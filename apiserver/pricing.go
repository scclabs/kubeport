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

package apiserver

import (
	"encoding/json"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
)

// SpecPriceRecord defines a reference unit price for an InstanceType (and
// optional ResourcePool) and usage metric used for private-deployment usage
// statistics.
type SpecPriceRecord struct {
	ID           string    `json:"id"`
	InstanceType string    `json:"instanceType"`
	ResourcePool string    `json:"resourcePool,omitempty"`
	Metric       string    `json:"metric"`
	UnitPrice    string    `json:"unitPrice"`
	Currency     string    `json:"currency"`
	Description  string    `json:"description,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// SpecPriceFilter filters spec price listings.
type SpecPriceFilter struct {
	InstanceType string
	ResourcePool string
	Metric       string
}

// SpecPriceID derives the canonical rule ID for a (instanceType, resourcePool,
// metric) tuple.
func SpecPriceID(instanceType, resourcePool, metric string) string {
	inst := strings.TrimSpace(instanceType)
	if inst == "" {
		inst = "*"
	}
	pool := strings.TrimSpace(resourcePool)
	if pool == "" {
		pool = "*"
	}
	return inst + ":" + pool + ":" + strings.TrimSpace(metric)
}

type specPriceStore struct {
	mu    sync.RWMutex
	items map[string]*SpecPriceRecord
}

func newSpecPriceStore() *specPriceStore {
	return &specPriceStore{items: map[string]*SpecPriceRecord{}}
}

func (s *specPriceStore) list(filter *SpecPriceFilter) []SpecPriceRecord {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SpecPriceRecord, 0, len(s.items))
	for _, rec := range s.items {
		if filter != nil {
			if filter.InstanceType != "" && rec.InstanceType != filter.InstanceType {
				continue
			}
			if filter.ResourcePool != "" && rec.ResourcePool != filter.ResourcePool {
				continue
			}
			if filter.Metric != "" && rec.Metric != filter.Metric {
				continue
			}
		}
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func (s *specPriceStore) get(id string) (*SpecPriceRecord, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	rec, ok := s.items[id]
	if !ok {
		return nil, false
	}
	cp := *rec
	return &cp, true
}

func (s *specPriceStore) upsert(rec *SpecPriceRecord) SpecPriceRecord {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	cp := *rec
	if existing, ok := s.items[cp.ID]; ok {
		cp.CreatedAt = existing.CreatedAt
	} else if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	stored := cp
	s.items[cp.ID] = &stored
	return cp
}

func (s *specPriceStore) delete(id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.items, id)
}

var validPricingMetrics = map[string]bool{
	"gpu-hour":         true,
	"cpu-hour":         true,
	"storage-gib-hour": true,
	"registry-gib":     true,
	"object-gib":       true,
	"sandbox-second":   true,
	"gateway-hour":     true,
}

// v1Pricing serves GET and POST on /v1/pricing and /api/v1/pricing.
//
// Spec pricing lets administrators configure reference unit prices per
// InstanceType (optionally narrowed by ResourcePool) and usage metric so that
// usage statistics (/v1/metering) can report per-spec cost estimates alongside
// physical consumption. Raw physical metering outbox endpoints
// (/v1/metering/records, /v1/workspaces/{ws}/meteringRecords) remain pricing-free
// for Layer 3 public-cloud billing integration.
func (s *Server) v1Pricing(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		items := s.prices.list(&SpecPriceFilter{
			InstanceType: strings.TrimSpace(q.Get("instance_type")),
			ResourcePool: strings.TrimSpace(q.Get("resource_pool")),
			Metric:       strings.TrimSpace(q.Get("metric")),
		})
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})

	case http.MethodPost:
		if !p.IsPlatformAdmin() {
			writeErr(w, api.Forbidden("only platform administrators can manage spec pricing",
				"use a platform-admin credential"))
			return
		}
		if strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("action")), "sync") {
			s.syncSpecPrices(w, r)
			return
		}
		s.withIdempotency(w, r, s.upsertSpecPrice)

	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// v1PricingItem serves GET and DELETE on /v1/pricing/{id} and /api/v1/pricing/{id}.
func (s *Server) v1PricingItem(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	id := strings.TrimSpace(chi.URLParam(r, "id"))
	if id == "" {
		writeErr(w, api.BadRequest("pricing rule id is required", ""))
		return
	}

	switch r.Method {
	case http.MethodGet:
		rec, ok := s.prices.get(id)
		if !ok {
			writeErr(w, api.NotFound("spec price "+id+" not found", ""))
			return
		}
		writeJSON(w, http.StatusOK, rec)

	case http.MethodDelete:
		if !p.IsPlatformAdmin() {
			writeErr(w, api.Forbidden("only platform administrators can delete spec pricing",
				"use a platform-admin credential"))
			return
		}
		s.prices.delete(id)
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "id": id})

	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (s *Server) upsertSpecPrice(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		ID           string `json:"id"`
		InstanceType string `json:"instanceType"`
		ResourcePool string `json:"resourcePool"`
		Metric       string `json:"metric"`
		UnitPrice    string `json:"unitPrice"`
		Currency     string `json:"currency"`
		Description  string `json:"description"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("invalid spec price payload: "+err.Error(), ""))
		return
	}

	req.InstanceType = strings.TrimSpace(req.InstanceType)
	if req.InstanceType == "" {
		req.InstanceType = "*"
	}
	req.ResourcePool = strings.TrimSpace(req.ResourcePool)
	req.Metric = strings.TrimSpace(req.Metric)
	if req.Metric == "" {
		req.Metric = "gpu-hour"
	}
	if !validPricingMetrics[req.Metric] {
		writeErr(w, api.BadRequest("unsupported metric "+req.Metric,
			"supported metrics: gpu-hour, cpu-hour, storage-gib-hour, registry-gib, object-gib, sandbox-second, gateway-hour"))
		return
	}
	req.UnitPrice = strings.TrimSpace(req.UnitPrice)
	if req.UnitPrice == "" {
		writeErr(w, api.BadRequest("unitPrice is required", `{"instanceType":"gpu-h100-8x","metric":"gpu-hour","unitPrice":"120.00","currency":"CNY"}`))
		return
	}
	priceRat, ok := new(big.Rat).SetString(req.UnitPrice)
	if !ok || priceRat.Sign() < 0 {
		writeErr(w, api.BadRequest("unitPrice must be a non-negative decimal string", `example: "12.50"`))
		return
	}
	req.Currency = strings.ToUpper(strings.TrimSpace(req.Currency))
	if req.Currency == "" {
		req.Currency = "CNY"
	}

	id := strings.TrimSpace(req.ID)
	if id == "" {
		id = SpecPriceID(req.InstanceType, req.ResourcePool, req.Metric)
	}
	stored := s.prices.upsert(&SpecPriceRecord{
		ID:           id,
		InstanceType: req.InstanceType,
		ResourcePool: req.ResourcePool,
		Metric:       req.Metric,
		UnitPrice:    trimDecimal(priceRat.FloatString(6)),
		Currency:     req.Currency,
		Description:  strings.TrimSpace(req.Description),
	})
	writeJSON(w, http.StatusCreated, stored)
}

