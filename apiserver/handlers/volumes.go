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
	"encoding/json"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// VolumeOps handles /v1/namespaces/{namespace}/volumes:file-session and
// /v1/namespaces/{namespace}/volumes/{name}:diagnose.
//
// PVC CRUD belongs to native Kubernetes APIs (/v1/k8s/api/v1/namespaces/{ns}/persistentvolumeclaims).
func (h *Handler) VolumeOps(w http.ResponseWriter, r *http.Request) {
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
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.diagnoseVolume(w, r, ns, name)
	case action == "diagnose":
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	default:
		h.writeErr(w, api.NotFound("no such endpoint: "+r.URL.Path,
			"manage PVCs via /v1/k8s/api/v1/namespaces/"+ns+"/persistentvolumeclaims; gateway exposes :file-session and :diagnose"))
	}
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
	req.Scope = strings.TrimSpace(req.Scope)
	switch req.Scope {
	case "":
		if p.CanWriteNamespace(ns) {
			req.Scope = "files:rw"
		} else {
			req.Scope = "files:ro"
		}
	case "files:ro", "files:read":
	case "files:rw":
		if !p.CanWriteNamespace(ns) {
			h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot mint write file sessions", "request scope files:ro"))
			return
		}
	default:
		h.writeErr(w, api.BadRequest("unsupported file-session scope "+req.Scope, "use files:rw or files:ro"))
		return
	}
	if req.TTLSeconds <= 0 {
		req.TTLSeconds = 900
	}

	// Send activity heartbeat so an existing idle FileServer wakes immediately.
	// Provisioning FileServer/default is owned by the fileserver/workspace
	// operator or native CRD writes; kp-apiserver never creates it.
	patchBody, err := json.Marshal(map[string]any{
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
	dyn := h.deps.Cache.Dynamic()
	if dyn == nil {
		h.writeErr(w, api.NotFound("FileServer/"+wellknown.ManagedFileServerName+" not found in namespace "+ns,
			"create a FileServer/default CR via /v1/k8s/apis/fileserver.scclabs.dev/v1alpha1/namespaces/"+ns+"/fileservers"))
		return
	}
	fsObj, err := dyn.Resource(cache.GVRFileServers).Namespace(ns).Patch(
		r.Context(),
		wellknown.ManagedFileServerName,
		types.MergePatchType,
		patchBody,
		metav1.PatchOptions{},
	)
	if err != nil {
		if apierrors.IsNotFound(err) {
			h.writeErr(w, api.NotFound("FileServer/"+wellknown.ManagedFileServerName+" not found in namespace "+ns,
				"create FileServer/default via /v1/k8s/apis/fileserver.scclabs.dev/v1alpha1/namespaces/"+ns+"/fileservers or ensure the fileserver operator provisioned it"))
			return
		}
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
	phase, _, _ := unstructured.NestedString(pvc.Object, "status", "phase")
	sc, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName")
	conditions := compiler.ProjectConditions(pvc)
	hints := make([]string, 0, 4)

	if compiler.IsTrashedPVC(pvc) {
		hints = append(hints, "volume is in the recycle bin; restore it before mounting or expanding")
	}
	if phase == "Pending" {
		class, ok := compiler.FindStorageClass(h.deps.Cache.StorageClasses(r.Context()), sc)
		switch {
		case sc == "":
			hints = append(hints, "PVC requests the cluster default StorageClass; set storageClassName explicitly if no default exists")
		case !ok:
			hints = append(hints, "StorageClass "+sc+" no longer exists; recreate the volume with an available class")
		case class.VolumeBindingMode == "WaitForFirstConsumer":
			hints = append(hints, "PVC uses WaitForFirstConsumer and stays Pending until a pod is scheduled")
		}
	}
	for _, c := range conditions {
		if c.Type == "FileSystemResizePending" || c.Reason == "FileSystemResizePending" {
			hints = append(hints, "file system resize is pending; restart the pods mounting this volume")
		}
	}
	devboxes, traintasks, inferDeploys, pods := h.loadConsumerLists(r.Context(), ns)
	if consumers := compiler.FindVolumeConsumers(name, devboxes, traintasks, inferDeploys, pods); len(consumers) > 1 &&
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

func (h *Handler) loadConsumerLists(ctx context.Context, ns string) (devboxes, traintasks, inferDeploys, pods []unstructured.Unstructured) {
	if h.deps.Cache.HasKind("devbox.scclabs.dev", "devboxes") {
		devboxes, _ = h.deps.Cache.List(ctx, cache.GVRDevBoxes, ns)
	}
	if h.deps.Cache.HasKind("training.scclabs.dev", "traintasks") {
		traintasks, _ = h.deps.Cache.List(ctx, cache.GVRTrainTasks, ns)
	}
	if h.deps.Cache.HasKind("inference.scclabs.dev", "inferencedeployments") {
		inferDeploys, _ = h.deps.Cache.List(ctx, cache.GVRInferenceDeployments, ns)
	}
	pods, _ = h.deps.Cache.List(ctx, cache.GVRPods, ns)
	return devboxes, traintasks, inferDeploys, pods
}
