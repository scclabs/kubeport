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

package kubeutil

import (
	"fmt"
	"time"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// DefaultTidalGracePeriodSeconds is the default SIGTERM checkpoint grace window
// applied to workloads scheduled onto Tidal pools when no explicit override is set.
const DefaultTidalGracePeriodSeconds int64 = 900

// IsTidalPool reports whether pool is configured with Tidal availability.
func IsTidalPool(pool *workspacev1alpha1.ResourcePool) bool {
	return pool != nil && IsTidalPoolSpec(&pool.Spec)
}

// IsTidalPoolSpec reports whether spec declares Tidal availability.
func IsTidalPoolSpec(spec *workspacev1alpha1.ResourcePoolSpec) bool {
	return spec != nil && spec.Availability != nil && spec.Availability.Kind == workspacev1alpha1.ResourcePoolAvailabilityTidal
}

// PoolAllowsAutoAllocate reports whether a pool may supply whole idle nodes for
// autoAllocate reservations (and commercial sellable node inventory).
func PoolAllowsAutoAllocate(pool *workspacev1alpha1.ResourcePool) bool {
	if pool == nil {
		return false
	}
	if pool.Spec.Availability != nil && pool.Spec.Availability.AllowAutoAllocate != nil {
		return *pool.Spec.Availability.AllowAutoAllocate
	}
	if IsTidalPool(pool) || pool.Spec.BillingMode == wellknown.BillingSpot {
		return false
	}
	return true
}

// PoolAvailabilityState returns the effective operational state of pool.
func PoolAvailabilityState(pool *workspacev1alpha1.ResourcePool) workspacev1alpha1.ResourcePoolAvailabilityState {
	if pool == nil || !IsTidalPool(pool) {
		return workspacev1alpha1.ResourcePoolAvailabilityStateOnline
	}
	if pool.Status.AvailabilityState != "" {
		return pool.Status.AvailabilityState
	}
	switch pool.Spec.Availability.DesiredState {
	case workspacev1alpha1.ResourcePoolDesiredDrain:
		return workspacev1alpha1.ResourcePoolAvailabilityStateDraining
	case workspacev1alpha1.ResourcePoolDesiredOffline:
		return workspacev1alpha1.ResourcePoolAvailabilityStateOffline
	default:
		return workspacev1alpha1.ResourcePoolAvailabilityStateOnline
	}
}

// IsPoolAcceptingNewWorkloads reports whether new workloads or replicas may be admitted.
func IsPoolAcceptingNewWorkloads(pool *workspacev1alpha1.ResourcePool) bool {
	if !IsTidalPool(pool) {
		return true
	}
	return PoolAvailabilityState(pool) == workspacev1alpha1.ResourcePoolAvailabilityStateOnline
}

// IsPoolDrainingOrOffline reports whether existing workloads on pool must gracefully pause/drain.
func IsPoolDrainingOrOffline(pool *workspacev1alpha1.ResourcePool) bool {
	if !IsTidalPool(pool) {
		return false
	}
	switch PoolAvailabilityState(pool) {
	case workspacev1alpha1.ResourcePoolAvailabilityStateDraining,
		workspacev1alpha1.ResourcePoolAvailabilityStateDrained,
		workspacev1alpha1.ResourcePoolAvailabilityStateOffline:
		return true
	default:
		return false
	}
}

// EffectiveTerminationGracePeriod returns the pod termination grace period for
// a workload: an explicit workload override always wins; otherwise a Tidal pool
// contributes its configured GracePeriodSeconds or DefaultTidalGracePeriodSeconds.
func EffectiveTerminationGracePeriod(explicit *int64, pool *workspacev1alpha1.ResourcePoolSpec) *int64 {
	if explicit != nil {
		v := *explicit
		return &v
	}
	if IsTidalPoolSpec(pool) {
		if pool.Availability.GracePeriodSeconds != nil {
			v := int64(*pool.Availability.GracePeriodSeconds)
			return &v
		}
		v := DefaultTidalGracePeriodSeconds
		return &v
	}
	return nil
}

// TidalEvaluation is the pure output of evaluating a pool's availability window
// against the current clock and live node/workload counts.
type TidalEvaluation struct {
	State            workspacev1alpha1.ResourcePoolAvailabilityState
	WindowOpen       bool
	Drained          bool
	NextTransitionAt *time.Time
	Reason           string
	Message          string
}

// EvaluateTidalAvailability computes the operational state of a Tidal pool at now.
func EvaluateTidalAvailability(
	spec *workspacev1alpha1.ResourcePoolAvailabilitySpec,
	now time.Time,
	totalNodes, activeWorkloads int32,
) TidalEvaluation {
	if spec == nil || spec.Kind != workspacev1alpha1.ResourcePoolAvailabilityTidal {
		return TidalEvaluation{
			State:      workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
			WindowOpen: true,
			Drained:    activeWorkloads == 0,
			Reason:     "AlwaysOn",
			Message:    "pool is always on",
		}
	}

	shanghai, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		shanghai = time.UTC
	}
	loc := LoadTimezone(spec.Timezone, shanghai)
	nowLocal := now.In(loc)

	const lookWindow = 7 * 24 * time.Hour
	var desired workspacev1alpha1.ResourcePoolAvailabilityState
	var nextTransition *time.Time

	switch spec.DesiredState {
	case workspacev1alpha1.ResourcePoolDesiredOnline:
		desired = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
	case workspacev1alpha1.ResourcePoolDesiredDrain:
		desired = workspacev1alpha1.ResourcePoolAvailabilityStateDraining
	case workspacev1alpha1.ResourcePoolDesiredOffline:
		desired = workspacev1alpha1.ResourcePoolAvailabilityStateOffline
	default:
		onlineExpr, hasOnline := ParseCron(spec.OnlineCron)
		drainExpr, hasDrain := ParseCron(spec.DrainStartCron)
		offlineExpr, hasOffline := ParseCron(spec.OfflineCron)

		if !hasOnline && !hasDrain && !hasOffline {
			desired = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
			break
		}

		var prevOnline, prevDrain, prevOffline time.Time
		var okOnline, okDrain, okOffline bool
		if hasOnline {
			prevOnline, okOnline = onlineExpr.Prev(nowLocal, lookWindow)
		}
		if hasDrain {
			prevDrain, okDrain = drainExpr.Prev(nowLocal, lookWindow)
		}
		if hasOffline {
			prevOffline, okOffline = offlineExpr.Prev(nowLocal, lookWindow)
		}

		var preDrainEnd time.Time
		switch latestCronWinner(prevOnline, okOnline, prevDrain, okDrain, prevOffline, okOffline) {
		case "online":
			desired = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
		case "drain":
			if spec.PreDrainSeconds != nil && *spec.PreDrainSeconds > 0 {
				end := prevDrain.Add(time.Duration(*spec.PreDrainSeconds) * time.Second)
				if nowLocal.Before(end) {
					desired = workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain
					preDrainEnd = end
				} else {
					desired = workspacev1alpha1.ResourcePoolAvailabilityStateDraining
				}
			} else {
				desired = workspacev1alpha1.ResourcePoolAvailabilityStateDraining
			}
		case "offline":
			desired = workspacev1alpha1.ResourcePoolAvailabilityStateOffline
		default:
			if hasOnline {
				desired = workspacev1alpha1.ResourcePoolAvailabilityStateOffline
			} else {
				desired = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
			}
		}

		var candidates []time.Time
		if !preDrainEnd.IsZero() && preDrainEnd.After(nowLocal) {
			candidates = append(candidates, preDrainEnd)
		}
		switch desired {
		case workspacev1alpha1.ResourcePoolAvailabilityStateOnline:
			if hasDrain {
				if t, ok := drainExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
			if hasOffline {
				if t, ok := offlineExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
		case workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain:
			if hasOffline {
				if t, ok := offlineExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
			if hasOnline {
				if t, ok := onlineExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
		case workspacev1alpha1.ResourcePoolAvailabilityStateDraining:
			if hasOffline {
				if t, ok := offlineExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
			if hasOnline {
				if t, ok := onlineExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
		case workspacev1alpha1.ResourcePoolAvailabilityStateOffline:
			if hasOnline {
				if t, ok := onlineExpr.Next(nowLocal, lookWindow); ok {
					candidates = append(candidates, t)
				}
			}
		}
		nextTransition = earliestTime(candidates)
	}

	switch desired {
	case workspacev1alpha1.ResourcePoolAvailabilityStateOnline:
		if totalNodes == 0 {
			return TidalEvaluation{
				State:            workspacev1alpha1.ResourcePoolAvailabilityStateOffline,
				WindowOpen:       false,
				Drained:          activeWorkloads == 0,
				NextTransitionAt: nextTransition,
				Reason:           "WaitingForNodes",
				Message:          "tidal window is open; waiting for nodes to join",
			}
		}
		return TidalEvaluation{
			State:            workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
			WindowOpen:       true,
			Drained:          false,
			NextTransitionAt: nextTransition,
			Reason:           "TidalWindowOpen",
			Message:          fmt.Sprintf("tidal window open with %d node(s)", totalNodes),
		}

	case workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain:
		if totalNodes == 0 && activeWorkloads == 0 {
			return TidalEvaluation{
				State:            workspacev1alpha1.ResourcePoolAvailabilityStateOffline,
				WindowOpen:       false,
				Drained:          true,
				NextTransitionAt: nextTransition,
				Reason:           "TidalOffline",
				Message:          "tidal pool is offline with 0 nodes",
			}
		}
		return TidalEvaluation{
			State:            workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain,
			WindowOpen:       false,
			Drained:          false,
			NextTransitionAt: nextTransition,
			Reason:           "PreDrainHold",
			Message:          fmt.Sprintf("pre-drain window active; holding new workloads while %d active workload(s) finish", activeWorkloads),
		}

	default:
		if activeWorkloads > 0 {
			return TidalEvaluation{
				State:            workspacev1alpha1.ResourcePoolAvailabilityStateDraining,
				WindowOpen:       false,
				Drained:          false,
				NextTransitionAt: nextTransition,
				Reason:           "DrainingWorkloads",
				Message:          fmt.Sprintf("draining %d active workload(s)/attachment(s) before handoff", activeWorkloads),
			}
		}
		if totalNodes > 0 {
			return TidalEvaluation{
				State:            workspacev1alpha1.ResourcePoolAvailabilityStateDrained,
				WindowOpen:       false,
				Drained:          true,
				NextTransitionAt: nextTransition,
				Reason:           "PoolDrained",
				Message:          fmt.Sprintf("all %d node(s) drained and ready for cross-cluster handoff", totalNodes),
			}
		}
		return TidalEvaluation{
			State:            workspacev1alpha1.ResourcePoolAvailabilityStateOffline,
			WindowOpen:       false,
			Drained:          true,
			NextTransitionAt: nextTransition,
			Reason:           "TidalOffline",
			Message:          "tidal pool is offline with 0 nodes",
		}
	}
}

func latestCronWinner(
	prevOnline time.Time, okOnline bool,
	prevDrain time.Time, okDrain bool,
	prevOffline time.Time, okOffline bool,
) string {
	winner := ""
	var latest time.Time
	consider := func(name string, t time.Time, ok bool) {
		if !ok {
			return
		}
		// Equal timestamps break in favor of later order: offline > drain > online.
		if winner == "" || !t.Before(latest) {
			winner = name
			latest = t
		}
	}
	consider("online", prevOnline, okOnline)
	consider("drain", prevDrain, okDrain)
	consider("offline", prevOffline, okOffline)
	return winner
}

func earliestTime(candidates []time.Time) *time.Time {
	if len(candidates) == 0 {
		return nil
	}
	best := candidates[0]
	for _, c := range candidates[1:] {
		if c.Before(best) {
			best = c
		}
	}
	return &best
}
