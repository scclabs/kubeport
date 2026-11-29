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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/schema"
)

// headerIdemKey carries the idempotency key kpctl sets. The routing headers
// (X-Kubeport-Cluster / -Workspace) live in apiserver/api beside the document
// that describes them.
const headerIdemKey = "X-Kubeport-Idempotency-Key"

// maxBody bounds a manifest so one request cannot exhaust API server memory.
const maxBody = 16 << 20

// call is one authorized API invocation: who is asking, about what, in which
// cluster and workspace.
type call struct {
	principal *identity.Principal
	cluster   string
	workspace string
}

// resolveCall authenticates the request and resolves its cluster and workspace
// scope.
func (s *Server) resolveCall(r *http.Request) (*call, error) {
	p, err := s.authenticate(r)
	if err != nil {
		return nil, api.Unauthenticated(err.Error(), "run `"+s.cliBinary()+" auth login`")
	}
	cluster := r.Header.Get(api.HeaderCluster)
	if cluster == "" {
		cluster = r.URL.Query().Get("cluster")
	}
	workspace := r.Header.Get(api.HeaderWorkspace)
	if workspace == "" {
		workspace = r.URL.Query().Get("workspace")
	}
	return s.resolveScope(r.Context(), p, cluster, workspace)
}

// resolveScope checks the cluster name for an authenticated caller.
func (s *Server) resolveScope(_ context.Context, p *identity.Principal, cluster, workspace string) (*call, error) {
	if cluster == "" {
		cluster = s.cfg.ClusterName
	}
	if cluster != s.cfg.ClusterName {
		return nil, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", s.cfg.ClusterName),
		)
	}
	return &call{principal: p, cluster: cluster, workspace: workspace}, nil
}

