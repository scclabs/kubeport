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

package compiler

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// InferenceBundle holds split-fieldManager primary InferenceService SSA objects
// plus desired companion MaaS CRs projected from a single request.
type InferenceBundle struct {
	Core         *unstructured.Unstructured
	InstanceType *unstructured.Unstructured
	ModelRoute   *unstructured.Unstructured
	RateLimit    *unstructured.Unstructured
	LoRAs        []*unstructured.Unstructured
}

type inferenceCompanionSnapshot struct {
	Route        *domainv1.InferenceRouteSpec     `json:"route,omitempty"`
	RateLimit    *domainv1.InferenceRateLimitSpec `json:"rateLimit,omitempty"`
	LoRAAdapters []domainv1.InferenceLoRASpec     `json:"loraAdapters,omitempty"`
}

// CompileInferenceBundle compiles a 5-in-1 InferenceService + ModelRoute +
// TokenRateLimitPolicy + LoRABindings bundle.
func CompileInferenceBundle(
	ns string,
	req *domainv1.InferenceCreateRequest,
	it *ParsedInstanceType,
	pool *ParsedResourcePool,
	modelMounts []ResolvedModelMount,
	queueName, actor, parentUID string,
	parentGen int64,
) (*InferenceBundle, error) {
	if req == nil || strings.TrimSpace(req.Name) == "" {
		return nil, fmt.Errorf("inference service name is required")
	}
	if strings.TrimSpace(req.Image) == "" {
		return nil, fmt.Errorf("inference image is required")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	name := strings.TrimSpace(req.Name)
	engineType := strings.TrimSpace(req.Engine)
	if engineType == "" {
		engineType = "vllm"
	}
	engine := map[string]any{
		"type":  engineType,
		"image": strings.TrimSpace(req.Image),
	}
	if len(req.ExtraArgs) > 0 {
		engine["extraArgs"] = stringSliceToAny(req.ExtraArgs)
	}
	if len(req.Env) > 0 {
		envAny := make([]any, 0, len(req.Env))
		for _, e := range req.Env {
			envAny = append(envAny, map[string]any{"name": e.Name, "value": e.Value})
		}
		engine["env"] = envAny
	}
	if req.MaxModelLen > 0 {
		engine["maxModelLen"] = int64(req.MaxModelLen)
	}
	if strings.TrimSpace(req.GPUMemoryUtilization) != "" {
		engine["gpuMemoryUtilization"] = strings.TrimSpace(req.GPUMemoryUtilization)
	}

	coreSpec := map[string]any{
		"desiredState": "Running",
		"engine":       engine,
	}
	if strings.TrimSpace(req.DisplayName) != "" {
		coreSpec["displayName"] = strings.TrimSpace(req.DisplayName)
	}
	if req.Preemptible {
		coreSpec["billingMode"] = "Spot"
	}
	effectiveQueue := strings.TrimSpace(req.QueueName)
	if effectiveQueue == "" {
		effectiveQueue = queueName
	}
	if effectiveQueue != "" {
		coreSpec["queueName"] = effectiveQueue
	}

	var extraVols []any
	for _, v := range req.Volumes {
		item := map[string]any{
			"name":      v.Name,
			"claimName": v.Name,
			"mountPath": v.MountPath,
			"readOnly":  v.ReadOnly,
		}
		if v.SubPath != "" {
			item["subPath"] = v.SubPath
		}
		extraVols = append(extraVols, item)
	}
	for i, m := range modelMounts {
		if i == 0 {
			mRef := map[string]any{
				"name":      m.ModelCache,
				"mountPath": m.MountPath,
			}
			if m.ClaimName != "" {
				mRef["pvcName"] = m.ClaimName
			}
			if m.SubPath != "" {
				mRef["subPath"] = m.SubPath
			}
			coreSpec["modelRef"] = mRef
			continue
		}
		if m.ClaimName != "" {
			item := map[string]any{
				"name":      wellknown.SanitizeName("model-" + m.ModelCache),
				"claimName": m.ClaimName,
				"mountPath": m.MountPath,
				"readOnly":  true,
			}
			if m.SubPath != "" {
				item["subPath"] = m.SubPath
			}
			extraVols = append(extraVols, item)
		}
	}
	if len(extraVols) > 0 {
		coreSpec["volumes"] = extraVols
	}

	if req.Autoscaling != nil {
		as := map[string]any{
			"maxReplicas": int64(req.Autoscaling.MaxReplicas),
		}
		if req.Autoscaling.MinReplicas != nil {
			as["minReplicas"] = int64(*req.Autoscaling.MinReplicas)
		}
		if req.Autoscaling.ScaleUpQueueDepthThreshold > 0 {
			as["scaleUpQueueDepthThreshold"] = int64(req.Autoscaling.ScaleUpQueueDepthThreshold)
		}
		if req.Autoscaling.ScaleUpKVCacheThresholdPercent > 0 {
			as["scaleUpKVCacheThresholdPercent"] = int64(req.Autoscaling.ScaleUpKVCacheThresholdPercent)
		}
		if req.Autoscaling.StabilizationWindowSeconds > 0 {
			as["stabilizationWindowSeconds"] = int64(req.Autoscaling.StabilizationWindowSeconds)
		}
		coreSpec["autoscaling"] = as
	}
	if len(req.LoRAAdapters) > 0 {
		coreSpec["multiLoRA"] = map[string]any{"enabled": true}
	}

	// Build InstanceType / Topology section (split fieldManager).
	replicas := int64(1)
	if req.Replicas != nil {
		replicas = int64(*req.Replicas)
	}
	mode := strings.TrimSpace(req.TopologyMode)
	if mode == "" {
		mode = "Auto"
	}
	tp := req.TensorParallelSize
	if tp <= 0 {
		tp = 1
	}
	pp := req.PipelineParallelSize
	if pp <= 0 {
		pp = 1
	}

	topo := map[string]any{
		"mode":                 mode,
		"replicas":             replicas,
		"tensorParallelSize":   int64(tp),
		"pipelineParallelSize": int64(pp),
	}
	rpw := map[string]any{}
	if it != nil {
		rpw["cpu"] = fmt.Sprintf("%d", it.CPU)
		rpw["memory"] = it.Memory
		rpw["gpus"] = it.GPUs
		if it.GPUModel != "" {
			rpw["gpuModel"] = it.GPUModel
		}
		if it.RDMA {
			rpw["rdmaHCA"] = int64(1)
		}
		if it.SharedMemory != "" {
			rpw["shmRatio"] = it.SharedMemory
		}
	} else if req.Resources != nil {
		if req.Resources.CPU != "" {
			rpw["cpu"] = req.Resources.CPU
		}
		if req.Resources.Memory != "" {
			rpw["memory"] = req.Resources.Memory
		}
		rpw["gpus"] = int64(req.Resources.GPUs)
		if req.Resources.GPUModel != "" {
			rpw["gpuModel"] = req.Resources.GPUModel
		}
		if req.Resources.RDMA {
			rpw["rdmaHCA"] = int64(1)
		}
		if req.Resources.ShmRatio != "" {
			rpw["shmRatio"] = req.Resources.ShmRatio
		}
	}
	if len(rpw) > 0 {
		topo["resourcesPerWorker"] = rpw
	}

	itSpec := map[string]any{"topology": topo}
	if it != nil && it.Name != "" {
		itSpec["instanceType"] = it.Name
	} else if req.InstanceType != "" {
		itSpec["instanceType"] = req.InstanceType
	}

	labels := map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue}
	if it != nil && it.Name != "" {
		labels[wellknown.LabelInstanceType] = it.Name
	} else if req.InstanceType != "" {
		labels[wellknown.LabelInstanceType] = req.InstanceType
	}
	if pool != nil && pool.Name != "" {
		labels[wellknown.LabelResourcePool] = pool.Name
	}
	if effectiveQueue != "" {
		labels[wellknown.LabelKueueQueueName] = effectiveQueue
	}

	// Persist the full high-level request so a later PATCH can round-trip every
	// field without reconstructing DTO state from the compiled CR. The snapshot
	// is a superset of inferenceCompanionSnapshot: older snapshots that only
	// carry route/rateLimit/loraAdapters still unmarshal cleanly.
	snapRaw, _ := json.Marshal(req)
	ann := buildAnnotationsAny(actor, req.ExternalLabels, map[string]string{
		wellknown.AnnotationSpecSnapshot: string(snapRaw),
	})

	coreObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "infer.scclabs.dev/v1alpha1",
			"kind":       "InferenceService",
			"metadata": map[string]any{
				"name":        name,
				"namespace":   ns,
				"labels":      labels,
				"annotations": ann,
			},
			"spec": coreSpec,
		},
	}
	itObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "infer.scclabs.dev/v1alpha1",
			"kind":       "InferenceService",
			"metadata":   map[string]any{"name": name, "namespace": ns},
			"spec":       itSpec,
		},
	}

	bundle := &InferenceBundle{
		Core:         coreObj,
		InstanceType: itObj,
	}
	populateInferenceCompanions(bundle, ns, name, parentUID, parentGen, req.Route, req.RateLimit, req.LoRAAdapters)
	return bundle, nil
}

