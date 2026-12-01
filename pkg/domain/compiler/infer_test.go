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
	"reflect"
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

func TestCompileInferenceNativeFields(t *testing.T) {
	bundle, err := CompileInferenceBundle("team-a", &domainv1.InferenceCreateRequest{
		Name:         "qwen-svc",
		Image:        "vllm/vllm-openai:v0.6.0",
		InstanceType: "gpu-h100-1x",
		ModelMounts:  []domainv1.ModelMountSpec{{ModelCache: "qwen2", MountPath: "/models/qwen2"}},
		Route:        &domainv1.InferenceRouteSpec{Enabled: true, ModelName: "qwen-2.5", Visibility: "Public"},
		RateLimit:    &domainv1.InferenceRateLimitSpec{Enabled: true, RequestsPerMinute: 120},
		LoRAAdapters: []domainv1.InferenceLoRASpec{{ArtifactName: "sql-lora", ExposedModelName: "qwen-sql"}},
	}, nil, []ResolvedModelMount{{
		ModelCache:        "qwen2",
		ArtifactName:      "qwen-2.5",
		ArtifactNamespace: "model-hub",
		MountPath:         "/models/qwen2",
		ClaimName:         "cas-pvc",
		SubPath:           "blobs/qwen2",
	}}, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}

	spec, ok := bundle.Core.Object["spec"].(map[string]any)
	if !ok {
		t.Fatalf("core spec = %T", bundle.Core.Object["spec"])
	}

	// Routing is native, not a separate ModelRoute.
	routing, ok := spec["routing"].(map[string]any)
	if !ok {
		t.Fatalf("spec.routing missing: %#v", spec)
	}
	if routing["enabled"] != true || routing["modelName"] != "qwen-2.5" || routing["visibility"] != "Public" {
		t.Errorf("routing = %#v", routing)
	}

	rateLimit, ok := spec["rateLimit"].(map[string]any)
	if !ok {
		t.Fatalf("spec.rateLimit missing: %#v", spec)
	}
	if rateLimit["enabled"] != true || rateLimit["requestsPerMinute"] != int64(120) {
		t.Errorf("rateLimit = %#v", rateLimit)
	}

	loras, ok := spec["loras"].([]any)
	if !ok || len(loras) != 1 {
		t.Fatalf("spec.loras = %#v", spec["loras"])
	}
	lora, ok := loras[0].(map[string]any)
	if !ok {
		t.Fatalf("loras[0] = %T", loras[0])
	}
	if lora["artifactName"] != "sql-lora" || lora["exposedModelName"] != "qwen-sql" {
		t.Errorf("loras[0] = %#v", lora)
	}
	if multi, ok := spec["multiLoRA"].(map[string]any); !ok || multi["enabled"] != true {
		t.Errorf("multiLoRA = %#v", spec["multiLoRA"])
	}

	// D2=B: the flavor is passed through by name and never expanded.
	itSpec, ok := bundle.InstanceType.Object["spec"].(map[string]any)
	if !ok {
		t.Fatalf("instance-type spec = %T", bundle.InstanceType.Object["spec"])
	}
	if itSpec["instanceTypeRef"] != "gpu-h100-1x" {
		t.Errorf("instanceTypeRef = %#v", itSpec["instanceTypeRef"])
	}
	topo, ok := itSpec["topology"].(map[string]any)
	if !ok {
		t.Fatalf("topology = %#v", itSpec["topology"])
	}
	if _, found := topo["resourcesPerWorker"]; found {
		t.Error("must not expand the flavor into topology.resourcesPerWorker")
	}

	// modelRef is keyed by the ModelArtifact identity the infer operator resolves;
	// the cache's claim/subPath stay as a fallback and in-use guard.
	modelRef, ok := spec["modelRef"].(map[string]any)
	if !ok {
		t.Fatalf("modelRef = %#v", spec["modelRef"])
	}
	if modelRef["name"] != "qwen-2.5" || modelRef["namespace"] != "model-hub" {
		t.Errorf("modelRef identity = %#v", modelRef)
	}
	if modelRef["pvcName"] != "cas-pvc" || modelRef["subPath"] != "blobs/qwen2" || modelRef["mountPath"] != "/models/qwen2" {
		t.Errorf("modelRef mount snapshot = %#v", modelRef)
	}
}

