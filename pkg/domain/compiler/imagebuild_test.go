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

func TestCompileImageBuildVariantsAndPrewarm(t *testing.T) {
	defaults := &domainv1.PlatformDefaults{Registry: "harbor.example.com"}

	// Short outputImage gets default registry and namespace prefix.
	obj, err := CompileImageBuild("team-a", &domainv1.ImageBuildCreateRequest{
		Name:        "trainer-img",
		OutputImage: "my-trainer:v2",
		Dockerfile:  "FROM ubuntu:24.04\nRUN echo ok\n",
		Prewarm:     true,
	}, defaults, "alice")
	if err != nil {
		t.Fatal(err)
	}
	reg, _, _ := unstructured.NestedString(obj.Object, "spec", "destination", "registry")
	repo, _, _ := unstructured.NestedString(obj.Object, "spec", "destination", "repository")
	tags, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "destination", "tags")
	if reg != "harbor.example.com" || repo != "team-a/my-trainer" || len(tags) != 1 || tags[0] != "v2" {
		t.Fatalf("unexpected destination: reg=%q repo=%q tags=%v", reg, repo, tags)
	}
	if !ShouldPrewarmImageBuild(obj) {
		t.Fatal("expected prewarm annotation true")
	}

	view := ProjectImageBuildView(obj, "team-a-trainer-img")
	if view.OutputImage != "harbor.example.com/team-a/my-trainer:v2" || view.PrewarmName != "team-a-trainer-img" {
		t.Fatalf("unexpected view: %+v", view)
	}

	// Git and script variants also compile.
	if _, err := CompileImageBuild("team-a", &domainv1.ImageBuildCreateRequest{
		Name:        "git-img",
		OutputImage: "ghcr.io/org/app:v1",
		Git:         &domainv1.ImageBuildGitSource{URL: "https://github.com/org/repo.git", Revision: "main"},
	}, nil, "alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := CompileImageBuild("team-a", &domainv1.ImageBuildCreateRequest{
		Name:        "script-img",
		OutputImage: "app",
		BaseImage:   "ubuntu:24.04",
		Script:      "apt-get update",
	}, nil, "alice"); err != nil {
		t.Fatal(err)
	}

	pw := CompileImagePrewarm("team-a", "trainer-img", view.OutputImage)
	if pw.GetKind() != "ImagePrewarm" || pw.GetName() != "team-a-trainer-img" {
		t.Fatalf("unexpected ImagePrewarm: %+v", pw.Object)
	}
}