// CompileInferenceCompanionsFromSnapshot reconstructs companion resources from
// the persisted AnnotationSpecSnapshot on an existing InferenceService.
func CompileInferenceCompanionsFromSnapshot(svc *unstructured.Unstructured) (*InferenceBundle, error) {
	if svc == nil {
		return &InferenceBundle{}, nil
	}
	raw := svc.GetAnnotations()[wellknown.AnnotationSpecSnapshot]
	if strings.TrimSpace(raw) == "" {
		return &InferenceBundle{}, nil
	}
	var snap inferenceCompanionSnapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return nil, fmt.Errorf("invalid inference companion snapshot: %w", err)
	}
	bundle := &InferenceBundle{}
	populateInferenceCompanions(bundle, svc.GetNamespace(), svc.GetName(), string(svc.GetUID()), svc.GetGeneration(), snap.Route, snap.RateLimit, snap.LoRAAdapters)
	return bundle, nil
}

func populateInferenceCompanions(
	bundle *InferenceBundle,
	ns, svcName, parentUID string,
	parentGen int64,
	routeSpec *domainv1.InferenceRouteSpec,
	rateSpec *domainv1.InferenceRateLimitSpec,
	loras []domainv1.InferenceLoRASpec,
) {
	companionMeta := func(name string) map[string]any {
		return map[string]any{
			"name":      name,
			"namespace": ns,
			"labels": map[string]any{
				wellknown.LabelManagedBy:  wellknown.ManagedByValue,
				wellknown.LabelParentKind: "InferenceService",
				wellknown.LabelParentName: svcName,
			},
			"annotations": map[string]any{
				wellknown.AnnotationParentGen: fmt.Sprintf("%d", parentGen),
			},
		}
	}
	applyOwnerRef := func(obj *unstructured.Unstructured) {
		if parentUID == "" {
			return
		}
		var refs []any
		refs = append(refs, map[string]any{
			"apiVersion":         "infer.scclabs.dev/v1alpha1",
			"kind":               "InferenceService",
			"name":               svcName,
			"uid":                parentUID,
			"controller":         false,
			"blockOwnerDeletion": false,
		})
		_ = unstructured.SetNestedSlice(obj.Object, refs, "metadata", "ownerReferences")
	}

	if routeSpec != nil && routeSpec.Enabled {
		modelName := strings.TrimSpace(routeSpec.ModelName)
		if modelName == "" {
			modelName = svcName
		}
		spec := map[string]any{
			"modelName": modelName,
			"backends": []any{
				map[string]any{
					"serviceRef": map[string]any{"name": svcName, "namespace": ns},
					"weight":     int64(100),
				},
			},
		}
		if routeSpec.Visibility != "" {
			spec["visibility"] = routeSpec.Visibility
		}
		if routeSpec.GatewayName != "" {
			gwRef := map[string]any{"name": routeSpec.GatewayName}
			if routeSpec.GatewayNamespace != "" {
				gwRef["namespace"] = routeSpec.GatewayNamespace
			}
			spec["gatewayRef"] = gwRef
		}
		routeObj := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "infer.scclabs.dev/v1alpha1",
				"kind":       "ModelRoute",
				"metadata":   companionMeta(svcName),
				"spec":       spec,
			},
		}
		applyOwnerRef(routeObj)
		bundle.ModelRoute = routeObj
	}

	if rateSpec != nil && rateSpec.Enabled {
		tierName := strings.TrimSpace(rateSpec.DefaultTier)
		if tierName == "" {
			tierName = "default"
		}
		limits := map[string]any{}
		if rateSpec.RequestsPerMinute > 0 {
			limits["requestsPerMinute"] = int64(rateSpec.RequestsPerMinute)
		}
		if rateSpec.TokensPerMinute > 0 {
			limits["tokensPerMinute"] = int64(rateSpec.TokensPerMinute)
		}
		if rateSpec.MaxConcurrentStreams > 0 {
			limits["maxConcurrentStreams"] = int64(rateSpec.MaxConcurrentStreams)
		}
		if rateSpec.MaxOutputTokensPerRequest > 0 {
			limits["maxOutputTokensPerRequest"] = int64(rateSpec.MaxOutputTokensPerRequest)
		}
		if len(limits) == 0 {
			limits["requestsPerMinute"] = int64(60)
		}
		gwName := "default"
		gwNS := ns
		if routeSpec != nil && routeSpec.GatewayName != "" {
			gwName = routeSpec.GatewayName
			if routeSpec.GatewayNamespace != "" {
				gwNS = routeSpec.GatewayNamespace
			}
		}
		limitObj := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "infer.scclabs.dev/v1alpha1",
				"kind":       "TokenRateLimitPolicy",
				"metadata":   companionMeta(svcName + "-ratelimit"),
				"spec": map[string]any{
					"defaultTier":      tierName,
					"targetGatewayRef": map[string]any{"name": gwName, "namespace": gwNS},
					"tiers": []any{
						map[string]any{
							"name":          tierName,
							"limitsPerUser": limits,
						},
					},
				},
			},
		}
		applyOwnerRef(limitObj)
		bundle.RateLimit = limitObj
	}

	for _, la := range loras {
		key := strings.TrimSpace(la.Name)
		if key == "" {
			key = strings.TrimSpace(la.ExposedModelName)
		}
		if key == "" {
			key = la.ArtifactName
		}
		loraName := wellknown.SanitizeName(svcName + "-lora-" + key)
		artRef := map[string]any{"name": la.ArtifactName}
		if la.ArtifactNamespace != "" {
			artRef["namespace"] = la.ArtifactNamespace
		} else {
			artRef["namespace"] = ns
		}
		loraObj := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "infer.scclabs.dev/v1alpha1",
				"kind":       "LoRABinding",
				"metadata":   companionMeta(loraName),
				"spec": map[string]any{
					"exposedModelName":     la.ExposedModelName,
					"adapterArtifactRef":   artRef,
					"targetBaseServiceRef": map[string]any{"name": svcName, "namespace": ns},
				},
			},
		}
		applyOwnerRef(loraObj)
		bundle.LoRAs = append(bundle.LoRAs, loraObj)
	}
}

