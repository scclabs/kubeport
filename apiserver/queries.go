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

	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/contracts"
	"github.com/scclabs/kubeport/pkg/identity"
)

type overviewCountTarget struct {
	key string
	gvr schema.GroupVersionResource
}

var overviewCountTargets = func() []overviewCountTarget {
	var out []overviewCountTarget
	policies := contracts.Resources()
	for i := range policies {
		p := &policies[i]
		if !p.CountInOverview || p.OverviewKey == "" {
			continue
		}
		out = append(out, overviewCountTarget{
			key: p.OverviewKey,
			gvr: schema.GroupVersionResource{Group: p.Group, Version: p.Version, Resource: p.Resource},
		})
	}
	return out
}()

func (s *Server) domainCounts(ctx context.Context, ns string) map[string]int {
	counts := make(map[string]int, len(overviewCountTargets))
	for _, entry := range overviewCountTargets {
		gvr := s.cache.ResolveGVR(entry.gvr.Group, entry.gvr.Resource, entry.gvr)
		n, err := s.cache.Count(ctx, gvr, ns)
		if err != nil {
			continue
		}
		counts[entry.key] = n
	}
	return counts
}

func (s *Server) volumeCount(ctx context.Context, ns string) int {
	n, err := s.cache.ActiveVolumeCount(ctx, ns)
	if err != nil {
		return 0
	}
	return n
}

func (s *Server) countNamespaces(ctx context.Context) int {
	n, err := s.cache.Count(ctx, s.cache.ResolveGVR("", "namespaces", schema.GroupVersionResource{Version: "v1", Resource: "namespaces"}), "")
	if err != nil {
		return 0
	}
	return n
}

func (s *Server) workspaceSummary(ctx context.Context, ns string) map[string]any {
	if s.cache == nil {
		return nil
	}
	return s.cache.WorkspaceSummary(ctx, ns, true)
}

func (s *Server) workspaceSummaryForCaller(ctx context.Context, ns string, p *identity.Principal) map[string]any {
	if s.cache == nil {
		return nil
	}
	return s.cache.WorkspaceSummary(ctx, ns, p != nil && p.IsClusterAdmin())
}

func (s *Server) podCounts(ctx context.Context, p *identity.Principal, ns string) map[string]int {
	if ns == "" && (p == nil || !p.IsClusterAdmin()) {
		return nil
	}
	running, total, err := s.cache.PodCounts(ctx, ns)
	if err != nil {
		return nil
	}
	return map[string]int{"running": running, "total": total}
}
