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
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const annotationPrewarm = "kubeport.scclabs.dev/prewarm"

// CompileImageBuild compiles an ImageBuildCreateRequest into an
// imgbuild.scclabs.dev/v1alpha1 ImageBuild object.
func CompileImageBuild(
	ns string,
	req *domainv1.ImageBuildCreateRequest,
	defaults *domainv1.PlatformDefaults,
	actor string,
) (*unstructured.Unstructured, error) {
	if req == nil {
		return nil, fmt.Errorf("imagebuild request is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("imagebuild name is required")
	}
	if strings.TrimSpace(req.OutputImage) == "" {
		return nil, fmt.Errorf("outputImage is required")
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	source := map[string]any{}
	switch {
	case req.Git != nil && strings.TrimSpace(req.Git.URL) != "":
		gitSrc := map[string]any{"url": strings.TrimSpace(req.Git.URL)}
		if req.Git.Revision != "" {
			gitSrc["revision"] = req.Git.Revision
		}
		if req.Git.ContextPath != "" {
			gitSrc["contextPath"] = req.Git.ContextPath
		}
		if req.Git.DockerfilePath != "" {
			gitSrc["dockerfilePath"] = req.Git.DockerfilePath
		}
		source["git"] = gitSrc
	case strings.TrimSpace(req.Dockerfile) != "":
		source["dockerfile"] = req.Dockerfile
	case strings.TrimSpace(req.BaseImage) != "" && strings.TrimSpace(req.Script) != "":
		source["baseImage"] = strings.TrimSpace(req.BaseImage)
		source["script"] = req.Script
	default:
		return nil, fmt.Errorf("one of dockerfile, git.url, or baseImage+script is required")
	}

	defaultReg := ""
	if defaults != nil {
		defaultReg = defaults.Registry
	}
	reg, repo, tag := splitOutputImage(req.OutputImage, req.Registry, defaultReg, ns)
	dest := map[string]any{
		"repository": repo,
		"tags":       []any{tag},
	}
	if reg != "" {
		dest["registry"] = reg
	}
	if strings.TrimSpace(req.CredentialsSecretRef) != "" {
		dest["credentialsSecretRef"] = strings.TrimSpace(req.CredentialsSecretRef)
	}

	var extra map[string]string
	if req.Prewarm {
		extra = map[string]string{annotationPrewarm: "true"}
	}
	ann := buildAnnotationsAny(actor, req.ExternalLabels, extra)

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
			"apiVersion": "imgbuild.scclabs.dev/v1alpha1",
			"kind":       "ImageBuild",
			"metadata":   meta,
			"spec": map[string]any{
				"destination": dest,
				"source":      source,
			},
		},
	}, nil
}

// CompileImagePrewarm builds a cluster-scoped ImagePrewarm CR triggered once an
// ImageBuild with prewarm=true succeeds.
func CompileImagePrewarm(ns, buildName, fullImage string) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "ImagePrewarm",
			"metadata": map[string]any{
				"name": wellknown.SanitizeName(ns + "-" + buildName),
				"labels": map[string]any{
					wellknown.LabelManagedBy:  wellknown.ManagedByValue,
					wellknown.LabelParentKind: "ImageBuild",
					wellknown.LabelParentName: buildName,
				},
				"annotations": map[string]any{
					"kubeport.scclabs.dev/parent-namespace": ns,
				},
			},
			"spec": map[string]any{
				"image":                 fullImage,
				"ttlHoursAfterComplete": int64(24),
			},
		},
	}
}

// ShouldPrewarmImageBuild reports whether an ImageBuild requested automatic node prewarming.
func ShouldPrewarmImageBuild(obj *unstructured.Unstructured) bool {
	return obj != nil && obj.GetAnnotations()[annotationPrewarm] == "true"
}

// ProjectImageBuildView formats an ImageBuild CR into an ImageBuildView DTO.
func ProjectImageBuildView(obj *unstructured.Unstructured, prewarmName string) domainv1.ImageBuildView {
	reg, _, _ := unstructured.NestedString(obj.Object, "spec", "destination", "registry")
	repo, _, _ := unstructured.NestedString(obj.Object, "spec", "destination", "repository")
	tags, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "destination", "tags")
	output := repo
	if reg != "" && repo != "" {
		output = strings.TrimRight(reg, "/") + "/" + strings.TrimLeft(repo, "/")
	}
	if len(tags) > 0 && output != "" {
		output += ":" + tags[0]
	}

	phase, _, _ := unstructured.NestedString(obj.Object, "status", "phase")
	digest, _, _ := unstructured.NestedString(obj.Object, "status", "digest")
	images, _, _ := unstructured.NestedStringSlice(obj.Object, "status", "images")
	msg, _, _ := unstructured.NestedString(obj.Object, "status", "message")
	startTime, _, _ := unstructured.NestedString(obj.Object, "status", "startTime")
	completionTime, _, _ := unstructured.NestedString(obj.Object, "status", "completionTime")

	var createdAt string
	if ts := obj.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}

	return domainv1.ImageBuildView{
		Name:           obj.GetName(),
		Namespace:      obj.GetNamespace(),
		OutputImage:    output,
		Phase:          phase,
		Digest:         digest,
		Images:         images,
		Message:        msg,
		StartTime:      startTime,
		CompletionTime: completionTime,
		PrewarmName:    prewarmName,
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(obj.GetAnnotations()),
	}
}

func splitOutputImage(rawImage, explicitReg, defaultReg, ns string) (registry, repo, tag string) {
	ref := strings.TrimSpace(rawImage)
	tag = "latest"
	if lastSlash := strings.LastIndex(ref, "/"); lastSlash < strings.LastIndex(ref, ":") {
		idx := strings.LastIndex(ref, ":")
		tag = strings.TrimSpace(ref[idx+1:])
		ref = ref[:idx]
	}
	if tag == "" {
		tag = "latest"
	}

	registry = strings.TrimRight(strings.TrimSpace(explicitReg), "/")
	if first, rest, ok := strings.Cut(ref, "/"); ok {
		if strings.ContainsAny(first, ".:") || first == "localhost" {
			if registry == "" {
				registry = first
			}
			ref = rest
		}
	}
	if registry == "" {
		registry = strings.TrimRight(strings.TrimSpace(defaultReg), "/")
	}
	repo = strings.TrimLeft(ref, "/")
	if !strings.Contains(repo, "/") && registry != "" && ns != "" {
		repo = ns + "/" + repo
	}
	return registry, repo, tag
}