// serveKind is the single read/write path every kind shares.
//
// Actions arrive as POST .../{name}:verb and become a merge patch. The API
// server only knows how to patch; the cluster's reconcilers decide what a patch
// means, which is why adding a verb never changes the API server's schema.
func (s *Server) serveKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	action := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name, action = name[:i], name[i+1:]
	}
	ws := workspaceFor(kind, c, r)
	ns := namespaceFor(kind, c, r)
	if kind.Namespaced && ns == "" && (name != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead)) {
		writeErr(w, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for a namespaced resource",
			Hint:    "pass --workspace, set KP_WORKSPACE, or set X-Kubeport-Workspace",
		})
		return
	}
	// A selected workspace must exist. Without this the request would list an
	// empty nonexistent namespace and report success.
	if err := s.requireWorkspaceExists(r.Context(), c.cluster, ws); err != nil {
		writeErr(w, err)
		return
	}

	sc, err := s.scope(r.Context(), c.cluster)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if ns != "" {
		target = res.Namespace(ns)
	}

	switch {
	case r.Method == http.MethodGet && name == "":
		s.listKind(w, r, c, kind, target)
	case r.Method == http.MethodGet && action == "logs":
		s.streamLogs(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet && action == "instances" && kind.Kind == "InferService":
		s.listInferInstances(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet && action == "instances":
		writeErr(w, api.BadRequest("/instances is only available on InferService", ""))
	case r.Method == http.MethodGet:
		obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, obj)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "SandboxClaim":
		s.execSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "TrainJob":
		s.execTrainJob(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "InferService":
		s.execInferService(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action == "dumpStacks" && kind.Kind == "TrainJob":
		s.dumpStacks(w, r, sc, kind, name, ns, s.rankStackExec(sc))
	case r.Method == http.MethodPost && action == "recreateInstance" && kind.Kind == "InferService":
		s.recreateInferInstance(w, r, sc, target, kind, name, ns)
	case r.Method == http.MethodPost && action == "isolateInstance" && kind.Kind == "InferService":
		s.setInferInstanceIsolation(w, r, sc, target, kind, name, ns, true)
	case r.Method == http.MethodPost && action == "unisolateInstance" && kind.Kind == "InferService":
		s.setInferInstanceIsolation(w, r, sc, target, kind, name, ns, false)
	case r.Method == http.MethodPost && action == "promote" && kind.Kind == "InferService":
		s.promoteInferService(w, r, target, name, ns)
	case r.Method == http.MethodPost && action == "rollback" && kind.Kind == "InferService":
		s.rollbackInferService(w, r, target, name, ns)
	case r.Method == http.MethodPost && action == "upload" && kind.Kind == "SandboxClaim":
		s.uploadSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet && action == "download" && kind.Kind == "SandboxClaim":
		s.downloadSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && (action == "commitImage" || action == "commit") && kind.Kind == "DevBox":
		s.commitDevBoxImage(w, r, sc, target, name, ns, c.workspace)
	case r.Method == http.MethodPost && action != "":
		s.actKind(w, r, kind, target, name, action)
	case r.Method == http.MethodPost:
		s.createKind(w, r, c, kind, sc, res, ns)
	case r.Method == http.MethodPatch && name != "" && action == "":
		s.patchKind(w, r, c, kind, sc, target, name, ws, ns)
	case r.Method == http.MethodPatch:
		writeErr(w, api.BadRequest("PATCH requires a resource name and no :action suffix", "PATCH /v1/{collection}/{name}"))
	case r.Method == http.MethodDelete && name == "":
		writeErr(w, api.MethodNotAllowed(r.Method))
	case r.Method == http.MethodDelete:
		if kind.Kind == "Workspace" {
			_, getErr := target.Get(r.Context(), name, metav1.GetOptions{})
			if apierrors.IsNotFound(getErr) {
				writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
				return
			}
			force := strings.EqualFold(r.URL.Query().Get("force"), "true") || r.URL.Query().Get("force") == "1"
			if !force {
				if delErr := checkWorkspaceDeletable(r.Context(), sc.dyn, name, s.cliBinary()); delErr != nil {
					writeErr(w, delErr)
					return
				}
			}
		}
		err := target.Delete(r.Context(), name, metav1.DeleteOptions{})
		if apierrors.IsNotFound(err) {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
			return
		}
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind.Kind, "name": name})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (s *Server) listKind(w http.ResponseWriter, r *http.Request, _ *call, kind *kinds.Kind, res dynamic.ResourceInterface) {
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := res.List(r.Context(), opts)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	if scopeFilter := strings.TrimSpace(r.URL.Query().Get("scope")); scopeFilter != "" && kind.Kind == "ClusterImage" {
		filtered := make([]unstructured.Unstructured, 0, len(list.Items))
		for i := range list.Items {
			if clusterImageMatchesScope(&list.Items[i], scopeFilter) {
				filtered = append(filtered, list.Items[i])
			}
		}
		list.Items = filtered
	}
	if r.URL.Query().Get("view") == "full" {
		writeJSON(w, http.StatusOK, list)
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, projectList(kind, &list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind.Kind, "items": items, "total": len(items)})
}

// clusterImageMatchesScope reports whether a ClusterImage is usable for scope.
// An empty spec.scopes list means the image is allowed for every workload scope.
func clusterImageMatchesScope(u *unstructured.Unstructured, scope string) bool {
	scopes, found, err := unstructured.NestedStringSlice(u.Object, "spec", "scopes")
	if err != nil || !found || len(scopes) == 0 {
		return true
	}
	for _, s := range scopes {
		if strings.EqualFold(s, scope) {
			return true
		}
	}
	return false
}

// workspaceAllowedForSharedVolume checks the physical SharedVolume.spec.allowedWorkspaces
// isolation constraint for a target workspace.
func workspaceAllowedForSharedVolume(u *unstructured.Unstructured, ws string) bool {
	if u == nil {
		return false
	}
	allowed, found, err := unstructured.NestedStringSlice(u.Object, "spec", "allowedWorkspaces")
	if err != nil || !found || len(allowed) == 0 {
		return true
	}
	return ws != "" && slices.Contains(allowed, ws)
}

func (s *Server) createKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, sc *scoped, res dynamic.NamespaceableResourceInterface, ns string) {
	body, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerIdemKey))
	}
	obj, err := decodeObject(body, kind, idemKey)
	if err != nil {
		writeErr(w, err)
		return
	}
	var target dynamic.ResourceInterface = res
	targetWS := c.workspace
	if kind.Namespaced {
		if ns == "" {
			writeErr(w, api.BadRequest("namespaced kind "+kind.Kind+" needs a workspace",
				"set --workspace, KP_WORKSPACE, or run `"+s.cliBinary()+" workspace use <name>`"))
			return
		}
		if targetWS == "" {
			targetWS = ns
		}
		obj.SetNamespace(ns)
		target = res.Namespace(ns)
	}
	if err := sanitizeAndBindManifest(obj, kind, targetWS, true); err != nil {
		writeErr(w, err)
		return
	}
	if kind.Kind == "Workspace" {
		applyWorkspaceCreateDefaults(r.Context(), sc.dyn, obj)
		if err := validateWorkspaceComputeQuotas(r.Context(), sc.dyn, obj, nil); err != nil {
			writeErr(w, err)
			return
		}
	}
	if createdBy := callerActor(c.principal); createdBy != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		if ann[wellknown.AnnotationCreatedBy] == "" {
			ann[wellknown.AnnotationCreatedBy] = createdBy
			obj.SetAnnotations(ann)
		}
	}
	created, err := target.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) && idemKey != "" {
			existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
			if getErr == nil && existing.GetAnnotations()[wellknown.AnnotationIdempotencyKey] == idemKey {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

func (s *Server) patchKind(w http.ResponseWriter, r *http.Request, _ *call, kind *kinds.Kind, sc *scoped, target dynamic.ResourceInterface, name, ws, ns string) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	jsonRaw := raw
	if !json.Valid(raw) {
		converted, err := yaml.YAMLToJSON(raw)
		if err != nil {
			writeErr(w, api.BadRequest("patch body is neither JSON nor YAML: "+err.Error(), ""))
			return
		}
		jsonRaw = converted
	}
	var patchDoc map[string]any
	if err := json.Unmarshal(jsonRaw, &patchDoc); err != nil {
		writeErr(w, api.BadRequest("decode patch body: "+err.Error(), ""))
		return
	}
	if len(patchDoc) == 0 {
		writeErr(w, api.BadRequest("patch body cannot be empty", `provide at least one field, e.g. {"spec":{"displayName":"New Name"}}`))
		return
	}

	if extLabels := extractExternalLabelsField(patchDoc["externalLabels"]); len(extLabels) > 0 {
		if err := validateExternalLabels(extLabels); err != nil {
			writeErr(w, err)
			return
		}
		meta, _ := patchDoc["metadata"].(map[string]any)
		if meta == nil {
			meta = map[string]any{}
			patchDoc["metadata"] = meta
		}
		existingAnn := map[string]string{}
		if rawAnn, ok := meta["annotations"].(map[string]any); ok {
			for k, v := range rawAnn {
				if sv, ok := v.(string); ok {
					existingAnn[k] = sv
				}
			}
		}
		annMap := map[string]any{}
		if rawAnn, ok := meta["annotations"].(map[string]any); ok {
			for k, v := range rawAnn {
				annMap[k] = v
			}
		}
		for k, v := range wellknown.ApplyExternalLabels(existingAnn, extLabels) {
			annMap[k] = v
		}
		meta["annotations"] = annMap
	}
	delete(patchDoc, "externalLabels")
	delete(patchDoc, "status")
	delete(patchDoc, "apiVersion")
	delete(patchDoc, "kind")

	if meta, ok := patchDoc["metadata"].(map[string]any); ok {
		if metaName, ok := meta["name"].(string); ok && metaName != "" && metaName != name {
			writeErr(w, api.BadRequest(
				fmt.Sprintf("metadata.name %q does not match path name %q", metaName, name),
				"omit metadata.name or match "+name,
			))
			return
		}
		if kind.Namespaced && ns != "" {
			if metaNS, ok := meta["namespace"].(string); ok && metaNS != "" && metaNS != ns {
				writeErr(w, api.BadRequest(
					fmt.Sprintf("metadata.namespace %q does not match workspace namespace %q", metaNS, ns),
					"omit metadata.namespace or match "+ns,
				))
				return
			}
		}
		delete(meta, "managedFields")
		delete(meta, "uid")
		delete(meta, "creationTimestamp")
		delete(meta, "generation")
		delete(meta, "selfLink")
		delete(meta, "finalizers")
		delete(meta, "ownerReferences")
		delete(meta, "resourceVersion")
		if len(meta) == 0 {
			delete(patchDoc, "metadata")
		}
	}

	if spec, _ := patchDoc["spec"].(map[string]any); spec != nil {
		if kind.Namespaced && ws != "" {
			if rawWS, ok := spec["workspace"].(string); ok && strings.TrimSpace(rawWS) != "" && strings.TrimSpace(rawWS) != ws {
				writeErr(w, api.BadRequest(
					fmt.Sprintf("spec.workspace %q does not match target workspace %q", rawWS, ws),
					"omit spec.workspace or set it to "+ws,
				))
				return
			}
		}
		if kind.Kind == "DevBox" {
			if enableBuild, _ := spec["enableContainerBuild"].(bool); enableBuild {
				writeErr(w, api.BadRequest(
					"spec.enableContainerBuild is not supported; use image commit to snapshot the DevBox root disk",
					"remove spec.enableContainerBuild and use `kpctl image commit <devbox> --target <image>` instead",
				))
				return
			}
			if q, _ := spec["queue"].(string); strings.TrimSpace(q) != "" {
				if err := kubeutil.ValidateQueueAdmission(wellknown.WorkloadDevBox, strings.TrimSpace(q), false); err != nil {
					writeErr(w, api.BadRequest(err.Error(), fmt.Sprintf("use queue %q for DevBox workloads", wellknown.QueueOnDemand)))
					return
				}
			}
		}
	}

	if len(patchDoc) == 0 {
		writeErr(w, api.BadRequest("patch body contains no mutable fields", "provide at least one field under spec or metadata.labels/annotations"))
		return
	}

	if kind.Kind == "Workspace" {
		existingObj, getErr := target.Get(r.Context(), name, metav1.GetOptions{})
		if getErr != nil {
			if apierrors.IsNotFound(getErr) {
				writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+s.cliBinary()+" "+kind.Name+" list` to see what exists"))
				return
			}
			writeErr(w, FromAPI(getErr))
			return
		}
		mergedObj := existingObj.DeepCopy()
		mergedObj.Object = mergePatchMap(mergedObj.Object, patchDoc)
		if err := validateWorkspaceComputeQuotas(r.Context(), sc.dyn, mergedObj, existingObj); err != nil {
			writeErr(w, err)
			return
		}
	}

	patchBytes, err := json.Marshal(patchDoc)
	if err != nil {
		writeErr(w, api.BadRequest("encode patch: "+err.Error(), ""))
		return
	}
	patched, err := target.Patch(r.Context(), name, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+s.cliBinary()+" "+kind.Name+" list` to see what exists"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, patched)
}

