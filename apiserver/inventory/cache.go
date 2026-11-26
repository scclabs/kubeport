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
	"sort"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/tools/cache"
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

// kinds is the subscription order; List iterates the same order so output is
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
		// outage of the inventory endpoint. Record it so the endpoint can say
		// "stale" rather than "empty".
		_ = inf.SetWatchErrorHandler(func(_ *cache.Reflector, err error) {
			c.mu.Lock()
			if cur, ok := c.clusters[cluster]; ok && cur == cc {
				cur.err = err
			}
			c.mu.Unlock()
		})
		go func(inf cache.SharedIndexInformer, done chan struct{}) {
			if !cache.WaitForCacheSync(ctx.Done(), inf.HasSynced) {
				return
			}
			c.mu.Lock()
			if cur, ok := c.clusters[cluster]; ok && cur == cc {
				cur.err = nil
			}
			c.mu.Unlock()
			close(done)
		}(inf, done)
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
	for _, kind := range kindOrder {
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
// the console's capacity board and `kpctl workspace capacity` display.
type FlavorAvailability struct {
	Cluster           string `json:"cluster"`
	Pool              string `json:"pool"`
	Flavor            string `json:"flavor"`
	GPUs              int32  `json:"gpus,omitempty"`
	GPUType           string `json:"gpuType,omitempty"`
	FreeGPU           int32  `json:"freeGPU"`
	Startable         int32  `json:"startable"`
	AvailabilityKind  string `json:"availabilityKind,omitempty"`
	AvailabilityState string `json:"availabilityState,omitempty"`
	NextTransitionAt  string `json:"nextTransitionAt,omitempty"`
}

// Availability joins resource-pool free capacity with instance-type shapes.
//
// The arithmetic is the point: a pool reports free GPU cards, a flavor reports
// how many cards one instance needs, and an agent asking "can I start an
// 8-GPU job here" needs the division, not the two numbers. CPU-only flavors
// divide by nodes instead, because their limiting resource is node count.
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

	type flavorInfo struct {
		gpus    int32
		gpuType string
	}
	info := map[string]flavorInfo{}
	for _, f := range flavors {
		gpus, _, _ := unstructured.NestedInt64(f.Object, "spec", "gpu")
		gpuType, _, _ := unstructured.NestedString(f.Object, "spec", "gpuType")
		info[f.Name] = flavorInfo{gpus: int32(gpus), gpuType: gpuType}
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
		if availKind == "Tidal" && availState != "" && availState != "Online" {
			freeGPU = 0
			healthy = 0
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
				// Leave Startable as 0 until the referenced InstanceType exists
				// rather than inventing CPU-only capacity.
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
	for _, kind := range kindOrder {
		select {
		case <-cc.synced[kind]:
		default:
			synced = false
		}
	}
	return synced, cc.err
}
