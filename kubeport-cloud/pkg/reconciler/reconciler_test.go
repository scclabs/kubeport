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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func TestOutboxNetworkRetryIdempotencyAndSuccess(t *testing.T) {
	var (
		mu       sync.Mutex
		attempts int
		idemKeys []string
		applied  bool
	)
	clusterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apply":
			attempts++
			idemKeys = append(idemKeys, r.Header.Get("Idempotency-Key"))
			if attempts == 1 {
				http.Error(w, `{"code":"CLUSTER_BUSY","message":"transient 503"}`, http.StatusServiceUnavailable)
				return
			}
			applied = true
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/resourcepools/kp-ord-net":
			if !applied {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "kp-ord-net"},
				Status: workspacev1alpha1.ResourcePoolStatus{
					Phase:          "Running",
					AllocatedNodes: []string{"gpu-node-1"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer clusterSrv.Close()

	ctx := t.Context()
	st := store.NewMemoryStore()
	_, _ = st.UpsertCluster(ctx, store.ClusterRecord{Name: "bj1", APIURL: clusterSrv.URL, Enabled: true})
	_, _, _, _ = st.ApplyWalletEntry(ctx, store.ApplyWalletInput{
		Workspace: "team-a", Currency: "CNY", Type: "credit", Amount: "500.00", EntryID: "topup-1",
	})
	_, err := st.CreatePoolOrderWithDebit(ctx, store.CreateOrderInput{
		Order: order.Record{
			ID: "ord-net", Workspace: "team-a", Cluster: "bj1", PoolName: "kp-ord-net",
			Mode: order.ModeDedicated, InstanceType: "gpu-h800-8x", NodeCount: 1, DurationDays: 1,
			Payer: order.PayerWorkspace, Currency: "CNY", UnitPrice: "1.00", TotalPrice: "192.00",
		},
		EntryID: "debit:ord-net", Operator: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}

	signer, _ := auth.NewSigner("https://cloud.example", nil)
	now := time.Now().UTC().Add(time.Second)
	rec := &Reconciler{
		Store:  st,
		Client: clusterclient.New(signer),
		Now:    func() time.Time { return now },
	}

	// Pass 1: 503 fails delivery -> backoff scheduled, order remains Provisioning, single debit.
	_ = rec.ReconcileOutbox(ctx)
	ord, _ := st.GetPoolOrder(ctx, "team-a", "ord-net")
	if ord.Phase != order.PhaseProvisioning {
		t.Fatalf("after transient 503 phase = %s, want Provisioning", ord.Phase)
	}

	// Advance clock past backoff -> retry reuses identical Idempotency-Key and converges to Active.
	now = now.Add(10 * time.Second)
	rec.Step(ctx)
	ord, _ = st.GetPoolOrder(ctx, "team-a", "ord-net")
	if ord.Phase != order.PhaseActive || len(ord.AllocatedNodes) != 1 || ord.AllocatedNodes[0] != "gpu-node-1" {
		t.Fatalf("after retry order = %+v, want Active with gpu-node-1", ord)
	}
	if len(idemKeys) != 2 || idemKeys[0] == "" || idemKeys[0] != idemKeys[1] {
		t.Fatalf("expected identical non-empty Idempotency-Key across retry, got %v", idemKeys)
	}
}

func TestInsufficientCapacityRefundsAndReleasesPool(t *testing.T) {
	deleted := false
	clusterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/apply":
			_, _ = w.Write([]byte(`{}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/resourcepools/kp-ord-cap":
			_ = json.NewEncoder(w).Encode(workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "kp-ord-cap"},
				Status: workspacev1alpha1.ResourcePoolStatus{
					Phase: "Pending",
					Conditions: []metav1.Condition{{
						Type:    "CapacityObserved",
						Status:  metav1.ConditionFalse,
						Reason:  "InsufficientCapacity",
						Message: "only 0 idle nodes match gpu-h800-8x, need 2",
					}},
				},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/resourcepools/kp-ord-cap":
			deleted = true
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer clusterSrv.Close()

	ctx := t.Context()
	st := store.NewMemoryStore()
	_, _ = st.UpsertCluster(ctx, store.ClusterRecord{Name: "bj1", APIURL: clusterSrv.URL, Enabled: true})
	_, _, _, _ = st.ApplyWalletEntry(ctx, store.ApplyWalletInput{
		Workspace: "team-a", Currency: "CNY", Type: "credit", Amount: "400.00", EntryID: "topup-cap",
	})
	_, _ = st.CreatePoolOrderWithDebit(ctx, store.CreateOrderInput{
		Order: order.Record{
			ID: "ord-cap", Workspace: "team-a", Cluster: "bj1", PoolName: "kp-ord-cap",
			Mode: order.ModeDedicated, InstanceType: "gpu-h800-8x", NodeCount: 2, DurationDays: 1,
			Payer: order.PayerWorkspace, Currency: "CNY", UnitPrice: "1.00", TotalPrice: "384.00",
		},
		EntryID: "debit:ord-cap", Operator: "alice",
	})

	signer, _ := auth.NewSigner("https://cloud.example", nil)
	rec := &Reconciler{Store: st, Client: clusterclient.New(signer)}
	rec.Step(ctx) // provision + detect InsufficientCapacity -> refund + enqueue release
	rec.Step(ctx) // flush release outbox

	ord, _ := st.GetPoolOrder(ctx, "team-a", "ord-cap")
	if ord.Phase != order.PhaseFailed || ord.RefundedAmount != "384.00" {
		t.Fatalf("order after capacity failure = %+v", ord)
	}
	w, _ := st.GetWallet(ctx, "team-a", "")
	if w.Balance != "400.00" {
		t.Fatalf("wallet balance after auto-refund = %s, want 400.00", w.Balance)
	}
	if !deleted {
		t.Fatal("expected release outbox event to delete ResourcePool on cluster")
	}
}

func TestMeteringPullDeduplicatesAndAutoSuspendsOnZeroBalance(t *testing.T) {
	suspendedCalls := 0
	clusterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/metering/records":
			_ = json.NewEncoder(w).Encode(clusterclient.MeteringPage{
				Items: []clusterclient.MeteringRecord{
					{
						ID: "ur-elastic", Workspace: "team-a", Cluster: "bj1",
						Metric: "gpu-hour", Quantity: "5", BillingMode: "elastic",
						WindowStart: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
					},
					{
						ID: "ur-sub", Workspace: "team-a", Cluster: "bj1",
						Metric: "gpu-hour", Quantity: "10", BillingMode: "subscription",
						WindowStart: time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC),
					},
				},
			})
		case "/v1/workspaces/team-a:suspend":
			suspendedCalls++
			_, _ = w.Write([]byte(`{}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer clusterSrv.Close()

	ctx := t.Context()
	st := store.NewMemoryStore()
	_, _ = st.UpsertCluster(ctx, store.ClusterRecord{Name: "bj1", APIURL: clusterSrv.URL, Enabled: true})
	_, _ = st.UpsertPricingRule(ctx, pricing.Rule{Metric: "gpu-hour", UnitPrice: "10.00", Currency: "CNY"})
	_, _, _, _ = st.ApplyWalletEntry(ctx, store.ApplyWalletInput{
		Workspace: "team-a", Currency: "CNY", Type: "credit", Amount: "40.00", EntryID: "topup-m",
	})

	signer, _ := auth.NewSigner("https://cloud.example", nil)
	rec := &Reconciler{Store: st, Client: clusterclient.New(signer)}
	rec.Step(ctx) // pulls elastic 5*10=50 -> balance -10.00 -> suspend; subscription stays 0
	rec.Step(ctx) // duplicate pull must NOT charge a second time

	w, _ := st.GetWallet(ctx, "team-a", "")
	if w.Balance != "-10.00" {
		t.Fatalf("wallet balance = %s, want -10.00 (elastic 50 deducted once, subscription 0)", w.Balance)
	}
	if suspendedCalls != 1 {
		t.Fatalf("expected exactly 1 :suspend call, got %d", suspendedCalls)
	}
}
