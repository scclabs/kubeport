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
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	headerIdemKey = "X-Kubeport-Idempotency-Key"
	maxBody       = 16 << 20
)

type call struct {
	principal *identity.Principal
	cluster   string
	namespace string
}

func (s *Server) resolveCall(r *http.Request) (*call, error) {
	p, err := s.authenticate(r)
	if err != nil {
		return nil, api.Unauthenticated(err.Error(), "run `"+s.cliBinary()+" auth login`")
	}
	cluster := r.Header.Get(api.HeaderCluster)
	if cluster == "" {
		cluster = r.URL.Query().Get("cluster")
	}
	ns := resolveRequestedNamespace(r)
	return s.resolveScope(r.Context(), p, cluster, ns)
}

func (s *Server) resolveScope(_ context.Context, p *identity.Principal, cluster, ns string) (*call, error) {
	if cluster == "" {
		cluster = s.cfg.ClusterName
	}
	if cluster != s.cfg.ClusterName {
		return nil, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", s.cfg.ClusterName),
		)
	}
	return &call{principal: p, cluster: cluster, namespace: ns}, nil
}

func (s *Server) checkMutationAllowed(kind *kinds.Kind) error {
	if kind.ReadOnly {
		return api.Forbidden(kind.Kind+" is read-only through this API gateway", "")
	}
	if kind.Group == "" && kind.Kind == "Pod" && !s.cfg.AllowRawPods {
		return api.Forbidden(
			"raw Pod mutation is disabled on this API server",
			"manage workloads via higher-level CRDs or enable --allow-raw-pods",
		)
	}
	return nil
}

