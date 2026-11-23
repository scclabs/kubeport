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
	"net/http"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/hub/aggregator"
)

// watchCluster starts the in-memory inventory cache for the local cluster.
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

// inventoryView reports per-flavor startable capacity for this cluster.
type inventoryView struct {
	Cluster      string                          `json:"cluster"`
	Synced       bool                            `json:"synced"`
	Error        string                          `json:"error,omitempty"`
	Availability []aggregator.FlavorAvailability `json:"availability"`
}

// fleetInventory returns the cached startable capacity of this cluster.
func (h *Hub) fleetInventory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": h.fleetInventoryFor(p)})
}

// clusterInventory returns startable capacity for the named local cluster.
func (h *Hub) clusterInventory(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !h.requireCluster(w, p, name) {
		return
	}
	if _, err := h.localRemote(name); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, h.inventoryFor(r.Context(), name))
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
