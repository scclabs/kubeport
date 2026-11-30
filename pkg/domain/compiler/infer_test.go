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
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestCompileInference5In1AndPruneStale(t *testing.T) {
	it := &ParsedInstanceType{
		Name:     "gpu-h100-1x",
		CPU:      16,
		Memory:   "64Gi",
		GPUs:     1,
		GPUModel: "NVIDIA-H100",
		RDMA:     true,
	}
	bundle, err := CompileInferenceBundle("team-a", &domainv1.InferenceCreateRequest{
		Name:         "qwen-svc",
		Image:        "vllm/vllm-openai:v0.6.0",
		InstanceType: it.Name,
		ModelMounts:  []domainv1.ModelMountSpec{{ModelCache: "qwen2", MountPath: "/models/qwen2"}},
		Route:        &domainv1.InferenceRouteSpec{Enabled: true, ModelName: "qwen-2.5", Visibility: "Public"},
		RateLimit:    &domainv1.InferenceRateLimitSpec{Enabled: true, RequestsPerMinute: 120},
		LoRAAdapters: []domainv1.InferenceLoRASpec{{ArtifactName: "sql-lora", ExposedModelName: "qwen-sql"}},
	}, it, nil, []ResolvedModelMount{{
		ModelCache: "qwen2",
		MountPath:  "/models/qwen2",
		ClaimName:  "cas-pvc",
		SubPath:    "blobs/qwen2",
	}}, "team-a-lq", "alice", "uid-inf-1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.ModelRoute == nil || bundle.RateLimit == nil || len(bundle.LoRAs) != 1 {
		t.Fatalf("expected ModelRoute, TokenRateLimitPolicy, and 1 LoRABinding: %+v", bundle)
	}

	// Snapshot round-trip produces identical companion names.
	fromSnap, err := CompileInferenceCompanionsFromSnapshot(bundle.Core)
	if err != nil || fromSnap.RateLimit == nil || len(fromSnap.LoRAs) != 1 {
		t.Fatalf("snapshot round-trip failed: err=%v bundle=%+v", err, fromSnap)
	}

	// Simulate PATCH removing rateLimit & LoRAs -> stale companions detected for deletion.
	bundleNoRL, err := CompileInferenceBundle("team-a", &domainv1.InferenceCreateRequest{
		Name:         "qwen-svc",
		Image:        "vllm/vllm-openai:v0.6.0",
		InstanceType: it.Name,
		Route:        &domainv1.InferenceRouteSpec{Enabled: true},
	}, it, nil, nil, "", "alice", "uid-inf-1", 4)
	if err != nil {
		t.Fatal(err)
	}
	staleRoutes, staleLimits, staleLoRAs := ComputeStaleInferenceCompanions(
		"qwen-svc",
		bundleNoRL,
		[]unstructured.Unstructured{*bundle.ModelRoute},
		[]unstructured.Unstructured{*bundle.RateLimit},
		[]unstructured.Unstructured{*bundle.LoRAs[0]},
	)
	if len(staleRoutes) != 0 || len(staleLimits) != 1 || staleLimits[0] != "qwen-svc-ratelimit" || len(staleLoRAs) != 1 {
		t.Fatalf("unexpected stale results: routes=%v limits=%v loras=%v", staleRoutes, staleLimits, staleLoRAs)
	}

	// Unmanaged object with different labels must never be pruned.
	unmanaged := *bundle.RateLimit.DeepCopy()
	unmanaged.SetLabels(map[string]string{wellknown.LabelManagedBy: "manual"})
	_, staleUnmanaged, _ := ComputeStaleInferenceCompanions("qwen-svc", bundleNoRL, nil, []unstructured.Unstructured{unmanaged}, nil)
	if len(staleUnmanaged) != 0 {
		t.Fatalf("must not prune unmanaged rate limit: %v", staleUnmanaged)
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
	bundle, err := CompileInferenceBundle("team-a", original, nil, nil, []ResolvedModelMount{{
		ModelCache: "qwen2", MountPath: "/models/qwen2", ClaimName: "cas-pvc", SubPath: "blobs/qwen2",
	}}, "team-a-lq", "alice", "uid-inf-1", 3)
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
		t.Errorf("companions lost: route=%+v limit=%+v loras=%+v", hydrated.Route, hydrated.RateLimit, hydrated.LoRAAdapters)
	}
	if hydrated.ExternalLabels["tenant"] != "team-a" {
		t.Errorf("external labels lost: %+v", hydrated.ExternalLabels)
	}

	// Recompiling the hydrated request must reproduce the original spec
	// exactly: a PATCH that changes nothing must be a no-op.
	recompiled, err := CompileInferenceBundle("team-a", &hydrated, nil, nil, []ResolvedModelMount{{
		ModelCache: "qwen2", MountPath: "/models/qwen2", ClaimName: "cas-pvc", SubPath: "blobs/qwen2",
	}}, "team-a-lq", "alice", "uid-inf-1", 3)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(bundle.Core.Object["spec"], recompiled.Core.Object["spec"]) {
		t.Errorf("recompiled spec diverged:\noriginal:   %#v\nrecompiled: %#v",
			bundle.Core.Object["spec"], recompiled.Core.Object["spec"])
	}

	// A partial caller PATCH overlays only the changed field.
	hydrated.DisplayName = "Qwen Serving v2"
	patched, err := CompileInferenceBundle("team-a", &hydrated, nil, nil, []ResolvedModelMount{{
		ModelCache: "qwen2", MountPath: "/models/qwen2", ClaimName: "cas-pvc", SubPath: "blobs/qwen2",
	}}, "team-a-lq", "alice", "uid-inf-1", 4)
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
}
