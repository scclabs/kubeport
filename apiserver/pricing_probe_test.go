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
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCanonicalGPUModel(t *testing.T) {
	cases := map[string]string{
		"NVIDIA-GeForce-RTX-5090": "RTX5090",
		"RTX-5090":                "RTX5090",
		"NVIDIA-H20-96GB":         "H20",
		"NVIDIA H100 80GB HBM3":   "H100",
		"NVIDIA H200 NVL":         "H200",
		"NVIDIA L40S":             "L40S",
		"NVIDIA L4":               "L4",
		"NVIDIA A100-SXM4-80GB":   "A100",
		"NVIDIA A10":              "A10",
		"gpu-h20-8x":              "H20",
		"gpu-5090-1x":             "RTX5090",
	}
	for input, want := range cases {
		if got := canonicalGPUModel(input); got != want {
			t.Errorf("canonicalGPUModel(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestSyncSpecPricesFromPublicMarketChannelsAndPreservesManual(t *testing.T) {
	var createdCRDs atomic.Int32
	var listedNodes atomic.Int32

	// Existing Operator-probed InstanceType CRDs only.
	store := map[string]map[string]any{
		"gpu-5090-1x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-5090-1x"},
			"spec":       map[string]any{"cpu": 16, "memory": "125Gi", "gpu": 1, "gpuType": "NVIDIA-GeForce-RTX-5090"},
		},
		"gpu-h100-8x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-h100-8x"},
			"spec":       map[string]any{"cpu": 96, "memory": "1024Gi", "gpu": 8, "gpuType": "NVIDIA-H100-80GB", "isResourceSpec": true},
		},
		"gpu-h20-8x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-h20-8x"},
			"spec":       map[string]any{"cpu": 64, "memory": "512Gi", "gpu": 8, "gpuType": "NVIDIA-H20-96GB", "isResourceSpec": true},
		},
		"cpu-8c16g": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "cpu-8c16g"},
			"spec":       map[string]any{"cpu": 8, "memory": "16Gi"},
		},
	}

	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodGet:
			items := make([]map[string]any, 0, len(store))
			for _, v := range store {
				items = append(items, v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "workspace.scclabs.dev/v1alpha1",
				"kind":       "InstanceTypeList",
				"items":      items,
			})
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodPost:
			createdCRDs.Add(1)
			http.Error(w, "apiserver must not synthesize InstanceType CRDs", http.StatusBadRequest)
		case strings.HasPrefix(r.URL.Path, "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/") && r.Method == http.MethodPut:
			var obj map[string]any
			_ = json.NewDecoder(r.Body).Decode(&obj)
			meta, _ := obj["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			store[name] = obj
			_ = json.NewEncoder(w).Encode(obj)
		case r.URL.Path == "/api/v1/nodes":
			listedNodes.Add(1)
			http.Error(w, "apiserver must not list nodes during pricing sync", http.StatusBadRequest)
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer k8sSrv.Close()

	// Local mock public pricing channels.
	fxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"amount":1.0,"base":"USD","rates":{"CNY":7.00}}`))
	}))
	defer fxSrv.Close()

	runpodSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"data":{"gpuTypes":[
			{"id":"NVIDIA GeForce RTX 5090","displayName":"RTX 5090","memoryInGb":32,"securePrice":1.40,"communityPrice":0.70},
			{"id":"NVIDIA H100 80GB HBM3","displayName":"H100 SXM","memoryInGb":80,"securePrice":4.00,"communityPrice":2.60},
			{"id":"NVIDIA RTX PRO 6000 Blackwell Server Edition MIG 1g.24gb","displayName":"PRO 6000 MIG 24GB","memoryInGb":24,"securePrice":0.69}
		]}}`))
	}))
	defer runpodSrv.Close()

	azureSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"Items":[
			{"armSkuName":"Standard_ND96isr_H100_v5","productName":"Virtual Machines NDsr H100 v5 Series","skuName":"ND96isrH100v5","currencyCode":"CNY","retailPrice":400.0},
			{"armSkuName":"Standard_D4s_v5","productName":"Virtual Machines Dsv5 Series","skuName":"D4s v5","currencyCode":"CNY","retailPrice":1.60},
			{"armSkuName":"Standard_D4s_v5","productName":"Virtual Machines Dsv5 Series Windows","skuName":"D4s v5","currencyCode":"CNY","retailPrice":3.20}
		]}`))
	}))
	defer azureSrv.Close()

	skySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/lambda/vms.csv":
			_, _ = w.Write([]byte("InstanceType,AcceleratorName,AcceleratorCount,vCPUs,MemoryGiB,Price,Region,GpuInfo,SpotPrice\n" +
				"gpu_8x_h100_sxm5,H100,8.0,208,1800,24.00,us-east-1,,\n" +
				"cpu_4x_generalx,,,4.0,16.0,0.40,us-east-1,,\n"))
		case "/shadeform/vms.csv":
			_, _ = w.Write([]byte("InstanceType,AcceleratorName,AcceleratorCount,vCPUs,MemoryGiB,Price,Region,GpuInfo,SpotPrice\n" +
				"B,H100,1.0,16,200,3.50,us-east-1,,\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer skySrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	s.market = &marketPricingClient{
		azureURL:        azureSrv.URL,
		runpodURL:       runpodSrv.URL,
		skypilotBaseURL: skySrv.URL,
		fxPrimaryURL:    fxSrv.URL,
		httpClient:      &http.Client{Timeout: 3 * time.Second},
		cacheTTL:        defaultMarketTTL,
		cache:           map[string]*MarketSnapshot{},
	}
	srv := newTestHTTPServer(t, s)

	// 1. Live sync populates all 4 existing CRDs from public market + fallback for H20.
	st, body := postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("sync status = %d, body = %s", st, body)
	}
	if createdCRDs.Load() != 0 {
		t.Fatalf("apiserver attempted to create %d InstanceType CRDs, want 0", createdCRDs.Load())
	}
	if listedNodes.Load() != 0 {
		t.Fatalf("apiserver attempted to list nodes %d times, want 0", listedNodes.Load())
	}

	var resp struct {
		Source   string               `json:"source"`
		Currency string               `json:"currency"`
		FXRate   float64              `json:"fxRate"`
		Updated  int                  `json:"updated"`
		Synced   []syncSpecResultItem `json:"synced"`
		Items    []SpecPriceRecord    `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if resp.Currency != "CNY" || resp.FXRate != 7.0 || resp.Updated < 4 {
		t.Fatalf("unexpected sync metadata: %+v", resp)
	}
	if !strings.HasPrefix(resp.Source, "public-market:") {
		t.Fatalf("expected public-market source summary, got %q", resp.Source)
	}

	bySpec := map[string]syncSpecResultItem{}
	for _, it := range resp.Synced {
		bySpec[it.InstanceType] = it
	}
	// gpu-5090-1x: RunPod 1.40 USD * 7.00 = 9.80 CNY
	if got := bySpec["gpu-5090-1x"]; got.UnitPrice != "9.80" || got.Source != "public-market:runpod" {
		t.Fatalf("gpu-5090-1x mismatch: %+v", got)
	}
	// gpu-h100-8x: azure=400/8=50, runpod=4*7=28, lambda=(24/8)*7=21, shadeform=3.5*7=24.5
	// sorted: [21, 24.5, 28, 50] -> median = (24.5 + 28) / 2 = 26.25 CNY
	if got := bySpec["gpu-h100-8x"]; got.UnitPrice != "26.25" || !strings.Contains(got.Source, "azure-retail") || len(got.Quotes) != 4 {
		t.Fatalf("gpu-h100-8x mismatch: %+v", got)
	}
	// gpu-h20-8x: China-only model -> baseline-fallback 32.00 CNY
	if got := bySpec["gpu-h20-8x"]; got.UnitPrice != "32.00" || got.Source != "baseline-fallback" {
		t.Fatalf("gpu-h20-8x mismatch: %+v", got)
	}
	// cpu-8c16g: azure=1.60/4=0.40, lambda=(0.40/4)*7=0.70 -> median=0.55 CNY
	if got := bySpec["cpu-8c16g"]; got.UnitPrice != "0.55" || !strings.Contains(got.Source, "public-market:") {
		t.Fatalf("cpu-8c16g mismatch: %+v", got)
	}

	// 2. Manual adjustment on gpu-5090-1x must be preserved when overwrite=false.
	spec5090 := store["gpu-5090-1x"]["spec"].(map[string]any)
	spec5090["referencePrice"] = map[string]any{
		"metric":    "gpu-hour",
		"unitPrice": "6.66",
		"currency":  "CNY",
		"source":    "manual",
		"poolOverrides": map[string]any{
			"vip-pool": "8.88",
		},
	}

	st, body = postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{"overwrite": false})
	if st != http.StatusOK {
		t.Fatalf("second sync status = %d, body = %s", st, body)
	}
	var resp2 struct {
		Items []SpecPriceRecord `json:"items"`
	}
	_ = json.Unmarshal(body, &resp2)
	foundBase, foundOverride := false, false
	for _, it := range resp2.Items {
		if it.InstanceType == "gpu-5090-1x" && it.ResourcePool == "" && it.UnitPrice == "6.66" {
			foundBase = true
		}
		if it.InstanceType == "gpu-5090-1x" && it.ResourcePool == "vip-pool" && it.UnitPrice == "8.88" {
			foundOverride = true
		}
	}
	if !foundBase || !foundOverride {
		t.Fatalf("manual price or poolOverride was overwritten: %+v", resp2.Items)
	}

	// 3. Re-running with overwrite=true refreshes the CRD from market rates.
	st, body = postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{"overwrite": true})
	if st != http.StatusOK {
		t.Fatalf("overwrite sync status = %d, body = %s", st, body)
	}
	var resp3 struct {
		Synced []syncSpecResultItem `json:"synced"`
	}
	_ = json.Unmarshal(body, &resp3)
	for _, it := range resp3.Synced {
		if it.InstanceType == "gpu-5090-1x" && it.UnitPrice != "9.80" {
			t.Fatalf("expected overwrite=true to refresh gpu-5090-1x to 9.80, got %+v", it)
		}
	}
}

