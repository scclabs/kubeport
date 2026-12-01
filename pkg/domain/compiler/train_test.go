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

func TestCompileTrainTaskGroupAndBenchmark(t *testing.T) {
	it := &ParsedInstanceType{
		Name:     "gpu-5090-rdma-1x",
		CPU:      16,
		Memory:   "64Gi",
		GPUs:     1,
		GPUModel: "NVIDIA-GeForce-RTX-5090",
		RDMA:     true,
	}

	coreObj, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
		Name:         "sft-1",
		Runtime:      "torch-distributed",
		Image:        "pytorch:25.08",
		Command:      []string{"torchrun", "train.py"},
		Workers:      2,
		InstanceType: it.Name,
		Volumes:      []domainv1.VolumeMountSpec{{Name: "datasets", MountPath: "/data"}},
		ModelMounts:  []domainv1.ModelMountSpec{{ModelCache: "qwen", MountPath: "/models/qwen"}},
		Env:          []domainv1.EnvVarSpec{{Name: "LR", Value: "1e-4"}},
	}, nil, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, hasRuntimeSpec, _ := unstructured.NestedString(coreObj.Object, "spec", "runtime"); hasRuntimeSpec {
		t.Fatal("must not write unknown spec.runtime on TrainTask")
	}

	// D2=B: the flavor is passed through by name and never expanded.
	ref, _, _ := unstructured.NestedString(coreObj.Object, "spec", "instanceTypeRef")
	if ref != it.Name {
		t.Fatalf("spec.instanceTypeRef = %q, want %q", ref, it.Name)
	}
	if _, found, _ := unstructured.NestedMap(coreObj.Object, "spec", "resources"); found {
		t.Fatal("must not expand the flavor into spec.resources")
	}
	if _, found, _ := unstructured.NestedString(coreObj.Object, "spec", "instanceType"); found {
		t.Fatal("must not write the legacy spec.instanceType")
	}

	// D2=B: modelMounts pass through as ModelCache references, not claims.
	mm, _, _ := unstructured.NestedSlice(coreObj.Object, "spec", "modelMounts")
	if len(mm) != 1 {
		t.Fatalf("modelMounts = %v, want one entry", mm)
	}
	entry, ok := mm[0].(map[string]any)
	if !ok {
		t.Fatalf("modelMounts[0] = %T, want map", mm[0])
	}
	if entry["modelCache"] != "qwen" || entry["mountPath"] != "/models/qwen" {
		t.Fatalf("modelMounts[0] = %v", entry)
	}
	if _, found := entry["claimName"]; found {
		t.Fatal("must not resolve ModelCache to a claim")
	}

	// Webhook parity: reserved env rejected.
	if _, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
		Name:    "bad-env",
		Image:   "pytorch:25.08",
		Command: []string{"echo"},
		Env:     []domainv1.EnvVarSpec{{Name: "MASTER_ADDR", Value: "1.2.3.4"}},
	}, nil, "", "alice"); err == nil {
		t.Fatal("expected error for reserved MASTER_ADDR")
	}

	// modelMounts validation surfaces as a 400-worthy compiler error.
	for _, tc := range []struct {
		name  string
		mount domainv1.ModelMountSpec
	}{
		{"missing cache", domainv1.ModelMountSpec{MountPath: "/models/x"}},
		{"relative path", domainv1.ModelMountSpec{ModelCache: "qwen", MountPath: "models/x"}},
		{"root path", domainv1.ModelMountSpec{ModelCache: "qwen", MountPath: "/"}},
		{"dotdot path", domainv1.ModelMountSpec{ModelCache: "qwen", MountPath: "/models/../x"}},
	} {
		if _, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
			Name:        tc.name,
			Image:       "pytorch:25.08",
			Command:     []string{"echo"},
			ModelMounts: []domainv1.ModelMountSpec{tc.mount},
		}, nil, "", "alice"); err == nil {
			t.Fatalf("%s: expected validation error", tc.name)
		}
	}
	if _, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
		Name:    "dup-path",
		Image:   "pytorch:25.08",
		Command: []string{"echo"},
		ModelMounts: []domainv1.ModelMountSpec{
			{ModelCache: "a", MountPath: "/models/x"},
			{ModelCache: "b", MountPath: "/models/x"},
		},
	}, nil, "", "alice"); err == nil {
		t.Fatal("expected duplicate modelMounts mountPath rejection")
	}

	bench, err := CompileBenchmarkSuite("team-a", &domainv1.BenchmarkCreateRequest{
		Name:   "nccl-check",
		Preset: "nccl",
		Nodes:  2,
	}, it, "team-a-lq", "alice")
	if err != nil {
		t.Fatal(err)
	}
	wc, _, _ := unstructured.NestedSlice(bench.Object, "spec", "workerCounts")
	if len(wc) != 1 || wc[0] != int64(2) {
		t.Fatalf("unexpected workerCounts: %v", wc)
	}
	// BenchmarkSuite now carries the flavor natively; the trainjob operator
	// resolves it on every child TrainTask, so the gateway writes no expansion.
	if ref, _, _ := unstructured.NestedString(bench.Object, "spec", "instanceTypeRef"); ref != it.Name {
		t.Fatalf("benchmark spec.instanceTypeRef = %q, want %q", ref, it.Name)
	}
	for _, field := range []string{"instanceType", "gpuType"} {
		if _, found, _ := unstructured.NestedString(bench.Object, "spec", field); found {
			t.Fatalf("benchmark spec.%s must not be expanded from the flavor", field)
		}
	}
	if _, found, _ := unstructured.NestedMap(bench.Object, "spec", "resources"); found {
		t.Fatal("benchmark spec.resources must not be expanded from the flavor")
	}
	if got := bench.GetLabels()[wellknown.LabelInstanceType]; got != it.Name {
		t.Fatalf("benchmark instance-type label = %q, want %q", got, it.Name)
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
		return CompileTrainTaskSpec(r, nil, "team-a-lq")
	}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if grp.GetKind() != "TrainTaskGroup" {
		t.Fatalf("kind = %q", grp.GetKind())
	}
}

