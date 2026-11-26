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

package reconciler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func TestReconcileAITokenBillingSettlesAndSuspendsDepletedWorkspace(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()

	var suspendCalls atomic.Int64
	clusterTS := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/v1/workspaces/team-ai:suspend" {
			suspendCalls.Add(1)
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"suspended":true}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/metering/records" {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"items":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer clusterTS.Close()

	if _, err := st.UpsertCluster(ctx, store.ClusterRecord{
		Name:    "c1",
		APIURL:  clusterTS.URL,
		Enabled: true,
	}); err != nil {
		t.Fatalf("seed cluster: %v", err)
	}
	if _, _, _, err := st.ApplyWalletEntry(ctx, store.ApplyWalletInput{
		Workspace: "team-ai",
		Currency:  "CNY",
		Type:      "credit",
		Amount:    "0.50",
		EntryID:   "seed-ai",
		Operator:  "admin",
	}); err != nil {
		t.Fatalf("credit wallet: %v", err)
	}
	if _, err := st.RecordAITokenUsageBatch(ctx, []store.AITokenUsageRecord{
		{
			RequestID:        "req-1",
			Workspace:        "team-ai",
			Model:            "qwen-72b",
			BillingMode:      store.AIBillingModeToken,
			PromptTokens:     500000,
			CompletionTokens: 250000,
			TotalTokens:      750000,
			CostAmount:       "0.500000",
			Currency:         "CNY",
			StatusCode:       http.StatusOK,
			CreatedAt:        time.Now().UTC().Add(-2 * time.Minute),
		},
	}); err != nil {
		t.Fatalf("record token usage: %v", err)
	}

	var invalidated int
	signer, err := auth.NewSigner("https://cloud.kubeport.test", nil)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	rec := &Reconciler{
		Store:  st,
		Client: clusterclient.New(signer),
		Now:    func() time.Time { return time.Now().UTC() },
		OnWalletSettled: func(ws, owner string) {
			if ws == "team-ai" && owner == "" {
				invalidated++
			}
		},
	}

	rec.Step(ctx)

	if invalidated != 1 {
		t.Fatalf("expected OnWalletSettled once, got %d", invalidated)
	}
	w, err := st.GetWallet(ctx, "team-ai", "")
	if err != nil || w.Balance != "0.00" {
		t.Fatalf("expected depleted wallet balance 0.00, got %+v err=%v", w, err)
	}
	if suspendCalls.Load() != 1 {
		t.Fatalf("expected 1 suspend RPC call to cluster, got %d", suspendCalls.Load())
	}
}
