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
	"net/http"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/yaml"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// applyRequest is the body `kpctl apply` sends.
type applyRequest struct {
	Manifest string `json:"manifest"`
	Cluster  string `json:"cluster,omitempty"`
}

// applyResult reports what one manifest changed.
type applyResult struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Action  string `json:"action"` // created | configured
	Cluster string `json:"cluster"`
}

// apply implements server-side apply.
//
// The manifest is decoded to its GVK, resolved against the hub's kind table and
// written with a Server-Side Apply patch as the caller's impersonated identity.
// Using SSA rather than create-or-update means a manifest with a field manager
// composes with other owners instead of overwriting them, and a retry is a
// no-op by construction.
func (h *Hub) apply(w http.ResponseWriter, r *http.Request) {
	c, err := h.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req applyRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		// Accept a bare manifest too, so `curl --data-binary @x.yaml` works.
		req.Manifest = string(raw)
	}
	if req.Cluster != "" {
		c.cluster = req.Cluster
		if err := c.principal.Authorize(c.cluster, c.workspace); err != nil {
			writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN", message: err.Error()})
			return
		}
	}

	jsonRaw, err := yaml.YAMLToJSON([]byte(req.Manifest))
	if err != nil {
		writeErr(w, badRequest("manifest is not valid YAML: "+err.Error(), ""))
		return
	}
	var obj unstructured.Unstructured
	if err := json.Unmarshal(jsonRaw, &obj.Object); err != nil {
		writeErr(w, badRequest("decode manifest: "+err.Error(), ""))
		return
	}
	found, err := kinds.LookupKind(obj.GetKind())
	if err != nil {
		writeErr(w, badRequest(err.Error(), "GET /api/v1/kinds lists every addressable kind"))
		return
	}
	kind := &found
	if obj.GetName() == "" {
		writeErr(w, badRequest("manifest has no metadata.name", ""))
		return
	}

	sc, err := h.scope(r.Context(), c.principal, c.cluster, c.workspace)
	if err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	ns := obj.GetNamespace()
	if kind.Namespaced && ns == "" {
		if c.workspace == "" {
			writeErr(w, badRequest("manifest for "+kind.Kind+" has no namespace and no workspace was selected",
				"set metadata.namespace, --workspace, or KP_WORKSPACE"))
			return
		}
		ns = wellknown.WorkspaceNamespace(c.workspace)
		obj.SetNamespace(ns)
	}

	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if kind.Namespaced {
		target = res.Namespace(ns)
	}

	action := "configured"
	if _, err := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{}); apierrors.IsNotFound(err) {
		action = "created"
	}

	payload, err := json.Marshal(obj.Object)
	if err != nil {
		writeErr(w, badRequest("encode manifest: "+err.Error(), ""))
		return
	}
	opts := metav1.PatchOptions{FieldManager: "kpctl", Force: ptr(true)}
	if key := r.Header.Get(headerIdemKey); key != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[wellknown.AnnotationIdempotencyKey] = key
		obj.SetAnnotations(ann)
	}
	if _, err := target.Patch(r.Context(), obj.GetName(), types.ApplyPatchType, payload, opts); err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, applyResult{
		Kind: kind.Kind, Name: obj.GetName(), Action: action, Cluster: c.cluster,
	})
}

// joinCluster returns the values that register a new cluster with this hub.
//
// It writes nothing: registration is a GitOps operation on the hub's own
// cluster, and a hub that minted credentials over HTTP would be an
// authentication server it was never meant to be. The response is the exact
// Helm values an operator commits.
func (h *Hub) joinCluster(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED", message: err.Error()})
		return
	}
	if p.KeyID == "" && len(p.Workspaces) > 0 {
		// A tenant key may not mint a cluster registration.
		writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN",
			message: "this key is scoped to tenant workspaces and cannot register a cluster",
			hint:    "use an administrative key"})
		return
	}
	name := r.URL.Query().Get("name")
	if name == "" {
		writeErr(w, badRequest("missing name", "POST /api/v1/clusters/join?name=beijing-gpu"))
		return
	}

	var existing clusterv1alpha1.ManagedCluster
	if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &existing); err == nil {
		writeErr(w, &apiError{status: http.StatusConflict, code: "ALREADY_JOINED",
			message: "cluster " + name + " is already registered"})
		return
	}

	// The token is the one credential with no prior relationship, so it is
	// single-use and time-boxed. Values carry it because that is what the
	// design asks an operator to commit; it is worthless after the first
	// agent dials, which is the point.
	token, expires, err := h.tokens.issue(name, time.Now())
	if err != nil {
		writeErr(w, &apiError{status: http.StatusInternalServerError, code: "TOKEN_FAILED", message: err.Error()})
		return
	}
	values := map[string]any{
		"name": name,
		"agent": map[string]any{
			"enabled":        true,
			"hubURL":         hubURLFor(r),
			"clusterName":    name,
			"bootstrapToken": token,
		},
	}
	next := []string{
		"helm install kp-cluster oci://ghcr.io/scclabs/charts/kp-cluster -n kubeport-system --create-namespace -f values.yaml",
		"kubectl get managedcluster " + name + " -w   # in the hub cluster",
	}
	if h.agentCA == nil {
		next = append(next, "the hub has no agent CA (--tunnel-tls-ca), so the agent cannot enroll; install its certificate secret out of band")
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"name":      name,
		"values":    values,
		"expiresAt": expires.UTC().Format(time.RFC3339),
		"nextSteps": next,
	})
}

// hubURLFor reconstructs the hub's public base URL from the request, honoring
// a proxy that terminates TLS in front of it.
func hubURLFor(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	if proto := r.Header.Get("X-Forwarded-Proto"); proto != "" {
		scheme = proto
	}
	host := r.Host
	if fwd := r.Header.Get("X-Forwarded-Host"); fwd != "" {
		host = fwd
	}
	return scheme + "://" + host
}

func ptr[T any](v T) *T { return &v }