// ComputeStaleInferenceCompanions returns the names of gateway-projected
// ModelRoute, TokenRateLimitPolicy, and LoRABinding companions owned by svcName
// that are no longer desired after an update.
func ComputeStaleInferenceCompanions(
	svcName string,
	desired *InferenceBundle,
	existingRoutes, existingLimits, existingLoRAs []unstructured.Unstructured,
) (staleRoutes, staleLimits, staleLoRAs []string) {
	isCompanion := func(u *unstructured.Unstructured) bool {
		lbl := u.GetLabels()
		return lbl[wellknown.LabelManagedBy] == wellknown.ManagedByValue &&
			lbl[wellknown.LabelParentKind] == "InferenceService" &&
			lbl[wellknown.LabelParentName] == svcName
	}
	wantRoute := ""
	if desired != nil && desired.ModelRoute != nil {
		wantRoute = desired.ModelRoute.GetName()
	}
	for i := range existingRoutes {
		r := &existingRoutes[i]
		if isCompanion(r) && r.GetName() != wantRoute {
			staleRoutes = append(staleRoutes, r.GetName())
		}
	}

	wantLimit := ""
	if desired != nil && desired.RateLimit != nil {
		wantLimit = desired.RateLimit.GetName()
	}
	for i := range existingLimits {
		l := &existingLimits[i]
		if isCompanion(l) && l.GetName() != wantLimit {
			staleLimits = append(staleLimits, l.GetName())
		}
	}

	wantLoRAs := map[string]bool{}
	if desired != nil {
		for _, lo := range desired.LoRAs {
			wantLoRAs[lo.GetName()] = true
		}
	}
	for i := range existingLoRAs {
		lo := &existingLoRAs[i]
		if isCompanion(lo) && !wantLoRAs[lo.GetName()] {
			staleLoRAs = append(staleLoRAs, lo.GetName())
		}
	}
	return staleRoutes, staleLimits, staleLoRAs
}

