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
)

func modelCacheObj(name, artifact, artifactNS string) unstructured.Unstructured {
	spec := map[string]any{}
	if artifact != "" {
		ref := map[string]any{"name": artifact}
		if artifactNS != "" {
			ref["namespace"] = artifactNS
		}
		spec["artifactRef"] = ref
	}
	return unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "modelhub.scclabs.dev/v1alpha1",
		"kind":       "ModelCache",
		"metadata":   map[string]any{"name": name, "namespace": "team-a"},
		"spec":       spec,
	}}
}

func TestSelectModelCacheExactNameWins(t *testing.T) {
	caches := []unstructured.Unstructured{
		modelCacheObj("alpha", "qwen", ""),
		modelCacheObj("qwen-nvme", "qwen", ""),
	}
	got := SelectModelCache(caches, "qwen-nvme")
	if got == nil || got.GetName() != "qwen-nvme" {
		t.Fatalf("SelectModelCache = %v, want qwen-nvme", got)
	}
}

func TestSelectModelCacheFallsBackToArtifact(t *testing.T) {
	caches := []unstructured.Unstructured{
		modelCacheObj("qwen-nvme", "qwen", ""),
		modelCacheObj("llama", "llama-3", ""),
	}
	got := SelectModelCache(caches, "qwen")
	if got == nil || got.GetName() != "qwen-nvme" {
		t.Fatalf("SelectModelCache = %v, want qwen-nvme", got)
	}
}

func TestSelectModelCacheAmbiguousArtifactIsDeterministic(t *testing.T) {
	caches := []unstructured.Unstructured{
		modelCacheObj("qwen-nvme", "qwen", ""),
		modelCacheObj("alpha", "qwen", ""),
	}
	for i := 0; i < 3; i++ {
		got := SelectModelCache(caches, "qwen")
		if got == nil || got.GetName() != "alpha" {
			t.Fatalf("SelectModelCache = %v, want lexical first alpha", got)
		}
	}
}

func TestSelectModelCacheNotFound(t *testing.T) {
	caches := []unstructured.Unstructured{modelCacheObj("qwen-nvme", "qwen", "")}
	if got := SelectModelCache(caches, "missing"); got != nil {
		t.Fatalf("SelectModelCache = %v, want nil", got.GetName())
	}
	if got := SelectModelCache(nil, "missing"); got != nil {
		t.Fatalf("SelectModelCache(nil) = %v, want nil", got.GetName())
	}
}

func TestModelCacheArtifact(t *testing.T) {
	cases := []struct {
		name     string
		obj      *unstructured.Unstructured
		wantName string
		wantNS   string
	}{
		{name: "identity recorded", obj: func() *unstructured.Unstructured {
			o := modelCacheObj("c", "qwen", "model-hub")
			return &o
		}(), wantName: "qwen", wantNS: "model-hub"},
		{name: "namespace omitted", obj: func() *unstructured.Unstructured {
			o := modelCacheObj("c", "qwen", "")
			return &o
		}(), wantName: "qwen"},
		{name: "no artifactRef", obj: func() *unstructured.Unstructured {
			o := modelCacheObj("c", "", "")
			return &o
		}()},
		{name: "nil object"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			name, ns := ModelCacheArtifact(tc.obj)
			if name != tc.wantName || ns != tc.wantNS {
				t.Fatalf("ModelCacheArtifact = (%q, %q), want (%q, %q)", name, ns, tc.wantName, tc.wantNS)
			}
		})
	}
}