func TestCompileInferenceModelRefFallsBackToCacheName(t *testing.T) {
	bundle, err := CompileInferenceBundle("team-a", &domainv1.InferenceCreateRequest{
		Name:        "fallback",
		Image:       "vllm/vllm-openai:v0.6.0",
		ModelMounts: []domainv1.ModelMountSpec{{ModelCache: "qwen2", MountPath: "/models/qwen2"}},
	}, nil, []ResolvedModelMount{{
		ModelCache: "qwen2",
		MountPath:  "/models/qwen2",
		ClaimName:  "cas-pvc",
	}}, "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	spec := bundle.Core.Object["spec"].(map[string]any)
	modelRef, ok := spec["modelRef"].(map[string]any)
	if !ok {
		t.Fatalf("modelRef = %#v", spec["modelRef"])
	}
	if modelRef["name"] != "qwen2" {
		t.Errorf("modelRef.name = %#v, want cache name fallback", modelRef["name"])
	}
	if _, found := modelRef["namespace"]; found {
		t.Errorf("modelRef.namespace must be omitted when the artifact namespace is unknown: %#v", modelRef)
	}
}

func TestCompileInferenceExplicitResourcesAndDefaults(t *testing.T) {
	bundle, err := CompileInferenceBundle("team-a", &domainv1.InferenceCreateRequest{
		Name:      "explicit",
		Image:     "vllm/vllm-openai:v0.6.0",
		Resources: &domainv1.ResourceSpec{CPU: "8", Memory: "32Gi", GPUs: 1, GPUModel: "NVIDIA-H100", RDMA: true},
		RateLimit: &domainv1.InferenceRateLimitSpec{Enabled: true},
	}, nil, nil, "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	itSpec := bundle.InstanceType.Object["spec"].(map[string]any)
	if _, found := itSpec["instanceTypeRef"]; found {
		t.Error("explicit resources must not carry instanceTypeRef")
	}
	topo := itSpec["topology"].(map[string]any)
	rpw, ok := topo["resourcesPerWorker"].(map[string]any)
	if !ok {
		t.Fatalf("resourcesPerWorker = %#v", topo["resourcesPerWorker"])
	}
	if rpw["cpu"] != "8" || rpw["memory"] != "32Gi" || rpw["gpus"] != int64(1) || rpw["rdmaHCA"] != int64(1) {
		t.Errorf("resourcesPerWorker = %#v", rpw)
	}

	spec := bundle.Core.Object["spec"].(map[string]any)
	rateLimit := spec["rateLimit"].(map[string]any)
	if rateLimit["requestsPerMinute"] != int64(60) {
		t.Errorf("enabled limiter without ceilings should default to 60 rpm: %#v", rateLimit)
	}
	if _, found := spec["routing"]; found {
		t.Error("routing must be omitted when the request does not enable it")
	}
	if _, found := spec["loras"]; found {
		t.Error("loras must be omitted when no adapters are requested")
	}
}

func TestCompileInferenceLoRAValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		lora domainv1.InferenceLoRASpec
	}{
		{"missing artifact", domainv1.InferenceLoRASpec{ExposedModelName: "qwen-sql"}},
		{"missing exposed name", domainv1.InferenceLoRASpec{ArtifactName: "sql-lora"}},
		{"blank artifact", domainv1.InferenceLoRASpec{ArtifactName: "  ", ExposedModelName: "qwen-sql"}},
	} {
		if _, err := CompileInferenceBundle("team-a", &domainv1.InferenceCreateRequest{
			Name:         "svc",
			Image:        "vllm/vllm-openai:v0.6.0",
			LoRAAdapters: []domainv1.InferenceLoRASpec{tc.lora},
		}, nil, nil, "", "alice"); err == nil {
			t.Fatalf("%s: expected a validation error", tc.name)
		}
	}
}

