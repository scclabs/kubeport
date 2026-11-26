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
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func seedGatewayTestEnv(t *testing.T, st store.Store) (plainKey, dedicatedKey string) {
	t.Helper()
	ctx := t.Context()
	if _, _, _, err := st.ApplyWalletEntry(ctx, store.ApplyWalletInput{
		Workspace: "team-a", Currency: "CNY", Type: "credit", Amount: "10.00", EntryID: "topup-gw", Operator: "admin",
	}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := st.TransferWallet(ctx, "team-a", "bob", "3.00", "xfer-bob", "lead", "sub"); err != nil {
		t.Fatal(err)
	}

	plainKey = store.AIKeyPrefix + "testkey_main"
	if err := st.CreateAIAPIKey(ctx, store.AIAPIKeyRecord{
		KeyID:         "ai-k-main",
		Name:          "team-key",
		Prefix:        plainKey[:12],
		TokenHash:     auth.HashToken(plainKey),
		Workspace:     "team-a",
		AllowedModels: []string{"qwen-shared", "qwen-dedicated"},
		RPMLimit:      50,
		TPMLimit:      500000,
	}); err != nil {
		t.Fatal(err)
	}
	dedicatedKey = store.AIKeyPrefix + "testkey_bob"
	if err := st.CreateAIAPIKey(ctx, store.AIAPIKeyRecord{
		KeyID:       "ai-k-bob",
		Name:        "bob-key",
		Prefix:      dedicatedKey[:12],
		TokenHash:   auth.HashToken(dedicatedKey),
		Workspace:   "team-a",
		WalletOwner: "bob",
		RPMLimit:    2,
		TPMLimit:    500,
	}); err != nil {
		t.Fatal(err)
	}
	return plainKey, dedicatedKey
}

func TestAIGatewayRoutingFailoverStreamingFallbackAndSettlement(t *testing.T) {
	ctx := t.Context()
	st := store.NewMemoryStore()
	mainKey, _ := seedGatewayTestEnv(t, st)

	var primaryCalls atomic.Int32
	primarySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := primaryCalls.Add(1)
		if n == 1 {
			http.Error(w, `{"error":"overloaded"}`, http.StatusServiceUnavailable)
			return
		}
		// Stream response with auto-injected stream_options.include_usage.
		raw, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(raw), `"include_usage":true`) {
			t.Errorf("expected injected stream_options.include_usage, got %s", raw)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"你好\"}}]}\n\n")
		_, _ = io.WriteString(w, "data: {\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":250,\"total_tokens\":1250,\"prompt_tokens_details\":{\"cached_tokens\":400}}}\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer primarySrv.Close()

	var fallbackSawModel atomic.Value
	fallbackSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		fallbackSawModel.Store(body["model"])
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"cmpl-1","choices":[{"message":{"content":"ok"}}],"usage":{"prompt_tokens":1000,"completion_tokens":500,"total_tokens":1500,"prompt_tokens_details":{"cached_tokens":500},"completion_tokens_details":{"reasoning_tokens":100}}}`)
	}))
	defer fallbackSrv.Close()

	if _, err := st.UpsertAIModel(ctx, store.AIModelRecord{
		Name:                  "qwen-shared",
		BillingMode:           store.AIBillingModeToken,
		RoutingStrategy:       store.AIRoutingPriority,
		InputPricePer1M:       "10.00",
		CachedInputPricePer1M: "2.00",
		OutputPricePer1M:      "20.00",
		ReasoningPricePer1M:   "40.00",
		Currency:              "CNY",
		Enabled:               true,
		Backends: []store.AIModelBackend{
			{ID: "primary", BaseURL: primarySrv.URL, Cluster: "bj1", Priority: 0, Weight: 100, Enabled: true},
			{ID: "fallback", BaseURL: fallbackSrv.URL, UpstreamModel: "qwen-2.5-upstream", Cluster: "bj2", Priority: 1, Weight: 100, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.UpsertAIModel(ctx, store.AIModelRecord{
		Name:             "qwen-dedicated",
		OwnerWorkspace:   "team-a",
		BillingMode:      store.AIBillingModeDedicated,
		RoutingStrategy:  store.AIRoutingWeighted,
		InputPricePer1M:  "99.00", // ignored because billingMode=dedicated prevents double billing
		OutputPricePer1M: "99.00",
		Currency:         "CNY",
		Enabled:          true,
		Backends: []store.AIModelBackend{
			{ID: "ded", BaseURL: fallbackSrv.URL, Enabled: true},
		},
	}); err != nil {
		t.Fatal(err)
	}

	gw := New(st)
	apiSrv := httptest.NewServer(http.StripPrefix("/ai/v1", gw.Handler()))
	defer apiSrv.Close()

	// 1. Primary fails once (503) -> seamlessly fails over to priority=1 backend with UpstreamModel rewrite.
	reqBody := []byte(`{"model":"qwen-shared","messages":[{"role":"user","content":"hello world"}]}`)
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, apiSrv.URL+"/ai/v1/chat/completions", bytes.NewReader(reqBody))
	req.Header.Set("Authorization", "Bearer "+mainKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("X-Kubeport-Backend-ID") != "fallback" {
		t.Fatalf("failover status=%d backend=%q", resp.StatusCode, resp.Header.Get("X-Kubeport-Backend-ID"))
	}
	if fallbackSawModel.Load() != "qwen-2.5-upstream" {
		t.Fatalf("expected rewritten upstream model, got %v", fallbackSawModel.Load())
	}

	// 2. Streaming SSE hits primary -> captures usage from injected stream_options chunk.
	streamBody := []byte(`{"model":"qwen-shared","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
	req2, _ := http.NewRequestWithContext(ctx, http.MethodPost, apiSrv.URL+"/ai/v1/chat/completions", bytes.NewReader(streamBody))
	req2.Header.Set("Authorization", "Bearer "+mainKey)
	resp2, err := http.DefaultClient.Do(req2)
	if err != nil {
		t.Fatal(err)
	}
	rawSSE, _ := io.ReadAll(resp2.Body)
	_ = resp2.Body.Close()
	if resp2.StatusCode != http.StatusOK || !strings.Contains(string(rawSSE), "你好") {
		t.Fatalf("SSE status=%d body=%s", resp2.StatusCode, rawSSE)
	}

	// 3. Dedicated model call records tokens with cost 0.000000 (no double billing).
	dedReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, apiSrv.URL+"/ai/v1/chat/completions", bytes.NewReader([]byte(`{"model":"qwen-dedicated","messages":[{"role":"user","content":"hi"}]}`)))
	dedReq.Header.Set("Authorization", "Bearer "+mainKey)
	resp3, err := http.DefaultClient.Do(dedReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp3.Body.Close()

	if err := gw.Flush(ctx); err != nil {
		t.Fatalf("Flush: %v", err)
	}
	recs, err := st.ListAITokenUsage(ctx, store.AITokenUsageFilter{Workspace: "team-a"})
	if err != nil || len(recs) != 3 {
		t.Fatalf("recorded usage = %d, err=%v", len(recs), err)
	}
	// Request #1 cost: uncachedIn 500*10 + cached 500*2 + stdOut 400*20 + reason 100*40 = (5000+1000+8000+4000)/1e6 = 0.018000
	// Request #2 cost: uncachedIn 600*10 + cached 400*2 + out 250*20 = (6000+800+5000)/1e6 = 0.011800
	// Request #3 cost: 0.000000 (dedicated)
	// Total paid = 0.029800 -> rounds 2dp to 0.03!
	settled, err := st.SettlePendingTokenUsage(ctx, false, time.Now().UTC())
	if err != nil || len(settled) != 1 || settled[0].Amount != "0.03" {
		t.Fatalf("settled = %+v, err=%v (want 0.03)", settled, err)
	}
	mainW, _ := st.GetWallet(ctx, "team-a", "")
	if mainW.Balance != "6.97" { // 10.00 - 3.00 transferred - 0.03 settled
		t.Fatalf("main wallet balance = %s, want 6.97", mainW.Balance)
	}
}

func TestAIGatewayRateLimitsDisconnectFallbackAndSolvency(t *testing.T) {
	ctx := t.Context()
	st := store.NewMemoryStore()
	_, bobKey := seedGatewayTestEnv(t, st)

	// Upstream omits usage so disconnect/missing-usage estimation runs.
	noUsageSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"id":"c1","choices":[{"message":{"content":"估计回复内容"}}]}`)
	}))
	defer noUsageSrv.Close()

	_, _ = st.UpsertAIModel(ctx, store.AIModelRecord{
		Name: "m-limit", BillingMode: store.AIBillingModeToken, Currency: "CNY", Enabled: true,
		Backends: []store.AIModelBackend{{ID: "b1", BaseURL: noUsageSrv.URL, Enabled: true}},
	})
	gw := New(st)
	srv := httptest.NewServer(http.StripPrefix("/ai/v1", gw.Handler()))
	defer srv.Close()

	// Call 1 & 2 succeed (RPM limit = 2 on bob's key); Call 3 hits 429 RPM_LIMIT.
	for i := range 2 {
		req, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/ai/v1/chat/completions", bytes.NewReader([]byte(`{"model":"m-limit","messages":[{"role":"user","content":"hello"}]}`)))
		req.Header.Set("Authorization", "Bearer "+bobKey)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("call %d status=%d", i+1, resp.StatusCode)
		}
	}
	req3, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/ai/v1/chat/completions", bytes.NewReader([]byte(`{"model":"m-limit","messages":[{"role":"user","content":"hello"}]}`)))
	req3.Header.Set("Authorization", "Bearer "+bobKey)
	resp3, _ := http.DefaultClient.Do(req3)
	_ = resp3.Body.Close()
	if resp3.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("expected 429 on 3rd request, got %d", resp3.StatusCode)
	}

	_ = gw.Flush(ctx)
	recs, _ := st.ListAITokenUsage(ctx, store.AITokenUsageFilter{KeyID: "ai-k-bob"})
	if len(recs) != 2 || !recs[0].Estimated || recs[0].TotalTokens == 0 {
		t.Fatalf("expected estimated token fallback records, got %+v", recs)
	}

	// Drain bob's sub-wallet to 0 -> CheckAdmission returns 402 INSUFFICIENT_BALANCE after invalidation.
	if _, _, _, err := st.ApplyWalletEntry(ctx, store.ApplyWalletInput{
		Workspace: "team-a", Owner: "bob", Currency: "CNY", Type: "debit", Amount: "3.00", EntryID: "drain-bob",
	}); err != nil {
		t.Fatal(err)
	}
	gw.InvalidateWalletCache("team-a", "bob")
	gw.Now = func() time.Time { return time.Now().UTC().Add(2 * time.Minute) } // clear RPM window
	req4, _ := http.NewRequestWithContext(ctx, http.MethodPost, srv.URL+"/ai/v1/chat/completions", bytes.NewReader([]byte(`{"model":"m-limit","messages":[{"role":"user","content":"hello"}]}`)))
	req4.Header.Set("Authorization", "Bearer "+bobKey)
	resp4, _ := http.DefaultClient.Do(req4)
	_ = resp4.Body.Close()
	if resp4.StatusCode != http.StatusPaymentRequired {
		t.Fatalf("expected 402 on empty wallet, got %d", resp4.StatusCode)
	}
}
