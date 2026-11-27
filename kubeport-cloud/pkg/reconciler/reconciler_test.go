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
		gpus     = int32(8)
		wsObj    = workspacev1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
			Status:     workspacev1alpha1.WorkspaceStatus{Phase: "Running"},
		}
	)
	clusterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instancetypes/gpu-h800-8x":
			_ = json.NewEncoder(w).Encode(workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-8x"},
				Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 64, Memory: "512Gi", GPU: &gpus, GPUType: "NVIDIA-H800", RDMA: true},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/team-a":
			_ = json.NewEncoder(w).Encode(wsObj)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/workspaces/team-a":
			attempts++
			idemKeys = append(idemKeys, r.Header.Get("Idempotency-Key"))
			if attempts == 1 {
				http.Error(w, `{"code":"CLUSTER_BUSY","message":"transient 503"}`, http.StatusServiceUnavailable)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if md, ok := body["metadata"].(map[string]any); ok {
				if annos, ok := md["annotations"].(map[string]any); ok {
					if wsObj.Annotations == nil {
						wsObj.Annotations = map[string]string{}
					}
					for k, v := range annos {
						if s, ok := v.(string); ok {
							wsObj.Annotations[k] = s
						}
					}
				}
			}
			if spec, ok := body["spec"].(map[string]any); ok {
				rawQ, _ := json.Marshal(spec["computeQuotas"])
				_ = json.Unmarshal(rawQ, &wsObj.Spec.ComputeQuotas)
			}
			_ = json.NewEncoder(w).Encode(wsObj)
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
			ID: "ord-net", Workspace: "team-a", Cluster: "bj1",
			InstanceType: "gpu-h800-8x", NodeCount: 1, DurationDays: 1,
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
	if ord.Phase != order.PhaseActive {
		t.Fatalf("after retry order = %+v, want Active", ord)
	}
	if len(wsObj.Spec.ComputeQuotas) != 1 || wsObj.Spec.ComputeQuotas[0].GuaranteedGPUs != 8 {
		t.Fatalf("expected team-a computeQuotas to have 8 guaranteed GPUs, got %+v", wsObj.Spec.ComputeQuotas)
	}
	if len(idemKeys) != 2 || idemKeys[0] == "" || idemKeys[0] != idemKeys[1] {
		t.Fatalf("expected identical non-empty Idempotency-Key across retry, got %v", idemKeys)
	}
}

func TestPermanentProvisionErrorAndExpiryRefundAndRelease(t *testing.T) {
	released := false
	gpus := int32(8)
	wsObj := workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-a"},
		Status:     workspacev1alpha1.WorkspaceStatus{Phase: "Running"},
	}
	rejectPatch := false
	clusterSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instancetypes/gpu-h800-8x":
			_ = json.NewEncoder(w).Encode(workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-8x"},
				Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 64, Memory: "512Gi", GPU: &gpus, GPUType: "NVIDIA-H800"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/team-a":
			_ = json.NewEncoder(w).Encode(wsObj)
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/workspaces/team-a":
			if rejectPatch {
				http.Error(w, `{"code":"INVALID_ARGUMENT","message":"cluster rejected workspace patch"}`, http.StatusBadRequest)
				return
			}
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if md, ok := body["metadata"].(map[string]any); ok {
				if annos, ok := md["annotations"].(map[string]any); ok {
					if wsObj.Annotations == nil {
						wsObj.Annotations = map[string]string{}
					}
					for k, v := range annos {
						if v == nil {
							delete(wsObj.Annotations, k)
							released = true
						} else if s, ok := v.(string); ok {
							wsObj.Annotations[k] = s
						}
					}
				}
			}
			if spec, ok := body["spec"].(map[string]any); ok {
				rawQ, _ := json.Marshal(spec["computeQuotas"])
				_ = json.Unmarshal(rawQ, &wsObj.Spec.ComputeQuotas)
			}
			_ = json.NewEncoder(w).Encode(wsObj)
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

	// 1. Permanent 4xx during provision outbox delivery fails the order and refunds automatically.
	rejectPatch = true
	_, err := st.CreatePoolOrderWithDebit(ctx, store.CreateOrderInput{
		Order: order.Record{
			ID: "ord-fail", Workspace: "team-a", Cluster: "bj1",
			InstanceType: "gpu-h800-8x", NodeCount: 2, DurationDays: 1,
			Payer: order.PayerWorkspace, Currency: "CNY", UnitPrice: "1.00", TotalPrice: "384.00",
		},
		EntryID: "debit:ord-fail", Operator: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}

	signer, _ := auth.NewSigner("https://cloud.example", nil)
	now := time.Now().UTC()
	rec := &Reconciler{Store: st, Client: clusterclient.New(signer), Now: func() time.Time { return now }}
	rec.Step(ctx)

	ord, _ := st.GetPoolOrder(ctx, "team-a", "ord-fail")
	if ord.Phase != order.PhaseFailed || ord.RefundedAmount != "384.00" {
		t.Fatalf("order after permanent failure = %+v", ord)
	}
	w, _ := st.GetWallet(ctx, "team-a", "")
	if w.Balance != "400.00" {
		t.Fatalf("wallet balance after auto-refund = %s, want 400.00", w.Balance)
	}

	// 2. An Active order past ExpiresAt expires and releases workspace computeQuotas via outbox.
	rejectPatch = false
	_, err = st.CreatePoolOrderWithDebit(ctx, store.CreateOrderInput{
		Order: order.Record{
			ID: "ord-exp", Workspace: "team-a", Cluster: "bj1",
			InstanceType: "gpu-h800-8x", NodeCount: 1, DurationDays: 1,
			Payer: order.PayerWorkspace, Currency: "CNY", UnitPrice: "1.00", TotalPrice: "192.00",
		},
		EntryID: "debit:ord-exp", Operator: "alice",
	})
	if err != nil {
		t.Fatal(err)
	}
	now = time.Now().UTC().Add(time.Second)
	rec.Step(ctx) // provision + converge to Active
	now = now.Add(25 * time.Hour)
	rec.Step(ctx) // detect expiry -> enqueue release
	rec.Step(ctx) // flush release outbox

	expOrd, _ := st.GetPoolOrder(ctx, "team-a", "ord-exp")
	if expOrd.Phase != order.PhaseExpired {
		t.Fatalf("expired order phase = %s, want Expired", expOrd.Phase)
	}
	if !released || len(wsObj.Spec.ComputeQuotas) != 0 {
		t.Fatalf("expected release outbox event to clear workspace computeQuotas, got %+v (released=%v)", wsObj.Spec.ComputeQuotas, released)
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
