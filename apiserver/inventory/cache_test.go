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

package inventory

import (
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	dynamicfake "k8s.io/client-go/dynamic/fake"
)

var listKinds = map[schema.GroupVersionResource]string{
	gvrByKind[KindInstanceType]:  "InstanceTypeList",
	gvrByKind[KindResourcePool]:  "ResourcePoolList",
	gvrByKind[KindWorkspace]:     "WorkspaceList",
	gvrByKind[KindComputeCohort]: "ComputeCohortList",
}

func flavor(name string, gpus int64, gpuType string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"spec": map[string]any{"cpu": int64(8), "memory": "64Gi"},
	}}
	u.SetAPIVersion("workspace.scclabs.dev/v1alpha1")
	u.SetKind("InstanceType")
	u.SetName(name)
	if gpus > 0 {
		_ = unstructured.SetNestedField(u.Object, gpus, "spec", "gpu")
	}
	if gpuType != "" {
		_ = unstructured.SetNestedField(u.Object, gpuType, "spec", "gpuType")
	}
	return u
}

func pool(name string, freeGPU, healthy int64, flavors ...string) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{}}
	u.SetAPIVersion("workspace.scclabs.dev/v1alpha1")
	u.SetKind("ResourcePool")
	u.SetName(name)
	_ = unstructured.SetNestedStringSlice(u.Object, flavors, "spec", "instanceTypes")
	_ = unstructured.SetNestedField(u.Object, freeGPU, "status", "freeGPU")
	_ = unstructured.SetNestedField(u.Object, healthy, "status", "healthyNodes")
	return u
}

func fakeClient(objs ...runtime.Object) *dynamicfake.FakeDynamicClient {
	return dynamicfake.NewSimpleDynamicClientWithCustomListKinds(runtime.NewScheme(), listKinds, objs...)
}

// subscribeAndWait is the common setup; it fails the test rather than returning
// an error because every caller needs a synced cache to assert anything.
func subscribeAndWait(t *testing.T, c *Cache, cluster string, objs ...runtime.Object) {
	t.Helper()
	c.Subscribe(cluster, 1, fakeClient(objs...))
	if !c.WaitForSync(t.Context(), cluster, 5*time.Second) {
		t.Fatalf("cache for %s did not sync", cluster)
	}
}

// TestListIsPerKind is the regression test for a cache that reported
// InstanceTypes for every kind: each kind needs its own informer store.
func TestListIsPerKind(t *testing.T) {
	c := New()
	defer c.Close()
	subscribeAndWait(t, c, "east",
		flavor("a100", 8, "nvidia"),
		flavor("2c4g", 0, ""),
		pool("gpu-pool", 16, 4, "a100"),
	)

	if got := len(c.List("east", KindInstanceType)); got != 2 {
		t.Fatalf("InstanceType entries = %d, want 2", got)
	}
	if got := len(c.List("east", KindResourcePool)); got != 1 {
		t.Fatalf("ResourcePool entries = %d, want 1", got)
	}
	for _, e := range c.List("east", KindResourcePool) {
		if e.Object["kind"] != "ResourcePool" {
			t.Fatalf("ResourcePool list returned a %v", e.Object["kind"])
		}
	}
}

func TestAvailabilityDividesFreeGPUByFlavorShape(t *testing.T) {
	c := New()
	defer c.Close()
	subscribeAndWait(t, c, "east",
		flavor("a100", 8, "nvidia"),
		flavor("2c4g", 0, ""),
		pool("gpu-pool", 16, 4, "a100", "2c4g"),
	)

	byFlavor := map[string]FlavorAvailability{}
	for _, a := range c.Availability("east") {
		byFlavor[a.Flavor] = a
	}

	// 16 free cards / 8 per instance: two more 8-GPU jobs fit.
	if got := byFlavor["a100"].Startable; got != 2 {
		t.Fatalf("a100 startable = %d, want 2", got)
	}
	if got := byFlavor["a100"].GPUs; got != 8 {
		t.Fatalf("a100 gpus = %d", got)
	}
	// A CPU-only flavor is limited by nodes, not cards.
	if got := byFlavor["2c4g"].Startable; got != 4 {
		t.Fatalf("2c4g startable = %d, want 4", got)
	}
	// The free-GPU count is per pool, so it is reported once per flavor row
	// rather than silently divided among them.
	if got := byFlavor["2c4g"].FreeGPU; got != 16 {
		t.Fatalf("2c4g freeGPU = %d, want 16", got)
	}
}