// CompileInferenceRollout builds an InferenceService rollout patch and optional
// RolloutChannel object for weight-sync / canary rollouts.
func CompileInferenceRollout(ns, svcName string, req *domainv1.InferenceRolloutRequest, parentUID string) (svcPatch map[string]any, rolloutChannel *unstructured.Unstructured, err error) {
	if req == nil {
		return nil, nil, fmt.Errorf("rollout request is required")
	}
	if req.Strategy != "" || req.CanaryWeight != nil || req.Action != "" {
		roll := map[string]any{}
		if req.Strategy != "" {
			roll["strategy"] = req.Strategy
		}
		if req.CanaryWeight != nil {
			roll["canaryWeight"] = int64(*req.CanaryWeight)
		}
		if req.Action != "" {
			roll["action"] = req.Action
		}
		svcPatch = map[string]any{"spec": map[string]any{"rollout": roll}}
	}
	if strings.TrimSpace(req.TrainTaskName) != "" {
		spec := map[string]any{
			"rolloutServiceRef": map[string]any{"name": svcName, "namespace": ns},
			"trainTaskRef":      map[string]any{"name": strings.TrimSpace(req.TrainTaskName), "namespace": ns},
		}
		if req.TargetPolicyVersion != "" {
			spec["targetPolicyVersion"] = req.TargetPolicyVersion
		}
		if req.Protocol != "" {
			spec["transport"] = map[string]any{"protocol": req.Protocol}
		}
		rolloutChannel = &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "infer.scclabs.dev/v1alpha1",
				"kind":       "RolloutChannel",
				"metadata": map[string]any{
					"name":      wellknown.SanitizeName(svcName + "-rollout"),
					"namespace": ns,
					"labels": map[string]any{
						wellknown.LabelManagedBy:  wellknown.ManagedByValue,
						wellknown.LabelParentKind: "InferenceService",
						wellknown.LabelParentName: svcName,
					},
				},
				"spec": spec,
			},
		}
		if parentUID != "" {
			_ = unstructured.SetNestedSlice(rolloutChannel.Object, []any{map[string]any{
				"apiVersion":         "infer.scclabs.dev/v1alpha1",
				"kind":               "InferenceService",
				"name":               svcName,
				"uid":                parentUID,
				"controller":         false,
				"blockOwnerDeletion": false,
			}}, "metadata", "ownerReferences")
		}
	}
	if svcPatch == nil && rolloutChannel == nil {
		return nil, nil, fmt.Errorf("specify rollout action/strategy/canaryWeight or trainTaskName")
	}
	return svcPatch, rolloutChannel, nil
}

