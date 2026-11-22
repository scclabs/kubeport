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

package hub

import (
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/hub/server"
	"github.com/scclabs/kubeport/pkg/identity"
)

const (
	testSecret = "secret-alice-all"
	westSecret = "secret-alice-west"
)

func newTestServer(t *testing.T, h *Hub) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(server.New(h.Routes(), h.log).Handler())
	t.Cleanup(srv.Close)
	return srv
}

// TestFleetAndClusterInventoryAreSeparate covers the multi-cluster contract:
// two spokes answer one hub, the fleet answer lists each of them, and a
// per-cluster answer is that cluster's own.
//
// A hub that mixed the two would still render a plausible console page — one
// cluster's capacity under another cluster's name — which is why this is a test
// rather than a manual look. The scoping assertion is the same boundary at a
// second door: a key limited to az1 must not read az2's inventory, and must be
// told so (403) rather than given an empty 200 that reads as "no capacity".
func TestFleetAndClusterInventoryAreSeparate(t *testing.T) {
	h := newFleetHub(t,
		[]identity.Key{
			{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
			{Principal: identity.Principal{User: "bob", KeyID: "west", Clusters: []string{"az1"}}, Hash: identity.HashToken(westSecret)},
		},
		managedCluster("az1", "华北一区"),
		managedCluster("az2", "华东二区"),
	)
	subscribeCluster(t, h, "az1", "a100-8")
	subscribeCluster(t, h, "az2", "h800-8")
	srv := newTestServer(t, h)

	var fleet struct {
		Items []ListItem `json:"items"`
		Total int        `json:"total"`
	}
	getJSON(t, srv, "/api/v1/clusters", testSecret, &fleet)
	if fleet.Total != 2 {
		t.Fatalf("unscoped key: total = %d, want 2 (%+v)", fleet.Total, fleet.Items)
	}

	getJSON(t, srv, "/api/v1/clusters", westSecret, &fleet)
	if fleet.Total != 1 || len(fleet.Items) != 1 || fleet.Items[0].Name != "az1" {
		t.Fatalf("scoped key: %+v, want only az1", fleet.Items)
	}

	var az1, az2 inventoryView
	getJSON(t, srv, "/api/v1/clusters/az1/inventory", testSecret, &az1)
	getJSON(t, srv, "/api/v1/clusters/az2/inventory", testSecret, &az2)
	if !az1.Synced || !az2.Synced {
		t.Fatalf("inventory not synced: az1=%v az2=%v", az1.Synced, az2.Synced)
	}
	if got := onlyFlavor(t, az1); got != "a100-8" {
		t.Fatalf("az1 flavors = %s, want a100-8", got)
	}
	if got := onlyFlavor(t, az2); got != "h800-8" {
		t.Fatalf("az2 flavors = %s, want h800-8", got)
	}

	if status, body := getStatus(t, srv, "/api/v1/clusters/az2/inventory", westSecret); status != http.StatusForbidden {
		t.Fatalf("scoped key reached az2: status %d body %s", status, body)
	}
}

// newFleetHub builds a hub whose management cluster holds the given clusters
// and whose key store holds the given keys.
func newFleetHub(t *testing.T, keys []identity.Key, clusters ...*clusterv1alpha1.ManagedCluster) *Hub {
	t.Helper()
	path := filepath.Join(t.TempDir(), "keys.yaml")
	doc := "keys:\n"
	for i := range keys {
		k := &keys[i]
		doc += fmt.Sprintf("  - user: %s\n    keyID: %s\n    hash: %s\n", k.User, k.KeyID, k.Hash)
		if len(k.Clusters) > 0 {
			doc += "    clusters:\n"
			for _, c := range k.Clusters {
				doc += "      - " + c + "\n"
			}
		}
		if len(k.Workspaces) > 0 {
			doc += "    workspaces:\n"
			for _, ws := range k.Workspaces {
				doc += "      - " + ws + "\n"
			}
		}
	}
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}

	// The same scheme the binary gives its manager, so a test cannot pass on a
	// scheme the real hub never has.
	scheme, err := ManagerScheme()
	if err != nil {
		t.Fatal(err)
	}
	objs := make([]runtime.Object, 0, len(clusters))
	for _, c := range clusters {
		objs = append(objs, c)
	}
	mgmt := fake.NewClientBuilder().WithScheme(scheme).WithRuntimeObjects(objs...).Build()

	h, err := New(Config{KeysFile: path, DefaultTimeout: 5 * time.Second}, mgmt,
		slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = h.Close() })
	return h
}

func managedCluster(name, display string) *clusterv1alpha1.ManagedCluster {
	return &clusterv1alpha1.ManagedCluster{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: clusterv1alpha1.ManagedClusterSpec{
			DisplayName: display,
			Region:      "cn-north",
			ConnectMode: clusterv1alpha1.ConnectDirect,
		},
		Status: clusterv1alpha1.ManagedClusterStatus{Phase: clusterv1alpha1.ClusterReady},
	}
}

// subscribeCluster attaches a static cache for one cluster, standing in for the
// informers watchCluster builds when a route appears. The flavor is reachable
// only through a pool that offers it, which is the join Availability performs.
func subscribeCluster(t *testing.T, h *Hub, cluster, flavor string) {
	t.Helper()
	flavorObj := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"gpu": int64(8), "gpuType": "nvidia"},
	}}
	flavorObj.SetAPIVersion("workspace.scclabs.dev/v1alpha1")
	flavorObj.SetKind("InstanceType")
	flavorObj.SetName(flavor)

	pool := &unstructured.Unstructured{Object: map[string]any{
		"spec":   map[string]any{"instanceTypes": []any{flavor}},
		"status": map[string]any{"freeGPU": int64(16), "healthyNodes": int64(2)},
	}}
	pool.SetAPIVersion("workspace.scclabs.dev/v1alpha1")
	pool.SetKind("ResourcePool")
	pool.SetName("pool-" + cluster)

	listKinds := map[schema.GroupVersionResource]string{
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"}: "InstanceTypeList",
		{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"}: "ResourcePoolList",
	}
	dyn := dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, flavorObj, pool)
	h.inv.Subscribe(cluster, 1, dyn)
	if !h.inv.WaitForSync(t.Context(), cluster, 5*time.Second) {
		t.Fatalf("inventory cache for %s did not sync", cluster)
	}
}

func onlyFlavor(t *testing.T, v inventoryView) string {
	t.Helper()
	if len(v.Availability) != 1 {
		t.Fatalf("cluster %s availability = %+v, want exactly one flavor", v.Cluster, v.Availability)
	}
	return v.Availability[0].Flavor
}

func getJSON(t *testing.T, srv *httptest.Server, path, secret string, out any) {
	t.Helper()
	status, body := getStatus(t, srv, path, secret)
	if status != http.StatusOK {
		t.Fatalf("GET %s: status %d body %s", path, status, body)
	}
	if err := json.Unmarshal(body, out); err != nil {
		t.Fatalf("GET %s: decode: %v (%s)", path, err, body)
	}
}

func getStatus(t *testing.T, srv *httptest.Server, path, secret string) (status int, body []byte) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+path, http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", path, err)
	}
	defer resp.Body.Close()
	body, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("GET %s: read: %v", path, err)
	}
	return resp.StatusCode, body
}
