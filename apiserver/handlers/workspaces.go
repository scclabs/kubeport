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
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/raw"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// Workspaces handles /v1/workspaces[/{name}].
func (h *Handler) Workspaces(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "workspaces") {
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
			view := projectWorkspaceView(ws)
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
			v := projectWorkspaceView(&items[i])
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
		if err := raw.ValidateExternalLabels(req.ExternalLabels); err != nil {
			h.writeErr(w, err)
			return
		}
		obj := buildWorkspaceObject(&req, raw.SanitizeIdentity(p.QualifiedUser()))
		exec := h.systemSSA()
		created, replayed, err := exec.CreateOrReplay(r.Context(), gvr, "", obj, wellknown.FieldManagerCore, idemKey, reqHash)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		view := projectWorkspaceView(created)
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

func buildWorkspaceObject(req *domainv1.WorkspaceCreateRequest, actor string) *unstructured.Unstructured {
	spec := map[string]any{}
	if req.DisplayName != "" {
		spec["displayName"] = req.DisplayName
	}
	if req.Namespace != "" {
		spec["namespace"] = req.Namespace
	}
	if len(req.ResourcePools) > 0 {
		pools := make([]any, 0, len(req.ResourcePools))
		for _, rp := range req.ResourcePools {
			pools = append(pools, rp)
		}
		spec["resourcePools"] = pools
	}
	if len(req.StoragePools) > 0 {
		sp := make([]any, 0, len(req.StoragePools))
		for _, p := range req.StoragePools {
			sp = append(sp, p)
		}
		spec["storagePools"] = sp
	}
	if req.SharedVolume != nil {
		sv := map[string]any{"enabled": req.SharedVolume.Enabled}
		if req.SharedVolume.Size != "" {
			sv["size"] = req.SharedVolume.Size
		}
		if req.SharedVolume.StorageClassName != "" {
			sv["storageClassName"] = req.SharedVolume.StorageClassName
		}
		spec["sharedVolume"] = sv
	}
	if req.TrashRetention != "" {
		spec["trashRetention"] = req.TrashRetention
	}
	if req.DeletionPolicy != "" {
		spec["deletionPolicy"] = req.DeletionPolicy
	}
	if req.MaxPods != nil || req.MaxStorageGiB != nil {
		q := map[string]any{}
		if req.MaxPods != nil {
			q["maxPods"] = int64(*req.MaxPods)
		}
		if req.MaxStorageGiB != nil {
			q["maxStorageGiB"] = int64(*req.MaxStorageGiB)
		}
		spec["quota"] = q
	}

	ann := map[string]string{}
	if actor != "" {
		ann[wellknown.AnnotationCreatedBy] = actor
	}
	ann = wellknown.ApplyExternalLabels(ann, req.ExternalLabels)
	annAny := map[string]any{}
	for k, v := range ann {
		annAny[k] = v
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata": map[string]any{
				"name":        req.Name,
				"labels":      map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue},
				"annotations": annAny,
			},
			"spec": spec,
		},
	}
}

func projectWorkspaceView(u *unstructured.Unstructured) domainv1.WorkspaceView {
	if u == nil {
		return domainv1.WorkspaceView{}
	}
	ns, _, _ := unstructured.NestedString(u.Object, "status", "namespace")
	if ns == "" {
		ns, _, _ = unstructured.NestedString(u.Object, "spec", "namespace")
	}
	disp, _, _ := unstructured.NestedString(u.Object, "spec", "displayName")
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	cq, _, _ := unstructured.NestedString(u.Object, "status", "clusterQueue")
	lq, _, _ := unstructured.NestedString(u.Object, "status", "localQueue")
	sv, _, _ := unstructured.NestedString(u.Object, "status", "sharedVolume")
	rps, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "resourcePools")

	var alloc map[string]int64
	if rawAlloc, ok, _ := unstructured.NestedMap(u.Object, "status", "allocatedGPUs"); ok && len(rawAlloc) > 0 {
		alloc = map[string]int64{}
		for k, v := range rawAlloc {
			if n, ok := toInt64(v); ok {
				alloc[k] = n
			}
		}
	}
	var conds []domainv1.ConditionView
	if rawConds, ok, _ := unstructured.NestedSlice(u.Object, "status", "conditions"); ok {
		for _, rc := range rawConds {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			conds = append(conds, domainv1.ConditionView{
				Type:    fmt.Sprint(cm["type"]),
				Status:  fmt.Sprint(cm["status"]),
				Reason:  fmt.Sprint(cm["reason"]),
				Message: fmt.Sprint(cm["message"]),
			})
		}
	}

	var createdAt string
	if ts := u.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}

	return domainv1.WorkspaceView{
		Name:           u.GetName(),
		Namespace:      ns,
		DisplayName:    disp,
		Phase:          phase,
		ClusterQueue:   cq,
		LocalQueue:     lq,
		SharedVolume:   sv,
		ResourcePools:  rps,
		AllocatedGPUs:  alloc,
		Conditions:     conds,
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(u.GetAnnotations()),
	}
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
