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

// Package raw implements the cluster-admin raw Kubernetes CRD escape hatch
// (/v1/raw/... and /v1/apply) and core fallback CRUD handlers.
package raw

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/ssa"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	// MaxBody bounds raw request body reads at 16 MiB.
	MaxBody               = 16 << 20
	headerIdemKey         = "X-Kubeport-Idempotency-Key"
	headerStandardIdemKey = "Idempotency-Key"
)

// Deps supplies server capabilities needed by raw handlers.
type Deps struct {
	ClusterName            string
	CLIBinary              string
	AllowRawPods           bool
	Authenticate           func(r *http.Request) (*identity.Principal, error)
	LookupKind             func(ctx context.Context, name string) (kinds.Kind, error)
	RequireNamespaceExists func(ctx context.Context, cluster, ns string) error
	DynamicFor             func(ctx context.Context, p *identity.Principal, cluster, ns string) (dynamic.Interface, error)
	KindsCatalog           func() *kinds.Catalog
	FilterKubeportNS       func(ctx context.Context, p *identity.Principal, items []unstructured.Unstructured) []unstructured.Unstructured
	StreamLogs             func(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, name, ns string)
	ExecWorkload           func(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, name, ns string)
	MapError               func(err error) *api.Error
}

// Handler serves /v1/raw/... (admin-only) and fallback collection endpoints.
type Handler struct {
	deps Deps
}

// NewHandler creates a Handler from deps.
func NewHandler(deps *Deps) *Handler {
	if deps == nil {
		return &Handler{}
	}
	return &Handler{deps: *deps}
}

// ServeRawNamespaceCollection handles /v1/raw/namespaces/{namespace}/{collection}[/{name}[:action]] (admin only).
func (h *Handler) ServeRawNamespaceCollection(w http.ResponseWriter, r *http.Request) {
	h.serveNamespaceCollection(w, r, true)
}

// ServeRawCollection handles /v1/raw/{collection}[/{name}[:action]] (admin only).
func (h *Handler) ServeRawCollection(w http.ResponseWriter, r *http.Request) {
	h.serveTopCollection(w, r, true)
}

// ServeNamespaceCollection handles fallback /v1/namespaces/{namespace}/{collection}[/{name}[:action]].
func (h *Handler) ServeNamespaceCollection(w http.ResponseWriter, r *http.Request) {
	h.serveNamespaceCollection(w, r, false)
}

// ServeCollection handles fallback /v1/{collection}[/{name}[:action]].
func (h *Handler) ServeCollection(w http.ResponseWriter, r *http.Request) {
	h.serveTopCollection(w, r, false)
}

func (h *Handler) serveNamespaceCollection(w http.ResponseWriter, r *http.Request, requireAdmin bool) {
	if ns := firstNonEmpty(chi.URLParam(r, "namespace"), chi.URLParam(r, "workspace")); ns != "" {
		r.Header.Set(api.HeaderNamespace, ns)
	}
	if cluster := r.URL.Query().Get("cluster"); cluster != "" && r.Header.Get(api.HeaderCluster) == "" {
		r.Header.Set(api.HeaderCluster, cluster)
	}
	h.serveKindByPath(w, r, chi.URLParam(r, "collection"), chi.URLParam(r, "*"), requireAdmin)
}

func (h *Handler) serveTopCollection(w http.ResponseWriter, r *http.Request, requireAdmin bool) {
	if cluster := r.URL.Query().Get("cluster"); cluster != "" && r.Header.Get(api.HeaderCluster) == "" {
		r.Header.Set(api.HeaderCluster, cluster)
	}
	if ns := r.URL.Query().Get("namespace"); ns != "" && r.Header.Get(api.HeaderNamespace) == "" {
		r.Header.Set(api.HeaderNamespace, ns)
	}
	if ws := r.URL.Query().Get("workspace"); ws != "" && r.Header.Get(api.HeaderNamespace) == "" && r.Header.Get(api.HeaderWorkspace) == "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	h.serveKindByPath(w, r, chi.URLParam(r, "collection"), chi.URLParam(r, "*"), requireAdmin)
}

