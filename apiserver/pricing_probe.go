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
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/kinds"
)

type syncSpecResultItem struct {
	InstanceType   string        `json:"instanceType"`
	CanonicalModel string        `json:"canonicalModel,omitempty"`
	Metric         string        `json:"metric"`
	UnitPrice      string        `json:"unitPrice"`
	Currency       string        `json:"currency"`
	Source         string        `json:"source"`
	Action         string        `json:"action"` // "updated" | "skipped" | "error"
	Description    string        `json:"description,omitempty"`
	Error          string        `json:"error,omitempty"`
	Quotes         []MarketQuote `json:"quotes,omitempty"`
}

// loadEffectiveSpecPrices merges active BillingRule CRDs (base layer),
// in-memory s.prices overrides/fallbacks (e.g. "*" storage-gib-hour and
// gateway-hour rules), and InstanceType.spec.referencePrice (canonical single
// source of truth on the InstanceType CRD).
func (s *Server) loadEffectiveSpecPrices(ctx context.Context) []SpecPriceRecord {
	byID := map[string]*SpecPriceRecord{}
	now := time.Now().UTC()

	dyn, dynErr := s.localDynClient()
	if dynErr == nil {
		if bk, bErr := kinds.LookupKind("BillingRule"); bErr == nil {
			if list, lErr := dyn.Resource(kinds.GVR(&bk)).List(ctx, metav1.ListOptions{}); lErr == nil {
				for i := range list.Items {
					if rec := specPriceFromBillingRule(&list.Items[i], now); rec != nil {
						byID[rec.ID] = rec
					}
				}
			}
		}
	}

	fallback := s.prices.list(nil)
	for i := range fallback {
		rec := fallback[i]
		byID[rec.ID] = &rec
	}

	if dynErr == nil {
		if k, kErr := kinds.LookupKind("InstanceType"); kErr == nil {
			if list, lErr := dyn.Resource(kinds.GVR(&k)).List(ctx, metav1.ListOptions{}); lErr == nil {
				for i := range list.Items {
					recs := specPricesFromInstanceType(&list.Items[i])
					for j := range recs {
						rec := recs[j]
						byID[rec.ID] = &rec
					}
				}
			}
		}
	}

	out := make([]SpecPriceRecord, 0, len(byID))
	for _, rec := range byID {
		out = append(out, *rec)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func specPriceFromBillingRule(u *unstructured.Unstructured, now time.Time) *SpecPriceRecord {
	spec, _ := u.Object["spec"].(map[string]any)
	if len(spec) == 0 {
		return nil
	}
	metric := strings.TrimSpace(asString(spec["metric"]))
	unitPrice := strings.TrimSpace(asString(spec["unitPrice"]))
	if metric == "" || unitPrice == "" {
		return nil
	}
	if from, err := asTime(spec["effectiveFrom"]); err == nil && from != nil && now.Before(*from) {
		return nil
	}
	if to, err := asTime(spec["effectiveTo"]); err == nil && to != nil && now.After(*to) {
		return nil
	}
	inst := strings.TrimSpace(asString(spec["instanceType"]))
	if inst == "" {
		inst = "*"
	}
	pool := strings.TrimSpace(asString(spec["resourcePool"]))
	currency := strings.ToUpper(strings.TrimSpace(asString(spec["currency"])))
	if currency == "" {
		currency = "CNY"
	}
	return &SpecPriceRecord{
		ID:           SpecPriceID(inst, pool, metric),
		InstanceType: inst,
		ResourcePool: pool,
		Metric:       metric,
		UnitPrice:    unitPrice,
		Currency:     currency,
		Description:  "BillingRule/" + u.GetName(),
		CreatedAt:    u.GetCreationTimestamp().UTC(),
		UpdatedAt:    u.GetCreationTimestamp().UTC(),
	}
}

func specPricesFromInstanceType(u *unstructured.Unstructured) []SpecPriceRecord {
	name := strings.TrimSpace(u.GetName())
	if name == "" {
		return nil
	}
	ref, found, _ := unstructured.NestedMap(u.Object, "spec", "referencePrice")
	if !found || len(ref) == 0 {
		return nil
	}
	unitPrice := strings.TrimSpace(asString(ref["unitPrice"]))
	metric := strings.TrimSpace(asString(ref["metric"]))
	if metric == "" {
		gpuCount, _, _ := unstructured.NestedInt64(u.Object, "spec", "gpu")
		if gpuCount > 0 {
			metric = "gpu-hour"
		} else {
			metric = "cpu-hour"
		}
	}
	currency := strings.ToUpper(strings.TrimSpace(asString(ref["currency"])))
	if currency == "" {
		currency = "CNY"
	}
	desc := strings.TrimSpace(asString(ref["description"]))

	var out []SpecPriceRecord
	if unitPrice != "" {
		out = append(out, SpecPriceRecord{
			ID:           SpecPriceID(name, "", metric),
			InstanceType: name,
			Metric:       metric,
			UnitPrice:    unitPrice,
			Currency:     currency,
			Description:  desc,
		})
	}
	if overrides, ok := ref["poolOverrides"].(map[string]any); ok {
		for pool, val := range overrides {
			poolName := strings.TrimSpace(pool)
			priceStr := strings.TrimSpace(asString(val))
			if poolName == "" || priceStr == "" {
				continue
			}
			out = append(out, SpecPriceRecord{
				ID:           SpecPriceID(name, poolName, metric),
				InstanceType: name,
				ResourcePool: poolName,
				Metric:       metric,
				UnitPrice:    priceStr,
				Currency:     currency,
				Description:  desc,
			})
		}
	}
	return out
}

// syncSpecPrices reads existing Operator-probed InstanceType CRDs (without
// probing Nodes or synthesizing new CRDs), fetches mainstream public cloud GPU /
// CPU pricing channels, and writes resolved reference prices onto
// InstanceType.spec.referencePrice without overwriting manually edited prices
// unless overwrite=true is requested.
func (s *Server) syncSpecPrices(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Overwrite bool   `json:"overwrite"`
		Currency  string `json:"currency"`
		Refresh   bool   `json:"refresh"`
	}
	if r.Body != nil {
		if raw, err := readBody(w, r); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &req)
		}
	}

	currency := strings.ToUpper(strings.TrimSpace(req.Currency))
	if currency != "USD" {
		currency = "CNY"
	}

	ctx := r.Context()
	market := s.market
	if market == nil {
		market = newMarketPricingClient(s.cfg.PricingFeedURL)
	}
	snap := market.Fetch(ctx, currency, req.Refresh)

	created := 0
	updated := 0
	skipped := 0
	failed := 0
	synced := make([]syncSpecResultItem, 0)

	dyn, err := s.localDynClient()
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	k, err := kinds.LookupKind("InstanceType")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	res := dyn.Resource(kinds.GVR(&k))
	list, err := res.List(ctx, metav1.ListOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	sort.Slice(list.Items, func(i, j int) bool {
		return list.Items[i].GetName() < list.Items[j].GetName()
	})

	for i := range list.Items {
		existing := list.Items[i].DeepCopy()
		spec := existingSpecFromInstanceType(existing)
		if spec.InstanceType == "" {
			continue
		}

		curPrice, _, _ := unstructured.NestedString(existing.Object, "spec", "referencePrice", "unitPrice")
		curMetric, _, _ := unstructured.NestedString(existing.Object, "spec", "referencePrice", "metric")
		curCurrency, _, _ := unstructured.NestedString(existing.Object, "spec", "referencePrice", "currency")
		curSource, _, _ := unstructured.NestedString(existing.Object, "spec", "referencePrice", "source")
		curDesc, _, _ := unstructured.NestedString(existing.Object, "spec", "referencePrice", "description")

		if strings.TrimSpace(curPrice) != "" && !req.Overwrite {
			skipped++
			if curMetric == "" {
				if spec.GPUCount > 0 || strings.TrimSpace(spec.GPUType) != "" {
					curMetric = "gpu-hour"
				} else {
					curMetric = "cpu-hour"
				}
			}
			if curCurrency == "" {
				curCurrency = currency
			}
			model := canonicalGPUModel(spec.GPUType)
			if model == "" && (spec.GPUCount > 0 || strings.TrimSpace(spec.GPUType) != "") {
				model = canonicalGPUModel(spec.InstanceType)
			}
			synced = append(synced, syncSpecResultItem{
				InstanceType:   spec.InstanceType,
				CanonicalModel: model,
				Metric:         curMetric,
				UnitPrice:      curPrice,
				Currency:       curCurrency,
				Source:         curSource,
				Action:         "skipped",
				Description:    curDesc,
			})
			continue
		}

		ref := resolveReferencePrice(snap, &spec)
		refMap := map[string]any{
			"metric":      ref.Metric,
			"unitPrice":   ref.UnitPrice,
			"currency":    ref.Currency,
			"source":      ref.Source,
			"description": ref.Description,
		}
		if curOverrides, hasOverrides, _ := unstructured.NestedMap(existing.Object, "spec", "referencePrice", "poolOverrides"); hasOverrides && len(curOverrides) > 0 {
			refMap["poolOverrides"] = curOverrides
		}
		_ = unstructured.SetNestedMap(existing.Object, refMap, "spec", "referencePrice")
		action := "updated"
		var itemErr string
		updatedObj, uErr := res.Update(ctx, existing, metav1.UpdateOptions{})
		if uErr != nil {
			action = "error"
			itemErr = uErr.Error()
			failed++
		} else {
			persistedPrice, _, _ := unstructured.NestedString(updatedObj.Object, "spec", "referencePrice", "unitPrice")
			if strings.TrimSpace(persistedPrice) == "" {
				action = "error"
				itemErr = "CRD instancetypes.workspace.scclabs.dev pruned spec.referencePrice; apply the latest charts/kp-cluster/crds/workspace.scclabs.dev_instancetypes.yaml"
				failed++
			} else {
				updated++
				s.prices.upsert(&SpecPriceRecord{
					ID:           SpecPriceID(spec.InstanceType, "", ref.Metric),
					InstanceType: spec.InstanceType,
					Metric:       ref.Metric,
					UnitPrice:    ref.UnitPrice,
					Currency:     ref.Currency,
					Description:  ref.Description,
				})
			}
		}
		synced = append(synced, syncSpecResultItem{
			InstanceType:   spec.InstanceType,
			CanonicalModel: ref.CanonicalModel,
			Metric:         ref.Metric,
			UnitPrice:      ref.UnitPrice,
			Currency:       ref.Currency,
			Source:         ref.Source,
			Action:         action,
			Description:    ref.Description,
			Error:          itemErr,
			Quotes:         ref.Quotes,
		})
	}

	// Ensure baseline wildcard storage & dedicated gateway fallback rates exist in memory without creating CRDs.
	storageID := SpecPriceID("*", "", "storage-gib-hour")
	if !s.prices.has(storageID) || req.Overwrite {
		exists := s.prices.has(storageID)
		storagePrice := formatMarketPrice(convertCurrency(0.0012, "CNY", snap.Currency, snap.FXRate))
		storageDesc := "基准参考价 · 持久化存储卷按量计费（元/GiB·时，可手动调整）"
		if snap.CustomStorageQuote != nil && snap.CustomStorageQuote.UnitPrice > 0 {
			storagePrice = formatMarketPrice(snap.CustomStorageQuote.UnitPrice)
			storageDesc = "自定义定价源 · 持久化存储卷按量计费（" + snap.CustomStorageQuote.Provider + "）"
		}
		s.prices.upsert(&SpecPriceRecord{
			ID:           storageID,
			InstanceType: "*",
			Metric:       "storage-gib-hour",
			UnitPrice:    storagePrice,
			Currency:     snap.Currency,
			Description:  storageDesc,
		})
		if exists {
			updated++
		} else {
			created++
		}
	} else {
		skipped++
	}

	gatewayBaselines := []struct {
		instanceType string
		cnyPrice     float64
		desc         string
	}{
		{"dedicated-http", 0.50, "基准参考价 · 独享 HTTP 网关按量计费（元/实例·时，可手动调整）"},
		{"dedicated-ssh", 0.30, "基准参考价 · 独享 SSH 网关按量计费（元/实例·时，可手动调整）"},
		{"*", 0.50, "基准参考价 · 独享网关通用兜底参考价（元/实例·时，可手动调整）"},
	}
	for _, gb := range gatewayBaselines {
		gwID := SpecPriceID(gb.instanceType, "", "gateway-hour")
		exists := s.prices.has(gwID)
		if !exists || req.Overwrite {
			s.prices.upsert(&SpecPriceRecord{
				ID:           gwID,
				InstanceType: gb.instanceType,
				Metric:       "gateway-hour",
				UnitPrice:    formatMarketPrice(convertCurrency(gb.cnyPrice, "CNY", snap.Currency, snap.FXRate)),
				Currency:     snap.Currency,
				Description:  gb.desc,
			})
			if exists {
				updated++
			} else {
				created++
			}
		} else {
			skipped++
		}
	}

	items := s.loadEffectiveSpecPrices(ctx)
	writeJSON(w, http.StatusOK, map[string]any{
		"source":   summarizeMarketSource(snap),
		"currency": snap.Currency,
		"fxRate":   snap.FXRate,
		"fxSource": snap.FXSource,
		"channels": snap.Channels,
		"synced":   synced,
		"created":  created,
		"updated":  updated,
		"skipped":  skipped,
		"errors":   failed,
		"items":    items,
		"total":    len(items),
	})
}

