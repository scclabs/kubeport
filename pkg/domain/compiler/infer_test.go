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
