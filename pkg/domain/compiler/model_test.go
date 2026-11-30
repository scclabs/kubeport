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

func TestModelAggregationCacheAndExport(t *testing.T) {
	repos := []unstructured.Unstructured{{
		Object: map[string]any{
			"metadata": map[string]any{"name": "qwen2-repo", "namespace": "team-a"},
			"status":   map[string]any{"ociRepository": "harbor.local/models/qwen2"},
		},
	}}
	artifacts := []unstructured.Unstructured{{
		Object: map[string]any{
			"metadata": map[string]any{"name": "qwen2-7b", "namespace": "team-a"},
			"spec": map[string]any{
				"repositoryRef": "qwen2-repo",
				"versionTag":    "v1",
				"artifactType":  "FullWeight",
				"ociDigest":     "sha256:abc",
				"stage":         "Production",
			},
		},
	}}
	caches := []unstructured.Unstructured{{
		Object: map[string]any{
			"metadata": map[string]any{"name": "qwen2-7b-cache", "namespace": "team-a"},
			"spec":     map[string]any{"artifactRef": map[string]any{"name": "qwen2-7b"}},
			"status": map[string]any{
				"phase": "Ready",
				"mountSpec": map[string]any{
					"mode":      "ReadOnlyManyPVC",
					"claimName": "cas-shared-pvc",
					"subPath":   "blobs/sha256-abc",
				},
			},
		},
	}}

	models := AggregateModelsView(repos, artifacts, caches)
	if len(models) != 1 || models[0].CacheState != "Cached" || models[0].MountSpec == nil || models[0].MountSpec.SubPath != "blobs/sha256-abc" {
		t.Fatalf("unexpected models view: %+v", models)
	}
	if models[0].OCIReference != "harbor.local/models/qwen2:v1" {
		t.Fatalf("unexpected ociReference: %q", models[0].OCIReference)
	}

	mc, err := CompileModelCache("team-a", "qwen2-7b", &domainv1.ModelCacheRequest{EnableP2P: true}, &artifacts[0], "alice")
	if err != nil {
		t.Fatal(err)
	}
	if strategy, _, _ := unstructured.NestedString(mc.Object, "spec", "strategy"); strategy != "SharedFilesystem" {
		t.Fatalf("unexpected strategy %q", strategy)
	}

	exp, err := CompileModelExport("team-a", &domainv1.ModelExportRequest{
		SourceVolume:   "datasets",
		SubPath:        "checkpoints/step-100",
		TargetArtifact: "llama3-ft:v1",
	}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	repo, _, _ := unstructured.NestedString(exp.Object, "spec", "targetRepository")
	tag, _, _ := unstructured.NestedString(exp.Object, "spec", "versionTag")
	if repo != "llama3-ft" || tag != "v1" {
		t.Fatalf("unexpected export target: %q:%q", repo, tag)
	}
}
