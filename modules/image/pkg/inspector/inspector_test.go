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

package inspector

import "testing"

func TestInspectCompatibility(t *testing.T) {
	cfg := ImageConfig{
		OS:           "linux",
		Architecture: "amd64",
		Env:          []string{"CUDA_VERSION=12.4.1"},
		Labels:       map[string]string{"kubeport.scclabs.dev/scopes": "train,devbox"},
	}
	rep := Inspect(&cfg, TargetSpec{WorkloadKind: "train", Architecture: "amd64", RequireCUDA: true, MinCUDA: "12.0"})
	if !rep.Compatible || len(rep.Errors) != 0 {
		t.Fatalf("expected compatible report, got %+v", rep)
	}

	badArch := Inspect(&cfg, TargetSpec{WorkloadKind: "train", Architecture: "arm64"})
	if badArch.Compatible {
		t.Fatal("architecture mismatch must fail")
	}

	badScope := Inspect(&cfg, TargetSpec{WorkloadKind: "infer", Architecture: "amd64"})
	if badScope.Compatible {
		t.Fatal("disallowed workload scope must fail")
	}

	oldCUDA := Inspect(&cfg, TargetSpec{WorkloadKind: "train", Architecture: "amd64", RequireCUDA: true, MinCUDA: "13.0"})
	if oldCUDA.Compatible {
		t.Fatal("CUDA older than MinCUDA must fail")
	}

	devboxWarn := Inspect(&ImageConfig{
		OS: "linux", Architecture: "amd64", Entrypoint: []string{"/usr/bin/python3"},
	}, TargetSpec{WorkloadKind: "devbox", Architecture: "amd64"})
	if !devboxWarn.Compatible || len(devboxWarn.Warnings) == 0 {
		t.Fatalf("expected warning for custom Entrypoint on devbox, got %+v", devboxWarn)
	}
}
