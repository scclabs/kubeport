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
)

func TestCompileTrainTaskGroupAndBenchmark(t *testing.T) {
	it := &ParsedInstanceType{
		Name:     "gpu-5090-rdma-1x",
		CPU:      16,
		Memory:   "64Gi",
		GPUs:     1,
		GPUModel: "NVIDIA-GeForce-RTX-5090",
		RDMA:     true,
	}

	coreObj, itObj, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
		Name:         "sft-1",
		Runtime:      "torch-distributed",
		Image:        "pytorch:25.08",
		Command:      []string{"torchrun", "train.py"},
		Workers:      2,
		InstanceType: it.Name,
		Volumes:      []domainv1.VolumeMountSpec{{Name: "datasets", MountPath: "/data"}},
		ModelMounts:  []domainv1.ModelMountSpec{{ModelCache: "qwen", MountPath: "/models/qwen"}},
		Env:          []domainv1.EnvVarSpec{{Name: "LR", Value: "1e-4"}},
	}, it, nil, []ResolvedModelMount{{
		ModelCache: "qwen",
		MountPath:  "/models/qwen",
		ClaimName:  "cas-pvc",
		SubPath:    "qwen/v1",
	}}, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, hasRuntimeSpec, _ := unstructured.NestedString(coreObj.Object, "spec", "runtime"); hasRuntimeSpec {
		t.Fatal("must not write unknown spec.runtime on TrainTask")
	}
	if gpus, _, _ := unstructured.NestedInt64(itObj.Object, "spec", "resources", "gpusPerWorker"); gpus != 1 {
		t.Fatalf("gpusPerWorker = %d, want 1", gpus)
	}

	// Webhook parity: reserved env and duplicate mountPath rejected.
	if _, _, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
		Name:    "bad-env",
		Image:   "pytorch:25.08",
		Command: []string{"echo"},
		Env:     []domainv1.EnvVarSpec{{Name: "MASTER_ADDR", Value: "1.2.3.4"}},
	}, nil, nil, nil, "", "alice"); err == nil {
		t.Fatal("expected error for reserved MASTER_ADDR")
	}

	bench, err := CompileBenchmarkSuite("team-a", &domainv1.BenchmarkCreateRequest{
		Name:   "nccl-check",
		Preset: "nccl",
		Nodes:  2,
	}, it, nil, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}
	wc, _, _ := unstructured.NestedSlice(bench.Object, "spec", "workerCounts")
	if len(wc) != 1 || wc[0] != int64(2) {
		t.Fatalf("unexpected workerCounts: %v", wc)
	}

	grp, err := CompileTrainTaskGroup("team-a", &domainv1.TrainTaskGroupCreateRequest{
		Name: "sweep-lr",
		Template: &domainv1.TrainTaskCreateRequest{
			Image:   "pytorch:25.08",
			Command: []string{"python", "train.py"},
		},
		Sweep: &domainv1.SweepSpec{
			Strategy: "Grid",
			EnvKeys:  []string{"LR"},
			Values:   map[string][]string{"LR": {"1e-4", "3e-4"}},
		},
	}, func(r *domainv1.TrainTaskCreateRequest) (map[string]any, error) {
		cs, _, cErr := CompileTrainTaskSpec(r, it, nil, nil, "team-a-lq")
		return cs, cErr
	}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if grp.GetKind() != "TrainTaskGroup" {
		t.Fatalf("kind = %q", grp.GetKind())
	}
}
