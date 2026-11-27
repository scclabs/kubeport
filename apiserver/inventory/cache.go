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

// Package inventory maintains an in-memory cache of the objects the console
// and kpctl ask about most, so a list request is answered from memory instead
// of hitting the local Kubernetes API server on every request.
//
// The cache is deliberately narrow. It holds the *inventory* kinds — instance
// types and resource pools — and nothing that changes per request. The design
// asks for "各规格实时可启动数" to be fast; that is a read of two
// cluster-scoped kinds, which is exactly the shape a SharedInformer serves
// well. Task and service listings stay on the live path, because a stale pod
// count is worse than a slow one.
//
// A cache for a cluster that cannot be reached is not an error, it is a
// capability the API server does not currently have. If a cluster watch is
// cancelled its entries disappear; the API reports sync status alongside the
// entries it has.
package inventory

import (
	"context"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/nodealloc"
)

// WaitTimeout bounds how long a caller waits for a cluster's first list.
//
// A cold informer answers "nothing yet" until its initial list returns, and
// reporting zero instances for a healthy cluster would be a lie; the first
// request for a cluster therefore waits, but not forever.
const WaitTimeout = 3 * time.Second

// Kind selects which inventory kind an entry is.
type Kind string

// Cached kinds.
const (
	KindInstanceType Kind = "InstanceType"
	KindResourcePool Kind = "ResourcePool"
	KindWorkspace    Kind = "Workspace"
)

// coreKindOrder is the required set waited on by WaitForSync and Status.
var coreKindOrder = []Kind{KindInstanceType, KindResourcePool, KindWorkspace}

// kindOrder is the subscription order; List iterates the same order so output is
// stable across calls.
var kindOrder = []Kind{KindInstanceType, KindResourcePool, KindWorkspace}