func mergePatchMap(dst, patch map[string]any) map[string]any {
	if dst == nil {
		dst = map[string]any{}
	}
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}
		if subPatch, ok := v.(map[string]any); ok {
			subDst, _ := dst[k].(map[string]any)
			dst[k] = mergePatchMap(subDst, subPatch)
			continue
		}
		dst[k] = v
	}
	return dst
}

// actKind applies a verb to one object.
func (s *Server) actKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface, name, action string) {
	patch, err := actionPatchForKind(r, kind.Kind, action)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := res.Patch(r.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+s.cliBinary()+" "+kind.Name+" list` to see what exists"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

func actionPatch(r *http.Request, action string) ([]byte, error) {
	return actionPatchForKind(r, "", action)
}

// actionPatchForKind maps a verb onto a merge patch.
//
// Every action is a spec or annotation change so the cluster's reconciler remains
// the only party that mutates real resources: `stop`/`freeze`/`suspend` sets
// spec.suspend, not "delete the pod", and a developer reading the CRD sees
// exactly what they asked for.
func actionPatchForKind(r *http.Request, kindName, action string) ([]byte, error) {
	body := map[string]any{}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10+1))
		if err != nil {
			return nil, api.BadRequest("read action body: "+err.Error(), "")
		}
		if len(raw) > 64<<10 {
			return nil, &api.Error{Status: http.StatusRequestEntityTooLarge, Code: "PAYLOAD_TOO_LARGE", Message: "action body exceeds 64 KiB"}
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				return nil, api.BadRequest("invalid action body: "+err.Error(), "")
			}
		}
	}
	spec := map[string]any{}
	var annotations map[string]any
	switch action {
	case "stop", "suspend", "freeze":
		if kindName == "InferService" {
			return nil, api.BadRequest(":"+action+" is not supported on InferService",
				`use :pause or :scale {"replicas":0} instead`)
		}
		spec["suspend"] = true
		if reason, ok := body["reason"].(string); ok && strings.TrimSpace(reason) != "" {
			annotations = map[string]any{
				wellknown.AnnotationSuspendReason: strings.TrimSpace(reason),
			}
		}
	case "start", "resume", "unsuspend", "unfreeze":
		if kindName == "InferService" {
			return nil, api.BadRequest(":"+action+" is not supported on InferService",
				`use :unpause or :scale {"replicas":1} instead`)
		}
		spec["suspend"] = false
		annotations = map[string]any{
			wellknown.AnnotationSuspendReason: nil,
		}
	case "pause":
		spec["paused"] = true
	case "unpause":
		spec["paused"] = false
	case "scale":
		replicas, ok := body["replicas"]
		if !ok {
			return nil, api.BadRequest("scale needs a replicas field", `{"replicas": 2}`)
		}
		spec["replicas"] = replicas
	case "rollout":
		image, ok := body["image"].(string)
		if !ok || image == "" {
			return nil, api.BadRequest("rollout needs an image", `{"image": "registry/name:tag"}`)
		}
		spec["image"] = image
		rollout := map[string]any{}
		if strategy, ok := body["strategy"].(string); ok && strategy != "" {
			rollout["strategy"] = strategy
		}
		if pct, ok := body["canaryTrafficPercent"]; ok && pct != nil {
			rollout["canaryTrafficPercent"] = pct
		}
		if len(rollout) > 0 {
			spec["rollout"] = rollout
		}
	case "resize":
		if kindName != "DevBox" {
			return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
				Message: ":resize is only available on a devbox",
				Hint:    "use `kpctl devbox resize <name> --instance-type <type>` or POST /v1/workspaces/{ws}/devboxes/{box}:resize"}
		}
		instanceType, _ := body["instanceType"].(string)
		instanceType = strings.TrimSpace(instanceType)
		if instanceType == "" {
			return nil, api.BadRequest("resize needs instanceType", `{"instanceType":"gpu-h800-1x"}`)
		}
		spec["instanceType"] = instanceType
		if pool, _ := body["resourcePool"].(string); strings.TrimSpace(pool) != "" {
			spec["resourcePool"] = strings.TrimSpace(pool)
		} else {
			// Clear spec.resourcePool so the operator keeps the current pool if
			// compatible or auto-selects a matching pool (e.g. CPU -> GPU switch).
			spec["resourcePool"] = nil
		}
	case "release":
		// Releasing a sandbox claim returns the box to its pool; the claim
		// object stays for audit, so this is a status-field patch, not a
		// delete.
		spec["released"] = true
	case "enable":
		spec["disabled"] = false
	case "disable":
		spec["disabled"] = true
	case "exec":
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: "exec is only available on a sandbox claim, a TrainJob rank, or an InferService instance",
			Hint:    "use `kpctl train exec`, `kpctl infer exec`, or `kpctl sandbox exec`"}
	case "recreateInstance", "isolateInstance", "unisolateInstance", "promote", "rollback":
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on an InferService",
			Hint:    "use `kpctl infer " + action + "`"}
	case "upload", "download":
		// Handled before this switch for a sandbox claim (apiserver/sandboxxfer.go).
		// Any other kind reaching here is a misuse of the patch surface.
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on a sandbox claim",
			Hint:    "use the sandbox transfer endpoint on a SandboxClaim"}
	case "commitImage", "commit":
		// Handled before this switch for a DevBox (apiserver/devbox_commit.go).
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on a devbox",
			Hint:    "use `kpctl image commit <devbox> --target <image>` or POST /v1/workspaces/{ws}/devboxes/{box}:commitImage"}
	default:
		return nil, api.BadRequest("unknown action :"+action,
			"supported: stop, suspend, freeze, start, resume, unsuspend, unfreeze, pause, unpause, scale, rollout, resize, release, enable, disable, commitImage")
	}
	patch := map[string]any{"spec": spec}
	if len(annotations) > 0 {
		patch["metadata"] = map[string]any{"annotations": annotations}
	}
	return json.Marshal(patch)
}