func TestProjectTrainTaskViewInstanceTypePrecedence(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "trainjob.scclabs.dev/v1alpha1",
		"kind":       "TrainTask",
		"metadata": map[string]any{
			"name":      "sft-1",
			"namespace": "team-a",
			"labels":    map[string]any{"kubeport.scclabs.dev/instance-type": "label-flavor"},
		},
		"spec": map[string]any{
			"instanceTypeRef": "ref-flavor",
			"instanceType":    "legacy-flavor",
		},
	}}
	if got := ProjectTrainTaskView(obj).InstanceType; got != "ref-flavor" {
		t.Fatalf("InstanceType = %q, want ref-flavor", got)
	}
	delete(obj.Object["spec"].(map[string]any), "instanceTypeRef")
	if got := ProjectTrainTaskView(obj).InstanceType; got != "legacy-flavor" {
		t.Fatalf("InstanceType = %q, want legacy-flavor", got)
	}
}

func TestProjectBenchmarkViewInstanceTypePrecedence(t *testing.T) {
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "trainjob.scclabs.dev/v1alpha1",
		"kind":       "BenchmarkSuite",
		"metadata": map[string]any{
			"name":      "nccl-1",
			"namespace": "team-a",
			"labels":    map[string]any{wellknown.LabelInstanceType: "label-flavor"},
		},
		"spec": map[string]any{
			"instanceTypeRef": "ref-flavor",
			"instanceType":    "legacy-flavor",
		},
	}}
	if got := ProjectBenchmarkView(obj).InstanceType; got != "ref-flavor" {
		t.Fatalf("InstanceType = %q, want ref-flavor", got)
	}
	delete(obj.Object["spec"].(map[string]any), "instanceTypeRef")
	if got := ProjectBenchmarkView(obj).InstanceType; got != "legacy-flavor" {
		t.Fatalf("InstanceType = %q, want legacy-flavor", got)
	}
	delete(obj.Object["spec"].(map[string]any), "instanceType")
	if got := ProjectBenchmarkView(obj).InstanceType; got != "label-flavor" {
		t.Fatalf("InstanceType = %q, want label-flavor", got)
	}
}

func TestCompileTrainTaskExplicitResources(t *testing.T) {
	obj, err := CompileTrainTask("team-a", &domainv1.TrainTaskCreateRequest{
		Name:    "explicit",
		Image:   "pytorch:25.08",
		Command: []string{"python", "train.py"},
		Workers: 2,
		Resources: &domainv1.ResourceSpec{
			CPU:    "8",
			Memory: "32Gi",
			RDMA:   true,
		},
	}, nil, "", "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, found, _ := unstructured.NestedString(obj.Object, "spec", "instanceTypeRef"); found {
		t.Fatal("explicit resources must not carry instanceTypeRef")
	}
	res, _, _ := unstructured.NestedMap(obj.Object, "spec", "resources")
	if res["cpu"] != "8" || res["memory"] != "32Gi" {
		t.Fatalf("resources = %v", res)
	}
	if gpus, _, _ := unstructured.NestedInt64(obj.Object, "spec", "resources", "gpusPerWorker"); gpus != 0 {
		t.Fatalf("gpusPerWorker = %d, want 0", gpus)
	}
	if rdma, _, _ := unstructured.NestedBool(obj.Object, "spec", "rdma"); !rdma {
		t.Fatal("rdma = false, want true")
	}
}