func existingSpecFromInstanceType(u *unstructured.Unstructured) existingInstanceSpec {
	name := strings.TrimSpace(u.GetName())
	displayName, _, _ := unstructured.NestedString(u.Object, "spec", "displayName")
	gpuCount, _, _ := unstructured.NestedInt64(u.Object, "spec", "gpu")
	gpuType, _, _ := unstructured.NestedString(u.Object, "spec", "gpuType")
	cpuCores, _, _ := unstructured.NestedInt64(u.Object, "spec", "cpu")
	memory, _, _ := unstructured.NestedString(u.Object, "spec", "memory")
	isRS, _, _ := unstructured.NestedBool(u.Object, "spec", "isResourceSpec")
	return existingInstanceSpec{
		InstanceType:   name,
		DisplayName:    strings.TrimSpace(displayName),
		GPUType:        strings.TrimSpace(gpuType),
		GPUCount:       gpuCount,
		CPUCores:       cpuCores,
		Memory:         strings.TrimSpace(memory),
		IsResourceSpec: isRS,
	}
}

func summarizeMarketSource(snap *MarketSnapshot) string {
	if snap == nil {
		return "baseline-fallback"
	}
	var okChannels []string
	hasCustom := false
	for _, ch := range snap.Channels {
		if ch.Status != "ok" || ch.Quotes == 0 {
			continue
		}
		if ch.Name == "custom-feed" {
			hasCustom = true
			continue
		}
		okChannels = append(okChannels, ch.Name)
	}
	sort.Strings(okChannels)
	switch {
	case hasCustom && len(okChannels) > 0:
		return "custom-feed+" + strings.Join(okChannels, "+")
	case hasCustom:
		return "custom-feed"
	case len(okChannels) > 0:
		return "public-market:" + strings.Join(okChannels, "+")
	default:
		return "baseline-fallback"
	}
}
