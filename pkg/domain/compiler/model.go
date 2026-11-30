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
	"fmt"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// AggregateModelsView merges ModelRepository, ModelArtifact, and ModelCache objects
// into unified ModelView rows showing cache state and mount coordinates.
func AggregateModelsView(repos, artifacts, caches []unstructured.Unstructured) []domainv1.ModelView {
	repoByKey := make(map[string]*unstructured.Unstructured, len(repos))
	for i := range repos {
		r := &repos[i]
		repoByKey[r.GetNamespace()+"/"+r.GetName()] = r
	}

	cachesByArt := make(map[string]*unstructured.Unstructured, len(caches))
	usedCache := make(map[string]bool, len(caches))
	for i := range caches {
		c := &caches[i]
		artName, _, _ := unstructured.NestedString(c.Object, "spec", "artifactRef", "name")
		artNS, _, _ := unstructured.NestedString(c.Object, "spec", "artifactRef", "namespace")
		if artNS == "" {
			artNS = c.GetNamespace()
		}
		if artName != "" {
			cachesByArt[artNS+"/"+artName] = c
		}
	}

	out := make([]domainv1.ModelView, 0, len(artifacts)+len(caches))
	for i := range artifacts {
		a := &artifacts[i]
		key := a.GetNamespace() + "/" + a.GetName()
		repoRef, _, _ := unstructured.NestedString(a.Object, "spec", "repositoryRef")
		versionTag, _, _ := unstructured.NestedString(a.Object, "spec", "versionTag")
		artType, _, _ := unstructured.NestedString(a.Object, "spec", "artifactType")
		digest, _, _ := unstructured.NestedString(a.Object, "spec", "ociDigest")
		stage, _, _ := unstructured.NestedString(a.Object, "spec", "stage")
		ociRef, _, _ := unstructured.NestedString(a.Object, "status", "ociReference")
		if ociRef == "" {
			if repoObj := repoByKey[a.GetNamespace()+"/"+repoRef]; repoObj != nil {
				ociRepo, _, _ := unstructured.NestedString(repoObj.Object, "status", "ociRepository")
				if ociRepo != "" && versionTag != "" {
					ociRef = ociRepo + ":" + versionTag
				}
			}
		}

		mv := domainv1.ModelView{
			Name:         a.GetName(),
			Namespace:    a.GetNamespace(),
			Repository:   repoRef,
			VersionTag:   versionTag,
			ArtifactType: artType,
			OCIDigest:    digest,
			OCIReference: ociRef,
			Stage:        stage,
			CacheState:   "Uncached",
		}
		if ts := a.GetCreationTimestamp(); !ts.IsZero() {
			mv.CreatedAt = ts.UTC().Format(time.RFC3339)
		}
		if c := cachesByArt[key]; c != nil {
			usedCache[c.GetNamespace()+"/"+c.GetName()] = true
			applyCacheToModelView(&mv, c)
		}
		out = append(out, mv)
	}

	// Include standalone ModelCache objects referencing external/cross-namespace artifacts.
	for i := range caches {
		c := &caches[i]
		if usedCache[c.GetNamespace()+"/"+c.GetName()] {
			continue
		}
		artName, _, _ := unstructured.NestedString(c.Object, "spec", "artifactRef", "name")
		digest, _, _ := unstructured.NestedString(c.Object, "spec", "artifactRef", "ociDigest")
		mv := domainv1.ModelView{
			Name:       c.GetName(),
			Namespace:  c.GetNamespace(),
			Repository: artName,
			OCIDigest:  digest,
			CacheState: "Uncached",
		}
		if ts := c.GetCreationTimestamp(); !ts.IsZero() {
			mv.CreatedAt = ts.UTC().Format(time.RFC3339)
		}
		applyCacheToModelView(&mv, c)
		out = append(out, mv)
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Namespace != out[j].Namespace {
			return out[i].Namespace < out[j].Namespace
		}
		return out[i].Name < out[j].Name
	})
	return out
}

