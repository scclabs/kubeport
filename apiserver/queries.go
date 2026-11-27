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

// Shared read projections for the REST API (/v1).

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/inventory"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// kindItem is one row of the kind inventory the API server publishes.
type kindItem struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Group         string   `json:"group"`
	Version       string   `json:"version"`
	Plural        string   `json:"plural"`
	Namespaced    bool     `json:"namespaced"`
	ClusterScoped bool     `json:"clusterScoped"`
	APIResource   string   `json:"apiResource"`
	Aliases       []string `json:"aliases"`
}

func kindItems() []kindItem {
	items := make([]kindItem, 0, len(kinds.Kinds))
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		items = append(items, kindItem{
			Name:          k.Name,
			Kind:          k.Kind,
			Group:         k.Group,
			Version:       k.Version,
			Plural:        k.Plural,
			Namespaced:    k.Namespaced,
			ClusterScoped: k.ClusterScoped,
			APIResource:   k.APIResource(),
			Aliases:       k.Aliases,
		})
	}
	return items
}

// inventoryFor answers this cluster's startable capacity, waiting for the first
// cache list when cold.
func (s *Server) inventoryFor(ctx context.Context, name, ws, pool string) inventoryView {
	if !s.inv.Synced(name) {
		s.inv.WaitForSync(ctx, name, inventory.WaitTimeout)
	}
	return s.inventoryOf(name, ws, pool)
}

// clusterView is one cluster's row in a workspace overview.
type clusterView struct {
	Cluster string         `json:"cluster"`
	Ready   bool           `json:"ready"`
	Objects map[string]any `json:"objects,omitempty"`
	Error   string         `json:"error,omitempty"`
}

// workspaceSummary summarizes a workspace's objects on this cluster.
type workspaceSummary struct {
	Workspace string        `json:"workspace"`
	Namespace string        `json:"namespace"`
	Clusters  []clusterView `json:"clusters"`
}

func (s *Server) workspaceSummaryOf(ctx context.Context, ws string) *workspaceSummary {
	ns := wellknown.WorkspaceNamespace(ws)
	view := clusterView{Cluster: s.cfg.ClusterName, Ready: true}
	sc, err := s.scope(ctx, s.cfg.ClusterName)
	if err != nil {
		view.Error = err.Error()
	} else {
		counts := map[string]any{}
		for j := range kinds.Kinds {
			k := &kinds.Kinds[j]
			if !k.Namespaced {
				continue
			}
			res := sc.dyn.Resource(kinds.GVR(k)).Namespace(ns)
			if list, err := res.List(ctx, metav1.ListOptions{Limit: 500}); err == nil {
				counts[k.Plural] = len(list.Items)
			}
		}
		view.Objects = counts
	}
	return &workspaceSummary{Workspace: ws, Namespace: ns, Clusters: []clusterView{view}}
}

// usage sums UsageRecords for one workspace on this cluster.
func (s *Server) usage(ctx context.Context, ws, from, to string) (*usageTotals, error) {
	start, end, err := parseWindow(from, to)
	if err != nil {
		return nil, badRequest(err.Error(), "use RFC3339, e.g. 2026-11-01T00:00:00Z")
	}

	cm := s.clusterMeters(ctx, s.cfg.ClusterName, ws, start, end)
	out := &usageTotals{
		Workspace:      ws,
		From:           formatTime(start),
		To:             formatTime(end),
		Totals:         cm.Totals,
		ByInstanceType: cm.ByInstanceType,
		Clusters:       []clusterMeters{cm},
	}
	if cm.Error != "" {
		out.Errors = []string{cm.Cluster + ": " + cm.Error}
	}
	return out, nil
}

func badRequest(message, hint string) *api.Error { return api.BadRequest(message, hint) }
