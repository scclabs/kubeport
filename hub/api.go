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

package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// Header names kpctl sets. The config file and command flags are resolved
// client-side into these, so the hub never reads environment variables.
const (
	headerCluster   = "X-Kubeport-Cluster"
	headerWorkspace = "X-Kubeport-Workspace"
	headerIdemKey   = "X-Kubeport-Idempotency-Key"
)

// maxBody bounds a manifest so one request cannot exhaust hub memory.
const maxBody = 16 << 20

// call is one authorized API invocation: who is asking, about what, in which
// cluster and tenant.
type call struct {
	principal *identity.Principal
	cluster   string
	workspace string
}

// resolveCall authenticates the request and picks its target cluster.
//
// The target falls back to the caller's sole Ready cluster, which makes
// `kpctl devbox list` work with no --cluster flag on a one-cluster
// installation and fail with an explicit hint on a multi-cluster one.
func (h *Hub) resolveCall(r *http.Request) (*call, error) {
	p, err := h.authenticate(r)
	if err != nil {
		return nil, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED",
			message: err.Error(),
			hint:    "run `kpctl auth login`, or set KP_API_KEY"}
	}
	cluster := r.Header.Get(headerCluster)
	workspace := r.Header.Get(headerWorkspace)
	// A key scoped to one workspace is pinned to it. Without this, omitting
	// the header reached the cluster-wide path and escaped the scope check
	// entirely, because Authorize only validates a workspace that was named.
	if workspace == "" && len(p.Workspaces) == 1 {
		workspace = p.Workspaces[0]
	}

	if cluster == "" {
		var list clusterv1alpha1.ManagedClusterList
		if err := h.client.List(r.Context(), &list); err != nil {
			return nil, fromAPI(err)
		}
		ready := make([]string, 0, len(list.Items))
		for i := range list.Items {
			if list.Items[i].Status.Phase == clusterv1alpha1.ClusterReady {
				ready = append(ready, list.Items[i].Name)
			}
		}
		switch len(ready) {
		case 1:
			cluster = ready[0]
		case 0:
			return nil, &apiError{status: http.StatusServiceUnavailable, code: "NO_CLUSTER",
				message: "no cluster is ready",
				hint:    "check `kpctl cluster list`; a Tunnel cluster is Ready only while its agent is connected"}
		default:
			return nil, &apiError{status: http.StatusBadRequest, code: "CLUSTER_REQUIRED",
				message: "several clusters are available",
				hint:    "pass --cluster, set KP_CLUSTER, or run `kpctl cluster use <name>`"}
		}
	}
	if err := p.Authorize(cluster, workspace); err != nil {
		return nil, &apiError{status: http.StatusForbidden, code: "FORBIDDEN", message: err.Error()}
	}
	return &call{principal: p, cluster: cluster, workspace: workspace}, nil
}

// serveKind is the single read/write path every kind shares.
//
// Actions arrive as POST .../{name}:verb and become a merge patch. The hub
// only knows how to patch; the spoke's reconcilers decide what a patch means,
// which is why adding a verb never changes the hub's schema.
func (h *Hub) serveKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	action := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name, action = name[:i], name[i+1:]
	}
	ns := namespaceFor(kind, c, r)

	sc, err := h.scope(r.Context(), c.principal, c.cluster, c.workspace)
	if err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if ns != "" {
		target = res.Namespace(ns)
	}

	switch {
	case r.Method == http.MethodGet && name == "":
		h.listKind(w, r, kind, target)
	case r.Method == http.MethodGet && action == "logs":
		h.streamLogs(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet:
		obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
		if err != nil {
			writeErr(w, fromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, obj)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "SandboxClaim":
		h.execSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action != "":
		h.actKind(w, r, kind, target, name, action)
	case r.Method == http.MethodPost:
		h.createKind(w, r, kind, res, ns)
	case r.Method == http.MethodDelete:
		err := target.Delete(r.Context(), name, metav1.DeleteOptions{})
		if apierrors.IsNotFound(err) {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
			return
		}
		if err != nil {
			writeErr(w, fromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind.Kind, "name": name})
	default:
		writeErr(w, methodNotAllowed(r.Method))
	}
}

func (h *Hub) listKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface) {
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	if r.URL.Query().Get("view") == "full" {
		list, err := res.List(r.Context(), opts)
		if err != nil {
			writeErr(w, fromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, list)
		return
	}
	list, err := res.List(r.Context(), opts)
	if err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, projectList(kind, &list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind.Kind, "items": items, "total": len(items)})
}

