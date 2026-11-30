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
	"context"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/raw"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// VolumesCollection handles /v1/namespaces/{namespace}/volumes[/{name}[:action]]
// and /v1/namespaces/{namespace}/volumes:file-session.
func (h *Handler) VolumesCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}

	if strings.HasSuffix(r.URL.Path, "/volumes:file-session") {
		if r.Method != http.MethodPost {
			h.writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		h.volumeFileSession(w, r, p, ns)
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		h.listVolumes(w, r, ns)
	case r.Method == http.MethodPost && name == "":
		h.createVolume(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		h.getVolume(w, r, ns, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteVolume(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "restore":
		h.restoreVolume(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "expand":
		h.expandVolume(w, r, p, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) listVolumes(w http.ResponseWriter, r *http.Request, ns string) {
	stateFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("state")))
	if stateFilter == "" {
		stateFilter = "active"
	}
	pvcs, err := h.deps.Cache.ListFresh(r.Context(), cache.GVRPVCs, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	devboxes, traintasks, infersvcs, pods := h.loadConsumerLists(r.Context(), ns)

	items := make([]domainv1.VolumeView, 0, len(pvcs))
	for i := range pvcs {
		pvc := &pvcs[i]
		if compiler.IsInternalOrSystemPVC(pvc) {
			continue
		}
		trashed := compiler.IsTrashedPVC(pvc)
		switch stateFilter {
		case "active":
			if trashed {
				continue
			}
		case "trashed":
			if !trashed {
				continue
			}
		case "all":
		default:
			h.writeErr(w, api.BadRequest("invalid state filter "+stateFilter, "use active, trashed, or all"))
			return
		}
		consumers := compiler.FindVolumeConsumers(pvc.GetName(), devboxes, traintasks, infersvcs, pods)
		items = append(items, compiler.ProjectVolumeView(pvc, consumers))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "state": stateFilter})
}

func (h *Handler) getVolume(w http.ResponseWriter, r *http.Request, ns, name string) {
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	devboxes, traintasks, infersvcs, pods := h.loadConsumerLists(r.Context(), ns)
	consumers := compiler.FindVolumeConsumers(name, devboxes, traintasks, infersvcs, pods)
	h.writeJSON(w, http.StatusOK, compiler.ProjectVolumeView(pvc, consumers))
}

func (h *Handler) createVolume(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	if h.deps.SyncDiscovery != nil {
		h.deps.SyncDiscovery(r.Context(), false)
	}
	var req domainv1.VolumeCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	caps := h.deps.Cache.Capabilities(r.Context())
	obj, err := compiler.CompileVolumePVC(ns, &req, &caps.Defaults, raw.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	created, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRPVCs, ns, obj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if !replayed && h.deps.Reconciler != nil && caps.Features["fileSession"] {
		if req.ExposeInFileServer == nil || *req.ExposeInFileServer {
			if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, true); fsErr != nil && h.deps.Log != nil {
				h.deps.Log.Warn("volumes: FileServer projection sync deferred to reconciler", "namespace", ns, "err", fsErr)
			}
		}
	}
	h.writeCreatedOrReplay(w, replayed, compiler.ProjectVolumeView(created, nil))
}

func (h *Handler) deleteVolume(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			h.writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
			return
		}
		h.writeErr(w, err)
		return
	}
	devboxes, traintasks, infersvcs, pods := h.loadConsumerLists(r.Context(), ns)
	if consumers := compiler.FindVolumeConsumers(name, devboxes, traintasks, infersvcs, pods); len(consumers) > 0 {
		h.writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    api.CodeVolumeInUse,
			Message: "volume " + name + " is currently mounted by active workloads: " + strings.Join(consumers, ", "),
			Hint:    "stop or delete " + strings.Join(consumers, ", ") + " before deleting this volume",
		})
		return
	}

	caps := h.deps.Cache.Capabilities(r.Context())
	purge := strings.EqualFold(r.URL.Query().Get("purge"), "true") || r.URL.Query().Get("purge") == "1"
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}

	if !purge && caps.Features["volumeTrash"] {
		retention := h.resolveTrashRetention(r.Context(), ns, caps.Defaults.TrashRetention)
		patch := compiler.CompileVolumeTrashPatch(time.Now(), retention)
		patched, pErr := exec.MergePatch(r.Context(), cache.GVRPVCs, ns, name, patch)
		if pErr != nil {
			h.writeErr(w, pErr)
			return
		}
		if h.deps.Reconciler != nil && caps.Features["fileSession"] {
			if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, false); fsErr != nil && h.deps.Log != nil {
				h.deps.Log.Warn("volumes: FileServer unmount deferred to reconciler", "namespace", ns, "err", fsErr)
			}
		}
		view := compiler.ProjectVolumeView(patched, nil)
		h.writeJSON(w, http.StatusOK, map[string]any{
			"deleted": true,
			"trashed": true,
			"volume":  view,
		})
		return
	}

	// Physical delete: mark ignored and unmount FileServer first so pod lock clears cleanly.
	if caps.Features["fileSession"] && pvc.GetLabels()[wellknown.LabelFileServerIgnore] != "true" {
		_, _ = exec.MergePatch(r.Context(), cache.GVRPVCs, ns, name, map[string]any{
			"metadata": map[string]any{
				"labels": map[string]any{wellknown.LabelFileServerIgnore: "true"},
			},
		})
		if h.deps.Reconciler != nil {
			_ = h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, false)
		}
	}
	deleted, err := exec.DeleteIfExists(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "purged": true, "name": name, "namespace": ns})
}

