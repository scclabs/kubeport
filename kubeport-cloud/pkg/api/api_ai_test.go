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

package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/aigateway"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func TestAIGatewayControlPlaneDataPlaneExtAuthzAndBilling(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	sessions := auth.NewSessionStore(time.Hour)
	signer, err := auth.NewSigner("https://cloud.kubeport.test", nil)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	adminHash, _ := auth.HashPassword("admin-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "admin",
		Role:         "platform_admin",
		PasswordHash: adminHash,
	}); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	aliceHash, _ := auth.HashPassword("alice-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "alice",
		Role:         "user",
		Workspaces:   []string{"ws-a"},
		PasswordHash: aliceHash,
	}); err != nil {
		t.Fatalf("seed alice: %v", err)
	}

	gw := aigateway.New(st)
	srv := &Server{
		Store:     st,
		Sessions:  sessions,
		Signer:    signer,
		Client:    clusterclient.New(signer),
		AIGateway: gw,
		Version:   "test-ai",
	}
	cloudTS := httptest.NewServer(srv.Handler())
	defer cloudTS.Close()

	// Mock vLLM/llm-d upstream backend.
	var upstreamHits atomic.Int64
	upstreamTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		if r.Header.Get("Authorization") != "Bearer upstream-secret-xyz" {
			http.Error(w, "bad upstream key", http.StatusUnauthorized)
			return
		}
		var reqBody map[string]any
		_ = json.NewDecoder(r.Body).Decode(&reqBody)
		if reqBody["model"] != "Qwen/Qwen2.5-72B-Instruct" {
			http.Error(w, fmt.Sprintf("unexpected upstream model: %v", reqBody["model"]), http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-1",
			"object":  "chat.completion",
			"model":   reqBody["model"],
			"choices": []map[string]any{{"index": 0, "message": map[string]any{"role": "assistant", "content": "hi"}}},
			"usage": map[string]any{
				"prompt_tokens":     1000,
				"completion_tokens": 500,
				"total_tokens":      1500,
			},
		})
	}))
	defer upstreamTS.Close()

	// Login admin & alice.
	_, adminRaw := doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/auth/login", map[string]string{"username": "admin", "password": "admin-secret"}, nil)
	var adminLogin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(adminRaw, &adminLogin)

	_, aliceRaw := doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/auth/login", map[string]string{"username": "alice", "password": "alice-secret"}, nil)
	var aliceLogin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(aliceRaw, &aliceLogin)

	// 1. Non-admin cannot create global AI models.
	code, _ := doReq(t, cloudTS.URL, aliceLogin.Token, http.MethodPost, "/v1/ai/models", map[string]any{
		"name":     "qwen-72b",
		"backends": []map[string]any{{"id": "b1", "baseUrl": upstreamTS.URL, "enabled": true}},
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin model upsert, got %d", code)
	}

	// 2. Admin upserts AI model with secret API key -> response redacts secret and sets hasApiKey.
	code, modRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPost, "/v1/ai/models", map[string]any{
		"name":             "qwen-72b",
		"displayName":      "Qwen 2.5 72B",
		"billingMode":      "token",
		"routingStrategy":  "priority",
		"inputPricePer1M":  "10.00",
		"outputPricePer1M": "20.00",
		"currency":         "CNY",
		"backends": []map[string]any{
			{
				"id":            "primary",
				"provider":      "inferservice",
				"baseUrl":       upstreamTS.URL,
				"upstreamModel": "Qwen/Qwen2.5-72B-Instruct",
				"apiKey":        "upstream-secret-xyz",
				"weight":        100,
				"priority":      0,
				"enabled":       true,
			},
		},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("upsert ai model status=%d body=%s", code, string(modRaw))
	}
	if strings.Contains(string(modRaw), "upstream-secret-xyz") || !strings.Contains(string(modRaw), `"hasApiKey":true`) {
		t.Fatalf("expected secret redacted with hasApiKey:true, got %s", string(modRaw))
	}

	// 3. Alice lists models in ws-a & creates a kp_ai_ key.
	code, listModRaw := doReq(t, cloudTS.URL, aliceLogin.Token, http.MethodGet, "/v1/ai/models?workspace=ws-a", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(listModRaw), `"qwen-72b"`) || strings.Contains(string(listModRaw), "upstream-secret-xyz") {
		t.Fatalf("alice list models status=%d body=%s", code, string(listModRaw))
	}
	code, keyRaw := doReq(t, cloudTS.URL, aliceLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/ai/keys", map[string]any{
		"name":     "dev-key",
		"rpmLimit": 30,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("create ai key status=%d body=%s", code, string(keyRaw))
	}
	var keyResp struct {
		KeyID string `json:"keyId"`
		Token string `json:"token"`
	}
	_ = json.Unmarshal(keyRaw, &keyResp)
	if !strings.HasPrefix(keyResp.Token, "kp_ai_") {
		t.Fatalf("expected kp_ai_ token, got %q", keyResp.Token)
	}

	// 4. Empty wallet blocks inference and ext-authz with 402; top-up immediately unblocks (cache invalidated).
	code, _ = doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/ai/ext-authz", map[string]any{
		"model": "qwen-72b",
	}, map[string]string{"Authorization": "Bearer " + keyResp.Token})
	if code != http.StatusPaymentRequired {
		t.Fatalf("expected 402 on ext-authz with zero wallet balance, got %d", code)
	}

	code, walRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/wallet:credit", map[string]any{
		"amount": "1.00",
		"reason": "top-up",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("wallet credit status=%d body=%s", code, string(walRaw))
	}

	// Ext-authz now allows and exposes upstreamModel.
	code, extRaw := doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/ai/ext-authz", map[string]any{
		"token": keyResp.Token,
		"model": "qwen-72b",
	}, nil)
	if code != http.StatusOK || !strings.Contains(string(extRaw), `"allowed":true`) || !strings.Contains(string(extRaw), `"Qwen/Qwen2.5-72B-Instruct"`) {
		t.Fatalf("expected ext-authz allowed=true with upstreamModel, status=%d body=%s", code, string(extRaw))
	}

	// 5. Data plane /ai/v1/models and /ai/v1/chat/completions succeed and record exact usage.
	code, modelsV1Raw := doReq(t, cloudTS.URL, keyResp.Token, http.MethodGet, "/ai/v1/models", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(modelsV1Raw), `"qwen-72b"`) {
		t.Fatalf("/ai/v1/models status=%d body=%s", code, string(modelsV1Raw))
	}

	code, chatRaw := doReq(t, cloudTS.URL, keyResp.Token, http.MethodPost, "/ai/v1/chat/completions", map[string]any{
		"model":    "qwen-72b",
		"messages": []map[string]any{{"role": "user", "content": "hello"}},
	}, nil)
	if code != http.StatusOK || upstreamHits.Load() != 1 {
		t.Fatalf("/ai/v1/chat/completions status=%d hits=%d body=%s", code, upstreamHits.Load(), string(chatRaw))
	}

	// 6. External ingest endpoint rates missing costAmount & deduplicates by requestId.
	// 1000 prompt tokens @ 10/1M = 0.01 + 500 completion tokens @ 20/1M = 0.01 => total = 0.020000 per call.
	code, ingRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPost, "/v1/ai/usage:ingest", map[string]any{
		"records": []map[string]any{
			{
				"requestId":        "ext-req-1",
				"workspace":        "ws-a",
				"keyId":            keyResp.KeyID,
				"model":            "qwen-72b",
				"promptTokens":     1000,
				"completionTokens": 500,
			},
			{
				"requestId":        "ext-req-1", // duplicate requestId within batch
				"workspace":        "ws-a",
				"keyId":            keyResp.KeyID,
				"model":            "qwen-72b",
				"promptTokens":     1000,
				"completionTokens": 500,
			},
		},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("ingest ai usage status=%d body=%s", code, string(ingRaw))
	}
	var ingResp struct {
		Submitted int `json:"submitted"`
		Ingested  int `json:"ingested"`
	}
	_ = json.Unmarshal(ingRaw, &ingResp)
	if ingResp.Submitted != 2 || ingResp.Ingested != 1 {
		t.Fatalf("expected submitted=2 ingested=1 (idempotent), got %+v", ingResp)
	}

	// 7. Trigger settlement (flushes buffered gateway usage + ingests => 0.02 + 0.02 = 0.04 CNY).
	code, settleRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPost, "/v1/ai/billing:settle", map[string]any{
		"force": true,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("settle ai billing status=%d body=%s", code, string(settleRaw))
	}
	var settleResp struct {
		Settlements []store.AITokenSettlement `json:"settlements"`
		Total       int                       `json:"total"`
	}
	_ = json.Unmarshal(settleRaw, &settleResp)
	if settleResp.Total != 1 || settleResp.Settlements[0].Amount != "0.04" || settleResp.Settlements[0].RequestCount != 2 {
		t.Fatalf("expected 1 settlement of 0.04 across 2 requests, got %+v (%s)", settleResp, string(settleRaw))
	}

	// Verify wallet balance became 0.96 CNY.
	w, err := st.GetWallet(ctx, "ws-a", "")
	if err != nil || w.Balance != "0.96" {
		t.Fatalf("expected workspace wallet balance 0.96, got %+v err=%v", w, err)
	}

	// 8. Query workspace AI usage returns totals & settlements.
	code, usageRaw := doReq(t, cloudTS.URL, aliceLogin.Token, http.MethodGet, "/v1/workspaces/ws-a/ai/usage", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("workspace ai usage status=%d body=%s", code, string(usageRaw))
	}
	var usageResp struct {
		Summary struct {
			TotalRequests int    `json:"totalRequests"`
			TotalTokens   int64  `json:"totalTokens"`
			TotalCost     string `json:"totalCost"`
		} `json:"summary"`
		Settlements []store.AITokenSettlement `json:"settlements"`
	}
	_ = json.Unmarshal(usageRaw, &usageResp)
	if usageResp.Summary.TotalRequests != 2 || usageResp.Summary.TotalTokens != 3000 || usageResp.Summary.TotalCost != "0.040000" || len(usageResp.Settlements) != 1 {
		t.Fatalf("unexpected usage summary: %+v (%s)", usageResp, string(usageRaw))
	}

	// 9. Revoke key blocks subsequent /ai/v1 calls with 401.
	code, _ = doReq(t, cloudTS.URL, aliceLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/ai/keys/"+keyResp.KeyID+":revoke", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("revoke ai key status=%d", code)
	}
	code, _ = doReq(t, cloudTS.URL, keyResp.Token, http.MethodGet, "/ai/v1/models", nil, nil)
	if code != http.StatusUnauthorized {
		t.Fatalf("expected 401 after key revocation, got %d", code)
	}
}