// TestHydrateInferenceRequestPreservesCompiledFields guards the PATCH path:
// every field the compiler wrote into the CR must come back through hydration,
// otherwise the forced Server-Side Apply that follows would erase it.
func TestHydrateInferenceRequestPreservesCompiledFields(t *testing.T) {
	replicas := 2
	minReplicas := 1
	original := &domainv1.InferenceCreateRequest{
		Name:                 "qwen-svc",
		DisplayName:          "Qwen Serving",
		Engine:               "vllm",
		Image:                "vllm/vllm-openai:v0.6.0",
		ExtraArgs:            []string{"--enable-chunked-prefill", "--max-num-seqs=64"},
		Env:                  []domainv1.EnvVarSpec{{Name: "HF_HOME", Value: "/models"}},
		MaxModelLen:          8192,
		GPUMemoryUtilization: "0.9",
		ResourcePool:         "gpu-pool",
		Resources: &domainv1.ResourceSpec{
			CPU: "8", Memory: "32Gi", GPUs: 1, GPUModel: "NVIDIA-H100", RDMA: true, ShmRatio: "2Gi",
		},
		Preemptible:          true,
		QueueName:            "team-a-lq",
		Replicas:             &replicas,
		TensorParallelSize:   2,
		PipelineParallelSize: 1,
		TopologyMode:         "MultiNode",
		ModelMounts:          []domainv1.ModelMountSpec{{ModelCache: "qwen2", MountPath: "/models/qwen2"}},
		Volumes:              []domainv1.VolumeMountSpec{{Name: "datasets", MountPath: "/data", SubPath: "train", ReadOnly: true}},
		Autoscaling: &domainv1.InferenceAutoscalingSpec{
			MinReplicas: &minReplicas, MaxReplicas: 4, ScaleUpQueueDepthThreshold: 5,
		},
		Route:        &domainv1.InferenceRouteSpec{Enabled: true, ModelName: "qwen-2.5", Visibility: "TenantPrivate"},
		RateLimit:    &domainv1.InferenceRateLimitSpec{Enabled: true, RequestsPerMinute: 120},
		LoRAAdapters: []domainv1.InferenceLoRASpec{{ArtifactName: "sql-lora", ExposedModelName: "qwen-sql"}},
		ExternalLabels: map[string]string{
			"tenant": "team-a",
		},
	}
	bundle, err := CompileInferenceBundle("team-a", original, nil, []ResolvedModelMount{{
		ModelCache: "qwen2", MountPath: "/models/qwen2", ClaimName: "cas-pvc", SubPath: "blobs/qwen2",
	}}, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}

	hydrated := HydrateInferenceRequest(bundle.Core)
	if !reflect.DeepEqual(hydrated.ExtraArgs, original.ExtraArgs) {
		t.Errorf("extraArgs lost: %v", hydrated.ExtraArgs)
	}
	if !reflect.DeepEqual(hydrated.Env, original.Env) {
		t.Errorf("env lost: %v", hydrated.Env)
	}
	if hydrated.MaxModelLen != 8192 || hydrated.GPUMemoryUtilization != "0.9" {
		t.Errorf("engine tuning lost: maxModelLen=%d gpuMemoryUtilization=%q", hydrated.MaxModelLen, hydrated.GPUMemoryUtilization)
	}
	if !hydrated.Preemptible {
		t.Error("preemptible lost: billingMode=Spot must hydrate to true")
	}
	if hydrated.DisplayName != "Qwen Serving" || hydrated.QueueName != "team-a-lq" {
		t.Errorf("displayName/queueName lost: %q %q", hydrated.DisplayName, hydrated.QueueName)
	}
	if hydrated.Replicas == nil || *hydrated.Replicas != 2 {
		t.Errorf("replicas lost: %v", hydrated.Replicas)
	}
	if hydrated.TensorParallelSize != 2 || hydrated.PipelineParallelSize != 1 || hydrated.TopologyMode != "MultiNode" {
		t.Errorf("topology lost: tp=%d pp=%d mode=%q", hydrated.TensorParallelSize, hydrated.PipelineParallelSize, hydrated.TopologyMode)
	}
	if hydrated.Autoscaling == nil || hydrated.Autoscaling.MaxReplicas != 4 ||
		hydrated.Autoscaling.MinReplicas == nil || *hydrated.Autoscaling.MinReplicas != 1 {
		t.Errorf("autoscaling lost: %+v", hydrated.Autoscaling)
	}
	if !reflect.DeepEqual(hydrated.Volumes, original.Volumes) {
		t.Errorf("volumes lost: %+v", hydrated.Volumes)
	}
	if len(hydrated.ModelMounts) != 1 || hydrated.ModelMounts[0].ModelCache != "qwen2" {
		t.Errorf("model mounts lost: %+v", hydrated.ModelMounts)
	}
	if hydrated.Resources == nil || hydrated.Resources.GPUs != 1 || !hydrated.Resources.RDMA || hydrated.Resources.GPUModel != "NVIDIA-H100" {
		t.Errorf("resources lost: %+v", hydrated.Resources)
	}
	if hydrated.Route == nil || hydrated.RateLimit == nil || len(hydrated.LoRAAdapters) != 1 {
		t.Errorf("routing/rateLimit/loras lost: route=%+v limit=%+v loras=%+v", hydrated.Route, hydrated.RateLimit, hydrated.LoRAAdapters)
	}
	if hydrated.ExternalLabels["tenant"] != "team-a" {
		t.Errorf("external labels lost: %+v", hydrated.ExternalLabels)
	}

	// Recompiling the hydrated request must reproduce the original spec
	// exactly: a PATCH that changes nothing must be a no-op.
	recompiled, err := CompileInferenceBundle("team-a", &hydrated, nil, []ResolvedModelMount{{
		ModelCache: "qwen2", MountPath: "/models/qwen2", ClaimName: "cas-pvc", SubPath: "blobs/qwen2",
	}}, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bundle.Core.Object["spec"], recompiled.Core.Object["spec"]) {
		t.Errorf("recompiled spec diverged:\noriginal:   %#v\nrecompiled: %#v",
			bundle.Core.Object["spec"], recompiled.Core.Object["spec"])
	}

	// A partial caller PATCH overlays only the changed field.
	hydrated.DisplayName = "Qwen Serving v2"
	patched, err := CompileInferenceBundle("team-a", &hydrated, nil, []ResolvedModelMount{{
		ModelCache: "qwen2", MountPath: "/models/qwen2", ClaimName: "cas-pvc", SubPath: "blobs/qwen2",
	}}, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}
	spec := patched.Core.Object["spec"].(map[string]any)
	engine := spec["engine"].(map[string]any)
	if !reflect.DeepEqual(engine["extraArgs"], []any{"--enable-chunked-prefill", "--max-num-seqs=64"}) {
		t.Errorf("PATCH erased extraArgs: %#v", engine["extraArgs"])
	}
	if _, ok := spec["volumes"]; !ok {
		t.Error("PATCH erased volumes")
	}
	if spec["billingMode"] != "Spot" {
		t.Errorf("PATCH erased billingMode: %#v", spec["billingMode"])
	}
	if _, ok := spec["routing"]; !ok {
		t.Error("PATCH erased routing")
	}
	if _, ok := spec["rateLimit"]; !ok {
		t.Error("PATCH erased rateLimit")
	}
	if _, ok := spec["loras"]; !ok {
		t.Error("PATCH erased loras")
	}
}

