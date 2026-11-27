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
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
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
	Cluster       string                               `json:"cluster"`
	Synced        bool                                 `json:"synced"`
	Error         string                               `json:"error,omitempty"`
	Availability  []inventory.FlavorAvailability       `json:"availability"`
	InstanceTypes []inventory.InstanceTypeAvailability `json:"instanceTypes,omitempty"`
}

// inventoryList returns the cached startable capacity of this cluster,
// optionally filtered by ?resourcePool= (or alias ?pool=) and ?workspace=.
func (s *Server) inventoryList(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	q := r.URL.Query()
	pool := strings.TrimSpace(q.Get("resourcePool"))
	alias := strings.TrimSpace(q.Get("pool"))
	if pool != "" && alias != "" && pool != alias {
		writeErr(w, api.BadRequest(
			fmt.Sprintf("conflicting resourcePool %q and pool %q filters", pool, alias),
			"pass only one of ?resourcePool=<name> or ?pool=<name>",
		))
		return
	}
	if pool == "" {
		pool = alias
	}
	ws := strings.TrimSpace(q.Get("workspace"))
	writeJSON(w, http.StatusOK, s.inventoryFor(r.Context(), s.cfg.ClusterName, ws, pool))
}

func (s *Server) inventoryOf(name, ws, pool string) inventoryView {
	synced, err := s.inv.Status(name)
	view := inventoryView{
		Cluster:       name,
		Synced:        synced,
		Availability:  s.inv.AvailabilityForPool(name, pool),
		InstanceTypes: s.inv.InstanceTypeAvailability(name, ws, pool),
	}
	if view.Availability == nil {
		view.Availability = []inventory.FlavorAvailability{}
	}
	if err != nil {
		view.Error = err.Error()
	}
	return view
}

// workspaceCapacity serves GET /v1/workspaces/{workspace}/capacity, joining
// the workspace's logical ComputeQuotas with live ComputeCohort flavor headroom.
func (s *Server) workspaceCapacity(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	ws := strings.TrimSpace(chi.URLParam(r, "workspace"))
	if !s.inv.Synced(s.cfg.ClusterName) {
		s.inv.WaitForSync(r.Context(), s.cfg.ClusterName, inventory.WaitTimeout)
	}
	view, found := s.inv.WorkspaceCapacity(s.cfg.ClusterName, ws)
	if !found {
		writeErr(w, api.NotFound("workspace "+ws+" not found in cluster inventory", "check GET /v1/workspaces"))
		return
	}
	writeJSON(w, http.StatusOK, view)
}
