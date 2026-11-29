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
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/pkg/kinds"
)

type kindItem struct {
	Name          string   `json:"name"`
	Kind          string   `json:"kind"`
	Group         string   `json:"group"`
	Version       string   `json:"version"`
	Plural        string   `json:"plural"`
	Namespaced    bool     `json:"namespaced"`
	ClusterScoped bool     `json:"clusterScoped"`
	APIResource   string   `json:"apiResource"`
	Aliases       []string `json:"aliases,omitempty"`
	ReadOnly      bool     `json:"readOnly,omitempty"`
	BuiltIn       bool     `json:"builtIn,omitempty"`
}

func kindItems(cat *kinds.Catalog) []kindItem {
	all := cat.All()
	items := make([]kindItem, 0, len(all))
	for i := range all {
		k := &all[i]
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
			ReadOnly:      k.ReadOnly,
			BuiltIn:       k.BuiltIn,
		})
	}
	return items
}

type clusterView struct {
	Cluster string         `json:"cluster"`
	Ready   bool           `json:"ready"`
	Objects map[string]any `json:"objects,omitempty"`
	Error   string         `json:"error,omitempty"`
}

type namespaceSummary struct {
	Namespace string        `json:"namespace"`
	Workspace string        `json:"workspace,omitempty"`
	Clusters  []clusterView `json:"clusters"`
}

func (s *Server) namespaceSummaryOf(ctx context.Context, ns string) *namespaceSummary {
	view := clusterView{Cluster: s.cfg.ClusterName, Ready: true}
	sc, err := s.scope(ctx, s.cfg.ClusterName)
	if err != nil {
		view.Error = err.Error()
	} else {
		counts := map[string]any{}
		all := s.kinds.All()
		for i := range all {
			k := &all[i]
			if !k.Namespaced {
				continue
			}
			res := sc.dyn.Resource(kinds.GVR(k)).Namespace(ns)
			if list, listErr := res.List(ctx, metav1.ListOptions{Limit: 500}); listErr == nil {
				counts[k.Plural] = len(list.Items)
			}
		}
		view.Objects = counts
	}
	return &namespaceSummary{Namespace: ns, Workspace: ns, Clusters: []clusterView{view}}
}
