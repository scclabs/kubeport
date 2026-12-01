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

// InferenceBundle holds the split-fieldManager SSA objects for one
// InferenceService.
//
// Routing, rate limiting and LoRA adapters are native InferenceService spec
// fields, so the bundle carries no companion CRs.
type InferenceBundle struct {
	Core         *unstructured.Unstructured
	InstanceType *unstructured.Unstructured
}

// CompileInferenceBundle compiles an InferenceCreateRequest into the core
// InferenceService object plus the minimal instance-type object.
//
// The infer operator resolves spec.instanceTypeRef natively (D2=B): the flavor
// seeds topology.resourcesPerWorker and contributes scheduling, so the gateway
// passes the reference name instead of expanding it.
func CompileInferenceBundle(
	ns string,
	req *domainv1.InferenceCreateRequest,
	pool *ParsedResourcePool,
	modelMounts []ResolvedModelMount,
	queueName, actor string,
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
	for i := range modelMounts {
		m := &modelMounts[i]
		if i == 0 {
			// spec.modelRef is keyed by the ModelArtifact identity: the infer
			// operator resolves the artifact and binds a Ready ModelCache for it
			// natively, so the cache's claim/subPath below are only a fallback
			// snapshot (also used for volume in-use checks). Older callers that
			// carry no artifact reference keep the cache name.
			modelName := strings.TrimSpace(m.ArtifactName)
			if modelName == "" {
				modelName = m.ModelCache
			}
			mRef := map[string]any{
				"name":      modelName,
				"mountPath": m.MountPath,
			}
			if artNS := strings.TrimSpace(m.ArtifactNamespace); artNS != "" {
				mRef["namespace"] = artNS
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
		loras := make([]any, 0, len(req.LoRAAdapters))
		for _, la := range req.LoRAAdapters {
			artifact := strings.TrimSpace(la.ArtifactName)
			exposed := strings.TrimSpace(la.ExposedModelName)
			if artifact == "" {
				return nil, fmt.Errorf("loraAdapters[].artifactName is required")
			}
			if exposed == "" {
				return nil, fmt.Errorf("loraAdapters[].exposedModelName is required")
			}
			item := map[string]any{
				"artifactName":     artifact,
				"exposedModelName": exposed,
			}
			if v := strings.TrimSpace(la.Name); v != "" {
				item["name"] = v
			}
			if v := strings.TrimSpace(la.ArtifactNamespace); v != "" {
				item["artifactNamespace"] = v
			}
			loras = append(loras, item)
		}
		coreSpec["loras"] = loras
		coreSpec["multiLoRA"] = map[string]any{"enabled": true}
	}

	// Routing and rate limiting are native spec fields; the infer operator
	// projects the ModelRoute and TokenRateLimitPolicy itself.
	if r := req.Route; r != nil {
		routing := map[string]any{"enabled": r.Enabled}
		if v := strings.TrimSpace(r.ModelName); v != "" {
			routing["modelName"] = v
		}
		if v := strings.TrimSpace(r.Visibility); v != "" {
			routing["visibility"] = v
		}
		if v := strings.TrimSpace(r.GatewayName); v != "" {
			gwRef := map[string]any{"name": v}
			if gwNS := strings.TrimSpace(r.GatewayNamespace); gwNS != "" {
				gwRef["namespace"] = gwNS
			}
			routing["gatewayRef"] = gwRef
		}
		coreSpec["routing"] = routing
	}
	if rl := req.RateLimit; rl != nil {
		limit := map[string]any{"enabled": rl.Enabled}
		if v := strings.TrimSpace(rl.DefaultTier); v != "" {
			limit["defaultTier"] = v
		}
		if rl.RequestsPerMinute > 0 {
			limit["requestsPerMinute"] = int64(rl.RequestsPerMinute)
		}
		if rl.TokensPerMinute > 0 {
			limit["tokensPerMinute"] = int64(rl.TokensPerMinute)
		}
		if rl.MaxConcurrentStreams > 0 {
			limit["maxConcurrentStreams"] = int64(rl.MaxConcurrentStreams)
		}
		if rl.MaxOutputTokensPerRequest > 0 {
			limit["maxOutputTokensPerRequest"] = int64(rl.MaxOutputTokensPerRequest)
		}
		if rl.Enabled && len(limit) == 1 {
			// An enabled limiter with no explicit ceilings keeps the historical
			// 60 requests/minute default rather than leaving it unbounded.
			limit["requestsPerMinute"] = int64(60)
		}
		coreSpec["rateLimit"] = limit
	}

	// Build the InstanceType / Topology section (split fieldManager).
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
	itSpec := map[string]any{"topology": topo}
	if itName := strings.TrimSpace(req.InstanceType); itName != "" {
		itSpec["instanceTypeRef"] = itName
	} else if req.Resources != nil {
		rpw := map[string]any{"gpus": int64(req.Resources.GPUs)}
		if req.Resources.CPU != "" {
			rpw["cpu"] = req.Resources.CPU
		}
		if req.Resources.Memory != "" {
			rpw["memory"] = req.Resources.Memory
		}
		if req.Resources.GPUModel != "" {
			rpw["gpuModel"] = req.Resources.GPUModel
		}
		if req.Resources.RDMA {
			rpw["rdmaHCA"] = int64(1)
		}
		if req.Resources.ShmRatio != "" {
			rpw["shmRatio"] = req.Resources.ShmRatio
		}
		topo["resourcesPerWorker"] = rpw
	}

	labels := map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue}
	if itName := strings.TrimSpace(req.InstanceType); itName != "" {
		labels[wellknown.LabelInstanceType] = itName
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
	return bundle, nil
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
	if v, ok, _ := unstructured.NestedString(obj, "spec", "instanceTypeRef"); ok && v != "" {
		req.InstanceType = v
	} else if v, ok, _ := unstructured.NestedString(obj, "spec", "instanceType"); ok {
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

	// Routing, rate limiting and LoRA adapters live on the service's own spec
	// now, so a direct edit (kubectl apply) is authoritative over the snapshot.
	if routing, ok, _ := unstructured.NestedMap(obj, "spec", "routing"); ok {
		route := &domainv1.InferenceRouteSpec{}
		route.Enabled, _, _ = unstructured.NestedBool(routing, "enabled")
		route.ModelName, _, _ = unstructured.NestedString(routing, "modelName")
		route.Visibility, _, _ = unstructured.NestedString(routing, "visibility")
		route.GatewayName, _, _ = unstructured.NestedString(routing, "gatewayRef", "name")
		route.GatewayNamespace, _, _ = unstructured.NestedString(routing, "gatewayRef", "namespace")
		req.Route = route
	}
	if limitMap, ok, _ := unstructured.NestedMap(obj, "spec", "rateLimit"); ok {
		limit := &domainv1.InferenceRateLimitSpec{}
		limit.Enabled, _, _ = unstructured.NestedBool(limitMap, "enabled")
		limit.DefaultTier, _, _ = unstructured.NestedString(limitMap, "defaultTier")
		limit.RequestsPerMinute = inferenceNumeric(limitMap["requestsPerMinute"])
		limit.TokensPerMinute = inferenceNumeric(limitMap["tokensPerMinute"])
		limit.MaxConcurrentStreams = inferenceNumeric(limitMap["maxConcurrentStreams"])
		limit.MaxOutputTokensPerRequest = inferenceNumeric(limitMap["maxOutputTokensPerRequest"])
		req.RateLimit = limit
	}
	if rawLoRAs, ok, _ := unstructured.NestedSlice(obj, "spec", "loras"); ok {
		req.LoRAAdapters = nil
		for _, raw := range rawLoRAs {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			la := domainv1.InferenceLoRASpec{}
			la.Name, _, _ = unstructured.NestedString(item, "name")
			la.ArtifactName, _, _ = unstructured.NestedString(item, "artifactName")
			la.ArtifactNamespace, _, _ = unstructured.NestedString(item, "artifactNamespace")
			la.ExposedModelName, _, _ = unstructured.NestedString(item, "exposedModelName")
			req.LoRAAdapters = append(req.LoRAAdapters, la)
		}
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

// ProjectInferenceView aggregates InferenceService status with the native
// routing, rate-limit and LoRA spec fields into a single InferenceView DTO.
func ProjectInferenceView(
	svc *unstructured.Unstructured,
	ingressDomain string,
	ingressPort int,
) domainv1.InferenceView {
	displayName, _, _ := unstructured.NestedString(svc.Object, "spec", "displayName")
	engineType, _, _ := unstructured.NestedString(svc.Object, "spec", "engine", "type")
	image, _, _ := unstructured.NestedString(svc.Object, "spec", "engine", "image")
	itName, _, _ := unstructured.NestedString(svc.Object, "spec", "instanceTypeRef")
	if itName == "" {
		itName, _, _ = unstructured.NestedString(svc.Object, "spec", "instanceType")
	}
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
	if routing, ok, _ := unstructured.NestedMap(svc.Object, "spec", "routing"); ok {
		enabled, _, _ := unstructured.NestedBool(routing, "enabled")
		mName, _, _ := unstructured.NestedString(routing, "modelName")
		vis, _, _ := unstructured.NestedString(routing, "visibility")
		gwName, _, _ := unstructured.NestedString(routing, "gatewayRef", "name")
		gwNS, _, _ := unstructured.NestedString(routing, "gatewayRef", "namespace")
		routeView = &domainv1.InferenceRouteSpec{
			Enabled:          enabled,
			ModelName:        mName,
			Visibility:       vis,
			GatewayName:      gwName,
			GatewayNamespace: gwNS,
		}
		if enabled && ingressDomain != "" {
			host := fmt.Sprintf("%s-%s.%s", svc.GetName(), svc.GetNamespace(), ingressDomain)
			if ingressPort > 0 && ingressPort != 443 {
				accessURL = fmt.Sprintf("https://%s:%d/v1", host, ingressPort)
			} else {
				accessURL = fmt.Sprintf("https://%s/v1", host)
			}
		}
	}

	var limitView *domainv1.InferenceRateLimitSpec
	if limitMap, ok, _ := unstructured.NestedMap(svc.Object, "spec", "rateLimit"); ok {
		enabled, _, _ := unstructured.NestedBool(limitMap, "enabled")
		tier, _, _ := unstructured.NestedString(limitMap, "defaultTier")
		limitView = &domainv1.InferenceRateLimitSpec{
			Enabled:                   enabled,
			DefaultTier:               tier,
			RequestsPerMinute:         inferenceNumeric(limitMap["requestsPerMinute"]),
			TokensPerMinute:           inferenceNumeric(limitMap["tokensPerMinute"]),
			MaxConcurrentStreams:      inferenceNumeric(limitMap["maxConcurrentStreams"]),
			MaxOutputTokensPerRequest: inferenceNumeric(limitMap["maxOutputTokensPerRequest"]),
		}
	}

	var loraViews []domainv1.InferenceLoRASpec
	if rawLoRAs, ok, _ := unstructured.NestedSlice(svc.Object, "spec", "loras"); ok {
		for _, raw := range rawLoRAs {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			la := domainv1.InferenceLoRASpec{}
			la.Name, _, _ = unstructured.NestedString(item, "name")
			la.ArtifactName, _, _ = unstructured.NestedString(item, "artifactName")
			la.ArtifactNamespace, _, _ = unstructured.NestedString(item, "artifactNamespace")
			la.ExposedModelName, _, _ = unstructured.NestedString(item, "exposedModelName")
			loraViews = append(loraViews, la)
		}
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
