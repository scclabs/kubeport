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

package pricing

import (
	"testing"
	"time"
)

func TestSelectRuleAndRateUsage(t *testing.T) {
	t0 := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	rules := []Rule{
		{ID: "default-gpu", Metric: "gpu-hour", UnitPrice: "20.00", Currency: "CNY"},
		{ID: "h800-pool", Metric: "gpu-hour", ResourcePool: "elastic-h800", InstanceType: "gpu-h800-8x", UnitPrice: "58.00", Currency: "CNY"},
		{ID: "h800-spot", Metric: "gpu-hour", Cluster: "bj1", ResourcePool: "elastic-h800", InstanceType: "gpu-h800-8x", BillingMode: "spot", UnitPrice: "29.00", Currency: "CNY"},
	}

	got := SelectRule(rules, Query{
		Metric:       "gpu-hour",
		Cluster:      "bj1",
		ResourcePool: "elastic-h800",
		InstanceType: "gpu-h800-8x",
		BillingMode:  "spot",
		At:           t0,
	})
	if got == nil || got.ID != "h800-spot" {
		t.Fatalf("got = %+v, want h800-spot", got)
	}

	amt, err := RateUsage("2.5", got.UnitPrice)
	if err != nil || amt != "72.50" {
		t.Fatalf("RateUsage = %q, %v (want 72.50)", amt, err)
	}
}

func TestResolveReferencePriceUsesBaselineFallback(t *testing.T) {
	res := ResolveReferencePrice(nil, &InstanceSpec{
		InstanceType: "gpu-h800-8x",
		GPUType:      "NVIDIA-H800",
		GPUCount:     8,
	})
	if res.Metric != "gpu-hour" || res.UnitPrice != "58.00" || res.Currency != "CNY" {
		t.Fatalf("unexpected fallback resolution: %+v", res)
	}
}
