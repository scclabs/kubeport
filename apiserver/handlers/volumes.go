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
	"errors"
	"math"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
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
	case r.Method == http.MethodPatch && name != "" && action == "":
		h.updateVolume(w, r, p, ns, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteVolume(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "restore":
		h.restoreVolume(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "expand":
		h.expandVolume(w, r, p, ns, name)
	case (r.Method == http.MethodGet || r.Method == http.MethodPost) && name != "" && action == "diagnose":
		h.diagnoseVolume(w, r, ns, name)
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
	modelCaches, modelExports := h.loadReferenceLists(r.Context(), ns)
	classes := h.deps.Cache.StorageClasses(r.Context())

	items := make([]domainv1.VolumeView, 0, len(pvcs))
	summary := domainv1.VolumeSummary{}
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
		references := inactiveReferences(compiler.FindVolumeReferences(
			pvc.GetName(), devboxes, traintasks, infersvcs, pods, modelCaches, modelExports,
		), consumers)
		view := compiler.ProjectVolumeView(pvc, consumers, references)
		compiler.EnrichVolumeViewWithStorageClass(&view, classes)
		if trashed {
			summary.TrashedCount++
			summary.TrashedCapacityGiB += viewCapacityGiB(&view)
		} else {
			summary.ActiveCount++
			summary.ActiveCapacityGiB += viewCapacityGiB(&view)
		}
		items = append(items, view)
	}
	quotaLimit, quotaUsed := h.namespaceQuotaGiB(r.Context(), ns)
	summary.ActiveCapacityGiB = round2(summary.ActiveCapacityGiB)
	summary.TrashedCapacityGiB = round2(summary.TrashedCapacityGiB)
	summary.QuotaLimitGiB = round2(quotaLimit)
	summary.QuotaUsedGiB = round2(quotaUsed)
	if quotaLimit > 0 {
		summary.QuotaRemainingGiB = round2(math.Max(0, quotaLimit-quotaUsed))
	}

	h.writeJSON(w, http.StatusOK, domainv1.VolumeListResponse{
		Items:   items,
		Total:   len(items),
		State:   stateFilter,
		Summary: summary,
	})
}

func (h *Handler) getVolume(w http.ResponseWriter, r *http.Request, ns, name string) {
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if !h.requireUserVolume(w, ns, name, pvc) {
		return
	}
	devboxes, traintasks, infersvcs, pods := h.loadConsumerLists(r.Context(), ns)
	modelCaches, modelExports := h.loadReferenceLists(r.Context(), ns)
	consumers := compiler.FindVolumeConsumers(name, devboxes, traintasks, infersvcs, pods)
	references := inactiveReferences(compiler.FindVolumeReferences(
		name, devboxes, traintasks, infersvcs, pods, modelCaches, modelExports,
	), consumers)
	view := compiler.ProjectVolumeView(pvc, consumers, references)
	compiler.EnrichVolumeViewWithStorageClass(&view, h.deps.Cache.StorageClasses(r.Context()))
	h.writeJSON(w, http.StatusOK, view)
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
	classes := h.deps.Cache.StorageClasses(r.Context())
	if err := compiler.ValidateVolumeRequest(&req, classes); err != nil {
		h.writeStorageErr(w, err)
		return
	}
	obj, err := compiler.CompileVolumePVC(ns, &req, &caps.Defaults, classes, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeStorageErr(w, err)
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
	if !replayed && h.deps.Reconciler != nil && caps.Features["fileSession"] &&
		created.GetLabels()[wellknown.LabelDefaultFileServerExpose] == "true" {
		if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, true); fsErr != nil && h.deps.Log != nil {
			h.deps.Log.Warn("volumes: FileServer projection sync deferred to reconciler", "namespace", ns, "err", fsErr)
		}
	}
	view := compiler.ProjectVolumeView(created, nil, nil)
	compiler.EnrichVolumeViewWithStorageClass(&view, classes)
	h.writeCreatedOrReplay(w, replayed, view)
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
	if !h.requireUserVolume(w, ns, name, pvc) {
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
	modelCaches, modelExports := h.loadReferenceLists(r.Context(), ns)
	references := compiler.FindVolumeReferences(name, devboxes, traintasks, infersvcs, pods, modelCaches, modelExports)
	force := strings.EqualFold(r.URL.Query().Get("force"), "true") || r.URL.Query().Get("force") == "1"
	if len(references) > 0 && !force {
		h.writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    "VOLUME_REFERENCED",
			Message: "volume " + name + " is still referenced by " + strings.Join(references, ", "),
			Hint:    "remove the reference or repeat the request with ?force=true to proceed",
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
		view := compiler.ProjectVolumeView(patched, nil, references)
		compiler.EnrichVolumeViewWithStorageClass(&view, h.deps.Cache.StorageClasses(r.Context()))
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
	if !h.requireUserVolume(w, ns, name, pvc) {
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
	if h.deps.Reconciler != nil && caps.Features["fileSession"] && compiler.IsReadWriteManyPVC(patched) {
		if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, true); fsErr != nil && h.deps.Log != nil {
			h.deps.Log.Warn("volumes: FileServer remount deferred to reconciler", "namespace", ns, "err", fsErr)
		}
	}
	view := compiler.ProjectVolumeView(patched, nil, nil)
	compiler.EnrichVolumeViewWithStorageClass(&view, h.deps.Cache.StorageClasses(r.Context()))
	h.writeJSON(w, http.StatusOK, view)
}

func (h *Handler) updateVolume(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.VolumeUpdateRequest
	if _, _, err := h.readJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	if req.DisplayName == nil && req.Description == nil && req.ExposeInFileServer == nil {
		h.writeErr(w, api.BadRequest("no mutable fields supplied", "set displayName, description, or exposeInFileServer"))
		return
	}
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if !h.requireUserVolume(w, ns, name, pvc) {
		return
	}
	if req.ExposeInFileServer != nil && *req.ExposeInFileServer {
		if compiler.IsTrashedPVC(pvc) {
			h.writeErr(w, &api.Error{
				Status:  http.StatusConflict,
				Code:    "VOLUME_TRASHED",
				Message: "volume " + name + " is in the trash and cannot be mounted",
				Hint:    "restore it first with POST /v1/namespaces/" + ns + "/volumes/" + name + ":restore",
			})
			return
		}
		if !compiler.IsReadWriteManyPVC(pvc) {
			h.writeErr(w, &api.Error{
				Status:  http.StatusConflict,
				Code:    "VOLUME_RWO_NOT_SHAREABLE",
				Message: "volume " + name + " uses a non-shared access mode and cannot be mounted into FileServer/default",
				Hint:    "create a ReadWriteMany volume instead",
			})
			return
		}
	}

	annotations := map[string]any{}
	if req.DisplayName != nil {
		annotations[wellknown.AnnotationDisplayName] = emptyToNil(*req.DisplayName)
	}
	if req.Description != nil {
		annotations[wellknown.AnnotationDescription] = emptyToNil(*req.Description)
	}
	patch := map[string]any{}
	if len(annotations) > 0 {
		patch["metadata"] = map[string]any{"annotations": annotations}
	}
	if req.ExposeInFileServer != nil {
		labels := map[string]any{}
		if *req.ExposeInFileServer {
			labels[wellknown.LabelDefaultFileServerExpose] = "true"
			labels[wellknown.LabelFileServerIgnore] = nil
		} else {
			labels[wellknown.LabelDefaultFileServerExpose] = "false"
			labels[wellknown.LabelFileServerIgnore] = "true"
		}
		meta, _ := patch["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			patch["metadata"] = meta
		}
		meta["labels"] = labels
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
	if req.ExposeInFileServer != nil && h.deps.Reconciler != nil &&
		h.deps.Cache.FeatureEnabled(r.Context(), "fileSession") {
		if fsErr := h.deps.Reconciler.ReconcileManagedFileServer(r.Context(), ns, *req.ExposeInFileServer); fsErr != nil && h.deps.Log != nil {
			h.deps.Log.Warn("volumes: FileServer resync deferred to reconciler", "namespace", ns, "err", fsErr)
		}
	}
	view := compiler.ProjectVolumeView(patched, nil, nil)
	compiler.EnrichVolumeViewWithStorageClass(&view, h.deps.Cache.StorageClasses(r.Context()))
	h.writeJSON(w, http.StatusOK, view)
}

func (h *Handler) expandVolume(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.VolumeExpandRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if !h.requireUserVolume(w, ns, name, pvc) {
		return
	}
	if compiler.IsTrashedPVC(pvc) {
		h.writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    "VOLUME_TRASHED",
			Message: "volume " + name + " is in the trash and cannot be expanded",
			Hint:    "restore it first with POST /v1/namespaces/" + ns + "/volumes/" + name + ":restore",
		})
		return
	}
	if idemKey != "" {
		switch compiler.CheckIdempotency(pvc, idemKey, reqHash) {
		case compiler.IdempotencyReplay:
			view := compiler.ProjectVolumeView(pvc, nil, nil)
			compiler.EnrichVolumeViewWithStorageClass(&view, h.deps.Cache.StorageClasses(r.Context()))
			w.Header().Set("X-Idempotency-Replayed", "true")
			h.writeJSON(w, http.StatusOK, view)
			return
		case compiler.IdempotencyConflict:
			h.writeErr(w, &api.Error{
				Status:  http.StatusConflict,
				Code:    api.CodeIdempotencyConflict,
				Message: "Idempotency-Key was already used with a different request payload",
				Hint:    "generate a fresh Idempotency-Key for a different request",
			})
			return
		}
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
	classes := h.deps.Cache.StorageClasses(r.Context())
	if sc, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName"); sc != "" {
		if class, ok := compiler.FindStorageClass(classes, sc); ok {
			if !class.AllowVolumeExpansion {
				h.writeErr(w, &api.Error{
					Status:  http.StatusConflict,
					Code:    "VOLUME_EXPANSION_DISABLED",
					Message: "StorageClass " + class.Name + " does not allow volume expansion",
					Hint:    "create a new volume with the desired size and copy the data instead",
				})
				return
			}
			if sizeErr := compiler.ValidateVolumeSizeRange(req.Size, &class); sizeErr != nil {
				h.writeStorageErr(w, sizeErr)
				return
			}
		}
	}
	patch, err := compiler.CompileVolumeExpandPatch(pvc, req.Size)
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	if idemKey != "" {
		meta, _ := patch["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			patch["metadata"] = meta
		}
		ann, _ := meta["annotations"].(map[string]any)
		if ann == nil {
			ann = map[string]any{}
			meta["annotations"] = ann
		}
		ann[wellknown.AnnotationIdempotencyKey] = idemKey
		ann[wellknown.AnnotationIdempotencyHash] = reqHash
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
	view := compiler.ProjectVolumeView(patched, nil, nil)
	compiler.EnrichVolumeViewWithStorageClass(&view, classes)
	h.writeJSON(w, http.StatusOK, view)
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

func (h *Handler) diagnoseVolume(w http.ResponseWriter, r *http.Request, ns, name string) {
	pvc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRPVCs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if !h.requireUserVolume(w, ns, name, pvc) {
		return
	}
	phase, _, _ := unstructured.NestedString(pvc.Object, "status", "phase")
	sc, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName")
	conditions := compiler.ProjectConditions(pvc)
	hints := make([]string, 0, 4)

	trashed := compiler.IsTrashedPVC(pvc)
	if trashed {
		hints = append(hints, "volume is in the recycle bin; restore it before mounting or expanding")
	}
	if phase == "Pending" {
		if sc == "" {
			hints = append(hints, "PVC requests the cluster default StorageClass; set storageClass explicitly if no default exists")
		} else if _, ok := compiler.FindStorageClass(h.deps.Cache.StorageClasses(r.Context()), sc); !ok {
			hints = append(hints, "StorageClass "+sc+" no longer exists; recreate the volume with an available class")
		}
		if class, ok := compiler.FindStorageClass(h.deps.Cache.StorageClasses(r.Context()), sc); ok && class.VolumeBindingMode == "WaitForFirstConsumer" {
			hints = append(hints, "PVC uses WaitForFirstConsumer and stays Pending until a pod is scheduled")
		}
	}
	for _, c := range conditions {
		if c.Type == "FileSystemResizePending" || c.Reason == "FileSystemResizePending" {
			hints = append(hints, "file system resize is pending; restart the pods mounting this volume")
		}
	}
	devboxes, traintasks, infersvcs, pods := h.loadConsumerLists(r.Context(), ns)
	if consumers := compiler.FindVolumeConsumers(name, devboxes, traintasks, infersvcs, pods); len(consumers) > 1 &&
		!compiler.IsReadWriteManyPVC(pvc) {
		hints = append(hints, "ReadWriteOnce volume is mounted by multiple workloads: "+strings.Join(consumers, ", "))
	}

	h.writeJSON(w, http.StatusOK, domainv1.DiagnoseResponse{
		Kind:       "Volume",
		Name:       name,
		Namespace:  ns,
		Phase:      phase,
		Conditions: conditions,
		Events:     h.volumeWarningEvents(r.Context(), ns, name),
		Hints:      hints,
	})
}

func (h *Handler) volumeWarningEvents(ctx context.Context, ns, name string) []domainv1.EventDiagnosis {
	events, err := h.deps.Cache.List(ctx, cache.GVREvents, ns)
	if err != nil {
		return nil
	}
	out := make([]domainv1.EventDiagnosis, 0, 4)
	for i := range events {
		ev := &events[i]
		kind, _, _ := unstructured.NestedString(ev.Object, "involvedObject", "kind")
		evName, _, _ := unstructured.NestedString(ev.Object, "involvedObject", "name")
		if evName != name || kind != "PersistentVolumeClaim" {
			continue
		}
		evType, _, _ := unstructured.NestedString(ev.Object, "type")
		if evType == "Normal" {
			continue
		}
		reason, _, _ := unstructured.NestedString(ev.Object, "reason")
		message, _, _ := unstructured.NestedString(ev.Object, "message")
		count, _, _ := unstructured.NestedInt64(ev.Object, "count")
		lastSeen, _, _ := unstructured.NestedString(ev.Object, "lastTimestamp")
		if lastSeen == "" {
			lastSeen, _, _ = unstructured.NestedString(ev.Object, "eventTime")
		}
		if lastSeen == "" {
			if ts := ev.GetCreationTimestamp(); !ts.IsZero() {
				lastSeen = ts.UTC().Format(time.RFC3339)
			}
		}
		out = append(out, domainv1.EventDiagnosis{
			InvolvedKind: kind,
			InvolvedName: evName,
			Reason:       reason,
			Message:      message,
			Count:        int32(count),
			LastSeen:     lastSeen,
		})
	}
	return out
}

func (h *Handler) requireUserVolume(w http.ResponseWriter, ns, name string, pvc *unstructured.Unstructured) bool {
	if !compiler.IsInternalOrSystemPVC(pvc) {
		return true
	}
	h.writeErr(w, &api.Error{
		Status:  http.StatusConflict,
		Code:    "SYSTEM_VOLUME_MANAGED",
		Message: "volume " + name + " is an internal rootdisk or modelcache claim managed by its owning workload",
		Hint:    "manage it through the DevBox or ModelCache API instead of /v1/namespaces/" + ns + "/volumes",
	})
	return false
}

func (h *Handler) writeStorageErr(w http.ResponseWriter, err error) {
	var sve *compiler.StorageValidationError
	if errors.As(err, &sve) {
		status := http.StatusBadRequest
		if sve.Conflict {
			status = http.StatusConflict
		}
		h.writeErr(w, &api.Error{
			Status:  status,
			Code:    sve.Code,
			Message: sve.Message,
			Hint:    sve.Hint,
		})
		return
	}
	h.writeErr(w, api.BadRequest(err.Error(), ""))
}

func (h *Handler) loadReferenceLists(ctx context.Context, ns string) (modelCaches, modelExports []unstructured.Unstructured) {
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelcaches") {
		modelCaches, _ = h.deps.Cache.List(ctx, cache.GVRModelCaches, ns)
	}
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelexports") {
		modelExports, _ = h.deps.Cache.List(ctx, cache.GVRModelExports, ns)
	}
	return modelCaches, modelExports
}

func (h *Handler) namespaceQuotaGiB(ctx context.Context, ns string) (limitGiB, usedGiB float64) {
	quotas, err := h.deps.Cache.List(ctx, cache.GVRResourceQuotas, ns)
	if err != nil {
		return 0, 0
	}
	for i := range quotas {
		q := &quotas[i]
		hardRaw, _, _ := unstructured.NestedString(q.Object, "spec", "hard", "requests.storage")
		hard := quantityGiB(hardRaw)
		if hard <= 0 {
			continue
		}
		if limitGiB == 0 || hard < limitGiB {
			limitGiB = hard
			usedRaw, _, _ := unstructured.NestedString(q.Object, "status", "used", "requests.storage")
			usedGiB = quantityGiB(usedRaw)
		}
	}
	return limitGiB, usedGiB
}

func inactiveReferences(all, active []string) []string {
	if len(all) == 0 {
		return nil
	}
	activeSet := make(map[string]bool, len(active))
	for _, ref := range active {
		activeSet[ref] = true
	}
	out := make([]string, 0, len(all))
	for _, ref := range all {
		if !activeSet[ref] {
			out = append(out, ref)
		}
	}
	return out
}

func viewCapacityGiB(view *domainv1.VolumeView) float64 {
	if view.Capacity != "" {
		return quantityGiB(view.Capacity)
	}
	return quantityGiB(view.Size)
}

func quantityGiB(raw string) float64 {
	q, err := resource.ParseQuantity(strings.TrimSpace(raw))
	if err != nil {
		return 0
	}
	return float64(q.Value()) / (1 << 30)
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func emptyToNil(v string) any {
	if strings.TrimSpace(v) == "" {
		return nil
	}
	return strings.TrimSpace(v)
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