func TestAvailabilityForPool(t *testing.T) {
	c := New()
	defer c.Close()
	subscribeAndWait(t, c, "east",
		flavor("a100", 8, "nvidia"),
		flavor("2c4g", 0, ""),
		pool("pool-a", 16, 2, "a100"),
		pool("pool-b", 0, 3, "2c4g"),
	)

	all := c.AvailabilityForPool("east", "")
	if len(all) != 2 {
		t.Fatalf("unfiltered AvailabilityForPool = %+v, want 2 rows", all)
	}

	onlyA := c.AvailabilityForPool("east", "pool-a")
	if len(onlyA) != 1 || onlyA[0].Pool != "pool-a" || onlyA[0].Flavor != "a100" || onlyA[0].Startable != 2 {
		t.Fatalf("pool-a AvailabilityForPool = %+v", onlyA)
	}

	onlyB := c.AvailabilityForPool("east", " pool-b ")
	if len(onlyB) != 1 || onlyB[0].Pool != "pool-b" || onlyB[0].Flavor != "2c4g" || onlyB[0].Startable != 3 {
		t.Fatalf("pool-b AvailabilityForPool = %+v", onlyB)
	}

	none := c.AvailabilityForPool("east", "missing")
	if len(none) != 0 {
		t.Fatalf("missing pool AvailabilityForPool = %+v, want empty", none)
	}
}

func TestAvailabilityIgnoresUnknownFlavor(t *testing.T) {
	c := New()
	defer c.Close()
	// The pool references a flavor that does not exist yet. That is a real
	// state during bootstrap; it must not panic or invent capacity.
	subscribeAndWait(t, c, "east", pool("gpu-pool", -4, 2, "ghost"))

	got := c.Availability("east")
	if len(got) != 1 || got[0].Flavor != "ghost" || got[0].Startable != 0 || got[0].FreeGPU != 0 {
		t.Fatalf("unknown flavor = %+v, want Startable=0 and clamped FreeGPU=0", got)
	}
}

func TestResubscribeReplacesAndSameGenerationIsNoop(t *testing.T) {
	c := New()
	defer c.Close()
	subscribeAndWait(t, c, "east", flavor("old", 8, "nvidia"))

	// Same generation: the existing informer is kept, so the new content must
	// not appear. This is what makes subscribing on every dial cheap.
	c.Subscribe("east", 1, fakeClient(flavor("ignored", 8, "nvidia")))
	time.Sleep(50 * time.Millisecond)
	if names := namesOf(c.List("east", KindInstanceType)); len(names) != 1 || names[0] != "old" {
		t.Fatalf("same-generation subscribe changed the cache: %v", names)
	}

	// A newer generation replaces the informers, e.g. after a client reload.
	c.Subscribe("east", 2, fakeClient(flavor("new", 8, "nvidia")))
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if names := namesOf(c.List("east", KindInstanceType)); len(names) == 1 && names[0] == "new" {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("generation 2 never replaced generation 1: %v", namesOf(c.List("east", KindInstanceType)))
}

func TestUnsubscribeAndStatus(t *testing.T) {
	c := New()
	defer c.Close()
	if synced, err := c.Status("nowhere"); synced || err == nil {
		t.Fatal("an unwatched cluster must report not-synced with a reason")
	}

	subscribeAndWait(t, c, "east", flavor("a100", 8, "nvidia"))
	if !c.Synced("east") {
		t.Fatal("cluster should be synced")
	}

	c.Unsubscribe("east")
	if c.Synced("east") {
		t.Fatal("an unsubscribed cluster must not report synced")
	}
	if got := c.List("east", KindInstanceType); got != nil {
		t.Fatalf("unsubscribed cluster still has entries: %v", got)
	}
	if got := c.Clusters(); len(got) != 0 {
		t.Fatalf("clusters after unsubscribe = %v", got)
	}
}

func TestClustersSorted(t *testing.T) {
	c := New()
	defer c.Close()
	subscribeAndWait(t, c, "west")
	subscribeAndWait(t, c, "east")
	got := c.Clusters()
	if len(got) != 2 || got[0] != "east" || got[1] != "west" {
		t.Fatalf("clusters = %v, want sorted [east west]", got)
	}
}

func namesOf(entries []Entry) []string {
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Name)
	}
	return out
}

