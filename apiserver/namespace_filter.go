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
	"slices"
	"strings"
	"sync"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

const (
	namespaceFilterQueryTimeout   = 5 * time.Second
	namespaceFilterMaxConcurrency = 6
)

func isKubeportControlPlaneNamespace(name string) bool {
	return name == "kubeport" || strings.HasPrefix(name, "kubeport-")
}

func isKubeportNamespaceMeta(u *unstructured.Unstructured) bool {
	if u == nil {
		return false
	}
	if isKubeportControlPlaneNamespace(u.GetName()) {
		return true
	}
	labels := u.GetLabels()
	managedBy := labels["app.kubernetes.io/managed-by"]
	if managedBy == "workspace" || managedBy == "kubeport" {
		return true
	}
	if labels["app.kubernetes.io/part-of"] == "kubeport" {
		return true
	}
	for k := range labels {
		if strings.Contains(k, ".scclabs.dev/") {
			return true
		}
	}
	for k := range u.GetAnnotations() {
		if strings.Contains(k, ".scclabs.dev/") {
			return true
		}
	}
	return false
}

func workspaceNamespaces(item *unstructured.Unstructured) []string {
	var out []string
	if ns, ok, _ := unstructured.NestedString(item.Object, "status", "namespace"); ok && strings.TrimSpace(ns) != "" {
		out = append(out, strings.TrimSpace(ns))
	}
	if ns, ok, _ := unstructured.NestedString(item.Object, "spec", "namespace"); ok && strings.TrimSpace(ns) != "" {
		out = append(out, strings.TrimSpace(ns))
	}
	if name := strings.TrimSpace(item.GetName()); name != "" {
		out = append(out, name)
	}
	return out
}

func (s *Server) collectKubeportRelatedNamespaces(ctx context.Context, sc *scoped) map[string]bool {
	related := map[string]bool{}
	if sc == nil || sc.dyn == nil {
		return related
	}
	all := s.kinds.All()
	var targets []*kinds.Kind
	for i := range all {
		k := &all[i]
		if !strings.HasSuffix(k.Group, ".scclabs.dev") {
			continue
		}
		if k.Namespaced || (k.Group == "workspace.scclabs.dev" && k.Kind == "Workspace") {
			targets = append(targets, k)
		}
	}
	if len(targets) == 0 {
		return related
	}

	qCtx, cancel := context.WithTimeout(ctx, namespaceFilterQueryTimeout)
	defer cancel()

	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, namespaceFilterMaxConcurrency)

	for _, k := range targets {
		wg.Add(1)
		go func(kind *kinds.Kind) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-qCtx.Done():
				return
			}
			list, err := sc.dyn.Resource(kinds.GVR(kind)).List(qCtx, metav1.ListOptions{Limit: 500})
			if err != nil || list == nil || len(list.Items) == 0 {
				return
			}
			mu.Lock()
			defer mu.Unlock()
			if kind.Group == "workspace.scclabs.dev" && kind.Kind == "Workspace" {
				for i := range list.Items {
					for _, ns := range workspaceNamespaces(&list.Items[i]) {
						related[ns] = true
					}
				}
				return
			}
			for i := range list.Items {
				if ns := strings.TrimSpace(list.Items[i].GetNamespace()); ns != "" {
					related[ns] = true
				}
			}
		}(k)
	}
	wg.Wait()
	return related
}

func (s *Server) filterKubeportNamespaces(ctx context.Context, p *identity.Principal, sc *scoped, items []unstructured.Unstructured) []unstructured.Unstructured {
	permitted := make([]unstructured.Unstructured, 0, len(items))
	for i := range items {
		if p.AllowsNamespace(items[i].GetName()) {
			permitted = append(permitted, items[i])
		}
	}
	if allowed := p.AllowedNamespaces(); len(allowed) > 0 && !slices.Contains(allowed, "*") {
		return permitted
	}

	related := s.collectKubeportRelatedNamespaces(ctx, sc)
	filtered := make([]unstructured.Unstructured, 0, len(permitted))
	hasNonControlPlane := false
	for i := range permitted {
		name := permitted[i].GetName()
		if isKubeportNamespaceMeta(&permitted[i]) || related[name] {
			filtered = append(filtered, permitted[i])
			if !isKubeportControlPlaneNamespace(name) {
				hasNonControlPlane = true
			}
		}
	}
	if !hasNonControlPlane {
		for i := range permitted {
			if permitted[i].GetName() == "default" {
				filtered = append(filtered, permitted[i])
				break
			}
		}
	}
	return filtered
}