func TestProjectInferenceViewReadsNativeSpec(t *testing.T) {
	svc := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "infer.scclabs.dev/v1alpha1",
		"kind":       "InferenceService",
		"metadata": map[string]any{
			"name":      "qwen-svc",
			"namespace": "team-a",
		},
		"spec": map[string]any{
			"instanceTypeRef": "gpu-h100-1x",
			"engine":          map[string]any{"type": "vllm", "image": "vllm/vllm-openai:v0.6.0"},
			"topology":        map[string]any{"replicas": int64(2)},
			"routing":         map[string]any{"enabled": true, "modelName": "qwen-2.5", "visibility": "Public"},
			"rateLimit":       map[string]any{"enabled": true, "defaultTier": "gold", "tokensPerMinute": int64(9000)},
			"loras": []any{
				map[string]any{"name": "sql", "artifactName": "sql-lora", "exposedModelName": "qwen-sql"},
			},
		},
	}}
	view := ProjectInferenceView(svc, "example.dev", 7443)
	if view.InstanceType != "gpu-h100-1x" {
		t.Errorf("InstanceType = %q", view.InstanceType)
	}
	if view.Route == nil || !view.Route.Enabled || view.Route.ModelName != "qwen-2.5" {
		t.Errorf("Route = %+v", view.Route)
	}
	if view.URL != "https://qwen-svc-team-a.example.dev:7443/v1" {
		t.Errorf("URL = %q", view.URL)
	}
	if view.RateLimit == nil || !view.RateLimit.Enabled || view.RateLimit.DefaultTier != "gold" || view.RateLimit.TokensPerMinute != 9000 {
		t.Errorf("RateLimit = %+v", view.RateLimit)
	}
	if len(view.LoRAAdapters) != 1 || view.LoRAAdapters[0].ArtifactName != "sql-lora" {
		t.Errorf("LoRAAdapters = %+v", view.LoRAAdapters)
	}

	// Disabled routing must not publish an access URL.
	svc.Object["spec"].(map[string]any)["routing"] = map[string]any{"enabled": false}
	if got := ProjectInferenceView(svc, "example.dev", 7443); got.URL != "" {
		t.Errorf("disabled routing published URL %q", got.URL)
	}
}