var gvrByKind = map[Kind]schema.GroupVersionResource{
	KindInstanceType: {Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"},
	KindResourcePool: {Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"},
	KindWorkspace:    {Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces"},
}

// Cache stores the inventory kinds of every reachable cluster.
type Cache struct {
	mu       sync.RWMutex
	clusters map[string]*clusterCache
	stopped  bool
}

// clusterCache is one cluster's informers.
//
// Each kind gets its own informer and its own store: sharing a single
// SharedInformer across kinds does not work, because a client-go informer is
// bound to one resource and its store only ever holds that resource.
type clusterCache struct {
	generation uint64
	stores     map[Kind]cache.Store
	synced     map[Kind]chan struct{}
	ctx        context.Context
	cancel     context.CancelFunc
	err        error // last list/watch error, cleared on a successful sync
}

// New creates an empty cache. Call Close to release every informer.
func New() *Cache {
	return &Cache{clusters: map[string]*clusterCache{}}
}

// Subscribe starts caching a cluster's inventory.
//
// It is called on every successful dial, so it must be cheap when nothing
// changed: the same generation is a no-op. A newer generation cancels the old
// informers first so stale reflectors are cleaned up before replacing them.
func (c *Cache) Subscribe(cluster string, gen uint64, client dynamic.Interface) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	if existing, ok := c.clusters[cluster]; ok {
		if existing.generation >= gen {
			return
		}
		existing.cancel()
	}

	ctx, cancel := context.WithCancel(context.Background())
	cc := &clusterCache{
		generation: gen,
		stores:     make(map[Kind]cache.Store, len(kindOrder)),
		synced:     make(map[Kind]chan struct{}, len(kindOrder)),
		ctx:        ctx,
		cancel:     cancel,
	}
	factory := dynamicinformer.NewFilteredDynamicSharedInformerFactory(client, 0, metav1.NamespaceAll, nil)
	for _, kind := range kindOrder {
		inf := factory.ForResource(gvrByKind[kind]).Informer()
		cc.stores[kind] = inf.GetStore()
		done := make(chan struct{})
		cc.synced[kind] = done
		// A watch error is not fatal: the reflector retries with backoff, and
		// dropping the cache on a transient 500 would turn a blip into an
		// outage of the inventory endpoint. Record it for core kinds so the
		// endpoint can say "stale" rather than "empty".
		k := kind
		_ = inf.SetWatchErrorHandler(func(_ *cache.Reflector, err error) {
			c.mu.Lock()
			if cur, ok := c.clusters[cluster]; ok && cur == cc {
				cur.err = err
			}
			c.mu.Unlock()
		})
		go func(inf cache.SharedIndexInformer, done chan struct{}, isCore bool) {
			if !cache.WaitForCacheSync(ctx.Done(), inf.HasSynced) {
				return
			}
			if isCore {
				c.mu.Lock()
				if cur, ok := c.clusters[cluster]; ok && cur == cc {
					cur.err = nil
				}
				c.mu.Unlock()
			}
			close(done)
		}(inf, done, k != "")
	}
	c.clusters[cluster] = cc
	factory.Start(ctx.Done())
}

// Unsubscribe drops a cluster's cache, e.g. when it is deregistered.
func (c *Cache) Unsubscribe(cluster string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cc, ok := c.clusters[cluster]; ok {
		cc.cancel()
		delete(c.clusters, cluster)
	}
}

// Close stops every informer.
func (c *Cache) Close() {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stopped {
		return
	}
	c.stopped = true
	for name, cc := range c.clusters {
		cc.cancel()
		delete(c.clusters, name)
	}
}

// Entry is one cached object, flattened for API output.
type Entry struct {
	Cluster string         `json:"cluster"`
	Kind    Kind           `json:"kind"`
	Name    string         `json:"name"`
	Object  map[string]any `json:"object"`
}

// WaitForSync blocks until every cached kind of the cluster has been listed
// once, or the timeout elapses. It returns false when the cluster is not
// subscribed or did not sync in time.
func (c *Cache) WaitForSync(ctx context.Context, cluster string, timeout time.Duration) bool {
	c.mu.RLock()
	cc, ok := c.clusters[cluster]
	c.mu.RUnlock()
	if !ok {
		return false
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for _, kind := range coreKindOrder {
		select {
		case <-cc.synced[kind]:
		case <-cc.ctx.Done():
			return false
		case <-ctx.Done():
			return false
		case <-timer.C:
			return false
		}
	}
	return true
}

// List returns the cached objects of one kind in one cluster.
func (c *Cache) List(cluster string, kind Kind) []Entry {
	c.mu.RLock()
	cc, ok := c.clusters[cluster]
	c.mu.RUnlock()
	if !ok {
		return nil
	}
	store, ok := cc.stores[kind]
	if !ok {
		return nil
	}
	out := make([]Entry, 0, 16)
	for _, obj := range store.List() {
		u, ok := obj.(*unstructured.Unstructured)
		if !ok {
			continue
		}
		out = append(out, Entry{Cluster: cluster, Kind: kind, Name: u.GetName(), Object: u.Object})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// FlavorAvailability is the per-flavor "how many more can start here" answer
// the console's capacity board and `kpctl cluster capacity` display.
type FlavorAvailability struct {
	Cluster              string `json:"cluster"`
	Pool                 string `json:"pool"`
	Flavor               string `json:"flavor"`
	GPUs                 int32  `json:"gpus,omitempty"`
	GPUType              string `json:"gpuType,omitempty"`
	FreeGPU              int32  `json:"freeGPU"`
	Startable            int32  `json:"startable"`
	ReclaimableStartable int32  `json:"reclaimableStartable,omitempty"`
	Fragmented           bool   `json:"fragmented,omitempty"`
	AvailabilityKind     string `json:"availabilityKind,omitempty"`
	AvailabilityState    string `json:"availabilityState,omitempty"`
	NextTransitionAt     string `json:"nextTransitionAt,omitempty"`
}

// InstanceTypeAvailability reports logical-pool-first discrete startable counts
// for one InstanceType, optionally intersected with a Workspace's quota.
type InstanceTypeAvailability struct {
	Cluster              string `json:"cluster"`
	Flavor               string `json:"flavor"`
	HardwareFamily       string `json:"hardwareFamily"`
	GPUs                 int32  `json:"gpus,omitempty"`
	GPUType              string `json:"gpuType,omitempty"`
	RDMA                 bool   `json:"rdma,omitempty"`
	FreeGPU              int32  `json:"freeGPU"`
	ReclaimableSpotGPU   int32  `json:"reclaimableSpotGPU,omitempty"`
	PhysicalStartable    int32  `json:"physicalStartable"`
	ReclaimableStartable int32  `json:"reclaimableStartable,omitempty"`
	QuotaRemainingGPUs   *int32 `json:"quotaRemainingGPUs,omitempty"`
	QuotaCeilingGPUs     *int32 `json:"quotaCeilingGPUs,omitempty"`
	Startable            int32  `json:"startable"`
	State                string `json:"state"`
	Reason               string `json:"reason,omitempty"`
}

type flavorShape struct {
	name     string
	gpus     int32
	gpuType  string
	gpuModel string
	cpu      int32
	memGiB   int32
	rdma     bool
	famKey   string
}

type poolNodeSlot struct {
	totalCPU    int32
	freeCPU     int32
	reclaimCPU  int32
	totalMemGiB int32
	freeMemGiB  int32
	reclaimMem  int32
	freeGPU     int32
	reclaimGPU  int32
}

func parseFlavorShape(e Entry) flavorShape {
	gpus, _, _ := unstructured.NestedInt64(e.Object, "spec", "gpu")
	gpuType, _, _ := unstructured.NestedString(e.Object, "spec", "gpuType")
	cpu, _, _ := unstructured.NestedInt64(e.Object, "spec", "cpu")
	memStr, _, _ := unstructured.NestedString(e.Object, "spec", "memory")
	rdma, _, _ := unstructured.NestedBool(e.Object, "spec", "rdma")

	var memGiB int32
	if memStr != "" {
		if q, err := resource.ParseQuantity(memStr); err == nil && q.Value() > 0 {
			const giB = int64(1) << 30
			if q.Value() >= giB {
				memGiB = int32((q.Value() + giB - 1) / giB)
			}
		}
	}
	gpuModel := wellknown.GPUModelCPU
	if gpus > 0 {
		gpuModel = nodealloc.GPUSlug(gpuType)
	}
	return flavorShape{
		name:     e.Name,
		gpus:     int32(gpus),
		gpuType:  gpuType,
		gpuModel: gpuModel,
		cpu:      int32(cpu),
		memGiB:   memGiB,
		rdma:     rdma,
		famKey:   wellknown.HardwareFamilyKey(gpuModel, rdma),
	}
}

func parsePoolSlots(obj map[string]any) []poolNodeSlot {
	rawSlots, found, _ := unstructured.NestedSlice(obj, "status", "nodeSlots")
	if !found || len(rawSlots) == 0 {
		return nil
	}
	out := make([]poolNodeSlot, 0, len(rawSlots))
	for _, raw := range rawSlots {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		out = append(out, poolNodeSlot{
			totalCPU:    int32(nestedInt64Map(m, "totalCPU")),
			freeCPU:     int32(nestedInt64Map(m, "freeCPU")),
			reclaimCPU:  int32(nestedInt64Map(m, "reclaimableSpotCPU")),
			totalMemGiB: int32(nestedInt64Map(m, "totalMemoryGiB")),
			freeMemGiB:  int32(nestedInt64Map(m, "freeMemoryGiB")),
			reclaimMem:  int32(nestedInt64Map(m, "reclaimableSpotMemoryGiB")),
			freeGPU:     int32(nestedInt64Map(m, "freeGPU")),
			reclaimGPU:  int32(nestedInt64Map(m, "reclaimableSpotGPU")),
		})
	}
	return out
}

func slotCapacity(slot poolNodeSlot, fi *flavorShape, includeReclaim bool) int32 {
	availGPU := max(slot.freeGPU, 0)
	availCPU := max(slot.freeCPU, 0)
	availMem := max(slot.freeMemGiB, 0)
	if includeReclaim {
		availGPU += max(slot.reclaimGPU, 0)
		availCPU += max(slot.reclaimCPU, 0)
		availMem += max(slot.reclaimMem, 0)
	}

	if fi.gpus > 0 {
		n := availGPU / fi.gpus
		if n == 0 {
			return 0
		}
		if slot.totalCPU > 0 && fi.cpu > 0 {
			if c := availCPU / fi.cpu; c < n {
				n = c
			}
		}
		if slot.totalMemGiB > 0 && fi.memGiB > 0 {
			if m := availMem / fi.memGiB; m < n {
				n = m
			}
		}
		return n
	}

	var n int32 = math.MaxInt32
	bounded := false
	if slot.totalCPU > 0 && fi.cpu > 0 {
		if c := availCPU / fi.cpu; c < n {
			n = c
		}
		bounded = true
	}
	if slot.totalMemGiB > 0 && fi.memGiB > 0 {
		if m := availMem / fi.memGiB; m < n {
			n = m
		}
		bounded = true
	}
	if !bounded {
		return 1
	}
	return n
}

func effectivePoolProvisioning(obj map[string]any) string {
	if prov, _, _ := unstructured.NestedString(obj, "spec", "provisioning"); strings.TrimSpace(prov) != "" {
		return strings.TrimSpace(prov)
	}
	if availKind, _, _ := unstructured.NestedString(obj, "spec", "availability", "kind"); availKind == "Tidal" {
		return wellknown.ProvisioningTidal
	}
	return wellknown.ProvisioningOnDemand
}

func poolHardwareFamily(obj map[string]any, name string) (gpuModel string, rdma, ok bool) {
	if m, _, _ := unstructured.NestedString(obj, "spec", "gpuModel"); strings.TrimSpace(m) != "" {
		rdma, _, _ := unstructured.NestedBool(obj, "spec", "rdmaEnabled")
		return strings.ToLower(strings.TrimSpace(m)), rdma, true
	}
	if m, _, _ := unstructured.NestedString(obj, "spec", "nodeSelector", wellknown.LabelGPUModel); strings.TrimSpace(m) != "" {
		rdma, _, _ := unstructured.NestedBool(obj, "spec", "rdmaEnabled")
		if rStr, _, _ := unstructured.NestedString(obj, "spec", "nodeSelector", wellknown.LabelNetworkRDMA); rStr == "true" {
			rdma = true
		}
		return strings.ToLower(strings.TrimSpace(m)), rdma, true
	}
	for _, prefix := range []string{"elastic-", "tidal-", "spot-"} {
		if strings.HasPrefix(name, prefix) {
			model, rdma := parseFamilyHint(strings.TrimPrefix(name, prefix))
			if rdmaSpec, _, _ := unstructured.NestedBool(obj, "spec", "rdmaEnabled"); rdmaSpec {
				rdma = true
			}
			return model, rdma, true
		}
	}
	for _, suffix := range []string{"-" + wellknown.ProvisioningOnDemand, "-" + wellknown.ProvisioningTidal, "-" + wellknown.ProvisioningIaaSSpot} {
		if strings.HasSuffix(name, suffix) {
			model, rdma := parseFamilyHint(strings.TrimSuffix(name, suffix))
			if rdmaSpec, _, _ := unstructured.NestedBool(obj, "spec", "rdmaEnabled"); rdmaSpec {
				rdma = true
			}
			return model, rdma, true
		}
	}
	return "", false, false
}

// Availability joins resource-pool free capacity with instance-type shapes.
//
// Fields are read through unstructured's typed accessors: JSON numbers decode
// as int64 into unstructured objects but as float64 into plain maps, and the
// accessors normalize that.
func (c *Cache) Availability(cluster string) []FlavorAvailability {
	return c.AvailabilityForPool(cluster, "")
}

// AvailabilityForPool joins resource-pool free capacity with instance-type shapes,
// optionally restricting results to a single ResourcePool when poolName is non-empty.
func (c *Cache) AvailabilityForPool(cluster, poolName string) []FlavorAvailability {
	poolName = strings.TrimSpace(poolName)
	flavors := c.List(cluster, KindInstanceType)
	pools := c.List(cluster, KindResourcePool)

	info := make(map[string]flavorShape, len(flavors))
	for _, f := range flavors {
		info[f.Name] = parseFlavorShape(f)
	}

	var out []FlavorAvailability
	for _, p := range pools {
		if poolName != "" && p.Name != poolName {
			continue
		}
		freeGPU64, _, _ := unstructured.NestedInt64(p.Object, "status", "freeGPU")
		healthy64, _, _ := unstructured.NestedInt64(p.Object, "status", "healthyNodes")
		schedNodes64, hasSched, _ := unstructured.NestedInt64(p.Object, "status", "schedulableNodes")
		availKind, _, _ := unstructured.NestedString(p.Object, "spec", "availability", "kind")
		availState, _, _ := unstructured.NestedString(p.Object, "status", "availabilityState")
		nextTransition, _, _ := unstructured.NestedString(p.Object, "status", "nextTransitionAt")

		freeGPU, healthy := int32(freeGPU64), int32(healthy64)
		if hasSched {
			healthy = int32(schedNodes64)
		}
		if freeGPU < 0 {
			freeGPU = 0
		}
		slots := parsePoolSlots(p.Object)
		if availKind == "Tidal" && availState != "" && availState != "Online" {
			freeGPU = 0
			healthy = 0
			slots = nil
		}

		list, _, _ := unstructured.NestedStringSlice(p.Object, "spec", "instanceTypes")
		for _, name := range list {
			if name == "" {
				continue
			}
			fi, known := info[name]
			entry := FlavorAvailability{
				Cluster: cluster, Pool: p.Name, Flavor: name,
				GPUs: fi.gpus, GPUType: fi.gpuType, FreeGPU: freeGPU,
				AvailabilityKind: availKind, AvailabilityState: availState, NextTransitionAt: nextTransition,
			}
			switch {
			case !known:
				// Leave Startable as 0 until the referenced InstanceType exists.
			case len(slots) > 0:
				var imm, withReclaim int32
				for _, s := range slots {
					imm += slotCapacity(s, &fi, false)
					withReclaim += slotCapacity(s, &fi, true)
				}
				entry.Startable = withReclaim
				entry.ReclaimableStartable = max(withReclaim-imm, 0)
				if fi.gpus > 0 && freeGPU >= fi.gpus && entry.Startable == 0 {
					entry.Fragmented = true
				}
			case fi.gpus > 0:
				entry.Startable = freeGPU / fi.gpus
			case healthy > 0:
				entry.Startable = healthy
			}
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Pool != out[j].Pool {
			return out[i].Pool < out[j].Pool
		}
		return out[i].Flavor < out[j].Flavor
	})
	return out
}

// Clusters lists the clusters currently cached, sorted.
func (c *Cache) Clusters() []string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, 0, len(c.clusters))
	for name := range c.clusters {
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// Synced reports whether every cached kind of a cluster has completed its
// first list. An unsubscribed cluster is not synced.
func (c *Cache) Synced(cluster string) bool {
	synced, _ := c.Status(cluster)
	return synced
}

// Status reports whether a cluster's cache is warm and, if not, why.
//
// The console shows this next to capacity numbers: "syncing" and "0 startable"
// are very different claims, and only one of them is safe to schedule on.
func (c *Cache) Status(cluster string) (synced bool, err error) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	cc, ok := c.clusters[cluster]
	if !ok {
		return false, fmt.Errorf("cluster %s is not being watched", cluster)
	}
	synced = true
	for _, kind := range coreKindOrder {
		select {
		case <-cc.synced[kind]:
		default:
			synced = false
		}
	}
	return synced, cc.err
}

// WorkspaceFlavorCapacity joins a workspace's logical guarantee/borrow limits
// with the backing ComputeCohort's live headroom per accelerator family.
type WorkspaceFlavorCapacity struct {
	Flavor                string `json:"flavor"`
	GPUModel              string `json:"gpuModel"`
	RDMA                  bool   `json:"rdma,omitempty"`
	GuaranteedGPUs        int32  `json:"guaranteedGPUs"`
	AllocatedGPUs         int32  `json:"allocatedGPUs,omitempty"`
	RemainingGPUs         *int32 `json:"remainingGPUs,omitempty"`
	BorrowLimitGPUs       *int32 `json:"borrowLimitGPUs,omitempty"`
	LendingLimitGPUs      *int32 `json:"lendingLimitGPUs,omitempty"`
	CohortElasticGPUs     int32  `json:"cohortElasticGPUs"`
	TidalSchedulableGPUs  int32  `json:"tidalSchedulableGPUs"`
	IaaSSpotCapGPUs       int32  `json:"iaasSpotCapGPUs"`
	SellableGuaranteeGPUs int32  `json:"sellableGuaranteeGPUs"`
	DegradedShortfallGPUs int32  `json:"degradedShortfallGPUs,omitempty"`
	SpotBorrowLimitGPUs   *int32 `json:"spotBorrowLimitGPUs,omitempty"`
}

// WorkspaceCapacityView summarizes one workspace's logical quota and cluster
// cohort headroom for capacity consoles and commercial quote checks.
type WorkspaceCapacityView struct {
	Cluster       string                     `json:"cluster"`
	Workspace     string                     `json:"workspace"`
	Cohort        string                     `json:"cohort"`
	CohortPhase   string                     `json:"cohortPhase,omitempty"`
	Synced        bool                       `json:"synced"`
	Flavors       []WorkspaceFlavorCapacity  `json:"flavors"`
	InstanceTypes []InstanceTypeAvailability `json:"instanceTypes,omitempty"`
}

type workspaceQuotaContext struct {
	wsEntry            *Entry
	hasClusterCapacity bool
	cohortName         string
	cohortPhase        string
	hasLogical         bool
	byFam              map[string]*WorkspaceFlavorCapacity
	wsAllowed          []string
}

type poolFamAggregate struct {
	odSchedGPU    int32
	odHotSpareGPU int32
	hasOD         bool
	tidalSchedGPU int32
	iaasCapGPU    int32
}

func (c *Cache) buildWorkspaceQuotaContext(cluster, wsName string) (workspaceQuotaContext, bool) {
	wsName = strings.TrimSpace(wsName)
	allWorkspaces := c.List(cluster, KindWorkspace)
	var wsEntry *Entry
	reservedByFam := map[string]int32{}
	for i := range allWorkspaces {
		e := allWorkspaces[i]
		if e.Name == wsName && wsName != "" {
			ec := e
			wsEntry = &ec
		}
		cqList, _, _ := unstructured.NestedSlice(e.Object, "spec", "computeQuotas")
		for _, raw := range cqList {
			qm, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			model, _ := qm["gpuModel"].(string)
			rdma, _ := qm["rdma"].(bool)
			m := strings.ToLower(strings.TrimSpace(model))
			if m == "" {
				m = wellknown.GPUModelCPU
			}
			reservedByFam[wellknown.HardwareFamilyKey(m, rdma)] += int32(nestedInt64Map(qm, "guaranteedGPUs"))
		}
	}
	if wsName != "" && wsEntry == nil {
		return workspaceQuotaContext{}, false
	}

	pools := c.List(cluster, KindResourcePool)
	aggByFam := map[string]*poolFamAggregate{}
	famInfo := map[string]struct {
		model string
		rdma  bool
	}{}
	for _, p := range pools {
		prov := effectivePoolProvisioning(p.Object)
		if prov == wellknown.ProvisioningSharedDevBox {
			continue
		}
		model, rdma, ok := poolHardwareFamily(p.Object, p.Name)
		if !ok {
			continue
		}
		key := wellknown.HardwareFamilyKey(model, rdma)
		famInfo[key] = struct {
			model string
			rdma  bool
		}{model: model, rdma: rdma}
		agg := aggByFam[key]
		if agg == nil {
			agg = &poolFamAggregate{}
			aggByFam[key] = agg
		}
		switch prov {
		case wellknown.ProvisioningOnDemand:
			agg.hasOD = true
			sched64, hasSched, _ := unstructured.NestedInt64(p.Object, "status", "schedulableGPU")
			if !hasSched {
				if total64, hasTotal, _ := unstructured.NestedInt64(p.Object, "status", "totalGPU"); hasTotal {
					sched64 = total64
				} else {
					sched64, _, _ = unstructured.NestedInt64(p.Object, "status", "freeGPU")
				}
			}
			hot64, _, _ := unstructured.NestedInt64(p.Object, "status", "hotSpareGPU")
			agg.odSchedGPU += max(int32(sched64), 0)
			agg.odHotSpareGPU += max(int32(hot64), 0)
		case wellknown.ProvisioningTidal:
			availState, _, _ := unstructured.NestedString(p.Object, "status", "availabilityState")
			if availState == "" || availState == "Online" {
				sched64, _, _ := unstructured.NestedInt64(p.Object, "status", "schedulableGPU")
				agg.tidalSchedGPU += max(int32(sched64), 0)
			}
		case wellknown.ProvisioningIaaSSpot:
			cap64, _, _ := unstructured.NestedInt64(p.Object, "spec", "iaasCapGPUs")
			if cap64 <= 0 {
				cap64, _, _ = unstructured.NestedInt64(p.Object, "status", "schedulableGPU")
			}
			agg.iaasCapGPU += max(int32(cap64), 0)
		}
	}

	byFam := map[string]*WorkspaceFlavorCapacity{}
	getFam := func(model string, rdma bool) *WorkspaceFlavorCapacity {
		m := strings.ToLower(strings.TrimSpace(model))
		if m == "" {
			m = wellknown.GPUModelCPU
		}
		key := wellknown.HardwareFamilyKey(m, rdma)
		if cur, ok := byFam[key]; ok {
			return cur
		}
		cur := &WorkspaceFlavorCapacity{
			Flavor:   key,
			GPUModel: m,
			RDMA:     rdma,
		}
		byFam[key] = cur
		return cur
	}

	anyDegraded := false
	oversubscribed := false
	for key, agg := range aggByFam {
		info := famInfo[key]
		row := getFam(info.model, info.rdma)
		guar := reservedByFam[key]
		if agg.hasOD {
			usable := max(agg.odSchedGPU-agg.odHotSpareGPU, 0)
			switch {
			case guar <= usable:
				row.CohortElasticGPUs = usable - guar
				row.SellableGuaranteeGPUs = row.CohortElasticGPUs
			case agg.odSchedGPU >= guar:
				row.CohortElasticGPUs = agg.odSchedGPU - guar
				row.SellableGuaranteeGPUs = 0
				row.DegradedShortfallGPUs = guar - usable
				anyDegraded = true
			default:
				row.CohortElasticGPUs = 0
				row.SellableGuaranteeGPUs = 0
				row.DegradedShortfallGPUs = guar - agg.odSchedGPU
				oversubscribed = true
			}
		}
		row.TidalSchedulableGPUs = agg.tidalSchedGPU
		row.IaaSSpotCapGPUs = agg.iaasCapGPU
	}

	cohortPhase := ""
	switch {
	case oversubscribed:
		cohortPhase = "Oversubscribed"
	case anyDegraded:
		cohortPhase = "Degraded"
	case len(aggByFam) > 0:
		cohortPhase = "Ready"
	}
	hasClusterCap := len(aggByFam) > 0

	if wsEntry == nil {
		return workspaceQuotaContext{
			hasClusterCapacity: hasClusterCap,
			cohortName:         wellknown.DefaultComputeCohort,
			cohortPhase:        cohortPhase,
			byFam:              byFam,
		}, true
	}

	cqSlice, foundCQ, _ := unstructured.NestedSlice(wsEntry.Object, "spec", "computeQuotas")
	if foundCQ {
		for _, raw := range cqSlice {
			qm, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			model, _ := qm["gpuModel"].(string)
			rdma, _ := qm["rdma"].(bool)
			row := getFam(model, rdma)
			row.GuaranteedGPUs = int32(nestedInt64Map(qm, "guaranteedGPUs"))
			if v, ok := nestedOptInt32Map(qm, "borrowLimitGPUs"); ok {
				row.BorrowLimitGPUs = v
			}
			if v, ok := nestedOptInt32Map(qm, "lendingLimitGPUs"); ok {
				row.LendingLimitGPUs = v
			}
		}
	}

	allocMap, _, _ := unstructured.NestedMap(wsEntry.Object, "status", "allocatedGPUs")
	for famKeyStr := range allocMap {
		if val := int32(nestedInt64Map(allocMap, famKeyStr)); val > 0 {
			model, rdma := parseFamilyHint(famKeyStr)
			row := getFam(model, rdma)
			row.AllocatedGPUs = val
		}
	}

	spotLimits, _, _ := unstructured.NestedMap(wsEntry.Object, "spec", "spotQuota", "borrowLimitByFlavor")
	for famKeyStr := range spotLimits {
		model, rdma := parseFamilyHint(famKeyStr)
		row := getFam(model, rdma)
		if v, ok := nestedOptInt32Map(spotLimits, famKeyStr); ok {
			row.SpotBorrowLimitGPUs = v
		}
	}

	statusQueues, _, _ := unstructured.NestedSlice(wsEntry.Object, "status", "queues")
	wsAllowed, _, _ := unstructured.NestedStringSlice(wsEntry.Object, "spec", "resourcePools")
	hasLogical := len(cqSlice) > 0 || len(statusQueues) > 0 || len(spotLimits) > 0 || (len(wsAllowed) == 0 && hasClusterCap)

	for _, row := range byFam {
		if len(spotLimits) > 0 && row.SpotBorrowLimitGPUs == nil {
			if v, ok := nestedOptInt32Map(spotLimits, row.Flavor); ok {
				row.SpotBorrowLimitGPUs = v
			} else if v, ok := nestedOptInt32Map(spotLimits, row.GPUModel); ok {
				row.SpotBorrowLimitGPUs = v
			}
		}
		if hasLogical && (hasClusterCap || row.BorrowLimitGPUs != nil || row.GuaranteedGPUs > 0) {
			rem, _ := computeFamilyRemainingQuota(row, hasClusterCap)
			if rem != nil {
				row.RemainingGPUs = rem
			}
		}
	}

	return workspaceQuotaContext{
		wsEntry:            wsEntry,
		hasClusterCapacity: hasClusterCap,
		cohortName:         wellknown.DefaultComputeCohort,
		cohortPhase:        cohortPhase,
		hasLogical:         hasLogical,
		byFam:              byFam,
		wsAllowed:          wsAllowed,
	}, true
}

func computeFamilyRemainingQuota(row *WorkspaceFlavorCapacity, hasCohort bool) (remaining, ceiling *int32) {
	if row == nil {
		return nil, nil
	}
	remGuar := max(row.GuaranteedGPUs-row.AllocatedGPUs, 0)
	usedBorrow := max(row.AllocatedGPUs-row.GuaranteedGPUs, 0)
	if row.BorrowLimitGPUs != nil {
		c := row.GuaranteedGPUs + *row.BorrowLimitGPUs
		ceiling = &c
		remBorrow := max(*row.BorrowLimitGPUs-usedBorrow, 0)
		if hasCohort && row.CohortElasticGPUs < remBorrow {
			remBorrow = max(row.CohortElasticGPUs, 0)
		}
		r := remGuar + remBorrow
		return &r, ceiling
	}
	if hasCohort {
		r := remGuar + max(row.CohortElasticGPUs, 0)
		return &r, nil
	}
	return nil, nil
}

// InstanceTypeAvailability returns discrete, workspace-quota-intersected
// availability per InstanceType for the cluster (optionally narrowed by workspace and pool).
func (c *Cache) InstanceTypeAvailability(cluster, wsName, poolName string) []InstanceTypeAvailability {
	wsName = strings.TrimSpace(wsName)
	poolName = strings.TrimSpace(poolName)

	flavors := c.List(cluster, KindInstanceType)
	if len(flavors) == 0 {
		return []InstanceTypeAvailability{}
	}
	pools := c.List(cluster, KindResourcePool)

	var wsCtx workspaceQuotaContext
	if wsName != "" {
		var found bool
		wsCtx, found = c.buildWorkspaceQuotaContext(cluster, wsName)
		if !found {
			wsCtx = workspaceQuotaContext{}
		}
	}

	hasOnDemandPools := false
	for _, p := range pools {
		if effectivePoolProvisioning(p.Object) == wellknown.ProvisioningOnDemand {
			hasOnDemandPools = true
			break
		}
	}

	out := make([]InstanceTypeAvailability, 0, len(flavors))
	for _, f := range flavors {
		fi := parseFlavorShape(f)
		var freeGPU, reclaimGPU, physImm, physReclaim int32
		matchedPools := 0

		for _, p := range pools {
			if poolName != "" && p.Name != poolName {
				continue
			}
			if !workspaceAllowsPool(wsCtx.wsEntry, wsName, wsCtx.wsAllowed, p) {
				continue
			}
			if !poolEligibleForLogicalView(p.Object, &fi, poolName, hasOnDemandPools) {
				continue
			}
			availKind, _, _ := unstructured.NestedString(p.Object, "spec", "availability", "kind")
			availState, _, _ := unstructured.NestedString(p.Object, "status", "availabilityState")
			if availKind == "Tidal" && availState != "" && availState != "Online" {
				matchedPools++
				continue
			}
			matchedPools++

			pFree64, _, _ := unstructured.NestedInt64(p.Object, "status", "freeGPU")
			pRec64, _, _ := unstructured.NestedInt64(p.Object, "status", "reclaimableSpotGPU")
			healthy64, _, _ := unstructured.NestedInt64(p.Object, "status", "healthyNodes")
			schedNodes64, hasSched, _ := unstructured.NestedInt64(p.Object, "status", "schedulableNodes")
			healthy := int32(healthy64)
			if hasSched {
				healthy = int32(schedNodes64)
			}
			pFree := max(int32(pFree64), 0)
			pRec := max(int32(pRec64), 0)
			freeGPU += pFree
			reclaimGPU += pRec

			slots := parsePoolSlots(p.Object)
			switch {
			case len(slots) > 0:
				var pImm, pWithRec int32
				for _, s := range slots {
					pImm += slotCapacity(s, &fi, false)
					pWithRec += slotCapacity(s, &fi, true)
				}
				physImm += pImm
				physReclaim += max(pWithRec-pImm, 0)
			case fi.gpus > 0:
				physImm += pFree / fi.gpus
				physReclaim += ((pFree + pRec) / fi.gpus) - (pFree / fi.gpus)
			case healthy > 0:
				physImm += healthy
			}
		}

		item := InstanceTypeAvailability{
			Cluster:              cluster,
			Flavor:               fi.name,
			HardwareFamily:       fi.famKey,
			GPUs:                 fi.gpus,
			GPUType:              fi.gpuType,
			RDMA:                 fi.rdma,
			FreeGPU:              freeGPU,
			ReclaimableSpotGPU:   reclaimGPU,
			PhysicalStartable:    physImm,
			ReclaimableStartable: physReclaim,
		}

		var quotaRem, quotaCeil *int32
		var row *WorkspaceFlavorCapacity
		if wsName != "" && wsCtx.wsEntry != nil && wsCtx.hasLogical && fi.gpus > 0 {
			row = wsCtx.byFam[fi.famKey]
			if row == nil {
				row = &WorkspaceFlavorCapacity{Flavor: fi.famKey, GPUModel: fi.gpuModel, RDMA: fi.rdma}
			}
			quotaRem, quotaCeil = computeFamilyRemainingQuota(row, wsCtx.hasClusterCapacity)
			item.QuotaRemainingGPUs = quotaRem
			item.QuotaCeilingGPUs = quotaCeil
		}

		totalPhys := physImm + physReclaim
		switch {
		case quotaCeil != nil && fi.gpus > *quotaCeil:
			item.Startable = 0
			item.ReclaimableStartable = 0
			item.State = "exceeds_quota"
			item.Reason = "exceeds_workspace_ceiling"
		default:
			eff := totalPhys
			if quotaRem != nil && fi.gpus > 0 {
				if qSlots := max(*quotaRem, 0) / fi.gpus; qSlots < eff {
					eff = qSlots
				}
			}
			immCapped := min(physImm, eff)
			recCapped := max(eff-immCapped, 0)
			item.PhysicalStartable = immCapped
			item.ReclaimableStartable = recCapped
			item.Startable = eff
			if eff > 0 {
				item.State = "available"
				if immCapped == 0 && recCapped > 0 {
					item.Reason = "reclaimable_spot"
				}
			} else {
				item.State = "queue_required"
				item.Reason = queueRequiredReason(&fi, matchedPools, freeGPU, reclaimGPU, totalPhys, quotaRem, row, wsCtx.hasClusterCapacity, poolName)
			}
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].Flavor < out[j].Flavor
	})
	return out
}

func workspaceAllowsPool(wsEntry *Entry, _ string, wsAllowed []string, p Entry) bool {
	if wsEntry != nil && len(wsAllowed) > 0 && !slices.Contains(wsAllowed, p.Name) {
		return false
	}
	return true
}

func poolEligibleForLogicalView(obj map[string]any, fi *flavorShape, explicitPool string, hasOnDemandPools bool) bool {
	if explicitPool == "" {
		prov := effectivePoolProvisioning(obj)
		if prov != wellknown.ProvisioningOnDemand {
			if hasOnDemandPools || prov != wellknown.ProvisioningSharedDevBox {
				return false
			}
		}
	}
	allowedITs, _, _ := unstructured.NestedStringSlice(obj, "spec", "instanceTypes")
	if len(allowedITs) > 0 {
		return slices.Contains(allowedITs, fi.name)
	}
	poolGPUModel, _, _ := unstructured.NestedString(obj, "spec", "gpuModel")
	poolRDMA, _, _ := unstructured.NestedBool(obj, "spec", "rdmaEnabled")
	poolGPUModel = strings.ToLower(strings.TrimSpace(poolGPUModel))
	if fi.gpus == 0 {
		return poolGPUModel == "" || poolGPUModel == wellknown.GPUModelCPU
	}
	if poolGPUModel != "" && poolGPUModel != fi.gpuModel {
		return false
	}
	if fi.rdma && !poolRDMA {
		return false
	}
	return true
}

func queueRequiredReason(
	fi *flavorShape,
	matchedPools int,
	freeGPU, reclaimGPU, totalPhys int32,
	quotaRem *int32,
	row *WorkspaceFlavorCapacity,
	hasCohort bool,
	poolName string,
) string {
	if fi.gpus > 0 && quotaRem != nil && *quotaRem < fi.gpus {
		if row != nil {
			remBorrowCap := int32(math.MaxInt32)
			if row.BorrowLimitGPUs != nil {
				usedBorrow := max(row.AllocatedGPUs-row.GuaranteedGPUs, 0)
				remBorrowCap = max(*row.BorrowLimitGPUs-usedBorrow, 0)
			}
			if (row.BorrowLimitGPUs != nil && remBorrowCap < fi.gpus) || !hasCohort || row.CohortElasticGPUs >= fi.gpus {
				return "workspace_quota_full"
			}
			return "cohort_full"
		}
		return "workspace_quota_full"
	}
	if fi.gpus > 0 && (freeGPU+reclaimGPU) >= fi.gpus && totalPhys == 0 {
		return "fragmented_nodes"
	}
	if matchedPools == 0 || poolName != "" {
		return "pool_full"
	}
	return "cohort_full"
}

// WorkspaceCapacity computes WorkspaceCapacityView by joining cached Workspace
// and ComputeCohort objects on cluster. Returns false if wsName is not found.
func (c *Cache) WorkspaceCapacity(cluster, wsName string) (WorkspaceCapacityView, bool) {
	wsName = strings.TrimSpace(wsName)
	if wsName == "" {
		return WorkspaceCapacityView{}, false
	}
	wsCtx, found := c.buildWorkspaceQuotaContext(cluster, wsName)
	if !found || wsCtx.wsEntry == nil {
		return WorkspaceCapacityView{}, false
	}

	out := make([]WorkspaceFlavorCapacity, 0, len(wsCtx.byFam))
	for _, row := range wsCtx.byFam {
		out = append(out, *row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].GPUModel != out[j].GPUModel {
			return out[i].GPUModel < out[j].GPUModel
		}
		return !out[i].RDMA && out[j].RDMA
	})

	synced, _ := c.Status(cluster)
	return WorkspaceCapacityView{
		Cluster:       cluster,
		Workspace:     wsName,
		Cohort:        wsCtx.cohortName,
		CohortPhase:   wsCtx.cohortPhase,
		Synced:        synced,
		Flavors:       out,
		InstanceTypes: c.InstanceTypeAvailability(cluster, wsName, ""),
	}, true
}

func nestedInt64Map(m map[string]any, key string) int64 {
	v, ok := m[key]
	if !ok || v == nil {
		return 0
	}
	switch x := v.(type) {
	case int64:
		return x
	case int32:
		return int64(x)
	case int:
		return int64(x)
	case float64:
		return int64(x)
	default:
		return 0
	}
}

func nestedOptInt32Map(m map[string]any, key string) (*int32, bool) {
	v, exists := m[key]
	if !exists || v == nil {
		return nil, false
	}
	val := int32(nestedInt64Map(m, key))
	return &val, true
}

func parseFamilyHint(s string) (string, bool) {
	norm := wellknown.SanitizeName(s)
	if norm == "" || norm == wellknown.GPUModelCPU {
		return wellknown.GPUModelCPU, false
	}
	if strings.HasSuffix(norm, "-rdma") {
		return strings.TrimSuffix(norm, "-rdma"), true
	}
	return norm, false
}