// workspaceFor resolves the tenant workspace a call acts in, or "" when the
// call is cluster-scoped: either the kind is cluster-scoped or no workspace was
// selected.
func workspaceFor(kind *kinds.Kind, c *call, r *http.Request) string {
	if !kind.Namespaced || kind.ClusterScoped {
		return ""
	}
	ws := r.Header.Get(api.HeaderWorkspace)
	if ws == "" {
		ws = c.workspace
	}
	if ws == "" {
		ws = r.URL.Query().Get("workspace")
	}
	return ws
}

// namespaceFor resolves the tenant namespace a call should act in.
//
// An empty result means cluster-scoped: either the kind is cluster-scoped or
// no workspace was selected, and createKind turns the latter into an explicit
// error where a namespace is genuinely required.
func namespaceFor(kind *kinds.Kind, c *call, r *http.Request) string {
	ws := workspaceFor(kind, c, r)
	if ws == "" {
		return ""
	}
	return wellknown.WorkspaceNamespace(ws)
}

// decodeObject turns a submitted manifest into a typed unstructured object.
func decodeObject(raw []byte, kind *kinds.Kind, idemKey string) (*unstructured.Unstructured, error) {
	jsonRaw := raw
	if !json.Valid(raw) {
		converted, err := yaml.YAMLToJSON(raw)
		if err != nil {
			return nil, api.BadRequest("manifest is neither JSON nor YAML: "+err.Error(), "")
		}
		jsonRaw = converted
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonRaw, &doc); err != nil {
		return nil, api.BadRequest("decode manifest: "+err.Error(), "")
	}

	extLabels := extractExternalLabelsField(doc["externalLabels"])

	obj := &unstructured.Unstructured{Object: doc}
	// A bare spec is accepted and wrapped so an agent can submit the fields
	// it cares about instead of retyping the envelope. The name is lifted
	// out because a spec has no name field.
	if _, hasSpec := doc["spec"]; !hasSpec {
		spec := map[string]any{}
		for k, v := range doc {
			if k == "name" || k == "namespace" || k == "metadata" || k == "apiVersion" || k == "kind" || k == "status" || k == "externalLabels" {
				continue
			}
			spec[k] = v
		}
		obj = &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		if n, ok := doc["name"].(string); ok {
			obj.SetName(n)
		}
		if nsStr, ok := doc["namespace"].(string); ok && nsStr != "" && obj.GetNamespace() == "" {
			obj.SetNamespace(nsStr)
		}
	}
	if obj.GetName() == "" {
		if meta, ok := doc["metadata"].(map[string]any); ok {
			if n, ok := meta["name"].(string); ok {
				obj.SetName(n)
			}
		}
	}
	if obj.GetName() == "" {
		if n, ok := doc["name"].(string); ok && n != "" {
			obj.SetName(n)
		}
	}
	delete(obj.Object, "name")
	delete(obj.Object, "externalLabels")
	if obj.GetName() == "" {
		return nil, api.BadRequest("manifest has no name",
			"add a name field or metadata.name, or pass the name in the request path")
	}
	if obj.GetAPIVersion() == "" {
		obj.SetAPIVersion(kind.Group + "/" + kind.Version)
	}
	if obj.GetKind() == "" {
		obj.SetKind(kind.Kind)
	}
	if len(extLabels) > 0 {
		if err := validateExternalLabels(extLabels); err != nil {
			return nil, err
		}
		obj.SetAnnotations(wellknown.ApplyExternalLabels(obj.GetAnnotations(), extLabels))
	}
	if idemKey != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[wellknown.AnnotationIdempotencyKey] = idemKey
		obj.SetAnnotations(ann)
	}
	return obj, nil
}

