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

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// InferenceServicesCollection handles /v1/namespaces/{namespace}/inferenceservices[/{name}[:action]].
func (h *Handler) InferenceServicesCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "inferences") {
		return
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		h.listInferenceServices(w, r, ns)
	case r.Method == http.MethodPost && name == "":
		h.createInferenceService(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		h.getInferenceService(w, r, ns, name)
	case (r.Method == http.MethodPatch || r.Method == http.MethodPut) && name != "" && action == "":
		h.patchInferenceService(w, r, p, ns, name)
	case r.Method == http.MethodGet && name != "" && action == "logs":
		h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), "InferenceService", cache.GVRInferenceSvcs, "InferenceService"), name, ns)
	case r.Method == http.MethodPost && name != "" && action == "exec":
		h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), "InferenceService", cache.GVRInferenceSvcs, "InferenceService"), name, ns)
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.handleDiagnose(w, r, p, ns, "InferenceService", cache.GVRInferenceSvcs, name)
	case r.Method == http.MethodPost && name != "" && action == "scale":
		h.scaleInferenceService(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && (action == "suspend" || action == "unsuspend"):
		h.toggleInferenceSuspend(w, r, p, ns, name, action == "suspend")
	case r.Method == http.MethodPost && name != "" && action == "rollout":
		h.rolloutInferenceService(w, r, p, ns, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteNamespacedGVR(w, r, p, cache.GVRInferenceSvcs, ns, name)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) listInferenceServices(w http.ResponseWriter, r *http.Request, ns string) {
	items, err := h.deps.Cache.List(r.Context(), cache.GVRInferenceSvcs, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())

	views := make([]domainv1.InferenceView, 0, len(items))
	for i := range items {
		views = append(views, compiler.ProjectInferenceView(&items[i], pc.IngressDomain, pc.IngressPort))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"kind": "InferenceService", "items": views, "total": len(views)})
}