func applyCacheToModelView(mv *domainv1.ModelView, c *unstructured.Unstructured) {
	mv.CacheName = c.GetName()
	phase, _, _ := unstructured.NestedString(c.Object, "status", "phase")
	switch phase {
	case "Ready":
		mv.CacheState = "Cached"
	case "Pending", "WarmingUp":
		mv.CacheState = "Caching"
	case "":
		mv.CacheState = "Caching"
	default:
		mv.CacheState = phase
	}
	mode, _, _ := unstructured.NestedString(c.Object, "status", "mountSpec", "mode")
	claim, _, _ := unstructured.NestedString(c.Object, "status", "mountSpec", "claimName")
	subPath, _, _ := unstructured.NestedString(c.Object, "status", "mountSpec", "subPath")
	hostPath, _, _ := unstructured.NestedString(c.Object, "status", "mountSpec", "hostPath")
	ociRef, _, _ := unstructured.NestedString(c.Object, "status", "mountSpec", "ociReference")
	if ociRef != "" && mv.OCIReference == "" {
		mv.OCIReference = ociRef
	}
	if mode != "" || claim != "" || hostPath != "" {
		mv.MountSpec = &domainv1.ModelCacheMountInfo{
			Mode:      mode,
			ClaimName: claim,
			SubPath:   subPath,
			HostPath:  hostPath,
		}
	}
}

// CompileModelCache builds a ModelCache CR to prewarm artifact into cluster storage.
func CompileModelCache(ns, name string, req *domainv1.ModelCacheRequest, artifact *unstructured.Unstructured, actor string) (*unstructured.Unstructured, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, fmt.Errorf("model name is required")
	}
	strategy := "SharedFilesystem"
	if req != nil && strings.TrimSpace(req.Strategy) != "" {
		strategy = strings.TrimSpace(req.Strategy)
	}

	artRef := map[string]any{"name": name, "namespace": ns}
	if artifact != nil {
		artRef["name"] = artifact.GetName()
		artRef["namespace"] = artifact.GetNamespace()
		if digest, ok, _ := unstructured.NestedString(artifact.Object, "spec", "ociDigest"); ok && digest != "" {
			artRef["ociDigest"] = digest
		}
	}

	spec := map[string]any{
		"artifactRef": artRef,
		"strategy":    strategy,
	}
	if req != nil {
		if req.EnableP2P {
			spec["enableP2P"] = true
		}
		if req.TTLHoursAfterUnused > 0 {
			spec["ttlHoursAfterUnused"] = int64(req.TTLHoursAfterUnused)
		}
		if req.CachePoolName != "" || req.PVCName != "" {
			sf := map[string]any{}
			if req.CachePoolName != "" {
				sf["cachePoolName"] = req.CachePoolName
			}
			if req.PVCName != "" {
				sf["pvcName"] = req.PVCName
			}
			spec["sharedFilesystem"] = sf
		}
	}

	ann := map[string]any{}
	if actor != "" {
		ann[wellknown.AnnotationCreatedBy] = actor
	}
	meta := map[string]any{
		"name":      wellknown.SanitizeName(name),
		"namespace": ns,
		"labels": map[string]any{
			wellknown.LabelManagedBy: wellknown.ManagedByValue,
		},
	}
	if len(ann) > 0 {
		meta["annotations"] = ann
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "modelhub.scclabs.dev/v1alpha1",
			"kind":       "ModelCache",
			"metadata":   meta,
			"spec":       spec,
		},
	}, nil
}