func TestAvailabilityRespectsTidalStateAndSchedulableNodes(t *testing.T) {
	c := New()
	defer c.Close()

	tidalPool := func(name, state string, freeGPU, healthy, schedNodes int64, flavors ...string) *unstructured.Unstructured {
		u := pool(name, freeGPU, healthy, flavors...)
		_ = unstructured.SetNestedField(u.Object, "Tidal", "spec", "availability", "kind")
		_ = unstructured.SetNestedField(u.Object, state, "status", "availabilityState")
		_ = unstructured.SetNestedField(u.Object, "2026-11-27T07:30:00+08:00", "status", "nextTransitionAt")
		_ = unstructured.SetNestedField(u.Object, schedNodes, "status", "schedulableNodes")
		return u
	}

	subscribeAndWait(t, c, "east",
		flavor("h800", 8, "nvidia"),
		flavor("2c4g", 0, ""),
		// Online: 4 healthy nodes total, only 1 warmed & schedulable (8 GPUs free).
		tidalPool("tidal-online", "Online", 8, 4, 1, "h800", "2c4g"),
		tidalPool("tidal-predrain", "PreDrain", 16, 4, 0, "h800", "2c4g"),
		tidalPool("tidal-draining", "Draining", 8, 2, 0, "h800", "2c4g"),
		tidalPool("tidal-offline", "Offline", 0, 0, 0, "h800", "2c4g"),
	)

	online := c.AvailabilityForPool("east", "tidal-online")
	if len(online) != 2 {
		t.Fatalf("tidal-online rows = %+v", online)
	}
	byFlavor := map[string]FlavorAvailability{}
	for _, row := range online {
		byFlavor[row.Flavor] = row
		if row.AvailabilityKind != "Tidal" || row.AvailabilityState != "Online" || row.NextTransitionAt == "" {
			t.Fatalf("missing tidal metadata on %+v", row)
		}
	}
	if byFlavor["h800"].Startable != 1 || byFlavor["h800"].FreeGPU != 8 {
		t.Fatalf("tidal-online h800 = %+v", byFlavor["h800"])
	}
	if byFlavor["2c4g"].Startable != 1 {
		t.Fatalf("tidal-online 2c4g should use schedulableNodes=1 rather than healthyNodes=4, got %d", byFlavor["2c4g"].Startable)
	}

	for _, closedPool := range []string{"tidal-predrain", "tidal-draining", "tidal-offline"} {
		rows := c.AvailabilityForPool("east", closedPool)
		for _, r := range rows {
			if r.FreeGPU != 0 || r.Startable != 0 {
				t.Fatalf("%s (%s) leaked non-zero capacity: %+v", closedPool, r.AvailabilityState, r)
			}
		}
	}
}