func (s *Server) serveKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	action := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name, action = name[:i], name[i+1:]
	}
	ns := namespaceFor(kind, c, r)

	// Enforce fail-closed namespace authorization for any namespaced resource.
	if kind.Namespaced {
		if ns == "" {
			if !c.principal.AllowsNamespace("*") {
				writeErr(w, api.Forbidden("caller "+c.principal.QualifiedUser()+" cannot list "+kind.Plural+" across all namespaces", "pass a permitted namespace with -n / X-Kubeport-Namespace"))
				return
			}
			if name != "" || (r.Method != http.MethodGet && r.Method != http.MethodHead) {
				writeErr(w, &api.Error{
					Status:  http.StatusBadRequest,
					Code:    "NAMESPACE_REQUIRED",
					Message: "namespace is required for a namespaced resource",
					Hint:    "use /v1/namespaces/{namespace}/" + kind.Plural + ", pass -n / --namespace, or set X-Kubeport-Namespace",
				})
				return
			}
		} else if !c.principal.AllowsNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+c.principal.QualifiedUser()+" is not allowed in namespace "+ns, ""))
			return
		}
	}

	if err := s.requireNamespaceExists(r.Context(), c.cluster, ns); err != nil {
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
		s.listKind(w, r, c, kind, sc, target)
	case r.Method == http.MethodGet && action == "logs":
		s.streamLogs(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet:
		obj, getErr := target.Get(r.Context(), name, metav1.GetOptions{})
		if getErr != nil {
			writeErr(w, FromAPI(getErr))
			return
		}
		writeJSON(w, http.StatusOK, obj)
	case r.Method == http.MethodPost && action == "exec":
		s.execWorkload(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action != "":
		if err := s.checkMutationAllowed(kind); err != nil {
			writeErr(w, err)
			return
		}
		s.actKind(w, r, kind, target, name, action)
	case r.Method == http.MethodPost:
		if err := s.checkMutationAllowed(kind); err != nil {
			writeErr(w, err)
			return
		}
		s.createKind(w, r, c, kind, sc, res, ns)
	case r.Method == http.MethodPatch && name != "" && action == "":
		if err := s.checkMutationAllowed(kind); err != nil {
			writeErr(w, err)
			return
		}
		s.patchKind(w, r, kind, target, name, ns)
	case r.Method == http.MethodPatch:
		writeErr(w, api.BadRequest("PATCH requires a resource name and no :action suffix", "PATCH /v1/namespaces/{ns}/{collection}/{name}"))
	case r.Method == http.MethodDelete && name == "":
		writeErr(w, api.MethodNotAllowed(r.Method))
	case r.Method == http.MethodDelete:
		if err := s.checkMutationAllowed(kind); err != nil {
			writeErr(w, err)
			return
		}
		delErr := target.Delete(r.Context(), name, metav1.DeleteOptions{})
		if apierrors.IsNotFound(delErr) {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
			return
		}
		if delErr != nil {
			writeErr(w, FromAPI(delErr))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind.Kind, "name": name, "namespace": ns})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (s *Server) listKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, sc *scoped, res dynamic.ResourceInterface) {
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := res.List(r.Context(), opts)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	scopeFilter := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("scope")))
	kubeportScope := kind.Group == "" && kind.Kind == "Namespace" && scopeFilter == "kubeport"
	if kubeportScope {
		list.Items = s.filterKubeportNamespaces(r.Context(), c, sc, list.Items)
	}
	if r.URL.Query().Get("view") == "full" {
		writeJSON(w, http.StatusOK, list)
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
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) createKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, _ *scoped, res dynamic.NamespaceableResourceInterface, ns string) {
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
	if kind.Namespaced {
		if ns == "" {
			writeErr(w, api.BadRequest("namespaced kind "+kind.Kind+" needs a namespace",
				"pass -n / --namespace or use /v1/namespaces/{ns}/"+kind.Plural))
			return
		}
		if metaNS := strings.TrimSpace(obj.GetNamespace()); metaNS != "" && metaNS != ns {
			writeErr(w, api.BadRequest(
				fmt.Sprintf("metadata.namespace %q does not match target namespace %q", metaNS, ns),
				"omit metadata.namespace or match "+ns,
			))
			return
		}
		obj.SetNamespace(ns)
		target = res.Namespace(ns)
	}
	if err := sanitizeAndBindManifest(obj, true); err != nil {
		writeErr(w, err)
		return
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

func (s *Server) patchKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, target dynamic.ResourceInterface, name, ns string) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	jsonRaw := raw
	if !json.Valid(raw) {
		converted, convErr := yaml.YAMLToJSON(raw)
		if convErr != nil {
			writeErr(w, api.BadRequest("patch body is neither JSON nor YAML: "+convErr.Error(), ""))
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
		writeErr(w, api.BadRequest("patch body cannot be empty", `provide at least one field, e.g. {"spec":{"suspend":true}}`))
		return
	}

	if extLabels := extractExternalLabelsField(patchDoc["externalLabels"]); len(extLabels) > 0 {
		if err := validateExternalLabels(extLabels); err != nil {
			writeErr(w, err)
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
			writeErr(w, api.BadRequest(
				fmt.Sprintf("metadata.name %q does not match path name %q", metaName, name),
				"omit metadata.name or match "+name,
			))
			return
		}
		if kind.Namespaced && ns != "" {
			if metaNS, ok := meta["namespace"].(string); ok && metaNS != "" && metaNS != ns {
				writeErr(w, api.BadRequest(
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
		writeErr(w, api.BadRequest("patch body contains no mutable fields", "provide at least one field under spec or metadata.labels/annotations"))
		return
	}

	patchBytes, err := json.Marshal(patchDoc)
	if err != nil {
		writeErr(w, api.BadRequest("encode patch: "+err.Error(), ""))
		return
	}
	patched, err := target.Patch(r.Context(), name, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+s.cliBinary()+" get "+kind.Plural+"` to see what exists"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, patched)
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

func (s *Server) actKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface, name, action string) {
	patch, err := actionPatch(r, action)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := res.Patch(r.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+s.cliBinary()+" get "+kind.Plural+"` to see what exists"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

func actionPatch(r *http.Request, action string) ([]byte, error) {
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

func namespaceFor(kind *kinds.Kind, c *call, r *http.Request) string {
	if !kind.Namespaced || kind.ClusterScoped {
		return ""
	}
	if ns := resolveRequestedNamespace(r); ns != "" {
		return ns
	}
	return c.namespace
}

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

func sanitizeAndBindManifest(obj *unstructured.Unstructured, stripOwnerFields bool) error {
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
		return validateExternalLabels(ext)
	}
	return nil
}

func validateExternalLabels(labels map[string]string) error {
	if err := wellknown.ValidateExternalLabels(labels); err != nil {
		return api.BadRequest(err.Error(), "")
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

// FromAPI maps a Kubernetes or api.Error into *api.Error.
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
