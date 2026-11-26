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