func (h *Handler) serveKindByPath(w http.ResponseWriter, r *http.Request, kindName, tail string, requireAdmin bool) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if requireAdmin && !p.IsClusterAdmin() {
		h.writeErr(w, forbiddenRawError(p))
		return
	}
	found, err := h.deps.LookupKind(r.Context(), kindName)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	cluster := firstNonEmpty(r.Header.Get(api.HeaderCluster), r.URL.Query().Get("cluster"), h.deps.ClusterName)
	if cluster != h.deps.ClusterName {
		h.writeErr(w, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", h.deps.ClusterName),
		))
		return
	}
	tail = strings.Trim(tail, "/")
	if name, action, ok := strings.Cut(tail, "/"); ok && (action == "logs" || action == "exec") {
		tail = name + ":" + action
	}
	h.serveKind(w, r, p, cluster, &found, tail)
}

func (h *Handler) serveKind(w http.ResponseWriter, r *http.Request, p *identity.Principal, cluster string, kind *kinds.Kind, name string) {
	action := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name, action = name[:i], name[i+1:]
	}
	ns := ""
	if kind.Namespaced && !kind.ClusterScoped {
		ns = ResolveRequestedNamespace(r)
	}

	if kind.Namespaced {
		if ns == "" {
			if !p.AllowsNamespace("*") {
				h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" cannot list "+kind.Plural+" across all namespaces", "pass a permitted namespace with -n / X-Kubeport-Namespace"))
				return
			}
			if name != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				h.writeErr(w, &api.Error{
					Status:  http.StatusBadRequest,
					Code:    "NAMESPACE_REQUIRED",
					Message: "namespace is required for a namespaced resource",
					Hint:    "use /v1/namespaces/{namespace}/" + kind.Plural + ", pass -n / --namespace, or set X-Kubeport-Namespace",
				})
				return
			}
		} else if !p.AllowsNamespace(ns) {
			h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
			return
		}
	}

	if err := h.deps.RequireNamespaceExists(r.Context(), cluster, ns); err != nil {
		h.writeErr(w, err)
		return
	}

	dyn, err := h.deps.DynamicFor(r.Context(), p, cluster, ns)
	if err != nil {
		h.writeErr(w, h.mapErr(err))
		return
	}
	res := dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if ns != "" {
		target = res.Namespace(ns)
	}

	switch {
	case r.Method == http.MethodGet && name == "":
		h.listKind(w, r, p, kind, target)
	case r.Method == http.MethodGet && action == "logs":
		h.deps.StreamLogs(w, r, p, kind, name, ns)
	case r.Method == http.MethodGet:
		obj, getErr := target.Get(r.Context(), name, metav1.GetOptions{})
		if getErr != nil {
			h.writeErr(w, h.mapErr(getErr))
			return
		}
		api.WriteJSON(w, http.StatusOK, obj)
	case r.Method == http.MethodPost && action == "exec":
		h.deps.ExecWorkload(w, r, p, kind, name, ns)
	case r.Method == http.MethodPost && action != "":
		if err := h.CheckMutationAllowed(kind); err != nil {
			h.writeErr(w, err)
			return
		}
		h.actKind(w, r, kind, target, name, action)
	case r.Method == http.MethodPost:
		if err := h.CheckMutationAllowed(kind); err != nil {
			h.writeErr(w, err)
			return
		}
		h.createKind(w, r, p, kind, dyn, ns)
	case r.Method == http.MethodPatch && name != "" && action == "":
		if err := h.CheckMutationAllowed(kind); err != nil {
			h.writeErr(w, err)
			return
		}
		h.patchKind(w, r, kind, target, name, ns)
	case r.Method == http.MethodPatch:
		h.writeErr(w, api.BadRequest("PATCH requires a resource name and no :action suffix", "PATCH /v1/namespaces/{ns}/{collection}/{name}"))
	case r.Method == http.MethodDelete && name == "":
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	case r.Method == http.MethodDelete:
		if err := h.CheckMutationAllowed(kind); err != nil {
			h.writeErr(w, err)
			return
		}
		delErr := target.Delete(r.Context(), name, metav1.DeleteOptions{})
		if apierrors.IsNotFound(delErr) {
			api.WriteJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
			return
		}
		if delErr != nil {
			h.writeErr(w, h.mapErr(delErr))
			return
		}
		api.WriteJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind.Kind, "name": name, "namespace": ns})
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) listKind(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, res dynamic.ResourceInterface) {
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := res.List(r.Context(), opts)
	if err != nil {
		h.writeErr(w, h.mapErr(err))
		return
	}
	scopeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
	kubeportScope := kind.Group == "" && kind.Kind == "Namespace" && scopeFilter == "kubeport"
	if kubeportScope && h.deps.FilterKubeportNS != nil {
		list.Items = h.deps.FilterKubeportNS(r.Context(), p, list.Items)
	}
	if r.URL.Query().Get("view") == "full" {
		api.WriteJSON(w, http.StatusOK, list)
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, projectList(kind, &list.Items[i]))
	}
	resp := map[string]any{"kind": kind.Kind, "items": items, "total": len(items)}
	if kubeportScope {
		resp["scope"] = "kubeport"
	}
	api.WriteJSON(w, http.StatusOK, resp)
}

