// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//     http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package aigateway

import (
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

const (
	backendFailureThreshold = 3
	backendCooldownDuration = 10 * time.Second
)

type backendStats struct {
	consecutiveFails int
	cooldownUntil    time.Time
	ewmaLatencyMS    int64
	hasLatency       bool
}

// Router picks ordered candidate backends per model using priority tiers,
// smooth weighted round-robin, integer EWMA latency, and short circuit-breaking.
type Router struct {
	mu             sync.Mutex
	stats          map[string]*backendStats
	currentWeights map[string]map[string]int64 // model+tier -> backendID -> weight accumulator
}

// NewRouter initializes a stateful backend router.
func NewRouter() *Router {
	return &Router{
		stats:          map[string]*backendStats{},
		currentWeights: map[string]map[string]int64{},
	}
}

// RecordOutcome updates latency EWMA and cooldown circuit breaker for backendID.
func (r *Router) RecordOutcome(backendID string, latencyMS int64, failed bool, now time.Time) {
	if r == nil || backendID == "" {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	st := r.stats[backendID]
	if st == nil {
		st = &backendStats{}
		r.stats[backendID] = st
	}
	if failed {
		st.consecutiveFails++
		if st.consecutiveFails >= backendFailureThreshold {
			st.cooldownUntil = now.Add(backendCooldownDuration)
		}
		return
	}
	st.consecutiveFails = 0
	st.cooldownUntil = time.Time{}
	if latencyMS < 0 {
		latencyMS = 0
	}
	if !st.hasLatency {
		st.ewmaLatencyMS = latencyMS
		st.hasLatency = true
	} else {
		st.ewmaLatencyMS = (7*st.ewmaLatencyMS + 3*latencyMS) / 10
	}
}

// SelectBackends returns enabled backends ordered by priority, health, and routingStrategy.
func (r *Router) SelectBackends(model *store.AIModelRecord, now time.Time) []store.AIModelBackend {
	if model == nil || len(model.Backends) == 0 {
		return nil
	}
	var enabled []store.AIModelBackend
	for _, b := range model.Backends {
		if b.Enabled {
			enabled = append(enabled, b)
		}
	}
	if len(enabled) == 0 {
		return nil
	}

	r.mu.Lock()
	defer r.mu.Unlock()

	var healthy, cooling []store.AIModelBackend
	for _, b := range enabled {
		st := r.stats[b.ID]
		if st != nil && st.cooldownUntil.After(now) {
			cooling = append(cooling, b)
		} else {
			healthy = append(healthy, b)
		}
	}

	orderTiers := func(list []store.AIModelBackend, advanceWeights bool) []store.AIModelBackend {
		if len(list) == 0 {
			return nil
		}
		byPrio := map[int32][]store.AIModelBackend{}
		var prios []int32
		for _, b := range list {
			if _, ok := byPrio[b.Priority]; !ok {
				prios = append(prios, b.Priority)
			}
			byPrio[b.Priority] = append(byPrio[b.Priority], b)
		}
		sort.Slice(prios, func(i, j int) bool { return prios[i] < prios[j] })

		var ordered []store.AIModelBackend
		for _, prio := range prios {
			tier := byPrio[prio]
			switch model.RoutingStrategy {
			case store.AIRoutingLeastLatency:
				sort.SliceStable(tier, func(i, j int) bool {
					li, hi := r.latencyLocked(tier[i].ID)
					lj, hj := r.latencyLocked(tier[j].ID)
					if hi != hj {
						return !hi // probe unmeasured healthy backends first
					}
					if li != lj {
						return li < lj
					}
					return tier[i].Weight > tier[j].Weight
				})
				ordered = append(ordered, tier...)
			case store.AIRoutingPriority:
				sort.SliceStable(tier, func(i, j int) bool {
					if tier[i].Weight != tier[j].Weight {
						return tier[i].Weight > tier[j].Weight
					}
					return tier[i].ID < tier[j].ID
				})
				ordered = append(ordered, tier...)
			default: // weighted
				if advanceWeights {
					ordered = append(ordered, r.smoothWeightedOrderLocked(model.Name, prio, tier)...)
				} else {
					sort.SliceStable(tier, func(i, j int) bool {
						return tier[i].Weight > tier[j].Weight
					})
					ordered = append(ordered, tier...)
				}
			}
		}
		return ordered
	}

	out := orderTiers(healthy, true)
	out = append(out, orderTiers(cooling, false)...)
	return out
}

func (r *Router) latencyLocked(id string) (int64, bool) {
	st := r.stats[id]
	if st == nil || !st.hasLatency {
		return 0, false
	}
	return st.ewmaLatencyMS, true
}

func (r *Router) smoothWeightedOrderLocked(modelName string, prio int32, tier []store.AIModelBackend) []store.AIModelBackend {
	if len(tier) <= 1 {
		return tier
	}
	tierKey := fmt.Sprintf("%s#%d", modelName, prio)
	cw := r.currentWeights[tierKey]
	if cw == nil {
		cw = map[string]int64{}
		r.currentWeights[tierKey] = cw
	}
	var totalWeight int64
	bestIdx := 0
	for i, b := range tier {
		w := int64(b.Weight)
		if w <= 0 {
			w = 1
		}
		totalWeight += w
		cw[b.ID] += w
		if cw[b.ID] > cw[tier[bestIdx].ID] {
			bestIdx = i
		}
	}
	cw[tier[bestIdx].ID] -= totalWeight

	out := make([]store.AIModelBackend, 0, len(tier))
	out = append(out, tier[bestIdx])
	for i, b := range tier {
		if i != bestIdx {
			out = append(out, b)
		}
	}
	return out
}
