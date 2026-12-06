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

package handlers

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// InstanceTypes handles /v1/instancetypes[/{name}] and /v1/namespaces/{ns}/instancetypes[/{name}].
func (h *Handler) InstanceTypes(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		h.writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}

	var ns string
	if strings.Contains(r.URL.Path, "/namespaces/") || strings.Contains(r.URL.Path, "/workspaces/") {
		var ok bool
		ns, ok = h.requireNamespace(w, r, p)
		if !ok {
			return
		}
	} else if !p.IsClusterAdmin() {
		h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" must query instance types within a permitted namespace", "use /v1/namespaces/{namespace}/instancetypes"))
		return
	}
	if !h.requireFeature(w, r, "instanceTypes") {
		return
	}

	name := strings.Trim(chi.URLParam(r, "name"), "/")
	itGVR := h.deps.Cache.ResolveGVR("workspace.scclabs.dev", "instancetypes", cache.GVRInstanceTypes)
	poolGVR := h.deps.Cache.ResolveGVR("workspace.scclabs.dev", "resourcepools", cache.GVRResourcePools)
	wsGVR := h.deps.Cache.ResolveGVR("workspace.scclabs.dev", "workspaces", cache.GVRWorkspaces)

	rawTypes, err := h.deps.Cache.List(r.Context(), itGVR, "")
	if err != nil {
		h.writeErr(w, err)
		return
	}
	rawPools, _ := h.deps.Cache.List(r.Context(), poolGVR, "")
	rawWS, _ := h.deps.Cache.List(r.Context(), wsGVR, "")
	nodes, _ := h.deps.Cache.List(r.Context(), cache.GVRNodes, "")
	pods, _ := h.deps.Cache.List(r.Context(), cache.GVRPods, "")

	parsedTypes := make([]compiler.ParsedInstanceType, 0, len(rawTypes))
	for i := range rawTypes {
		if pt, err := compiler.ParseInstanceType(&rawTypes[i]); err == nil {
			parsedTypes = append(parsedTypes, pt)
		}
	}
	parsedPools := make([]compiler.ParsedResourcePool, 0, len(rawPools))
	for i := range rawPools {
		parsedPools = append(parsedPools, compiler.ParseResourcePool(&rawPools[i]))
	}

	restricted := false
	if ns != "" {
		parsedPools, parsedTypes, restricted = compiler.ScopeToNamespace(ns, rawWS, parsedPools, parsedTypes)
	}

	if name != "" {
		for i := range parsedTypes {
			if parsedTypes[i].Name == name {
				h.writeJSON(w, http.StatusOK, compiler.ProjectInstanceTypeViewScoped(&parsedTypes[i], parsedPools, restricted, nodes, pods))
				return
			}
		}
		h.writeErr(w, api.NotFound("InstanceType "+name+" not found", "list available flavors with GET /v1/instancetypes"))
		return
	}

	nodeCaps := compiler.BuildNodeCapacities(nodes, pods)
	items := make([]domainv1.InstanceTypeView, 0, len(parsedTypes))
	for i := range parsedTypes {
		items = append(items, compiler.ProjectInstanceTypeViewWithCapacities(&parsedTypes[i], parsedPools, restricted, nodeCaps))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}
