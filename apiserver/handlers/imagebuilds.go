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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// ImageBuildsCollection handles /v1/namespaces/{namespace}/imagebuilds[/{name}[:action]].
func (h *Handler) ImageBuildsCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "imageBuilds") {
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		h.listImageBuilds(w, r, ns)
	case r.Method == http.MethodPost && name == "":
		h.createImageBuild(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		h.getImageBuild(w, r, ns, name)
	case r.Method == http.MethodGet && name != "" && action == "logs":
		h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), "ImageBuild", cache.GVRImageBuilds, "ImageBuild"), name, ns)
	case r.Method == http.MethodPost && name != "" && action == "exec":
		h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), "ImageBuild", cache.GVRImageBuilds, "ImageBuild"), name, ns)
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.handleDiagnose(w, r, p, ns, "ImageBuild", cache.GVRImageBuilds, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteImageBuild(w, r, p, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) listImageBuilds(w http.ResponseWriter, r *http.Request, ns string) {
	items, err := h.deps.Cache.List(r.Context(), cache.GVRImageBuilds, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	prewarms := h.indexPrewarmsByBuild(r.Context(), ns)
	views := make([]domainv1.ImageBuildView, 0, len(items))
	for i := range items {
		ib := &items[i]
		views = append(views, compiler.ProjectImageBuildView(ib, prewarms[ib.GetName()]))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"kind": "ImageBuild", "items": views, "total": len(views)})
}

func (h *Handler) getImageBuild(w http.ResponseWriter, r *http.Request, ns, name string) {
	ib, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRImageBuilds, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	prewarms := h.indexPrewarmsByBuild(r.Context(), ns)
	h.writeJSON(w, http.StatusOK, compiler.ProjectImageBuildView(ib, prewarms[name]))
}

func (h *Handler) createImageBuild(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	var req domainv1.ImageBuildCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	caps := h.deps.Cache.Capabilities(r.Context())
	obj, err := compiler.CompileImageBuild(ns, &req, &caps.Defaults, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	created, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRImageBuilds, ns, obj, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeCreatedOrReplay(w, replayed, compiler.ProjectImageBuildView(created, ""))
}

func (h *Handler) deleteImageBuild(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	deleted, err := exec.DeleteIfExists(r.Context(), cache.GVRImageBuilds, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"name": name, "namespace": ns, "deleted": deleted})
}

func (h *Handler) indexPrewarmsByBuild(ctx context.Context, ns string) map[string]string {
	out := map[string]string{}
	if !h.deps.Cache.HasKind("devbox.scclabs.dev", "imageprewarms") {
		return out
	}
	list, _ := h.deps.Cache.List(ctx, cache.GVRImagePrewarms, "")
	for i := range list {
		pw := &list[i]
		lbl := pw.GetLabels()
		ann := pw.GetAnnotations()
		if lbl[wellknown.LabelParentKind] == "ImageBuild" && ann[wellknown.AnnotationParentNamespace] == ns {
			out[lbl[wellknown.LabelParentName]] = pw.GetName()
		}
	}
	return out
}

// ReconcileExtras converges post-build ImagePrewarm projections inside ns.
// It runs on the elected reconciler leader only (debounced informer events plus
// the periodic sweep), so reads never write: GET handlers just project state.
//
// Routing, rate limiting and LoRA adapters live on the InferenceService spec,
// so ImagePrewarm is the only remaining cross-operator projection swept here.
func (h *Handler) ReconcileExtras(ctx context.Context, ns string) error {
	if h.deps.Cache == nil || !h.deps.Cache.HasKind("imgbuild.scclabs.dev", "imagebuilds") {
		return nil
	}
	builds, err := h.deps.Cache.List(ctx, cache.GVRImageBuilds, ns)
	if err != nil {
		return err
	}
	for i := range builds {
		h.maybePrewarmBuild(ctx, &builds[i])
	}
	return nil
}

func (h *Handler) maybePrewarmBuild(ctx context.Context, ib *unstructured.Unstructured) {
	if !compiler.ShouldPrewarmImageBuild(ib) || !h.deps.Cache.HasKind("devbox.scclabs.dev", "imageprewarms") {
		return
	}
	phase, _, _ := unstructured.NestedString(ib.Object, "status", "phase")
	if phase != "Succeeded" {
		return
	}
	view := compiler.ProjectImageBuildView(ib, "")
	img := view.OutputImage
	if len(view.Images) > 0 && view.Images[0] != "" {
		img = view.Images[0]
	}
	if img == "" {
		return
	}
	pw := compiler.CompileImagePrewarm(ib.GetNamespace(), ib.GetName(), img)
	_, _ = h.systemSSA().ApplyProjection(ctx, cache.GVRImagePrewarms, "", pw)
}
