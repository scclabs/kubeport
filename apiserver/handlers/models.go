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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// ModelsCollection handles /v1/namespaces/{namespace}/models[/{name}[:cache]] and :export.
func (h *Handler) ModelsCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "models") {
		return
	}

	if strings.HasSuffix(r.URL.Path, "/models:export") {
		if r.Method != http.MethodPost {
			h.writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		h.exportModel(w, r, p, ns)
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		items := h.loadModelViews(r.Context(), ns)
		h.writeJSON(w, http.StatusOK, map[string]any{"kind": "Model", "items": items, "total": len(items)})
	case r.Method == http.MethodPost && name == "":
		h.registerModel(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		h.getModel(w, r, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "cache":
		h.cacheModel(w, r, p, ns, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteModelResource(w, r, p, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) loadModelViews(ctx context.Context, ns string) []domainv1.ModelView {
	var repos, artifacts, caches []unstructured.Unstructured
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelrepositories") {
		repos, _ = h.deps.Cache.List(ctx, cache.GVRModelRepos, ns)
	}
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelartifacts") {
		artifacts, _ = h.deps.Cache.ListFresh(ctx, cache.GVRModelArtifacts, ns)
	}
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelcaches") {
		caches, _ = h.deps.Cache.ListFresh(ctx, cache.GVRModelCaches, ns)
	}
	return compiler.AggregateModelsView(repos, artifacts, caches)
}

func (h *Handler) registerModel(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	if !h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelartifacts") {
		h.writeErr(w, &api.Error{
			Status:  http.StatusNotImplemented,
			Code:    api.CodeCapabilityDisabled,
			Message: "ModelArtifact CRD is not installed on this cluster",
			Hint:    "enable the modelhub operator subchart in charts/kubeport",
		})
		return
	}
	var req domainv1.ModelRegisterRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	obj, err := compiler.CompileModelArtifact(ns, &req, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	created, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRModelArtifacts, ns, obj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	views := compiler.AggregateModelsView(nil, []unstructured.Unstructured{*created}, nil)
	out := domainv1.ModelView{Name: created.GetName(), Namespace: ns, CacheState: "Uncached"}
	if len(views) > 0 {
		out = views[0]
	}
	h.writeCreatedOrReplay(w, replayed, out)
}

func (h *Handler) getModel(w http.ResponseWriter, r *http.Request, ns, name string) {
	items := h.loadModelViews(r.Context(), ns)
	for i := range items {
		if items[i].Name == name || items[i].CacheName == name {
			h.writeJSON(w, http.StatusOK, items[i])
			return
		}
	}
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelexports") {
		if exp, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRModelExports, ns, name); err == nil && exp != nil {
			h.writeJSON(w, http.StatusOK, compiler.ProjectModelExportView(exp))
			return
		}
	}
	h.writeErr(w, api.NotFound("model or export "+name+" not found in namespace "+ns, "list models with GET /v1/namespaces/"+ns+"/models"))
}

func (h *Handler) cacheModel(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	if !h.requireFeature(w, r, "modelMounts") {
		return
	}
	var req domainv1.ModelCacheRequest
	if err := h.readOptionalJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	var artifact *unstructured.Unstructured
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelartifacts") {
		if a, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRModelArtifacts, ns, name); err == nil {
			artifact = a
		}
	}
	mcObj, err := compiler.CompileModelCache(ns, name, &req, artifact, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if _, err := exec.ApplyCore(r.Context(), cache.GVRModelCaches, ns, mcObj); err != nil {
		h.writeErr(w, err)
		return
	}
	items := h.loadModelViews(r.Context(), ns)
	for i := range items {
		if items[i].Name == name || items[i].CacheName == mcObj.GetName() {
			h.writeJSON(w, http.StatusOK, items[i])
			return
		}
	}
	h.writeJSON(w, http.StatusOK, domainv1.ModelView{
		Name:       name,
		Namespace:  ns,
		CacheName:  mcObj.GetName(),
		CacheState: "Caching",
	})
}

func (h *Handler) exportModel(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	if !h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelexports") {
		h.writeErr(w, &api.Error{
			Status:  http.StatusNotImplemented,
			Code:    api.CodeCapabilityDisabled,
			Message: "ModelExport CRD is not installed on this cluster",
			Hint:    "enable modelhub operator in charts/kubeport",
		})
		return
	}
	var req domainv1.ModelExportRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if err := h.validateActiveVolumes(r.Context(), ns, []string{req.SourceVolume}, false, "", 1); err != nil {
		h.writeErr(w, err)
		return
	}
	expObj, err := compiler.CompileModelExport(ns, &req, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	created, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRModelExports, ns, expObj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeCreatedOrReplay(w, replayed, compiler.ProjectModelExportView(created))
}

func (h *Handler) deleteModelResource(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	deleted := false
	if h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelcaches") {
		if d, dErr := exec.DeleteIfExists(r.Context(), cache.GVRModelCaches, ns, name); dErr == nil && d {
			deleted = true
		} else if dErr != nil && !apierrors.IsNotFound(dErr) {
			h.writeErr(w, dErr)
			return
		}
	}
	if !deleted && h.deps.Cache.HasKind("modelhub.scclabs.dev", "modelexports") {
		if d, dErr := exec.DeleteIfExists(r.Context(), cache.GVRModelExports, ns, name); dErr == nil && d {
			deleted = true
		} else if dErr != nil && !apierrors.IsNotFound(dErr) {
			h.writeErr(w, dErr)
			return
		}
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"name": name, "namespace": ns, "deleted": deleted})
}
