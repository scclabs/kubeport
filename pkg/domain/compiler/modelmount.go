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
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// ResolvedModelMount represents a verified ModelCache mount specification.
// It is used by TrainTask and InferenceService; DevBox mounts model weights
// through ordinary namespace PVC volumes instead.
//
// ArtifactName/ArtifactNamespace carry the ModelArtifact identity recorded in
// the cache's spec.artifactRef. InferenceService.spec.modelRef is keyed by that
// identity (the infer operator binds a Ready cache for the artifact itself),
// while TrainTask.spec.modelMounts and the claim snapshot keep using the cache.
type ResolvedModelMount struct {
	ModelCache        string
	ArtifactName      string
	ArtifactNamespace string
	MountPath         string
	ClaimName         string
	SubPath           string
	Mode              string
	HostPath          string
}

// ModelCacheArtifact returns the ModelArtifact identity named by a ModelCache's
// spec.artifactRef. It returns empty strings when the object is nil or carries
// no reference.
func ModelCacheArtifact(mc *unstructured.Unstructured) (name, namespace string) {
	if mc == nil {
		return "", ""
	}
	name, _, _ = unstructured.NestedString(mc.Object, "spec", "artifactRef", "name")
	namespace, _, _ = unstructured.NestedString(mc.Object, "spec", "artifactRef", "namespace")
	return name, namespace
}

// SelectModelCache resolves the cache a caller asked for. An exact metadata.name
// match always wins; otherwise the requested name is treated as a ModelArtifact
// name and the first cache warming that artifact (lexically by name, matching
// the infer operator's list order) is returned. It returns nil when nothing
// matches.
func SelectModelCache(caches []unstructured.Unstructured, requested string) *unstructured.Unstructured {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return nil
	}
	for i := range caches {
		if caches[i].GetName() == requested {
			return &caches[i]
		}
	}
	sorted := make([]*unstructured.Unstructured, 0, len(caches))
	for i := range caches {
		if name, _ := ModelCacheArtifact(&caches[i]); name == requested {
			sorted = append(sorted, &caches[i])
		}
	}
	if len(sorted) == 0 {
		return nil
	}
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].GetName() < sorted[j].GetName() })
	return sorted[0]
}
