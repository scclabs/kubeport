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

package clusterclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func TestPoolIsSellableExcludesSpotTidalReservedAndOptOut(t *testing.T) {
	boolPtr := func(v bool) *bool { return &v }

	cases := []struct {
		name string
		pool *workspacev1alpha1.ResourcePool
		want bool
	}{
		{
			name: "public always-on elastic",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "pub-elastic"},
				Spec:       workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingElastic},
			},
			want: true,
		},
		{
			name: "reserved dedicated pool",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "dedicated"},
				Spec: workspacev1alpha1.ResourcePoolSpec{
					BillingMode:           wellknown.BillingElastic,
					ReservedForWorkspaces: []string{"acme"},
				},
			},
			want: false,
		},
		{
			name: "spot billing pool",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "spot-pool"},
				Spec:       workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingSpot},
			},
			want: false,
		},
		{
			name: "tidal pool defaults to non-sellable",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "tidal-default"},
				Spec: workspacev1alpha1.ResourcePoolSpec{
					BillingMode: wellknown.BillingElastic,
					Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
						Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
					},
				},
			},
			want: false,
		},
		{
			name: "tidal pool with explicit AllowAutoAllocate=true",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "tidal-optin"},
				Spec: workspacev1alpha1.ResourcePoolSpec{
					BillingMode: wellknown.BillingElastic,
					Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
						Kind:              workspacev1alpha1.ResourcePoolAvailabilityTidal,
						AllowAutoAllocate: boolPtr(true),
					},
				},
			},
			want: true,
		},
		{
			name: "always-on pool with AllowAutoAllocate=false",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "alwayson-optout"},
				Spec: workspacev1alpha1.ResourcePoolSpec{
					BillingMode: wellknown.BillingElastic,
					Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
						Kind:              workspacev1alpha1.ResourcePoolAvailabilityAlwaysOn,
						AllowAutoAllocate: boolPtr(false),
					},
				},
			},
			want: false,
		},
	}

	for _, tc := range cases {
		if got := poolIsSellable(tc.pool); got != tc.want {
			t.Errorf("%s: poolIsSellable = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCountSellableNodesExcludesTidalAndSpotPools(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/resourcepools":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []workspacev1alpha1.ResourcePool{
					{
						ObjectMeta: metav1.ObjectMeta{Name: "public-h800"},
						Spec:       workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingElastic},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800"},
						Spec: workspacev1alpha1.ResourcePoolSpec{
							BillingMode: wellknown.BillingElastic,
							Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
								Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Name: "spot-h800"},
						Spec:       workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingSpot},
					},
				},
			})
		case "/v1/inventory":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"availability": []InventoryAvailability{
					{Pool: "public-h800", Flavor: "8xh800", Startable: 3},
					{Pool: "tidal-h800", Flavor: "8xh800", Startable: 10, AvailabilityKind: "Tidal", AvailabilityState: "Online"},
					{Pool: "spot-h800", Flavor: "8xh800", Startable: 5},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := New(nil)
	cluster := &store.ClusterRecord{Name: "east", APIURL: srv.URL}
	got, err := cl.CountSellableNodes(context.Background(), cluster, AdminPrincipal(), "8xh800")
	if err != nil {
		t.Fatalf("CountSellableNodes: %v", err)
	}
	if got != 3 {
		t.Fatalf("CountSellableNodes = %d, want 3 (must exclude tidal-h800 and spot-h800)", got)
	}
}

func TestLogicalPoolClusterClientEndpoints(t *testing.T) {
	var appliedManifest string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/computecohorts/root-gpu-pool":
			_ = json.NewEncoder(w).Encode(workspacev1alpha1.ComputeCohort{
				ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultComputeCohort},
				Status: workspacev1alpha1.ComputeCohortStatus{
					Phase: "Ready",
					Flavors: []workspacev1alpha1.CohortFlavorStatus{{
						Flavor:                "h800-rdma-ondemand",
						GPUModel:              "h800",
						RDMA:                  true,
						Provisioning:          wellknown.ProvisioningOnDemand,
						EffectiveCohortGPUs:   16,
						SellableGuaranteeGPUs: 8,
					}},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/alpha/capacity":
			_ = json.NewEncoder(w).Encode(WorkspaceCapacity{
				Cluster:     "east",
				Workspace:   "alpha",
				Cohort:      wellknown.DefaultComputeCohort,
				CohortPhase: "Ready",
				Synced:      true,
				Flavors: []WorkspaceFlavorCapacity{{
					Flavor:                "h800-rdma",
					GPUModel:              "h800",
					RDMA:                  true,
					GuaranteedGPUs:        16,
					CohortElasticGPUs:     16,
					SellableGuaranteeGPUs: 8,
				}},
			})
		case r.Method == http.MethodPatch && r.URL.Path == "/v1/workspaces/alpha":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			raw, _ := json.Marshal(body)
			appliedManifest = string(raw)
			_, _ = w.Write([]byte(`{"metadata":{"name":"alpha"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl := New(nil)
	cluster := &store.ClusterRecord{Name: "east", APIURL: srv.URL}

	cohort, st, err := cl.GetComputeCohort(context.Background(), cluster, wellknown.DefaultComputeCohort)
	if err != nil || st != http.StatusOK || cohort.Status.Phase != "Ready" || len(cohort.Status.Flavors) != 1 {
		t.Fatalf("GetComputeCohort = (%+v, %d, %v)", cohort, st, err)
	}

	wsCap, err := cl.GetWorkspaceCapacity(context.Background(), cluster, AdminPrincipal(), "alpha")
	if err != nil || wsCap.Workspace != "alpha" || len(wsCap.Flavors) != 1 || wsCap.Flavors[0].SellableGuaranteeGPUs != 8 {
		t.Fatalf("GetWorkspaceCapacity = (%+v, %v)", wsCap, err)
	}

	err = cl.PatchWorkspaceComputeQuotas(context.Background(), cluster, "alpha", []workspacev1alpha1.WorkspaceComputeQuota{
		{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 24},
	}, "idem-quota-1")
	if err != nil {
		t.Fatalf("PatchWorkspaceComputeQuotas: %v", err)
	}
	var parsed struct {
		Spec struct {
			ComputeQuotas []workspacev1alpha1.WorkspaceComputeQuota `json:"computeQuotas"`
		} `json:"spec"`
	}
	if err := json.Unmarshal([]byte(appliedManifest), &parsed); err != nil {
		t.Fatalf("unmarshal patched body: %v", err)
	}
	if len(parsed.Spec.ComputeQuotas) != 1 || parsed.Spec.ComputeQuotas[0].GuaranteedGPUs != 24 {
		t.Fatalf("expected Workspace computeQuotas patch with 24 GPUs, got %+v", parsed)
	}
}