// HydrateInferenceRequest reconstructs the full high-level create request for a
// stored InferenceService. PATCH handlers overlay the caller's JSON onto this
// value before recompiling, so fields the compiled CR already carries
// (extraArgs, env, volumes, autoscaling, topology, scheduling) are never
// dropped by the forced Server-Side Apply that follows.
//
// The persisted spec-input annotation is the primary source; values present in
// the live CR win because direct edits (kubectl apply) are authoritative. The
// annotation only supplies state the CR cannot express, such as the original
// ModelCache names behind a compiled modelRef.
func HydrateInferenceRequest(existing *unstructured.Unstructured) domainv1.InferenceCreateRequest {
	var req domainv1.InferenceCreateRequest
	if existing == nil {
		return req
	}
	obj := existing.Object
	if raw := strings.TrimSpace(existing.GetAnnotations()[wellknown.AnnotationSpecSnapshot]); raw != "" {
		_ = json.Unmarshal([]byte(raw), &req)
	}
	req.Name = existing.GetName()

	if v, ok, _ := unstructured.NestedString(obj, "spec", "displayName"); ok {
		req.DisplayName = v
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "engine", "type"); ok {
		req.Engine = v
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "engine", "image"); ok {
		req.Image = v
	}
	if v, ok, _ := unstructured.NestedStringSlice(obj, "spec", "engine", "extraArgs"); ok {
		req.ExtraArgs = v
	}
	if env, ok, _ := unstructured.NestedSlice(obj, "spec", "engine", "env"); ok {
		req.Env = nil
		for _, raw := range env {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			name, _, _ := unstructured.NestedString(item, "name")
			value, _, _ := unstructured.NestedString(item, "value")
			if name != "" {
				req.Env = append(req.Env, domainv1.EnvVarSpec{Name: name, Value: value})
			}
		}
	}
	if v, ok, _ := unstructured.NestedInt64(obj, "spec", "engine", "maxModelLen"); ok {
		req.MaxModelLen = int(v)
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "engine", "gpuMemoryUtilization"); ok {
		req.GPUMemoryUtilization = v
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "billingMode"); ok {
		req.Preemptible = strings.EqualFold(v, "Spot")
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "queueName"); ok {
		req.QueueName = v
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "instanceType"); ok {
		req.InstanceType = v
	} else if v := existing.GetLabels()[wellknown.LabelInstanceType]; v != "" {
		req.InstanceType = v
	}
	if v := existing.GetLabels()[wellknown.LabelResourcePool]; v != "" {
		req.ResourcePool = v
	}
	if v, ok, _ := unstructured.NestedInt64(obj, "spec", "topology", "replicas"); ok {
		replicas := int(v)
		req.Replicas = &replicas
	}
	if v, ok, _ := unstructured.NestedString(obj, "spec", "topology", "mode"); ok {
		req.TopologyMode = v
	}
	if v, ok, _ := unstructured.NestedInt64(obj, "spec", "topology", "tensorParallelSize"); ok {
		req.TensorParallelSize = int(v)
	}
	if v, ok, _ := unstructured.NestedInt64(obj, "spec", "topology", "pipelineParallelSize"); ok {
		req.PipelineParallelSize = int(v)
	}
	if rpw, ok, _ := unstructured.NestedMap(obj, "spec", "topology", "resourcesPerWorker"); ok && len(rpw) > 0 {
		res := &domainv1.ResourceSpec{}
		res.CPU, _ = rpw["cpu"].(string)
		res.Memory, _ = rpw["memory"].(string)
		res.GPUModel, _ = rpw["gpuModel"].(string)
		res.ShmRatio, _ = rpw["shmRatio"].(string)
		res.GPUs = inferenceNumeric(rpw["gpus"])
		res.RDMA = inferenceNumeric(rpw["rdmaHCA"]) > 0
		req.Resources = res
	}
	if as, ok, _ := unstructured.NestedMap(obj, "spec", "autoscaling"); ok && len(as) > 0 {
		spec := &domainv1.InferenceAutoscalingSpec{
			MaxReplicas:                    inferenceNumeric(as["maxReplicas"]),
			ScaleUpQueueDepthThreshold:     inferenceNumeric(as["scaleUpQueueDepthThreshold"]),
			ScaleUpKVCacheThresholdPercent: inferenceNumeric(as["scaleUpKVCacheThresholdPercent"]),
			StabilizationWindowSeconds:     inferenceNumeric(as["stabilizationWindowSeconds"]),
		}
		if _, has := as["minReplicas"]; has {
			minReplicasValue := inferenceNumeric(as["minReplicas"])
			spec.MinReplicas = &minReplicasValue
		}
		req.Autoscaling = spec
	}

	// Rebuild ordinary volume mounts and model mounts from the compiled CR.
	var modelVolumes []map[string]any
	if vols, ok, _ := unstructured.NestedSlice(obj, "spec", "volumes"); ok {
		req.Volumes = nil
		for _, raw := range vols {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			name, _, _ := unstructured.NestedString(item, "name")
			if strings.HasPrefix(name, "model-") {
				modelVolumes = append(modelVolumes, item)
				continue
			}
			claim, _, _ := unstructured.NestedString(item, "claimName")
			mountPath, _, _ := unstructured.NestedString(item, "mountPath")
			subPath, _, _ := unstructured.NestedString(item, "subPath")
			readOnly, _, _ := unstructured.NestedBool(item, "readOnly")
			if claim == "" {
				claim = name
			}
			if claim == "" || mountPath == "" {
				continue
			}
			req.Volumes = append(req.Volumes, domainv1.VolumeMountSpec{
				Name: claim, MountPath: mountPath, SubPath: subPath, ReadOnly: readOnly,
			})
		}
	}
	if len(req.ModelMounts) == 0 {
		if modelRef, ok, _ := unstructured.NestedMap(obj, "spec", "modelRef"); ok {
			cache, _, _ := unstructured.NestedString(modelRef, "name")
			mountPath, _, _ := unstructured.NestedString(modelRef, "mountPath")
			if cache != "" {
				req.ModelMounts = append(req.ModelMounts, domainv1.ModelMountSpec{
					ModelCache: cache, MountPath: mountPath,
				})
			}
		}
		for _, item := range modelVolumes {
			name, _, _ := unstructured.NestedString(item, "name")
			mountPath, _, _ := unstructured.NestedString(item, "mountPath")
			cache := strings.TrimPrefix(name, "model-")
			if cache == "" {
				continue
			}
			req.ModelMounts = append(req.ModelMounts, domainv1.ModelMountSpec{
				ModelCache: cache, MountPath: mountPath, Namespace: existing.GetNamespace(),
			})
		}
	}

	if external := wellknown.ExtractExternalLabels(existing.GetAnnotations()); len(external) > 0 {
		req.ExternalLabels = external
	}
	return req
}