func TestWorkspaceCapacityJoinsWorkspaceAndCohort(t *testing.T) {
	c := New()
	defer c.Close()

	cohort := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ComputeCohort",
		"metadata":   map[string]any{"name": "root-gpu-pool"},
		"status": map[string]any{
			"phase": "Ready",
			"flavors": []any{
				map[string]any{
					"flavor":                "h800-rdma-ondemand",
					"gpuModel":              "h800",
					"rdma":                  true,
					"provisioning":          "ondemand",
					"effectiveCohortGPUs":   int64(16),
					"sellableGuaranteeGPUs": int64(8),
				},
				map[string]any{
					"flavor":          "h800-rdma-tidal",
					"gpuModel":        "h800",
					"rdma":            true,
					"provisioning":    "tidal",
					"schedulableGPUs": int64(24),
				},
				map[string]any{
					"flavor":          "h800-rdma-iaas-spot",
					"gpuModel":        "h800",
					"rdma":            true,
					"provisioning":    "iaas-spot",
					"schedulableGPUs": int64(64),
				},
			},
		},
	}}

	ws := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "alpha"},
		"spec": map[string]any{
			"displayName": "Alpha",
			"computeQuotas": []any{
				map[string]any{
					"gpuModel":         "h800",
					"rdma":             true,
					"guaranteedGPUs":   int64(16),
					"borrowLimitGPUs":  int64(32),
					"lendingLimitGPUs": int64(0),
				},
			},
			"spotQuota": map[string]any{
				"borrowLimitByFlavor": map[string]any{"h800-rdma": int64(48)},
			},
		},
	}}

	subscribeAndWait(t, c, "east", cohort, ws)

	if _, found := c.WorkspaceCapacity("east", "missing"); found {
		t.Fatal("expected false for unknown workspace")
	}
	view, found := c.WorkspaceCapacity("east", "alpha")
	if !found {
		t.Fatal("expected workspace capacity view for alpha")
	}
	if view.Cohort != "root-gpu-pool" || view.CohortPhase != "Ready" || len(view.Flavors) != 1 {
		t.Fatalf("unexpected view: %+v", view)
	}
	fl := view.Flavors[0]
	if fl.Flavor != "h800-rdma" ||
		fl.GuaranteedGPUs != 16 ||
		fl.BorrowLimitGPUs == nil || *fl.BorrowLimitGPUs != 32 ||
		fl.LendingLimitGPUs == nil || *fl.LendingLimitGPUs != 0 ||
		fl.CohortElasticGPUs != 16 ||
		fl.TidalSchedulableGPUs != 24 ||
		fl.IaaSSpotCapGPUs != 64 ||
		fl.SellableGuaranteeGPUs != 8 ||
		fl.SpotBorrowLimitGPUs == nil || *fl.SpotBorrowLimitGPUs != 48 {
		t.Fatalf("unexpected flavor capacity row: %+v", fl)
	}
}