func sanitizeAndBindManifest(obj *unstructured.Unstructured, kind *kinds.Kind, targetWS string, stripOwnerFields bool) error {
	if obj == nil || kind == nil {
		return nil
	}
	delete(obj.Object, "status")
	if meta, ok := obj.Object["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
		delete(meta, "uid")
		delete(meta, "creationTimestamp")
		delete(meta, "generation")
		delete(meta, "selfLink")
		if stripOwnerFields {
			delete(meta, "finalizers")
			delete(meta, "ownerReferences")
		}
	}
	if ext := wellknown.ExtractExternalLabels(obj.GetAnnotations()); len(ext) > 0 {
		if err := validateExternalLabels(ext); err != nil {
			return err
		}
	}
	if kind.Namespaced && targetWS != "" {
		spec, _ := obj.Object["spec"].(map[string]any)
		if spec != nil {
			if rawWS, ok := spec["workspace"].(string); ok && strings.TrimSpace(rawWS) != "" && strings.TrimSpace(rawWS) != targetWS {
				return api.BadRequest(
					fmt.Sprintf("spec.workspace %q does not match target workspace %q", rawWS, targetWS),
					"omit spec.workspace or set it to "+targetWS,
				)
			}
		}
		if entry, ok := schema.Lookup(kind.Kind); ok {
			if _, hasWS := entry.Spec["workspace"]; hasWS {
				if spec == nil {
					spec = map[string]any{}
					obj.Object["spec"] = spec
				}
				if rawWS, _ := spec["workspace"].(string); strings.TrimSpace(rawWS) == "" {
					spec["workspace"] = targetWS
				}
			}
		}
	}
	if kind.Kind == "DevBox" {
		spec, _ := obj.Object["spec"].(map[string]any)
		if spec == nil {
			spec = map[string]any{}
			obj.Object["spec"] = spec
		}
		if enableBuild, _ := spec["enableContainerBuild"].(bool); enableBuild {
			return api.BadRequest(
				"spec.enableContainerBuild is not supported; use image commit to snapshot the DevBox root disk",
				"remove spec.enableContainerBuild and use `kpctl image commit <devbox> --target <image>` instead",
			)
		}
		if q, _ := spec["queue"].(string); strings.TrimSpace(q) != "" {
			if err := kubeutil.ValidateQueueAdmission(wellknown.WorkloadDevBox, strings.TrimSpace(q), false); err != nil {
				return api.BadRequest(err.Error(), fmt.Sprintf("use queue %q for DevBox workloads", wellknown.QueueOnDemand))
			}
		}
	}
	return nil
}