func (h *Hub) createKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.NamespaceableResourceInterface, ns string) {
	body, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := decodeObject(body, kind, r.Header.Get(headerIdemKey))
	if err != nil {
		writeErr(w, err)
		return
	}
	var target dynamic.ResourceInterface = res
	if kind.Namespaced {
		if ns == "" {
			writeErr(w, badRequest("namespaced kind "+kind.Kind+" needs a workspace",
				"set --workspace, KP_WORKSPACE, or run `kpctl workspace use <name>`"))
			return
		}
		obj.SetNamespace(ns)
		target = res.Namespace(ns)
	}
	created, err := target.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A retried create must converge on the existing object rather
			// than fail: agents retry after a timeout by design.
			existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
			if getErr == nil {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeErr(w, fromAPI(err))
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// actKind applies a verb to one object.
func (h *Hub) actKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface, name, action string) {
	patch, err := actionPatch(r, action)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := res.Patch(r.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, &apiError{status: http.StatusNotFound, code: "NOT_FOUND",
				message: fmt.Sprintf("%s %q does not exist", kind.Kind, name),
				hint:    "run `kpctl " + kind.Name + " list` to see what exists"})
			return
		}
		writeErr(w, fromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

// actionPatch maps a verb onto a merge patch.
//
// Every action is a spec or status change so the spoke's reconciler remains
// the only party that mutates real resources: `stop` sets spec.suspend, not
// "delete the pod", and a developer reading the CRD sees exactly what they
// asked for.
func actionPatch(r *http.Request, action string) ([]byte, error) {
	body := map[string]any{}
	if raw, _ := io.ReadAll(io.LimitReader(r.Body, maxBody)); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, badRequest("invalid action body: "+err.Error(), "")
		}
	}
	spec := map[string]any{}
	switch action {
	case "stop":
		spec["suspend"] = true
	case "start", "resume":
		spec["suspend"] = false
	case "pause":
		spec["paused"] = true
	case "unpause":
		spec["paused"] = false
	case "scale":
		replicas, ok := body["replicas"]
		if !ok {
			return nil, badRequest("scale needs a replicas field", `{"replicas": 2}`)
		}
		spec["replicas"] = replicas
	case "rollout":
		image, ok := body["image"].(string)
		if !ok || image == "" {
			return nil, badRequest("rollout needs an image", `{"image": "registry/name:tag"}`)
		}
		spec["image"] = image
	case "resize":
		// A devbox resize is a spec change like any other: the controller
		// decides whether the running box can be resized in place or must be
		// recreated, and reports that through status.
		instanceType, ok := body["instanceType"].(string)
		if !ok || instanceType == "" {
			return nil, badRequest("resize needs an instanceType", `{"instanceType": "a100-1"}`)
		}
		spec["instanceType"] = instanceType
	case "release":
		// Releasing a sandbox claim returns the box to its pool; the claim
		// object stays for audit, so this is a status-field patch, not a
		// delete.
		spec["released"] = true
	case "exec":
		// SandboxClaim :exec is handled before this switch (hub/exec.go); any
		// other kind has no command surface.
		return nil, &apiError{status: http.StatusNotImplemented, code: "NOT_A_PATCH",
			message: "exec is only available on a sandbox claim",
			hint:    "only sandbox claims can be exec'd; use the SSH gateway for devboxes"}
	case "upload", "download":
		return nil, &apiError{status: http.StatusNotImplemented, code: "NOT_A_PATCH",
			message: ":" + action + " is not a spec change",
			hint:    "file transfer needs a byte stream; use the /k8s proxy's pod/cp equivalent"}
	default:
		return nil, badRequest("unknown action :"+action,
			"supported: stop, start, resume, pause, unpause, scale, rollout, resize, release")
	}
	return json.Marshal(map[string]any{"spec": spec})
}

