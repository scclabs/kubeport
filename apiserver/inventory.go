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

package apiserver

import (
	"net/http"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/inventory"
)

// watchCluster starts the in-memory inventory cache for the local cluster.
func (s *Server) watchCluster(cluster string, cfg *rest.Config) {
	if cfg == nil {
		return
	}
	s.invMu.Lock()
	s.invGen[cluster]++
	gen := s.invGen[cluster]
	s.invMu.Unlock()

	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		s.log.Warn("apiserver: build inventory client", "cluster", cluster, "err", err)
		return
	}
	s.inv.Subscribe(cluster, gen, dyn)
}

// inventoryView reports per-flavor startable capacity for this cluster.
type inventoryView struct {
	Cluster      string                         `json:"cluster"`
	Synced       bool                           `json:"synced"`
	Error        string                         `json:"error,omitempty"`
	Availability []inventory.FlavorAvailability `json:"availability"`
}

// inventoryList returns the cached startable capacity of this cluster.
func (s *Server) inventoryList(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"clusters": s.inventoryListFor(p)})
}

// clusterInventory returns startable capacity for the named local cluster.
func (s *Server) clusterInventory(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !s.requireCluster(w, p, name) {
		return
	}
	if _, err := s.localRemote(name); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.inventoryFor(r.Context(), name))
}

func (s *Server) inventoryOf(name string) inventoryView {
	synced, err := s.inv.Status(name)
	view := inventoryView{Cluster: name, Synced: synced, Availability: s.inv.Availability(name)}
	if view.Availability == nil {
		view.Availability = []inventory.FlavorAvailability{}
	}
	if err != nil {
		view.Error = err.Error()
	}
	return view
}
