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
	key           string
	gvr           schema.GroupVersionResource
	clusterScoped bool
}{
	{"devboxes", cache.GVRDevBoxes, false},
	{"imagebuilds", cache.GVRImageBuilds, false},
	{"models", cache.GVRClusterModels, true},
	{"traintasks", cache.GVRTrainTasks, false},
	{"traintaskgroups", cache.GVRTrainTaskGroups, false},
	{"benchmarks", cache.GVRBenchmarkSuites, false},
	{"inferenceservices", cache.GVRInferenceSvcs, false},
}

func (s *Server) domainCounts(ctx context.Context, ns string) map[string]int {
	counts := make(map[string]int, len(domainCountGVRs))
	for _, entry := range domainCountGVRs {
		scopeNS := ns
		if entry.clusterScoped {
			scopeNS = ""
		}
		n, err := s.cache.Count(ctx, entry.gvr, scopeNS)
		if err != nil {
			continue
		}
		counts[entry.key] = n
	}
	return counts
}

func (s *Server) volumeCount(ctx context.Context, ns string) int {
	n, err := s.cache.CountMatching(ctx, cache.GVRPVCs, ns, func(u *unstructured.Unstructured) bool {
		return !compiler.IsTrashedPVC(u) && !compiler.IsInternalOrSystemPVC(u)
	})
	if err != nil {
		return 0
	}
	return n
}

func (s *Server) countNamespaces(ctx context.Context) int {
	n, err := s.cache.Count(ctx, cache.GVRNamespaces, "")
	if err != nil {
		return 0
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
	var explicit, byName *unstructured.Unstructured
	_ = s.cache.ForEach(ctx, gvr, "", func(u *unstructured.Unstructured) bool {
		statusNS := unstructuredNestedString(u.Object, "status", "namespace")
		specNS := unstructuredNestedString(u.Object, "spec", "namespace")
		switch {
		case statusNS == ns || specNS == ns:
			explicit = u.DeepCopy()
			return false
		case statusNS == "" && specNS == "" && u.GetName() == ns && byName == nil:
			byName = u.DeepCopy()
		}
		return true
	})
	matched := explicit
	if matched == nil {
		matched = byName
	}
	if matched == nil {
		return nil
	}
	out := map[string]any{"name": matched.GetName()}
	if spec, ok := matched.Object["spec"]; ok {
		out["spec"] = spec
	}
	if status, ok := matched.Object["status"]; ok {
		out["status"] = status
	}
	return out
}

func (s *Server) podCounts(ctx context.Context, p *identity.Principal, ns string) map[string]int {
	if ns == "" && !p.IsClusterAdmin() {
		return nil
	}
	total, running := 0, 0
	err := s.cache.ForEach(ctx, cache.GVRPods, ns, func(u *unstructured.Unstructured) bool {
		total++
		if u.GetDeletionTimestamp() != nil {
			return true
		}
		phase := unstructuredNestedString(u.Object, "status", "phase")
		if phase == "Running" {
			running++
		}
		return true
	})
	if err != nil {
		return nil
	}
	return map[string]int{"running": running, "total": total}
}

// unstructuredNestedString is a tiny local reader so the overview helpers keep
// zero dependency on client-go typed structs.
func unstructuredNestedString(obj map[string]any, fields ...string) string {
	cur := any(obj)
	for _, field := range fields {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[field]
		if !ok {
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}
