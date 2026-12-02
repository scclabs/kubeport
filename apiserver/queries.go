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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/identity"
)

// domainCountGVRs lists every composed domain collection surfaced by the
// overview endpoints. Counting reads the shared informer cache only.
var domainCountGVRs = []struct {
	key string
	gvr schema.GroupVersionResource
}{
	{"devboxes", cache.GVRDevBoxes},
	{"imagebuilds", cache.GVRImageBuilds},
	{"models", cache.GVRModelArtifacts},
	{"traintasks", cache.GVRTrainTasks},
	{"traintaskgroups", cache.GVRTrainTaskGroups},
	{"benchmarks", cache.GVRBenchmarkSuites},
	{"inferenceservices", cache.GVRInferenceSvcs},
}

// visibleTo drops cached objects living in namespaces p's exclusions hide.
// Namespace-scoped reads (ns != "") were already authorized and pass through.
func visibleTo(p *identity.Principal, ns string, items []unstructured.Unstructured) []unstructured.Unstructured {
	if ns != "" || !p.HasExclusions() {
		return items
	}
	out := items[:0:0]
	for i := range items {
		if !p.ExcludesNamespace(items[i].GetNamespace()) {
			out = append(out, items[i])
		}
	}
	return out
}

func (s *Server) domainCounts(ctx context.Context, p *identity.Principal, ns string) map[string]int {
	counts := make(map[string]int, len(domainCountGVRs))
	for _, entry := range domainCountGVRs {
		items, err := s.cache.List(ctx, entry.gvr, ns)
		if err != nil {
			continue
		}
		counts[entry.key] = len(visibleTo(p, ns, items))
	}
	return counts
}

func (s *Server) volumeCount(ctx context.Context, p *identity.Principal, ns string) int {
	pvcs, err := s.cache.List(ctx, cache.GVRPVCs, ns)
	if err != nil {
		return 0
	}
	pvcs = visibleTo(p, ns, pvcs)
	active := 0
	for i := range pvcs {
		if !compiler.IsTrashedPVC(&pvcs[i]) && !compiler.IsInternalOrSystemPVC(&pvcs[i]) {
			active++
		}
	}
	return active
}

func (s *Server) countNamespaces(ctx context.Context, p *identity.Principal) int {
	items, err := s.cache.List(ctx, cache.GVRNamespaces, "")
	if err != nil {
		return 0
	}
	n := 0
	for i := range items {
		if !p.ExcludesNamespace(items[i].GetName()) {
			n++
		}
	}
	return n
}

// workspaceSummary returns the read-only spec/status of the Workspace that
// owns ns, so a namespace-scoped caller can see its own quota, pools, and
// queues without being granted the cluster-scoped workspaces resource.
// It returns nil when the workspace operator is absent or nothing owns ns.
func (s *Server) workspaceSummary(ctx context.Context, ns string) map[string]any {
	if ns == "" || s.cache == nil || !s.cache.HasKind("workspace.scclabs.dev", "workspaces") {
		return nil
	}
	gvr := s.cache.ResolveGVR("workspace.scclabs.dev", "workspaces", cache.GVRWorkspaces)
	items, err := s.cache.List(ctx, gvr, "")
	if err != nil {
		return nil
	}
	ws := compiler.WorkspaceForNamespace(ns, items)
	if ws == nil {
		return nil
	}
	out := map[string]any{"name": ws.GetName()}
	if spec, ok := ws.Object["spec"]; ok {
		out["spec"] = spec
	}
	if status, ok := ws.Object["status"]; ok {
		out["status"] = status
	}
	return out
}

func (s *Server) podCounts(ctx context.Context, p *identity.Principal, ns string) map[string]int {
	if ns == "" && !p.IsClusterAdmin() {
		return nil
	}
	pods, err := s.cache.List(ctx, cache.GVRPods, ns)
	if err != nil {
		return nil
	}
	pods = visibleTo(p, ns, pods)
	running := 0
	for i := range pods {
		if pods[i].GetDeletionTimestamp() != nil {
			continue
		}
		phase, _ := unstructuredNestedString(pods[i].Object, "status", "phase")
		if phase == "Running" {
			running++
		}
	}
	return map[string]int{"running": running, "total": len(pods)}
}

// unstructuredNestedString is a tiny local reader so the overview helpers keep
// zero dependency on client-go typed structs.
func unstructuredNestedString(obj map[string]any, fields ...string) (value string, found bool) {
	cur := any(obj)
	for _, field := range fields {
		m, ok := cur.(map[string]any)
		if !ok {
			return "", false
		}
		cur, ok = m[field]
		if !ok {
			return "", false
		}
	}
	s, ok := cur.(string)
	return s, ok
}