func (h *Handler) createKind(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, dyn dynamic.Interface, ns string) {
	body, err := ReadBody(r)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	idemKey := ReadIdempotencyKey(r)
	obj, err := DecodeObject(body, kind, idemKey)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if kind.Namespaced {
		if ns == "" {
			h.writeErr(w, api.BadRequest("namespaced kind "+kind.Kind+" needs a namespace",
				"pass -n / --namespace or use /v1/namespaces/{ns}/"+kind.Plural))
			return
		}
		if metaNS := strings.TrimSpace(obj.GetNamespace()); metaNS != "" && metaNS != ns {
			h.writeErr(w, api.BadRequest(
				fmt.Sprintf("metadata.namespace %q does not match target namespace %q", metaNS, ns),
				"omit metadata.namespace or match "+ns,
			))
			return
		}
		obj.SetNamespace(ns)
	}
	if err := SanitizeAndBindManifest(obj, true); err != nil {
		h.writeErr(w, err)
		return
	}
	if createdBy := SanitizeIdentity(p.QualifiedUser()); createdBy != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		if ann[wellknown.AnnotationCreatedBy] == "" {
			ann[wellknown.AnnotationCreatedBy] = createdBy
			obj.SetAnnotations(ann)
		}
	}

	reqHash := compiler.CanonicalJSONHash(body)
	compiler.SetIdempotencyAnnotations(obj, idemKey, reqHash)

	gvr := kinds.GVR(kind)
	var target dynamic.ResourceInterface = dyn.Resource(gvr)
	if kind.Namespaced {
		target = dyn.Resource(gvr).Namespace(ns)
	}

	if idemKey != "" {
		existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
		if getErr == nil && existing != nil {
			switch compiler.CheckIdempotency(existing, idemKey, reqHash) {
			case compiler.IdempotencyReplay:
				w.Header().Set("X-Idempotency-Replayed", "true")
				api.WriteJSON(w, http.StatusOK, existing)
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
	}

	created, err := target.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) && idemKey != "" {
			existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
			if getErr == nil {
				switch compiler.CheckIdempotency(existing, idemKey, reqHash) {
				case compiler.IdempotencyReplay:
					w.Header().Set("X-Idempotency-Replayed", "true")
					api.WriteJSON(w, http.StatusOK, existing)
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
		}
		h.writeErr(w, h.mapErr(err))
		return
	}
	api.WriteJSON(w, http.StatusCreated, created)
}

func (h *Handler) patchKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, target dynamic.ResourceInterface, name, ns string) {
	raw, err := ReadBody(r)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	jsonRaw := raw
	if !json.Valid(raw) {
		converted, convErr := yaml.YAMLToJSON(raw)
		if convErr != nil {
			h.writeErr(w, api.BadRequest("patch body is neither JSON nor YAML: "+convErr.Error(), ""))
			return
		}
		jsonRaw = converted
	}
	var patchDoc map[string]any
	if err := json.Unmarshal(jsonRaw, &patchDoc); err != nil {
		h.writeErr(w, api.BadRequest("decode patch body: "+err.Error(), ""))
		return
	}
	if len(patchDoc) == 0 {
		h.writeErr(w, api.BadRequest("patch body cannot be empty", `provide at least one field, e.g. {"spec":{"suspend":true}}`))
		return
	}
	if extLabels := ExtractExternalLabelsField(patchDoc["externalLabels"]); len(extLabels) > 0 {
		if err := ValidateExternalLabels(extLabels); err != nil {
			h.writeErr(w, err)
			return
		}
		mergePatchExternalLabels(patchDoc, extLabels)
	}
	delete(patchDoc, "externalLabels")
	delete(patchDoc, "status")
	delete(patchDoc, "apiVersion")
	delete(patchDoc, "kind")

	if meta, ok := patchDoc["metadata"].(map[string]any); ok {
		if metaName, ok := meta["name"].(string); ok && metaName != "" && metaName != name {
			h.writeErr(w, api.BadRequest(
				fmt.Sprintf("metadata.name %q does not match path name %q", metaName, name),
				"omit metadata.name or match "+name,
			))
			return
		}
		if kind.Namespaced && ns != "" {
			if metaNS, ok := meta["namespace"].(string); ok && metaNS != "" && metaNS != ns {
				h.writeErr(w, api.BadRequest(
					fmt.Sprintf("metadata.namespace %q does not match target namespace %q", metaNS, ns),
					"omit metadata.namespace or match "+ns,
				))
				return
			}
		}
		for _, k := range []string{"managedFields", "uid", "creationTimestamp", "generation", "selfLink", "finalizers", "ownerReferences", "resourceVersion"} {
			delete(meta, k)
		}
		if len(meta) == 0 {
			delete(patchDoc, "metadata")
		}
	}
	if len(patchDoc) == 0 {
		h.writeErr(w, api.BadRequest("patch body contains no mutable fields", "provide at least one field under spec or metadata.labels/annotations"))
		return
	}
	patchBytes, err := json.Marshal(patchDoc)
	if err != nil {
		h.writeErr(w, api.BadRequest("encode patch: "+err.Error(), ""))
		return
	}
	patched, err := target.Patch(r.Context(), name, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			h.writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+h.cliBin()+" get "+kind.Plural+"` to see what exists"))
			return
		}
		h.writeErr(w, h.mapErr(err))
		return
	}
	api.WriteJSON(w, http.StatusOK, patched)
}