func validateExternalLabels(labels map[string]string) error {
	if len(labels) > 32 {
		return api.BadRequest("externalLabels exceeds maximum of 32 keys", "")
	}
	for k, v := range labels {
		if k == "" || len(k) > 63 {
			return api.BadRequest(fmt.Sprintf("invalid externalLabels key %q: must be 1..63 characters", k), "")
		}
		for i := 0; i < len(k); i++ {
			c := k[i]
			valid := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
			if !valid {
				return api.BadRequest(fmt.Sprintf("invalid externalLabels key %q: allowed characters [A-Za-z0-9_.-]", k), "")
			}
		}
		if len(v) > 256 {
			return api.BadRequest(fmt.Sprintf("externalLabels[%q] exceeds 256 bytes", k), "")
		}
	}
	return nil
}

func extractExternalLabelsField(v any) map[string]string {
	raw, ok := v.(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, val := range raw {
		if s, ok := val.(string); ok {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// projectList trims an object to the fields a list view needs.
func projectList(kind *kinds.Kind, u *unstructured.Unstructured) any {
	status, _, _ := unstructured.NestedMap(u.Object, "status")
	out := map[string]any{
		"kind":      kind.Kind,
		"name":      u.GetName(),
		"namespace": u.GetNamespace(),
		"createdAt": u.GetCreationTimestamp(),
		"labels":    u.GetLabels(),
		"phase":     status["phase"],
		"status":    status,
	}
	if ext := wellknown.ExtractExternalLabels(u.GetAnnotations()); len(ext) > 0 {
		out["externalLabels"] = ext
	}
	if diag := extractDiagnosisCode(u, status); diag != "" {
		out["diagnosisCode"] = diag
	}
	return out
}

func extractDiagnosisCode(u *unstructured.Unstructured, status map[string]any) string {
	if ann := u.GetAnnotations(); ann != nil {
		if code := strings.TrimSpace(ann[wellknown.AnnotationDiagnosisCode]); code != "" {
			return code
		}
	}
	if code, ok := status["diagnosisCode"].(string); ok && strings.TrimSpace(code) != "" {
		return strings.TrimSpace(code)
	}
	return ""
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	raw, err := readBodyOptional(w, r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, api.BadRequest("empty body", "pipe a JSON or YAML manifest on stdin")
	}
	return raw, nil
}

// readBodyOptional is readBody for an action whose body may be absent because
// the defaults *are* the request -- :dumpStacks collects every rank when asked
// for nothing. An action that needs arguments keeps using readBody, where an
// empty body is the mistake it usually is.
func readBodyOptional(_ http.ResponseWriter, r *http.Request) ([]byte, error) {
	defer func() { _ = r.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, api.BadRequest("read body: "+err.Error(), "")
	}
	if len(raw) > maxBody {
		return nil, &api.Error{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: fmt.Sprintf("request body exceeds %d bytes", maxBody),
		}
	}
	return raw, nil
}

// FromAPI maps a Kubernetes or api error into the API server's error vocabulary.
//
// It is exported because the gateway package (apiserver/server) hands it to
// api.WriteErr for the responses it writes itself: a miss on an unknown API
// path, and a console that was not built into the image.
func FromAPI(err error) *api.Error {
	var ae *api.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case apierrors.IsNotFound(err):
		return api.NotFound(err.Error(), "")
	case apierrors.IsForbidden(err):
		return api.Forbidden(err.Error(), "kp-apiserver's ServiceAccount lacks Kubernetes RBAC permission for this resource")
	case apierrors.IsConflict(err):
		return &api.Error{Status: http.StatusConflict, Code: "CONFLICT", Message: err.Error(), Retryable: true}
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return &api.Error{Status: http.StatusUnprocessableEntity, Code: "INVALID", Message: err.Error()}
	case apierrors.IsAlreadyExists(err):
		return &api.Error{Status: http.StatusConflict, Code: "ALREADY_EXISTS", Message: err.Error()}
	case apierrors.IsServerTimeout(err), apierrors.IsTimeout(err), apierrors.IsTooManyRequests(err):
		return &api.Error{Status: http.StatusServiceUnavailable, Code: "CLUSTER_BUSY", Message: err.Error(), Retryable: true}
	default:
		return &api.Error{Status: http.StatusBadGateway, Code: "CLUSTER_ERROR", Message: err.Error(), Retryable: true}
	}
}