func TestSyncSpecPricesCustomFeedAndOfflineFallback(t *testing.T) {
	store := map[string]map[string]any{
		"gpu-h100-1x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-h100-1x"},
			"spec":       map[string]any{"cpu": 16, "memory": "128Gi", "gpu": 1, "gpuType": "NVIDIA-H100"},
		},
		"gpu-5090-1x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-5090-1x"},
			"spec":       map[string]any{"cpu": 16, "memory": "125Gi", "gpu": 1, "gpuType": "RTX-5090"},
		},
	}

	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodGet:
			items := make([]map[string]any, 0, len(store))
			for _, v := range store {
				items = append(items, v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "workspace.scclabs.dev/v1alpha1",
				"kind":       "InstanceTypeList",
				"items":      items,
			})
		case strings.HasPrefix(r.URL.Path, "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/") && r.Method == http.MethodPut:
			var obj map[string]any
			_ = json.NewDecoder(r.Body).Decode(&obj)
			name := obj["metadata"].(map[string]any)["name"].(string)
			store[name] = obj
			_ = json.NewEncoder(w).Encode(obj)
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer k8sSrv.Close()

	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "upstream down", http.StatusServiceUnavailable)
	}))
	defer downSrv.Close()

	feedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{
			"source": "internal-volc",
			"currency": "CNY",
			"gpu": {"H100": 55.5},
			"storagePerGiBHour": 0.0015
		}`))
	}))
	defer feedSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	s.market = &marketPricingClient{
		customFeedURL:   feedSrv.URL,
		azureURL:        downSrv.URL,
		runpodURL:       downSrv.URL,
		skypilotBaseURL: downSrv.URL,
		fxPrimaryURL:    downSrv.URL,
		fxSecondaryURL:  downSrv.URL,
		httpClient:      &http.Client{Timeout: 2 * time.Second},
		cacheTTL:        defaultMarketTTL,
		cache:           map[string]*MarketSnapshot{},
	}
	srv := newTestHTTPServer(t, s)

	st, body := postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("sync status = %d, body = %s", st, body)
	}
	var resp struct {
		FXSource string               `json:"fxSource"`
		FXRate   float64              `json:"fxRate"`
		Synced   []syncSpecResultItem `json:"synced"`
		Items    []SpecPriceRecord    `json:"items"`
	}
	_ = json.Unmarshal(body, &resp)
	if resp.FXSource != "fallback" || resp.FXRate != fallbackUSDToCNY {
		t.Fatalf("expected fallback FX, got source=%q rate=%v", resp.FXSource, resp.FXRate)
	}

	bySpec := map[string]syncSpecResultItem{}
	for _, it := range resp.Synced {
		bySpec[it.InstanceType] = it
	}
	if bySpec["gpu-h100-1x"].UnitPrice != "55.50" || bySpec["gpu-h100-1x"].Source != "custom-feed:internal-volc" {
		t.Fatalf("expected custom feed price for H100, got %+v", bySpec["gpu-h100-1x"])
	}
	if bySpec["gpu-5090-1x"].UnitPrice != "9.80" || bySpec["gpu-5090-1x"].Source != "baseline-fallback" {
		t.Fatalf("expected offline baseline fallback for 5090, got %+v", bySpec["gpu-5090-1x"])
	}

	var storagePrice string
	for _, it := range resp.Items {
		if it.InstanceType == "*" && it.Metric == "storage-gib-hour" {
			storagePrice = it.UnitPrice
		}
	}
	if storagePrice != "0.0015" {
		t.Fatalf("expected custom feed storage price 0.0015, got %q", storagePrice)
	}
}

func TestSyncSpecPricesDetectsStaleCRDPruning(t *testing.T) {
	store := map[string]map[string]any{
		"rtx5090-1x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "rtx5090-1x"},
			"spec":       map[string]any{"cpu": 16, "memory": "64Gi", "gpu": 1, "gpuType": "RTX-5090"},
		},
		"cpu-4c8g": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "cpu-4c8g"},
			"spec":       map[string]any{"cpu": 4, "memory": "8Gi"},
		},
	}

	// Simulate an outdated Kubernetes CRD schema that silently prunes spec.referencePrice
	// and still responds HTTP 200 on PUT.
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodGet:
			items := make([]map[string]any, 0, len(store))
			for _, v := range store {
				items = append(items, v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "workspace.scclabs.dev/v1alpha1",
				"kind":       "InstanceTypeList",
				"items":      items,
			})
		case strings.HasPrefix(r.URL.Path, "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/") && r.Method == http.MethodPut:
			var obj map[string]any
			_ = json.NewDecoder(r.Body).Decode(&obj)
			if spec, ok := obj["spec"].(map[string]any); ok {
				delete(spec, "referencePrice")
			}
			name := obj["metadata"].(map[string]any)["name"].(string)
			store[name] = obj
			_ = json.NewEncoder(w).Encode(obj)
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer k8sSrv.Close()

	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer downSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	s.market = &marketPricingClient{
		azureURL:        downSrv.URL,
		runpodURL:       downSrv.URL,
		skypilotBaseURL: downSrv.URL,
		fxPrimaryURL:    downSrv.URL,
		fxSecondaryURL:  downSrv.URL,
		httpClient:      &http.Client{Timeout: 2 * time.Second},
		cacheTTL:        defaultMarketTTL,
		cache:           map[string]*MarketSnapshot{},
	}
	srv := newTestHTTPServer(t, s)

	st, body := postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{})
	if st != http.StatusOK {
		t.Fatalf("sync status = %d, body = %s", st, body)
	}
	var resp struct {
		Created int                  `json:"created"`
		Updated int                  `json:"updated"`
		Errors  int                  `json:"errors"`
		Synced  []syncSpecResultItem `json:"synced"`
		Items   []SpecPriceRecord    `json:"items"`
	}
	if err := json.Unmarshal(body, &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Errors != 2 || resp.Updated != 0 || resp.Created != 4 {
		t.Fatalf("expected errors=2 updated=0 created=4, got %+v", resp)
	}
	if len(resp.Synced) != 2 {
		t.Fatalf("expected 2 synced items, got %d", len(resp.Synced))
	}
	for _, item := range resp.Synced {
		if item.Action != "error" || !strings.Contains(item.Error, "pruned spec.referencePrice") {
			t.Fatalf("expected pruning error item, got %+v", item)
		}
	}
	for _, rec := range resp.Items {
		if rec.InstanceType == "rtx5090-1x" || rec.InstanceType == "cpu-4c8g" {
			t.Fatalf("pruned InstanceType price should not be recorded in items: %+v", rec)
		}
	}
}

func TestCanonicalGPUModelShortTokenBoundary(t *testing.T) {
	if got := canonicalGPUModel("gpt-4-worker"); got != "" {
		t.Fatalf("gpt-4-worker false matched GPU model %q", got)
	}
	if got := canonicalGPUModel("pool-4-cpu"); got != "" {
		t.Fatalf("pool-4-cpu false matched GPU model %q", got)
	}
	if got := canonicalGPUModel("Standard_NC4as_T4_v3"); got != "T4" {
		t.Fatalf("Standard_NC4as_T4_v3 = %q, want T4", got)
	}
	if got := canonicalGPUModel("NVIDIA L4"); got != "L4" {
		t.Fatalf("NVIDIA L4 = %q, want L4", got)
	}
}

func TestPricingPersistencePoolOverridePreservationAndGatewayDefaults(t *testing.T) {
	store := map[string]map[string]any{
		"gpu-h100-8x": {
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "InstanceType",
			"metadata":   map[string]any{"name": "gpu-h100-8x"},
			"spec": map[string]any{
				"cpu":     96,
				"memory":  "1024Gi",
				"gpu":     8,
				"gpuType": "NVIDIA-H100",
				"referencePrice": map[string]any{
					"metric":        "gpu-hour",
					"unitPrice":     "40.00",
					"currency":      "CNY",
					"poolOverrides": map[string]any{"vip-pool": "45.00"},
				},
			},
		},
	}

	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/instancetypes" && r.Method == http.MethodGet:
			items := make([]map[string]any, 0, len(store))
			for _, v := range store {
				items = append(items, v)
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"apiVersion": "workspace.scclabs.dev/v1alpha1", "kind": "InstanceTypeList", "items": items})
		case strings.HasPrefix(r.URL.Path, "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/") && r.Method == http.MethodGet:
			name := strings.TrimPrefix(r.URL.Path, "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/")
			if obj, ok := store[name]; ok {
				_ = json.NewEncoder(w).Encode(obj)
				return
			}
			http.NotFound(w, r)
		case strings.HasPrefix(r.URL.Path, "/apis/workspace.scclabs.dev/v1alpha1/instancetypes/") && r.Method == http.MethodPut:
			var obj map[string]any
			_ = json.NewDecoder(r.Body).Decode(&obj)
			name := obj["metadata"].(map[string]any)["name"].(string)
			store[name] = obj
			_ = json.NewEncoder(w).Encode(obj)
		default:
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	}))
	defer k8sSrv.Close()

	downSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "offline", http.StatusServiceUnavailable)
	}))
	defer downSrv.Close()

	s := newStandaloneTestServer(t, k8sSrv.URL)
	s.market = &marketPricingClient{
		azureURL: downSrv.URL, runpodURL: downSrv.URL, skypilotBaseURL: downSrv.URL,
		fxPrimaryURL: downSrv.URL, fxSecondaryURL: downSrv.URL,
		httpClient: &http.Client{Timeout: 2 * time.Second}, cacheTTL: defaultMarketTTL, cache: map[string]*MarketSnapshot{},
	}
	srv := newTestHTTPServer(t, s)

	// 1. Fresh server hydrates GET /v1/pricing and GET /v1/pricing/{id} directly from InstanceType CRD.
	var listResp struct {
		Items []SpecPriceRecord `json:"items"`
	}
	getJSON(t, srv, "/v1/pricing", testSecret, &listResp)
	if len(listResp.Items) != 2 {
		t.Fatalf("expected GET /v1/pricing to hydrate base + poolOverride from CRD, got %+v", listResp.Items)
	}
	var itemResp SpecPriceRecord
	getJSON(t, srv, "/v1/pricing/"+SpecPriceID("gpu-h100-8x", "vip-pool", "gpu-hour"), testSecret, &itemResp)
	if itemResp.UnitPrice != "45.00" {
		t.Fatalf("GET /v1/pricing/{id} = %+v, want 45.00", itemResp)
	}

	// 2. sync with overwrite=true preserves poolOverrides and seeds gateway-hour defaults.
	st, body := postJSONStatus(t, srv, "/v1/pricing?action=sync", testSecret, map[string]any{"overwrite": true})
	if st != http.StatusOK {
		t.Fatalf("sync status=%d body=%s", st, body)
	}
	var syncResp struct {
		Items []SpecPriceRecord `json:"items"`
	}
	_ = json.Unmarshal(body, &syncResp)
	var hasOverride, hasGatewayHTTP bool
	for _, it := range syncResp.Items {
		if it.InstanceType == "gpu-h100-8x" && it.ResourcePool == "vip-pool" && it.UnitPrice == "45.00" {
			hasOverride = true
		}
		if it.Metric == "gateway-hour" && it.InstanceType == "dedicated-http" {
			hasGatewayHTTP = true
		}
	}
	if !hasOverride || !hasGatewayHTTP {
		t.Fatalf("expected poolOverride preserved and gateway-hour seeded, got %+v", syncResp.Items)
	}

	// 3. POST /v1/pricing persists unitPrice onto InstanceType CRD even after clearing s.prices.
	stUp, bodyUp := postJSONStatus(t, srv, "/v1/pricing", testSecret, map[string]any{
		"instanceType": "gpu-h100-8x",
		"metric":       "gpu-hour",
		"unitPrice":    "38.50",
		"currency":     "CNY",
	})
	if stUp != http.StatusCreated {
		t.Fatalf("upsert status=%d body=%s", stUp, bodyUp)
	}
	s.prices.delete(SpecPriceID("gpu-h100-8x", "", "gpu-hour"))
	var reloaded SpecPriceRecord
	getJSON(t, srv, "/v1/pricing/"+SpecPriceID("gpu-h100-8x", "", "gpu-hour"), testSecret, &reloaded)
	if reloaded.UnitPrice != "38.5" {
		t.Fatalf("expected CRD-persisted price 38.5, got %+v", reloaded)
	}
}