// matchSpecPrice selects the most specific SpecPriceRecord matching
// (instanceType, resourcePool, metric):
//   - exact instanceType + exact resourcePool (score 3)
//   - exact instanceType + any resourcePool   (score 2)
//   - wildcard "*"       + exact resourcePool (score 1)
//   - wildcard "*"       + any resourcePool   (score 0)
func matchSpecPrice(prices []SpecPriceRecord, instanceType, resourcePool, metric string) *SpecPriceRecord {
	var best *SpecPriceRecord
	bestScore := -1
	for i := range prices {
		pr := &prices[i]
		if pr.Metric != metric {
			continue
		}
		if pr.InstanceType != "*" && pr.InstanceType != instanceType {
			continue
		}
		if pr.ResourcePool != "" && pr.ResourcePool != resourcePool {
			continue
		}
		score := 0
		if pr.InstanceType != "*" {
			score += 2
		}
		if pr.ResourcePool != "" {
			score++
		}
		if score > bestScore || (score == bestScore && best != nil && pr.ID < best.ID) {
			best = pr
			bestScore = score
		}
	}
	return best
}

// multiplyDecimal multiplies two non-negative decimal strings using exact
// math/big.Rat arithmetic.
func multiplyDecimal(quantity, unitPrice string) string {
	q := parseRatOrZero(quantity)
	p := parseRatOrZero(unitPrice)
	prod := new(big.Rat).Mul(q, p)
	return trimDecimal(prod.FloatString(6))
}