func inferenceNumeric(v any) int {
	switch n := v.(type) {
	case int:
		return n
	case int32:
		return int(n)
	case int64:
		return int(n)
	case float64:
		return int(n)
	default:
		return 0
	}
}

// ProjectInferenceView aggregates InferenceService status and companion route,
// rate-limit, and LoRA resources into a single InferenceView DTO.
func ProjectInferenceView(
	svc, route, limit *unstructured.Unstructured,
	loras []unstructured.Unstructured,
	ingressDomain string,
	ingressPort int,
) domainv1.InferenceView {
	displayName, _, _ := unstructured.NestedString(svc.Object, "spec", "displayName")
	engineType, _, _ := unstructured.NestedString(svc.Object, "spec", "engine", "type")
	image, _, _ := unstructured.NestedString(svc.Object, "spec", "engine", "image")
	itName, _, _ := unstructured.NestedString(svc.Object, "spec", "instanceType")
	if itName == "" {
		itName = svc.GetLabels()[wellknown.LabelInstanceType]
	}
	desired, _, _ := unstructured.NestedString(svc.Object, "spec", "desiredState")
	phase, _, _ := unstructured.NestedString(svc.Object, "status", "phase")
	desiredReps, ok, _ := unstructured.NestedInt64(svc.Object, "spec", "topology", "replicas")
	if !ok {
		desiredReps, _, _ = unstructured.NestedInt64(svc.Object, "status", "desiredReplicas")
	}
	readyReps, _, _ := unstructured.NestedInt64(svc.Object, "status", "readyReplicas")
	poolName, _, _ := unstructured.NestedString(svc.Object, "status", "inferencePoolName")
	epp, _, _ := unstructured.NestedString(svc.Object, "status", "eppServiceEndpoint")
	msg, _, _ := unstructured.NestedString(svc.Object, "status", "message")

	var routeView *domainv1.InferenceRouteSpec
	accessURL := ""
	if route != nil {
		mName, _, _ := unstructured.NestedString(route.Object, "spec", "modelName")
		vis, _, _ := unstructured.NestedString(route.Object, "spec", "visibility")
		gwName, _, _ := unstructured.NestedString(route.Object, "spec", "gatewayRef", "name")
		gwNS, _, _ := unstructured.NestedString(route.Object, "spec", "gatewayRef", "namespace")
		routeView = &domainv1.InferenceRouteSpec{
			Enabled:          true,
			ModelName:        mName,
			Visibility:       vis,
			GatewayName:      gwName,
			GatewayNamespace: gwNS,
		}
		if ingressDomain != "" {
			host := fmt.Sprintf("%s-%s.%s", svc.GetName(), svc.GetNamespace(), ingressDomain)
			if ingressPort > 0 && ingressPort != 443 {
				accessURL = fmt.Sprintf("https://%s:%d/v1", host, ingressPort)
			} else {
				accessURL = fmt.Sprintf("https://%s/v1", host)
			}
		}
	}

	var limitView *domainv1.InferenceRateLimitSpec
	if limit != nil {
		tier, _, _ := unstructured.NestedString(limit.Object, "spec", "defaultTier")
		tiers, _, _ := unstructured.NestedSlice(limit.Object, "spec", "tiers")
		limitView = &domainv1.InferenceRateLimitSpec{Enabled: true, DefaultTier: tier}
		for _, rt := range tiers {
			tm, ok := rt.(map[string]any)
			if !ok {
				continue
			}
			rpm, _, _ := unstructured.NestedInt64(tm, "limitsPerUser", "requestsPerMinute")
			tpm, _, _ := unstructured.NestedInt64(tm, "limitsPerUser", "tokensPerMinute")
			streams, _, _ := unstructured.NestedInt64(tm, "limitsPerUser", "maxConcurrentStreams")
			maxOut, _, _ := unstructured.NestedInt64(tm, "limitsPerUser", "maxOutputTokensPerRequest")
			limitView.RequestsPerMinute = int(rpm)
			limitView.TokensPerMinute = int(tpm)
			limitView.MaxConcurrentStreams = int(streams)
			limitView.MaxOutputTokensPerRequest = int(maxOut)
			break
		}
	}

	var loraViews []domainv1.InferenceLoRASpec
	for i := range loras {
		lo := &loras[i]
		artName, _, _ := unstructured.NestedString(lo.Object, "spec", "adapterArtifactRef", "name")
		artNS, _, _ := unstructured.NestedString(lo.Object, "spec", "adapterArtifactRef", "namespace")
		expName, _, _ := unstructured.NestedString(lo.Object, "spec", "exposedModelName")
		loraViews = append(loraViews, domainv1.InferenceLoRASpec{
			Name:              lo.GetName(),
			ArtifactName:      artName,
			ArtifactNamespace: artNS,
			ExposedModelName:  expName,
		})
	}

	var createdAt string
	if ts := svc.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}

	return domainv1.InferenceView{
		Name:               svc.GetName(),
		Namespace:          svc.GetNamespace(),
		DisplayName:        displayName,
		Engine:             engineType,
		Image:              image,
		InstanceType:       itName,
		DesiredState:       desired,
		Phase:              phase,
		DesiredReplicas:    int(desiredReps),
		ReadyReplicas:      int(readyReps),
		InferencePoolName:  poolName,
		EPPServiceEndpoint: epp,
		URL:                accessURL,
		Route:              routeView,
		RateLimit:          limitView,
		LoRAAdapters:       loraViews,
		Conditions:         extractConditionViews(svc),
		Message:            msg,
		CreatedAt:          createdAt,
		ExternalLabels:     wellknown.ExtractExternalLabels(svc.GetAnnotations()),
	}
}
