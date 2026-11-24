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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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
	ws := r.Header.Get(api.HeaderWorkspace)
	if ws == "" {
		ws = r.URL.Query().Get("workspace")
	}
	ws = resolveWorkspace(p, ws)
	if err := p.Authorize(ws); err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}
	view := s.inventoryFor(r.Context(), s.cfg.ClusterName)
	if !p.IsPlatformAdmin() {
		pools := s.inv.List(s.cfg.ClusterName, inventory.KindResourcePool)
		if len(pools) > 0 {
			allowed := make(map[string]bool, len(pools))
			for _, entry := range pools {
				u := &unstructured.Unstructured{Object: entry.Object}
				if canReadResourcePool(u, p, ws) {
					allowed[entry.Name] = true
				}
			}
			filtered := make([]inventory.FlavorAvailability, 0, len(view.Availability))
			for _, av := range view.Availability {
				if allowed[av.Pool] {
					filtered = append(filtered, av)
				}
			}
			view.Availability = filtered
		}
	}
	writeJSON(w, http.StatusOK, view)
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