func (h *Handler) restoreVolume(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if !compiler.IsTrashedPVC(pvc) {
		h.writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    "VOLUME_NOT_TRASHED",
			Message: "volume " + name + " is not in the trash",
		})
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	patched, err := exec.MergePatch(r.Context(), cache.GVRPVCs, ns, name, compiler.CompileVolumeRestorePatch(pvc))
	if err != nil {
		h.writeErr(w, err)
		return
	}
	caps := h.deps.Cache.Capabilities(r.Context())
	if h.deps.Reconciler != nil && caps.Features["fileSession"] {
		if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, true); fsErr != nil && h.deps.Log != nil {
			h.deps.Log.Warn("volumes: FileServer remount deferred to reconciler", "namespace", ns, "err", fsErr)
		}
	}
	h.writeJSON(w, http.StatusOK, compiler.ProjectVolumeView(patched, nil))
}

func (h *Handler) expandVolume(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.VolumeExpandRequest
	if _, _, err := h.readJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if phase, _, _ := unstructured.NestedString(pvc.Object, "status", "phase"); phase != "Bound" {
		h.writeErr(w, &api.Error{
			Status:    http.StatusConflict,
			Code:      "VOLUME_NOT_BOUND",
			Message:   "volume " + name + " cannot be expanded while phase is " + phase,
			Hint:      "retry once the PersistentVolumeClaim reaches phase Bound",
			Retryable: true,
		})
		return
	}
	patch, err := compiler.CompileVolumeExpandPatch(pvc, req.Size)
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	patched, err := exec.MergePatch(r.Context(), cache.GVRPVCs, ns, name, patch)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, compiler.ProjectVolumeView(patched, nil))
}

func (h *Handler) volumeFileSession(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	if !h.requireFeature(w, r, "fileSession") {
		return
	}
	var req domainv1.FileSessionRequest
	if err := h.readOptionalJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	if req.Scope == "" {
		req.Scope = "files:rw"
	}
	if req.TTLSeconds <= 0 {
		req.TTLSeconds = 900
	}

	if h.deps.Reconciler != nil {
		if err := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, true); err != nil {
			h.writeErr(w, err)
			return
		}
	}
	// Send activity heartbeat so an idle FileServer wakes immediately.
	fsObj, err := h.systemSSA().MergePatch(r.Context(), cache.GVRFileServers, ns, wellknown.ManagedFileServerName, map[string]any{
		"metadata": map[string]any{
			"annotations": map[string]any{
				wellknown.AnnotationFileServerLastAct: time.Now().UTC().Format(time.RFC3339),
			},
		},
	})
	if err != nil {
		h.writeErr(w, err)
		return
	}

	tokResp, err := h.deps.STS.Issue(&sts.TokenRequest{
		Subject:   p.QualifiedUser(),
		Audience:  "fileserver",
		Namespace: ns,
		Workspace: ns,
		Cluster:   h.deps.ClusterName,
		Scope:     req.Scope,
		TTL:       time.Duration(req.TTLSeconds) * time.Second,
	})
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}

	fsURL, _, _ := unstructured.NestedString(fsObj.Object, "status", "url")
	authMode, _, _ := unstructured.NestedString(fsObj.Object, "spec", "authMode")
	phase, _, _ := unstructured.NestedString(fsObj.Object, "status", "phase")

	var mounts []domainv1.FileSessionMount
	if rawMounts, ok, _ := unstructured.NestedSlice(fsObj.Object, "spec", "volumeMounts"); ok {
		for _, rm := range rawMounts {
			mm, ok := rm.(map[string]any)
			if !ok {
				continue
			}
			mName, _ := mm["name"].(string)
			claimName, _ := mm["claimName"].(string)
			ro, _ := mm["readOnly"].(bool)
			mounts = append(mounts, domainv1.FileSessionMount{
				Name:     mName,
				Claim:    claimName,
				Path:     "/" + mName,
				ReadOnly: ro,
			})
		}
	}

	h.writeJSON(w, http.StatusOK, domainv1.FileSessionResponse{
		Namespace:       ns,
		URL:             fsURL,
		AuthMode:        authMode,
		FileServerPhase: phase,
		AccessToken:     tokResp.AccessToken,
		TokenType:       tokResp.TokenType,
		ExpiresAt:       tokResp.ExpiresAt.UTC().Format(time.RFC3339),
		Mounts:          mounts,
	})
}

func (h *Handler) resolveTrashRetention(ctx context.Context, ns, fallback string) string {
	if h.deps.Cache.HasKind("workspace.scclabs.dev", "workspaces") {
		if workspaces, err := h.deps.Cache.List(ctx, cache.GVRWorkspaces, ""); err == nil {
			for i := range workspaces {
				ws := &workspaces[i]
				sNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace")
				spNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace")
				if sNS == ns || spNS == ns || ws.GetName() == ns {
					if tr, _, _ := unstructured.NestedString(ws.Object, "spec", "trashRetention"); tr != "" {
						return tr
					}
				}
			}
		}
	}
	if fallback != "" {
		return fallback
	}
	return "24h"
}

func (h *Handler) loadConsumerLists(ctx context.Context, ns string) (devboxes, traintasks, infersvcs, pods []unstructured.Unstructured) {
	if h.deps.Cache.HasKind("devbox.scclabs.dev", "devboxes") {
		devboxes, _ = h.deps.Cache.List(ctx, cache.GVRDevBoxes, ns)
	}
	if h.deps.Cache.HasKind("trainjob.scclabs.dev", "traintasks") {
		traintasks, _ = h.deps.Cache.List(ctx, cache.GVRTrainTasks, ns)
	}
	if h.deps.Cache.HasKind("infer.scclabs.dev", "inferenceservices") {
		infersvcs, _ = h.deps.Cache.List(ctx, cache.GVRInferenceSvcs, ns)
	}
	pods, _ = h.deps.Cache.List(ctx, cache.GVRPods, ns)
	return devboxes, traintasks, infersvcs, pods
}