func (h *Handler) actKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface, name, action string) {
	patch, err := ActionPatch(r, action)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	obj, err := res.Patch(r.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			h.writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+h.cliBin()+" get "+kind.Plural+"` to see what exists"))
			return
		}
		h.writeErr(w, h.mapErr(err))
		return
	}
	api.WriteJSON(w, http.StatusOK, obj)
}

type applyRequest struct {
	Manifest string `json:"manifest"`
	Cluster  string `json:"cluster,omitempty"`
}

type applyResult struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Action    string `json:"action"`
	Cluster   string `json:"cluster"`
	DryRun    bool   `json:"dryRun,omitempty"`
}

// ServeApply serves raw multi-document YAML/JSON Server-Side Apply (cluster admin only).
func (h *Handler) ServeApply(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if !p.IsClusterAdmin() {
		h.writeErr(w, forbiddenRawError(p))
		return
	}
	pathNS := firstNonEmpty(chi.URLParam(r, "namespace"), chi.URLParam(r, "workspace"))
	if pathNS != "" {
		if hdrNS := strings.TrimSpace(r.Header.Get(api.HeaderNamespace)); hdrNS != "" && hdrNS != pathNS {
			h.writeErr(w, api.BadRequest(
				fmt.Sprintf("header %s %q disagrees with path namespace %q", api.HeaderNamespace, hdrNS, pathNS),
				"omit "+api.HeaderNamespace+" or match the URL namespace",
			))
			return
		}
		if !p.AllowsNamespace(pathNS) {
			h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+pathNS, ""))
			return
		}
	}
	raw, err := ReadBody(r)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	var req applyRequest
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.Manifest) == "" {
		req.Manifest = string(raw)
	}
	cluster := firstNonEmpty(req.Cluster, r.Header.Get(api.HeaderCluster), h.deps.ClusterName)
	if cluster != h.deps.ClusterName {
		h.writeErr(w, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", h.deps.ClusterName),
		))
		return
	}
	ns := ResolveRequestedNamespace(r)
	dryRun := IsDryRun(r)

	docs, err := decodeMultiDocuments(req.Manifest)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	dyn, err := h.deps.DynamicFor(r.Context(), p, cluster, ns)
	if err != nil {
		h.writeErr(w, h.mapErr(err))
		return
	}

	idemKey := ReadIdempotencyKey(r)
	reqHash := compiler.CanonicalJSONHash(raw)

	results := make([]applyResult, 0, len(docs))
	for i := range docs {
		res, appErr := h.applyOneObject(r, p, dyn, cluster, ns, &docs[i], idemKey, reqHash, dryRun)
		if appErr != nil {
			h.writeErr(w, appErr)
			return
		}
		results = append(results, res)
	}

	if len(results) == 1 {
		api.WriteJSON(w, http.StatusOK, results[0])
		return
	}
	api.WriteJSON(w, http.StatusOK, map[string]any{"items": results, "total": len(results)})
}