// CompileModelExport builds a ModelExport CR archiving weights from an active PVC.
func CompileModelExport(ns string, req *domainv1.ModelExportRequest, actor string) (*unstructured.Unstructured, error) {
	if req == nil {
		return nil, fmt.Errorf("modelexport request is required")
	}
	vol := strings.TrimSpace(req.SourceVolume)
	if vol == "" {
		return nil, fmt.Errorf("sourceVolume is required")
	}
	if strings.Contains(req.SubPath, "..") {
		return nil, fmt.Errorf("subPath must not traverse parent directories")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	repo := strings.TrimSpace(req.TargetRepository)
	tag := strings.TrimSpace(req.VersionTag)
	if repo == "" && strings.TrimSpace(req.TargetArtifact) != "" {
		target := strings.TrimSpace(req.TargetArtifact)
		if r, t, ok := strings.Cut(target, ":"); ok {
			repo, tag = r, t
		} else {
			repo = target
		}
	}
	if repo == "" {
		return nil, fmt.Errorf("targetRepository or targetArtifact is required")
	}
	if tag == "" {
		tag = "latest"
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = wellknown.SanitizeName(fmt.Sprintf("export-%s-%s", repo, tag))
	}

	pvcSource := map[string]any{"claimName": vol}
	if strings.TrimSpace(req.SubPath) != "" {
		pvcSource["subPath"] = strings.TrimSpace(req.SubPath)
	}
	if len(req.IncludePatterns) > 0 {
		pvcSource["includePatterns"] = stringSliceToAny(req.IncludePatterns)
	}
	if len(req.ExcludePatterns) > 0 {
		pvcSource["excludePatterns"] = stringSliceToAny(req.ExcludePatterns)
	}

	spec := map[string]any{
		"source":           map[string]any{"pvcSource": pvcSource},
		"targetRepository": repo,
		"versionTag":       tag,
	}
	if req.ArtifactType != "" {
		spec["artifactType"] = req.ArtifactType
	}
	if req.InitialStage != "" {
		spec["initialStage"] = req.InitialStage
	}

	ann := buildAnnotationsAny(actor, req.ExternalLabels, nil)
	meta := map[string]any{
		"name":      name,
		"namespace": ns,
		"labels": map[string]any{
			wellknown.LabelManagedBy: wellknown.ManagedByValue,
		},
	}
	if len(ann) > 0 {
		meta["annotations"] = ann
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "modelhub.scclabs.dev/v1alpha1",
			"kind":       "ModelExport",
			"metadata":   meta,
			"spec":       spec,
		},
	}, nil
}

// CompileModelArtifact builds a ModelArtifact CR registering an externally
// published OCI/ModelPack artifact.
func CompileModelArtifact(ns string, req *domainv1.ModelRegisterRequest, actor string) (*unstructured.Unstructured, error) {
	if req == nil {
		return nil, fmt.Errorf("model register request is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("model name is required")
	}
	repo := strings.TrimSpace(req.Repository)
	if repo == "" {
		return nil, fmt.Errorf("repository is required")
	}
	digest := strings.TrimSpace(req.OCIDigest)
	if digest == "" {
		return nil, fmt.Errorf("ociDigest is required for an externally registered artifact")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	spec := map[string]any{
		"repositoryRef": repo,
		"ociDigest":     digest,
	}
	if tag := strings.TrimSpace(req.VersionTag); tag != "" {
		spec["versionTag"] = tag
	}
	if req.ArtifactType != "" {
		spec["artifactType"] = req.ArtifactType
	}
	if req.Stage != "" {
		spec["stage"] = req.Stage
	}

	ann := buildAnnotationsAny(actor, req.ExternalLabels, nil)
	meta := map[string]any{
		"name":      name,
		"namespace": ns,
		"labels": map[string]any{
			wellknown.LabelManagedBy: wellknown.ManagedByValue,
		},
	}
	if len(ann) > 0 {
		meta["annotations"] = ann
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "modelhub.scclabs.dev/v1alpha1",
			"kind":       "ModelArtifact",
			"metadata":   meta,
			"spec":       spec,
		},
	}, nil
}

// ProjectModelExportView formats a ModelExport CR into a ModelExportView DTO.
func ProjectModelExportView(obj *unstructured.Unstructured) domainv1.ModelExportView {
	srcVol, _, _ := unstructured.NestedString(obj.Object, "spec", "source", "pvcSource", "claimName")
	repo, _, _ := unstructured.NestedString(obj.Object, "spec", "targetRepository")
	tag, _, _ := unstructured.NestedString(obj.Object, "spec", "versionTag")
	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	artName, _, _ := unstructured.NestedString(obj.Object, "status", "artifactName")
	digest, _, _ := unstructured.NestedString(obj.Object, "status", "exportedDigest")
	msg, _, _ := unstructured.NestedString(obj.Object, "status", "message")
	var createdAt string
	if ts := obj.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}
	return domainv1.ModelExportView{
		Name:             obj.GetName(),
		Namespace:        obj.GetNamespace(),
		SourceVolume:     srcVol,
		TargetRepository: repo,
		VersionTag:       tag,
		Phase:            phase,
		ArtifactName:     artName,
		ExportedDigest:   digest,
		Message:          msg,
		CreatedAt:        createdAt,
		ExternalLabels:   wellknown.ExtractExternalLabels(obj.GetAnnotations()),
	}
}