func (h *Handler) getInferenceService(w http.ResponseWriter, r *http.Request, ns, name string) {
	svc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRInferenceSvcs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, compiler.ProjectInferenceView(svc, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) createInferenceService(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	var req domainv1.InferenceCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	bundle, err := h.prepareInferenceBundle(r.Context(), p, ns, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	createdCore, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRInferenceSvcs, ns, bundle.Core, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if replayed {
		pc := h.deps.Cache.PlatformConfig(r.Context())
		h.writeCreatedOrReplay(w, true, compiler.ProjectInferenceView(createdCore, pc.IngressDomain, pc.IngressPort))
		return
	}

	applied, err := exec.ApplyInstanceType(r.Context(), cache.GVRInferenceSvcs, ns, bundle.InstanceType)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeCreatedOrReplay(w, false, compiler.ProjectInferenceView(applied, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) patchInferenceService(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	bodyBytes, err := api.ReadBody(r)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	var rawMap map[string]any
	if err := json.Unmarshal(bodyBytes, &rawMap); err != nil {
		h.writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
		return
	}

	existing, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRInferenceSvcs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	req := compiler.HydrateInferenceRequest(existing)
	if err := api.UnmarshalBodyStrict(bodyBytes, &req); err != nil {
		h.writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
		return
	}
	req.Name = name
	// null explicitly clears a projected companion; omitting a field preserves it.
	if v, ok := rawMap["rateLimit"]; ok && v == nil {
		req.RateLimit = nil
	}
	if v, ok := rawMap["route"]; ok && v == nil {
		req.Route = nil
	}
	if v, ok := rawMap["loraAdapters"]; ok && v == nil {
		req.LoRAAdapters = nil
	}

	bundle, err := h.prepareInferenceBundle(r.Context(), p, ns, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if _, err := exec.ApplyCore(r.Context(), cache.GVRInferenceSvcs, ns, bundle.Core); err != nil {
		h.writeErr(w, err)
		return
	}
	applied, err := exec.ApplyInstanceType(r.Context(), cache.GVRInferenceSvcs, ns, bundle.InstanceType)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, compiler.ProjectInferenceView(applied, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) scaleInferenceService(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.InferenceScaleRequest
	if _, _, err := h.readJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	if req.Replicas < 0 {
		h.writeErr(w, api.BadRequest("replicas must be >= 0", ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	patched, err := exec.MergePatch(r.Context(), cache.GVRInferenceSvcs, ns, name, map[string]any{
		"spec": map[string]any{
			"topology": map[string]any{"replicas": int64(req.Replicas)},
		},
	})
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, compiler.ProjectInferenceView(patched, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) toggleInferenceSuspend(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string, suspend bool) {
	state := "Running"
	if suspend {
		state = "Stopped"
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	patched, err := exec.MergePatch(r.Context(), cache.GVRInferenceSvcs, ns, name, map[string]any{
		"spec": map[string]any{"desiredState": state},
	})
	if err != nil {
		h.writeErr(w, err)
		return
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, compiler.ProjectInferenceView(patched, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) rolloutInferenceService(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.InferenceRolloutRequest
	if _, _, err := h.readJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	svc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRInferenceSvcs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	patchMap, rcObj, err := compiler.CompileInferenceRollout(ns, name, &req, string(svc.GetUID()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if patchMap != nil {
		svc, err = exec.MergePatch(r.Context(), cache.GVRInferenceSvcs, ns, name, patchMap)
		if err != nil {
			h.writeErr(w, err)
			return
		}
	}
	if rcObj != nil {
		if _, err := exec.ApplyProjection(r.Context(), cache.GVRRolloutChannels, ns, rcObj); err != nil {
			h.writeErr(w, err)
			return
		}
	}
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, compiler.ProjectInferenceView(svc, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) prepareInferenceBundle(
	ctx context.Context,
	p *identity.Principal,
	ns string,
	req *domainv1.InferenceCreateRequest,
) (*compiler.InferenceBundle, error) {
	volNames := make([]string, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		volNames = append(volNames, v.Name)
	}
	replicas := 1
	if req.Replicas != nil && *req.Replicas > 0 {
		replicas = *req.Replicas
	}
	workersPerReplica := 1
	if req.TensorParallelSize > 1 {
		workersPerReplica *= req.TensorParallelSize
	}
	if req.PipelineParallelSize > 1 {
		workersPerReplica *= req.PipelineParallelSize
	}
	if err := h.validateActiveVolumes(ctx, ns, volNames, true, "", replicas*workersPerReplica); err != nil {
		return nil, err
	}
	// The flavor is validated here for an early, actionable 404; the infer
	// operator resolves spec.instanceTypeRef itself.
	if _, pool, err := h.resolveInstanceTypeAndPool(ctx, req.InstanceType, req.ResourcePool); err != nil {
		return nil, err
	} else {
		models, mErr := h.resolveModelMounts(ctx, ns, req.ModelMounts)
		if mErr != nil {
			return nil, mErr
		}
		bundle, cErr := compiler.CompileInferenceBundle(
			ns,
			req,
			pool,
			models,
			h.resolveDefaultQueue(ctx, ns),
			api.SanitizeIdentity(p.QualifiedUser()),
		)
		if cErr != nil {
			return nil, api.BadRequest(cErr.Error(), "")
		}
		return bundle, nil
	}
}

// ReconcileExtras converges post-build ImagePrewarm projections inside ns
// during background sweeps.
//
// Routing, rate limiting and LoRA adapters moved onto the InferenceService
// spec, so there are no inference companion resources left to sweep.
func (h *Handler) ReconcileExtras(ctx context.Context, ns string) error {
	if h.deps.Cache == nil {
		return nil
	}
	if h.deps.Cache.HasKind("imgbuild.scclabs.dev", "imagebuilds") {
		builds, err := h.deps.Cache.List(ctx, cache.GVRImageBuilds, ns)
		if err == nil {
			for i := range builds {
				h.maybePrewarmBuild(ctx, &builds[i])
			}
		}
	}
	return nil
}
