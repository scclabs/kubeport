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
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func TestPoolIsSellableExcludesSpotTidalAndSharedDevBox(t *testing.T) {
	cases := []struct {
		name string
		pool *workspacev1alpha1.ResourcePool
		want bool
	}{
		{
			name: "public always-on default",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "pub-default"},
			},
			want: true,
		},
		{
			name: "public always-on explicit ondemand",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "pub-ondemand"},
				Spec:       workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningOnDemand},
			},
			want: true,
		},
		{
			name: "shared devbox pool",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "devbox-pool"},
				Spec:       workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningSharedDevBox},
			},
			want: false,
		},
		{
			name: "iaas spot pool",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "spot-pool"},
				Spec:       workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningIaaSSpot},
			},
			want: false,
		},
		{
			name: "tidal provisioning pool",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "tidal-prov"},
				Spec:       workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningTidal},
			},
			want: false,
		},
		{
			name: "tidal availability pool",
			pool: &workspacev1alpha1.ResourcePool{
				ObjectMeta: metav1.ObjectMeta{Name: "tidal-avail"},
				Spec: workspacev1alpha1.ResourcePoolSpec{
					Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
						Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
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
						Spec:       workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningOnDemand},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Name: "tidal-h800"},
						Spec: workspacev1alpha1.ResourcePoolSpec{
							Provisioning: wellknown.ProvisioningTidal,
							Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
								Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
							},
						},
					},
					{
						ObjectMeta: metav1.ObjectMeta{Name: "spot-h800"},
						Spec:       workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningIaaSSpot},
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
	gpus := int32(8)
	wsObj := workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "alpha"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
				{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 8},
			},
		},
	}
	var lastPatch string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instancetypes/gpu-h800-8x":
			_ = json.NewEncoder(w).Encode(workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-8x"},
				Spec: workspacev1alpha1.InstanceTypeSpec{
					CPU: 96, Memory: "512Gi", GPU: &gpus, GPUType: "NVIDIA-H800", RDMA: true,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/alpha":
			_ = json.NewEncoder(w).Encode(wsObj)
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
			lastPatch = string(raw)
			if md, ok := body["metadata"].(map[string]any); ok {
				if annos, ok := md["annotations"].(map[string]any); ok {
					if wsObj.Annotations == nil {
						wsObj.Annotations = map[string]string{}
					}
					for k, v := range annos {
						if v == nil {
							delete(wsObj.Annotations, k)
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
	defer srv.Close()

	cl := New(nil)
	cluster := &store.ClusterRecord{Name: "east", APIURL: srv.URL}

	wsCap, err := cl.GetWorkspaceCapacity(context.Background(), cluster, AdminPrincipal(), "alpha")
	if err != nil || wsCap.Workspace != "alpha" || len(wsCap.Flavors) != 1 || wsCap.Flavors[0].SellableGuaranteeGPUs != 8 {
		t.Fatalf("GetWorkspaceCapacity = (%+v, %v)", wsCap, err)
	}

	err = cl.EnsureOrderWorkspaceQuota(context.Background(), cluster, &order.Record{
		ID:           "ord-1",
		Workspace:    "alpha",
		InstanceType: "gpu-h800-8x",
		NodeCount:    2,
	}, "idem-order-1")
	if err != nil {
		t.Fatalf("EnsureOrderWorkspaceQuota: %v", err)
	}
	if len(wsObj.Spec.ComputeQuotas) != 1 || wsObj.Spec.ComputeQuotas[0].GuaranteedGPUs != 24 {
		t.Fatalf("expected 8 + 16 = 24 GPUs after order grant, got %+v (patch=%s)", wsObj.Spec.ComputeQuotas, lastPatch)
	}
	// Repeating EnsureOrderWorkspaceQuota must be idempotent (stays 24).
	if err := cl.EnsureOrderWorkspaceQuota(context.Background(), cluster, &order.Record{
		ID: "ord-1", Workspace: "alpha", InstanceType: "gpu-h800-8x", NodeCount: 2,
	}, "idem-order-1"); err != nil {
		t.Fatalf("EnsureOrderWorkspaceQuota retry: %v", err)
	}
	if wsObj.Spec.ComputeQuotas[0].GuaranteedGPUs != 24 {
		t.Fatalf("expected idempotent retry to stay 24, got %d", wsObj.Spec.ComputeQuotas[0].GuaranteedGPUs)
	}

	if err := cl.ReleaseOrderWorkspaceQuota(context.Background(), cluster, "alpha", "ord-1", "idem-rel-1"); err != nil {
		t.Fatalf("ReleaseOrderWorkspaceQuota: %v", err)
	}
	if len(wsObj.Spec.ComputeQuotas) != 1 || wsObj.Spec.ComputeQuotas[0].GuaranteedGPUs != 8 {
		t.Fatalf("expected release to restore 8 GPUs, got %+v", wsObj.Spec.ComputeQuotas)
	}
	if _, exists := wsObj.Annotations[AnnotationCloudOrders]; exists {
		t.Fatalf("expected cloud-orders annotation deleted when empty, got %+v", wsObj.Annotations)
	}
}
