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
	"context"
	"net/http"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/hub/aggregator"
)

// watchCluster starts (or restarts) the inventory cache for one cluster.
//
// It is called whenever the hub's route to a cluster changes — a tunnel
// attached, a direct config was rebuilt — and never per request: subscribing
// creates informers, so doing it on a hot path would leak one reflector per
// call. The generation is the hub's own counter, bumped on every
// invalidation, which is what tells the cache to replace rather than reuse an
// informer bound to a dead transport.
//
// The config is the base (non-impersonated) one on purpose: inventory is
// public-to-the-fleet data, and an informer built on an impersonated identity
// would die the moment that caller's key rotated.
func (h *Hub) watchCluster(cluster string, cfg *rest.Config) {
	if cfg == nil {
		return
	}
	h.invMu.Lock()
	h.invGen[cluster]++
	gen := h.invGen[cluster]
	h.invMu.Unlock()

	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		h.log.Warn("hub: build inventory client", "cluster", cluster, "err", err)
		return
	}
	h.inv.Subscribe(cluster, gen, dyn)
}

// unwatchCluster drops a cluster's cache after its route went away.
func (h *Hub) unwatchCluster(cluster string) {
	h.inv.Unsubscribe(cluster)
}

// inventoryView is one cluster's entry in the fleet-wide answer.
type inventoryView struct {
	Cluster      string                          `json:"cluster"`
	Synced       bool                            `json:"synced"`
	Error        string                          `json:"error,omitempty"`
	Availability []aggregator.FlavorAvailability `json:"availability"`
}

// fleetInventory answers "where can I start this" across every cluster from
// the in-memory cache, which is the whole point of aggregator: the console's
// capacity board polls this and must not touch N API servers each time.
func (h *Hub) fleetInventory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	views := make([]inventoryView, 0, len(h.inv.Clusters()))
	for _, name := range h.inv.Clusters() {
		if p.Authorize(name, "") != nil {
			continue
		}
		views = append(views, h.inventoryOf(name))
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": views})
}

// clusterInventory is the same answer for one cluster.
func (h *Hub) clusterInventory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !h.requireCluster(w, p, name) {
		return
	}
	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &mc); err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	if !h.inv.Synced(name) {
		// The caller may be the first request after a hub restart. Wait for
		// the first list instead of reporting a cold zero, but only as long as
		// the cache's own bound allows.
		h.inv.WaitForSync(r.Context(), name, aggregator.WaitTimeout)
	}
	writeJSON(w, http.StatusOK, h.inventoryOf(name))
}

func (h *Hub) inventoryOf(name string) inventoryView {
	synced, err := h.inv.Status(name)
	view := inventoryView{Cluster: name, Synced: synced, Availability: h.inv.Availability(name)}
	if view.Availability == nil {
		view.Availability = []aggregator.FlavorAvailability{}
	}
	if err != nil {
		view.Error = err.Error()
	}
	return view
}

// ensureInventorySubscribed lazily starts the cache for every Ready cluster
// the hub has not managed to watch yet.
//
// Without this a cluster registered before a hub restart would only be watched
// once something dialed it — the console's capacity board would show nothing
// until someone happened to run a command. It runs on the health loop, so
// "registered" and "watched" converge within one interval.
func (h *Hub) ensureInventorySubscribed() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()

	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(ctx, &list); err != nil {
		return
	}
	watched := make(map[string]struct{})
	for _, name := range h.inv.Clusters() {
		watched[name] = struct{}{}
	}
	for i := range list.Items {
		mc := &list.Items[i]
		if _, ok := watched[mc.Name]; ok {
			continue
		}
		if mc.Status.Phase != clusterv1alpha1.ClusterReady {
			continue
		}
		rm, err := h.dialFor(mc)
		if err != nil {
			continue
		}
		h.watchCluster(mc.Name, rm.config)
	}
}