func (h *Handler) applyOneObject(
	r *http.Request,
	p *identity.Principal,
	dyn dynamic.Interface,
	cluster, targetNS string,
	obj *unstructured.Unstructured,
	idemKey, reqHash string,
	dryRun bool,
) (applyResult, error) {
	kindLookup := obj.GetKind()
	if grp := obj.GroupVersionKind().Group; grp != "" && kindLookup != "" {
		kindLookup = grp + "/" + kindLookup
	}
	found, err := h.deps.LookupKind(r.Context(), kindLookup)
	if err != nil {
		return applyResult{}, err
	}
	kind := &found
	if err := h.CheckMutationAllowed(kind); err != nil {
		return applyResult{}, err
	}
	if obj.GetName() == "" {
		return applyResult{}, api.BadRequest("manifest has no metadata.name", "")
	}
	if extLabels := ExtractExternalLabelsField(obj.Object["externalLabels"]); len(extLabels) > 0 {
		if err := ValidateExternalLabels(extLabels); err != nil {
			return applyResult{}, err
		}
		obj.SetAnnotations(wellknown.ApplyExternalLabels(obj.GetAnnotations(), extLabels))
	}
	delete(obj.Object, "externalLabels")

	objNS := obj.GetNamespace()
	if kind.Namespaced {
		if objNS == "" {
			if targetNS == "" {
				return applyResult{}, api.BadRequest("manifest for "+kind.Kind+" has no namespace and no namespace was selected",
					"set metadata.namespace, -n/--namespace, or X-Kubeport-Namespace")
			}
			objNS = targetNS
			obj.SetNamespace(objNS)
		} else if targetNS != "" && objNS != targetNS {
			return applyResult{}, api.BadRequest(
				fmt.Sprintf("manifest metadata.namespace %q disagrees with target namespace %q", objNS, targetNS),
				"omit X-Kubeport-Namespace or match metadata.namespace",
			)
		}
		if !p.AllowsNamespace(objNS) {
			return applyResult{}, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+objNS, "")
		}
	}
	if err := SanitizeAndBindManifest(obj, false); err != nil {
		return applyResult{}, err
	}

	gvr := kinds.GVR(kind)
	var target dynamic.ResourceInterface = dyn.Resource(gvr)
	if kind.Namespaced {
		target = dyn.Resource(gvr).Namespace(objNS)
	}

	action := "configured"
	if existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{}); apierrors.IsNotFound(getErr) {
		action = "created"
	} else if getErr == nil && idemKey != "" {
		if compiler.CheckIdempotency(existing, idemKey, reqHash) == compiler.IdempotencyConflict {
			return applyResult{}, &api.Error{
				Status:  http.StatusConflict,
				Code:    api.CodeIdempotencyConflict,
				Message: "Idempotency-Key was already used with a different request payload",
				Hint:    "generate a fresh Idempotency-Key for a different request",
			}
		}
	}

	compiler.SetIdempotencyAnnotations(obj, idemKey, reqHash)
	exec := ssa.NewExecutor(dyn)
	applied, err := exec.Apply(r.Context(), gvr, objNS, obj, wellknown.FieldManagerCore, dryRun)
	if err != nil {
		return applyResult{}, h.mapErr(err)
	}
	return applyResult{
		Kind:      applied.GetKind(),
		Name:      applied.GetName(),
		Namespace: applied.GetNamespace(),
		Action:    action,
		Cluster:   cluster,
		DryRun:    dryRun,
	}, nil
}

