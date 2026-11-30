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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/ssa"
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
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, false)
	pc := h.deps.Cache.PlatformConfig(r.Context())

	views := make([]domainv1.InferenceView, 0, len(items))
	for i := range items {
		svc := &items[i]
		views = append(views, projectInferenceWithCompanions(svc, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"kind": "InferenceService", "items": views, "total": len(views)})
}

func (h *Handler) getInferenceService(w http.ResponseWriter, r *http.Request, ns, name string) {
	svc, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRInferenceSvcs, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, projectInferenceWithCompanions(svc, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) createInferenceService(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	var req domainv1.InferenceCreateRequest
	idemKey, reqHash, err := h.readJSONBody(r, &req)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	bundle, err := h.prepareInferenceBundle(r.Context(), p, ns, &req, "", 0)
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
		routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
		pc := h.deps.Cache.PlatformConfig(r.Context())
		h.writeCreatedOrReplay(w, true, projectInferenceWithCompanions(createdCore, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
		return
	}

	applied, err := exec.ApplyInstanceType(r.Context(), cache.GVRInferenceSvcs, ns, bundle.InstanceType)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	fullBundle, err := h.prepareInferenceBundle(r.Context(), p, ns, &req, string(applied.GetUID()), applied.GetGeneration())
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if err := h.applyAndPruneCompanions(r.Context(), ns, req.Name, fullBundle); err != nil {
		h.writeErr(w, err)
		return
	}
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeCreatedOrReplay(w, false, projectInferenceWithCompanions(applied, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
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
	req := hydrateInferenceRequest(existing)
	if err := json.Unmarshal(bodyBytes, &req); err != nil {
		h.writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
		return
	}
	req.Name = name
	if v, ok := rawMap["rateLimit"]; ok && v == nil {
		req.RateLimit = nil
	} else if _, hasRL := rawMap["rateLimit"]; !hasRL && rawMap["image"] != nil {
		req.RateLimit = nil
	}
	if v, ok := rawMap["route"]; ok && v == nil {
		req.Route = nil
	}
	if v, ok := rawMap["loraAdapters"]; ok && v == nil {
		req.LoRAAdapters = nil
	}

	bundle, err := h.prepareInferenceBundle(r.Context(), p, ns, &req, string(existing.GetUID()), existing.GetGeneration())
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
	fullBundle, err := h.prepareInferenceBundle(r.Context(), p, ns, &req, string(applied.GetUID()), applied.GetGeneration())
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if err := h.applyAndPruneCompanions(r.Context(), ns, name, fullBundle); err != nil {
		h.writeErr(w, err)
		return
	}
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, projectInferenceWithCompanions(applied, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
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
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, projectInferenceWithCompanions(patched, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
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
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, projectInferenceWithCompanions(patched, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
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
	routes, limits, loras := h.loadInferenceCompanions(r.Context(), ns, true)
	pc := h.deps.Cache.PlatformConfig(r.Context())
	h.writeJSON(w, http.StatusOK, projectInferenceWithCompanions(svc, routes, limits, loras, pc.IngressDomain, pc.IngressPort))
}

func (h *Handler) prepareInferenceBundle(
	ctx context.Context,
	p *identity.Principal,
	ns string,
	req *domainv1.InferenceCreateRequest,
	parentUID string,
	parentGen int64,
) (*compiler.InferenceBundle, error) {
	volNames := make([]string, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		volNames = append(volNames, v.Name)
	}
	if err := h.validateActiveVolumes(ctx, ns, volNames, true, ""); err != nil {
		return nil, err
	}
	replicas := 1
	if req.Replicas != nil && *req.Replicas > 0 {
		replicas = *req.Replicas
	}
	workersPerReplica := req.WorkersPerReplica
	if workersPerReplica < 1 {
		workersPerReplica = 1
	}
	if err := h.validateVolumeAccessForReplicas(ctx, ns, volNames, replicas*workersPerReplica); err != nil {
		return nil, err
	}
	it, pool, err := h.resolveInstanceTypeAndPool(ctx, req.InstanceType, req.ResourcePool)
	if err != nil {
		return nil, err
	}
	models, err := h.resolveModelMounts(ctx, ns, req.ModelMounts)
	if err != nil {
		return nil, err
	}
	bundle, err := compiler.CompileInferenceBundle(
		ns,
		req,
		it,
		pool,
		models,
		h.resolveDefaultQueue(ctx, ns),
		api.SanitizeIdentity(p.QualifiedUser()),
		parentUID,
		parentGen,
	)
	if err != nil {
		return nil, api.BadRequest(err.Error(), "")
	}
	return bundle, nil
}

func (h *Handler) applyAndPruneCompanions(ctx context.Context, ns, svcName string, bundle *compiler.InferenceBundle) error {
	return ReconcileInferenceBundle(ctx, h.deps.Cache, h.systemSSA(), ns, svcName, bundle)
}

// ReconcileInferenceBundle applies desired InferenceService companion CRs and
// deletes any stale gateway-projected companions no longer requested.
func ReconcileInferenceBundle(ctx context.Context, store *cache.Store, exec *ssa.Executor, ns, svcName string, bundle *compiler.InferenceBundle) error {
	if bundle == nil || store == nil || exec == nil {
		return nil
	}
	if bundle.ModelRoute != nil && store.HasKind("infer.scclabs.dev", "modelroutes") {
		if _, err := exec.ApplyProjection(ctx, cache.GVRModelRoutes, ns, bundle.ModelRoute); err != nil {
			return err
		}
	}
	if bundle.RateLimit != nil && store.HasKind("infer.scclabs.dev", "tokenratelimitpolicies") {
		if _, err := exec.ApplyProjection(ctx, cache.GVRTokenRateLimits, ns, bundle.RateLimit); err != nil {
			return err
		}
	}
	if store.HasKind("infer.scclabs.dev", "lorabindings") {
		for _, lo := range bundle.LoRAs {
			if _, err := exec.ApplyProjection(ctx, cache.GVRLoRABindings, ns, lo); err != nil {
				return err
			}
		}
	}

	var existingRoutes, existingLimits, existingLoRAs []unstructured.Unstructured
	if store.HasKind("infer.scclabs.dev", "modelroutes") {
		existingRoutes, _ = store.ListFresh(ctx, cache.GVRModelRoutes, ns)
	}
	if store.HasKind("infer.scclabs.dev", "tokenratelimitpolicies") {
		existingLimits, _ = store.ListFresh(ctx, cache.GVRTokenRateLimits, ns)
	}
	if store.HasKind("infer.scclabs.dev", "lorabindings") {
		existingLoRAs, _ = store.ListFresh(ctx, cache.GVRLoRABindings, ns)
	}
	staleRoutes, staleLimits, staleLoRAs := compiler.ComputeStaleInferenceCompanions(svcName, bundle, existingRoutes, existingLimits, existingLoRAs)
	for _, rName := range staleRoutes {
		_, _ = exec.DeleteIfExists(ctx, cache.GVRModelRoutes, ns, rName)
	}
	for _, lName := range staleLimits {
		_, _ = exec.DeleteIfExists(ctx, cache.GVRTokenRateLimits, ns, lName)
	}
	for _, loName := range staleLoRAs {
		_, _ = exec.DeleteIfExists(ctx, cache.GVRLoRABindings, ns, loName)
	}
	return nil
}

func (h *Handler) loadInferenceCompanions(ctx context.Context, ns string, fresh bool) (routes, limits, loras []unstructured.Unstructured) {
	listFn := h.deps.Cache.List
	if fresh {
		listFn = h.deps.Cache.ListFresh
	}
	if h.deps.Cache.HasKind("infer.scclabs.dev", "modelroutes") {
		routes, _ = listFn(ctx, cache.GVRModelRoutes, ns)
	}
	if h.deps.Cache.HasKind("infer.scclabs.dev", "tokenratelimitpolicies") {
		limits, _ = listFn(ctx, cache.GVRTokenRateLimits, ns)
	}
	if h.deps.Cache.HasKind("infer.scclabs.dev", "lorabindings") {
		loras, _ = listFn(ctx, cache.GVRLoRABindings, ns)
	}
	return routes, limits, loras
}

func projectInferenceWithCompanions(
	svc *unstructured.Unstructured,
	routes, limits, loras []unstructured.Unstructured,
	ingressDomain string,
	ingressPort int,
) domainv1.InferenceView {
	name := svc.GetName()
	var matchedRoute, matchedLimit *unstructured.Unstructured
	for i := range routes {
		if routes[i].GetName() == name || routes[i].GetLabels()[wellknown.LabelParentName] == name {
			matchedRoute = &routes[i]
			break
		}
	}
	for i := range limits {
		if limits[i].GetName() == name+"-ratelimit" || limits[i].GetLabels()[wellknown.LabelParentName] == name {
			matchedLimit = &limits[i]
			break
		}
	}
	var matchedLoRAs []unstructured.Unstructured
	for i := range loras {
		if loras[i].GetLabels()[wellknown.LabelParentName] == name {
			matchedLoRAs = append(matchedLoRAs, loras[i])
		}
	}
	return compiler.ProjectInferenceView(svc, matchedRoute, matchedLimit, matchedLoRAs, ingressDomain, ingressPort)
}

func hydrateInferenceRequest(existing *unstructured.Unstructured) domainv1.InferenceCreateRequest {
	image, _, _ := unstructured.NestedString(existing.Object, "spec", "engine", "image")
	engType, _, _ := unstructured.NestedString(existing.Object, "spec", "engine", "type")
	itName, _, _ := unstructured.NestedString(existing.Object, "spec", "instanceType")
	display, _, _ := unstructured.NestedString(existing.Object, "spec", "displayName")
	reps, hasReps, _ := unstructured.NestedInt64(existing.Object, "spec", "topology", "replicas")

	req := domainv1.InferenceCreateRequest{
		Name:         existing.GetName(),
		DisplayName:  display,
		Engine:       engType,
		Image:        image,
		InstanceType: itName,
	}
	if hasReps {
		r := int(reps)
		req.Replicas = &r
	}
	if snap := existing.GetAnnotations()[wellknown.AnnotationSpecSnapshot]; snap != "" {
		var saved struct {
			Route        *domainv1.InferenceRouteSpec     `json:"route,omitempty"`
			RateLimit    *domainv1.InferenceRateLimitSpec `json:"rateLimit,omitempty"`
			LoRAAdapters []domainv1.InferenceLoRASpec     `json:"loraAdapters,omitempty"`
		}
		if json.Unmarshal([]byte(snap), &saved) == nil {
			req.Route = saved.Route
			req.RateLimit = saved.RateLimit
			req.LoRAAdapters = saved.LoRAAdapters
		}
	}
	return req
}

// ReconcileExtras converges InferenceService companion resources and
// post-build ImagePrewarm projections inside ns during background sweeps.
func (h *Handler) ReconcileExtras(ctx context.Context, ns string) error {
	if h.deps.Cache == nil {
		return nil
	}
	if h.deps.Cache.HasKind("infer.scclabs.dev", "inferenceservices") {
		svcs, err := h.deps.Cache.List(ctx, cache.GVRInferenceSvcs, ns)
		if err == nil {
			exec := h.systemSSA()
			for i := range svcs {
				svc := &svcs[i]
				if svc.GetLabels()[wellknown.LabelManagedBy] != wellknown.ManagedByValue || svc.GetDeletionTimestamp() != nil {
					continue
				}
				if b, bErr := compiler.CompileInferenceCompanionsFromSnapshot(svc); bErr == nil {
					if rErr := ReconcileInferenceBundle(ctx, h.deps.Cache, exec, ns, svc.GetName(), b); rErr != nil {
						return rErr
					}
				}
			}
		}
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
