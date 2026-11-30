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
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// Workspaces handles /v1/workspaces[/{name}].
func (h *Handler) Workspaces(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if h.deps.SyncDiscovery != nil {
		h.deps.SyncDiscovery(r.Context(), false)
	}
	if !h.deps.Cache.FeatureEnabled(r.Context(), "workspaces") {
		h.workspacesNative(w, r, p)
		return
	}
	name := strings.Trim(chi.URLParam(r, "name"), "/")
	gvr := h.deps.Cache.ResolveGVR("workspace.scclabs.dev", "workspaces", cache.GVRWorkspaces)

	switch r.Method {
	case http.MethodGet:
		if name != "" {
			ws, err := h.deps.Cache.Get(r.Context(), gvr, "", name)
			if err != nil {
				h.writeErr(w, err)
				return
			}
			view := compiler.ProjectWorkspaceView(ws)
			targetNS := view.Namespace
			if targetNS == "" {
				targetNS = view.Name
			}
			if !p.AllowsNamespace(targetNS) && !p.IsClusterAdmin() {
				h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in workspace "+name, ""))
				return
			}
			h.writeJSON(w, http.StatusOK, view)
			return
		}
		items, err := h.deps.Cache.List(r.Context(), gvr, "")
		if err != nil {
			h.writeErr(w, err)
			return
		}
		views := make([]domainv1.WorkspaceView, 0, len(items))
		for i := range items {
			v := compiler.ProjectWorkspaceView(&items[i])
			targetNS := v.Namespace
			if targetNS == "" {
				targetNS = v.Name
			}
			if p.IsClusterAdmin() || p.AllowsNamespace(targetNS) {
				views = append(views, v)
			}
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"kind": "Workspace", "items": views, "total": len(views)})

	case http.MethodPost:
		if !p.IsClusterAdmin() {
			h.writeErr(w, api.Forbidden("only cluster-admin callers can create or update Workspaces", ""))
			return
		}
		var req domainv1.WorkspaceCreateRequest
		idemKey, reqHash, err := h.readJSONBody(r, &req)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		if strings.TrimSpace(req.Name) == "" {
			h.writeErr(w, api.BadRequest("workspace name is required", ""))
			return
		}
		if err := api.ValidateExternalLabels(req.ExternalLabels); err != nil {
			h.writeErr(w, err)
			return
		}
		obj := compiler.BuildWorkspaceObject(&req, api.SanitizeIdentity(p.QualifiedUser()))
		exec := h.systemSSA()
		created, replayed, err := exec.CreateOrReplay(r.Context(), gvr, "", obj, wellknown.FieldManagerCore, idemKey, reqHash)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		view := compiler.ProjectWorkspaceView(created)
		targetNS := view.Namespace
		if targetNS == "" {
			targetNS = req.Namespace
		}
		if targetNS == "" {
			targetNS = req.Name
		}
		if h.deps.Reconciler != nil && targetNS != "" {
			if _, nsErr := h.deps.Cache.GetFresh(r.Context(), cache.GVRNamespaces, "", targetNS); nsErr == nil {
				if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), targetNS, true); fsErr != nil && h.deps.Log != nil {
					h.deps.Log.Warn("workspaces: bootstrap FileServer failed", "namespace", targetNS, "err", fsErr)
				}
			}
		}
		h.writeCreatedOrReplay(w, replayed, view)

	case http.MethodDelete:
		if !p.IsClusterAdmin() {
			h.writeErr(w, api.Forbidden("only cluster-admin callers can delete Workspaces", ""))
			return
		}
		if name == "" {
			h.writeErr(w, api.BadRequest("workspace name is required", ""))
			return
		}
		deleted, err := h.systemSSA().DeleteIfExists(r.Context(), gvr, "", name)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "kind": "Workspace", "name": name})

	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// nativeResourceQuotaGVR is the core ResourceQuota kind used when the workspace
// operator is disabled and the gateway degrades to native Namespace management.
var nativeResourceQuotaGVR = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "resourcequotas"}

// workspacesNative is the capability-degraded Workspace API. Without the
// workspace operator there is no Workspace CR, so the gateway manages native
// Namespaces (plus an optional ResourceQuota) under the same domain contract.
func (h *Handler) workspacesNative(w http.ResponseWriter, r *http.Request, p *identity.Principal) {
	name := strings.Trim(chi.URLParam(r, "name"), "/")

	switch r.Method {
	case http.MethodGet:
		if name != "" {
			nsObj, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRNamespaces, "", name)
			if err != nil {
				h.writeErr(w, err)
				return
			}
			if !p.IsClusterAdmin() && !p.AllowsNamespace(name) {
				h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in workspace "+name, ""))
				return
			}
			h.writeJSON(w, http.StatusOK, compiler.ProjectNativeWorkspaceView(nsObj))
			return
		}
		items, err := h.deps.Cache.List(r.Context(), cache.GVRNamespaces, "")
		if err != nil {
			h.writeErr(w, err)
			return
		}
		views := make([]domainv1.WorkspaceView, 0, len(items))
		for i := range items {
			view := compiler.ProjectNativeWorkspaceView(&items[i])
			if !p.IsClusterAdmin() && !p.AllowsNamespace(view.Name) {
				continue
			}
			views = append(views, view)
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"kind": "Workspace", "items": views, "total": len(views)})

	case http.MethodPost:
		if !p.IsClusterAdmin() {
			h.writeErr(w, api.Forbidden("only cluster-admin callers can create or update Workspaces", ""))
			return
		}
		var req domainv1.WorkspaceCreateRequest
		idemKey, reqHash, err := h.readJSONBody(r, &req)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		if strings.TrimSpace(req.Name) == "" {
			h.writeErr(w, api.BadRequest("workspace name is required", ""))
			return
		}
		if err := api.ValidateExternalLabels(req.ExternalLabels); err != nil {
			h.writeErr(w, err)
			return
		}
		targetNS := strings.TrimSpace(req.Namespace)
		if targetNS == "" {
			targetNS = strings.TrimSpace(req.Name)
		}
		nsObj := compiler.BuildNativeNamespaceObject(&req, targetNS, api.SanitizeIdentity(p.QualifiedUser()))
		created, replayed, err := h.systemSSA().CreateOrReplay(r.Context(), cache.GVRNamespaces, "", nsObj, wellknown.FieldManagerCore, idemKey, reqHash)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		if quota := compiler.BuildNativeResourceQuota(&req, targetNS); quota != nil {
			if _, qErr := h.systemSSA().ApplyProjection(r.Context(), nativeResourceQuotaGVR, targetNS, quota); qErr != nil {
				h.writeErr(w, qErr)
				return
			}
		}
		view := compiler.ProjectNativeWorkspaceView(created)
		view.Namespace = targetNS
		h.writeCreatedOrReplay(w, replayed, view)

	case http.MethodDelete:
		if !p.IsClusterAdmin() {
			h.writeErr(w, api.Forbidden("only cluster-admin callers can delete Workspaces", ""))
			return
		}
		if name == "" {
			h.writeErr(w, api.BadRequest("workspace name is required", ""))
			return
		}
		deleted, err := h.systemSSA().DeleteIfExists(r.Context(), cache.GVRNamespaces, "", name)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "kind": "Workspace", "name": name})

	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}