// CheckMutationAllowed rejects writes to read-only resources or raw Pods when disallowed.
func (h *Handler) CheckMutationAllowed(kind *kinds.Kind) error {
	if kind.ReadOnly {
		return api.Forbidden(kind.Kind+" is read-only through this API gateway", "")
	}
	if kind.Group == "" && kind.Kind == "Pod" && !h.deps.AllowRawPods {
		return api.Forbidden(
			"raw Pod mutation is disabled on this API server",
			"manage workloads via higher-level CRDs or enable --allow-raw-pods",
		)
	}
	return nil
}

func (h *Handler) caller(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, err := h.deps.Authenticate(r)
	if err != nil {
		h.writeErr(w, api.Unauthenticated(err.Error(), "run `"+h.cliBin()+" auth login`"))
		return nil, false
	}
	return p, true
}

func (h *Handler) cliBin() string {
	if h.deps.CLIBinary != "" {
		return h.deps.CLIBinary
	}
	return "kpctl"
}

func (h *Handler) mapErr(err error) *api.Error {
	if h.deps.MapError != nil {
		return h.deps.MapError(err)
	}
	return &api.Error{Status: http.StatusBadGateway, Code: api.CodeClusterError, Message: err.Error(), Retryable: true}
}

func (h *Handler) writeErr(w http.ResponseWriter, err error) {
	api.WriteErr(w, err, h.deps.MapError)
}

func forbiddenRawError(p *identity.Principal) *api.Error {
	return &api.Error{
		Status:  http.StatusForbidden,
		Code:    api.CodeForbiddenRawAccess,
		Message: "caller " + p.QualifiedUser() + " lacks cluster-admin privileges for raw CRD passthrough",
		Hint:    "use the domain orchestration endpoints under /v1/namespaces/{namespace}/...",
	}
}

// ResolveRequestedNamespace extracts namespace from chi URL params, headers, or query params.
func ResolveRequestedNamespace(r *http.Request) string {
	for _, v := range []string{
		chi.URLParam(r, "namespace"),
		chi.URLParam(r, "workspace"),
		r.Header.Get(api.HeaderNamespace),
		r.URL.Query().Get("namespace"),
		r.Header.Get(api.HeaderWorkspace),
		r.URL.Query().Get("workspace"),
	} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// ReadIdempotencyKey extracts Idempotency-Key or X-Kubeport-Idempotency-Key.
func ReadIdempotencyKey(r *http.Request) string {
	if v := strings.TrimSpace(r.Header.Get(headerStandardIdemKey)); v != "" {
		return v
	}
	return strings.TrimSpace(r.Header.Get(headerIdemKey))
}

// IsDryRun reports whether ?dryRun=true|1|all is set.
func IsDryRun(r *http.Request) bool {
	v := strings.TrimSpace(r.URL.Query().Get("dryRun"))
	return strings.EqualFold(v, "true") || v == "1" || strings.EqualFold(v, "all")
}

// ReadBody reads a required JSON/YAML request body bounded by MaxBody.
func ReadBody(r *http.Request) ([]byte, error) {
	raw, err := ReadBodyOptional(r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, api.BadRequest("empty body", "pipe a JSON or YAML manifest on stdin")
	}
	return raw, nil
}

// ReadBodyOptional reads an optional request body bounded by MaxBody.
func ReadBodyOptional(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, nil
	}
	defer func() { _ = r.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r.Body, MaxBody+1))
	if err != nil {
		return nil, api.BadRequest("read body: "+err.Error(), "")
	}
	if len(raw) > MaxBody {
		return nil, &api.Error{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: fmt.Sprintf("request body exceeds %d bytes", MaxBody),
		}
	}
	return raw, nil
}