func TestInstanceTypeAvailabilityFragmentationReclaimAndWorkspaceQuota(t *testing.T) {
	c := New()
	defer c.Close()

	it1x := flavor("gpu-h800-rdma-1x", 1, "H800")
	_ = unstructured.SetNestedField(it1x.Object, int64(16), "spec", "cpu")
	_ = unstructured.SetNestedField(it1x.Object, "128Gi", "spec", "memory")
	_ = unstructured.SetNestedField(it1x.Object, true, "spec", "rdma")

	it4x := flavor("gpu-h800-rdma-4x", 4, "H800")
	_ = unstructured.SetNestedField(it4x.Object, int64(64), "spec", "cpu")
	_ = unstructured.SetNestedField(it4x.Object, "512Gi", "spec", "memory")
	_ = unstructured.SetNestedField(it4x.Object, true, "spec", "rdma")

	// Pool A has 4 free GPUs fragmented 1+1+1+1 across 4 nodes, and 2 reclaimable spot GPUs on n4 (1 free + 2 reclaim = 3, still < 4).
	fragPool := pool("elastic-h800-rdma", 4, 4, "gpu-h800-rdma-1x", "gpu-h800-rdma-4x")
	_ = unstructured.SetNestedField(fragPool.Object, true, "spec", "rdmaEnabled")
	_ = unstructured.SetNestedField(fragPool.Object, int64(2), "status", "reclaimableSpotGPU")
	_ = unstructured.SetNestedSlice(fragPool.Object, []any{
		map[string]any{"node": "n1", "totalCPU": int64(64), "freeCPU": int64(16), "totalMemoryGiB": int64(512), "freeMemoryGiB": int64(128), "freeGPU": int64(1)},
		map[string]any{"node": "n2", "totalCPU": int64(64), "freeCPU": int64(16), "totalMemoryGiB": int64(512), "freeMemoryGiB": int64(128), "freeGPU": int64(1)},
		map[string]any{"node": "n3", "totalCPU": int64(64), "freeCPU": int64(16), "totalMemoryGiB": int64(512), "freeMemoryGiB": int64(128), "freeGPU": int64(1)},
		map[string]any{"node": "n4", "totalCPU": int64(64), "freeCPU": int64(16), "reclaimableSpotCPU": int64(32), "totalMemoryGiB": int64(512), "freeMemoryGiB": int64(128), "reclaimableSpotMemoryGiB": int64(256), "freeGPU": int64(1), "reclaimableSpotGPU": int64(2)},
	}, "status", "nodeSlots")

	cohort := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ComputeCohort",
		"metadata":   map[string]any{"name": "root-gpu-pool"},
		"status": map[string]any{
			"phase": "Ready",
			"flavors": []any{
				map[string]any{
					"flavor":              "h800-rdma-ondemand",
					"gpuModel":            "h800",
					"rdma":                true,
					"provisioning":        "ondemand",
					"effectiveCohortGPUs": int64(8),
				},
			},
		},
	}}

	wsSmall := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "ws-small"},
		"spec": map[string]any{
			"computeQuotas": []any{
				map[string]any{"gpuModel": "h800", "rdma": true, "guaranteedGPUs": int64(2), "borrowLimitGPUs": int64(0)},
			},
		},
		"status": map[string]any{
			"allocatedGPUs": map[string]any{"h800-rdma": int64(1)},
		},
	}}

	subscribeAndWait(t, c, "east", it1x, it4x, fragPool, cohort, wsSmall)

	// Cluster-wide physical view: 1x has 4 free + 2 reclaim = 6; 4x has 0 (fragmented despite 6 total GPUs!).
	physByFlavor := map[string]InstanceTypeAvailability{}
	for _, item := range c.InstanceTypeAvailability("east", "", "") {
		physByFlavor[item.Flavor] = item
	}
	if got := physByFlavor["gpu-h800-rdma-1x"]; got.Startable != 6 || got.PhysicalStartable != 4 || got.ReclaimableStartable != 2 || got.State != "available" {
		t.Fatalf("cluster 1x availability = %+v, want startable=6 (4+2)", got)
	}
	if got := physByFlavor["gpu-h800-rdma-4x"]; got.Startable != 0 || got.State != "queue_required" || got.Reason != "fragmented_nodes" {
		t.Fatalf("cluster 4x availability = %+v, want queue_required/fragmented_nodes", got)
	}

	// Workspace-intersected view for ws-small: ceiling=2, used=1 => 1 remaining GPU.
	// 1x gets capped from 6 -> 1; 4x exceeds ceiling (4 > 2) => exceeds_quota.
	wsByFlavor := map[string]InstanceTypeAvailability{}
	for _, item := range c.InstanceTypeAvailability("east", "ws-small", "") {
		wsByFlavor[item.Flavor] = item
	}
	if got := wsByFlavor["gpu-h800-rdma-1x"]; got.Startable != 1 || got.State != "available" || got.QuotaRemainingGPUs == nil || *got.QuotaRemainingGPUs != 1 {
		t.Fatalf("ws-small 1x availability = %+v, want startable=1 quotaRem=1", got)
	}
	if got := wsByFlavor["gpu-h800-rdma-4x"]; got.Startable != 0 || got.State != "exceeds_quota" || got.Reason != "exceeds_workspace_ceiling" {
		t.Fatalf("ws-small 4x availability = %+v, want exceeds_quota", got)
	}
}

func TestInstanceTypeAvailabilityPureReclaimableSpotReason(t *testing.T) {
	c := New()
	defer c.Close()

	it1x := flavor("gpu-h800-1x", 1, "H800")
	_ = unstructured.SetNestedField(it1x.Object, int64(16), "spec", "cpu")
	_ = unstructured.SetNestedField(it1x.Object, "128Gi", "spec", "memory")

	p := pool("elastic-h800", 0, 1, "gpu-h800-1x")
	_ = unstructured.SetNestedField(p.Object, int64(3), "status", "reclaimableSpotGPU")
	_ = unstructured.SetNestedSlice(p.Object, []any{
		map[string]any{"node": "n1", "totalCPU": int64(64), "freeCPU": int64(0), "reclaimableSpotCPU": int64(48), "totalMemoryGiB": int64(512), "freeMemoryGiB": int64(0), "reclaimableSpotMemoryGiB": int64(384), "freeGPU": int64(0), "reclaimableSpotGPU": int64(3)},
	}, "status", "nodeSlots")

	subscribeAndWait(t, c, "east", it1x, p)
	got := c.InstanceTypeAvailability("east", "", "")
	if len(got) != 1 || got[0].Startable != 3 || got[0].PhysicalStartable != 0 || got[0].ReclaimableStartable != 3 || got[0].State != "available" || got[0].Reason != "reclaimable_spot" {
		t.Fatalf("reclaimable spot availability = %+v", got)
	}
}