// namespaceFor resolves the tenant namespace a call should act in.
//
// An empty result means cluster-scoped: either the kind is cluster-scoped or
// no workspace was selected, and createKind turns the latter into an explicit
// error where a namespace is genuinely required.
func namespaceFor(kind *kinds.Kind, c *call, r *http.Request) string {
	if !kind.Namespaced || kind.ClusterScoped {
		return ""
	}
	ws := r.Header.Get(headerWorkspace)
	if ws == "" {
		ws = c.workspace
	}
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
			return nil, badRequest("manifest is neither JSON nor YAML: "+err.Error(), "")
		}
		jsonRaw = converted
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonRaw, &doc); err != nil {
		return nil, badRequest("decode manifest: "+err.Error(), "")
	}

	obj := &unstructured.Unstructured{Object: doc}
	// A bare spec is accepted and wrapped so an agent can submit the fields
	// it cares about instead of retyping the envelope. The name is lifted
	// out because a spec has no name field.
	if _, hasSpec := doc["spec"]; !hasSpec {
		spec := map[string]any{}
		for k, v := range doc {
			if k == "name" || k == "metadata" || k == "apiVersion" || k == "kind" || k == "status" {
				continue
			}
			spec[k] = v
		}
		obj = &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		if n, ok := doc["name"].(string); ok {
			obj.SetName(n)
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
		return nil, badRequest("manifest has no name",
			"add a name field or metadata.name, or pass the name in the request path")
	}
	if obj.GetAPIVersion() == "" {
		obj.SetAPIVersion(kind.Group + "/" + kind.Version)
	}
	if obj.GetKind() == "" {
		obj.SetKind(kind.Kind)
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

// projectList trims an object to the fields a list view needs.
func projectList(kind *kinds.Kind, u *unstructured.Unstructured) any {
	status, _, _ := unstructured.NestedMap(u.Object, "status")
	return map[string]any{
		"kind":      kind.Kind,
		"name":      u.GetName(),
		"namespace": u.GetNamespace(),
		"createdAt": u.GetCreationTimestamp(),
		"labels":    u.GetLabels(),
		"phase":     status["phase"],
		"status":    status,
	}
}

func readBody(_ http.ResponseWriter, r *http.Request) ([]byte, error) {
	defer func() { _ = r.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody))
	if err != nil {
		return nil, badRequest("read body: "+err.Error(), "")
	}
	if len(raw) == 0 {
		return nil, badRequest("empty body", "pipe a JSON or YAML manifest on stdin")
	}
	return raw, nil
}

// apiError is the structured failure every endpoint returns.
type apiError struct {
	status    int
	code      string
	message   string
	hint      string
	retryable bool
}

func (e *apiError) Error() string { return e.code + ": " + e.message }

func badRequest(message, hint string) *apiError {
	return &apiError{status: http.StatusBadRequest, code: "BAD_REQUEST", message: message, hint: hint}
}

func methodNotAllowed(method string) *apiError {
	return &apiError{status: http.StatusMethodNotAllowed, code: "METHOD_NOT_ALLOWED", message: method + " is not supported here"}
}

// fromAPI maps a Kubernetes status error onto the hub's error vocabulary.
func fromAPI(err error) *apiError {
	var ae *apiError
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case apierrors.IsNotFound(err):
		return &apiError{status: http.StatusNotFound, code: "NOT_FOUND", message: err.Error()}
	case apierrors.IsForbidden(err):
		return &apiError{status: http.StatusForbidden, code: "FORBIDDEN",
			message: err.Error(),
			hint:    "the API key is valid but its identity lacks RBAC for this resource in the target cluster"}
	case apierrors.IsConflict(err):
		return &apiError{status: http.StatusConflict, code: "CONFLICT", message: err.Error(), retryable: true}
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return &apiError{status: http.StatusUnprocessableEntity, code: "INVALID", message: err.Error()}
	case apierrors.IsAlreadyExists(err):
		return &apiError{status: http.StatusConflict, code: "ALREADY_EXISTS", message: err.Error()}
	case apierrors.IsServerTimeout(err), apierrors.IsTimeout(err), apierrors.IsTooManyRequests(err):
		return &apiError{status: http.StatusServiceUnavailable, code: "CLUSTER_BUSY", message: err.Error(), retryable: true}
	default:
		return &apiError{status: http.StatusBadGateway, code: "CLUSTER_ERROR", message: err.Error(), retryable: true}
	}
}