// DecodeObject parses a raw JSON/YAML object into an Unstructured manifest for kind.
func DecodeObject(raw []byte, kind *kinds.Kind, idemKey string) (*unstructured.Unstructured, error) {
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

	extLabels := ExtractExternalLabelsField(doc["externalLabels"])

	obj := &unstructured.Unstructured{Object: doc}
	if _, hasSpec := doc["spec"]; !hasSpec {
		if _, hasMeta := doc["metadata"]; !hasMeta {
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
			if nsStr, ok := doc["namespace"].(string); ok && nsStr != "" {
				obj.SetNamespace(nsStr)
			}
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
		obj.SetAPIVersion(kind.APIVersion())
	}
	if obj.GetKind() == "" {
		obj.SetKind(kind.Kind)
	}
	if len(extLabels) > 0 {
		if err := ValidateExternalLabels(extLabels); err != nil {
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

// SanitizeAndBindManifest strips server-managed metadata and status fields.
func SanitizeAndBindManifest(obj *unstructured.Unstructured, stripOwnerFields bool) error {
	if obj == nil {
		return nil
	}
	delete(obj.Object, "status")
	if meta, ok := obj.Object["metadata"].(map[string]any); ok {
		for _, k := range []string{"managedFields", "uid", "creationTimestamp", "generation", "selfLink"} {
			delete(meta, k)
		}
		if stripOwnerFields {
			delete(meta, "finalizers")
			delete(meta, "ownerReferences")
		}
	}
	if ext := wellknown.ExtractExternalLabels(obj.GetAnnotations()); len(ext) > 0 {
		return ValidateExternalLabels(ext)
	}
	return nil
}

// ActionPatch converts a generic :action payload into a JSON Merge Patch.
func ActionPatch(r *http.Request, action string) ([]byte, error) {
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
		spec["suspend"] = true
		if reason, ok := body["reason"].(string); ok && strings.TrimSpace(reason) != "" {
			annotations = map[string]any{wellknown.AnnotationSuspendReason: strings.TrimSpace(reason)}
		}
	case "start", "resume", "unsuspend", "unfreeze":
		spec["suspend"] = false
		annotations = map[string]any{wellknown.AnnotationSuspendReason: nil}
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
	case "enable":
		spec["disabled"] = false
	case "disable":
		spec["disabled"] = true
	case "release":
		spec["released"] = true
	default:
		return nil, api.BadRequest("unknown action :"+action,
			"supported generic actions: suspend, unsuspend, stop, start, pause, unpause, scale, enable, disable")
	}
	patch := map[string]any{"spec": spec}
	if len(annotations) > 0 {
		patch["metadata"] = map[string]any{"annotations": annotations}
	}
	return json.Marshal(patch)
}

// ValidateExternalLabels enforces bounded key/value limits on externalLabels.
func ValidateExternalLabels(labels map[string]string) error {
	if err := wellknown.ValidateExternalLabels(labels); err != nil {
		return api.BadRequest(err.Error(), "")
	}
	return nil
}

// ExtractExternalLabelsField extracts string pairs from an untyped externalLabels map.
func ExtractExternalLabelsField(v any) map[string]string {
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

// SanitizeIdentity formats a principal identifier for Kubernetes annotations.
func SanitizeIdentity(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out = append(out, r)
		case r == '-', r == '_', r == '.', r == '@', r == ':':
			out = append(out, r)
		default:
			out = append(out, '-')
		}
	}
	if len(out) == 0 {
		return "anonymous"
	}
	return string(out)
}

func mergePatchExternalLabels(patchDoc map[string]any, extLabels map[string]string) {
	meta, _ := patchDoc["metadata"].(map[string]any)
	if meta == nil {
		meta = map[string]any{}
		patchDoc["metadata"] = meta
	}
	existingAnn := map[string]string{}
	annMap := map[string]any{}
	if rawAnn, ok := meta["annotations"].(map[string]any); ok {
		for k, v := range rawAnn {
			annMap[k] = v
			if sv, ok := v.(string); ok {
				existingAnn[k] = sv
			}
		}
	}
	for k, v := range wellknown.ApplyExternalLabels(existingAnn, extLabels) {
		annMap[k] = v
	}
	meta["annotations"] = annMap
}

func decodeMultiDocuments(manifest string) ([]unstructured.Unstructured, error) {
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader([]byte(manifest)), 4096)
	var docs []unstructured.Unstructured
	for {
		var rawObj map[string]any
		err := dec.Decode(&rawObj)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, api.BadRequest("manifest is not valid YAML/JSON: "+err.Error(), "")
		}
		if len(rawObj) == 0 {
			continue
		}
		docs = append(docs, unstructured.Unstructured{Object: rawObj})
	}
	if len(docs) == 0 {
		return nil, api.BadRequest("manifest is empty", "provide a YAML or JSON object")
	}
	return docs, nil
}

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
	if ann := u.GetAnnotations(); ann != nil {
		if createdBy := strings.TrimSpace(ann[wellknown.AnnotationCreatedBy]); createdBy != "" {
			out["createdBy"] = createdBy
		}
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

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
