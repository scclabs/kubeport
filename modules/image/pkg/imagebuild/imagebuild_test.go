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

package imagebuild

import (
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func testBuild(mode imagev1alpha1.ImageBuildMode) *imagev1alpha1.ImageBuild {
	return &imagev1alpha1.ImageBuild{
		ObjectMeta: metav1.ObjectMeta{Name: "Train_Env", Namespace: "acme"},
		Spec: imagev1alpha1.ImageBuildSpec{
			Workspace:   "acme",
			Mode:        mode,
			TargetImage: "harbor.example.com/acme/train:v3",
			BaseImage:   "pytorch/pytorch:2.5",
			SourceRef:   "box-1",
		},
	}
}

func TestProjectNameIsDerivedFromWorkspace(t *testing.T) {
	repo := &imagev1alpha1.ImageRepository{
		Spec: imagev1alpha1.ImageRepositorySpec{Workspace: "Acme_ML", Project: ""},
	}
	if got := ProjectName(repo); got != "acme-ml" {
		t.Fatalf("ProjectName = %q", got)
	}
	repo.Spec.Project = "Explicit"
	if got := ProjectName(repo); got != "explicit" {
		t.Fatalf("explicit ProjectName = %q", got)
	}
}

func TestQuotaBytes(t *testing.T) {
	repo := &imagev1alpha1.ImageRepository{Spec: imagev1alpha1.ImageRepositorySpec{QuotaGiB: 50}}
	if got := QuotaBytes(repo); got != 50<<30 {
		t.Fatalf("QuotaBytes = %d", got)
	}
	repo.Spec.QuotaGiB = 0
	if got := QuotaBytes(repo); got != -1 {
		t.Fatalf("unlimited QuotaBytes = %d", got)
	}
}

func TestPullSecretIsDockerConfigJSON(t *testing.T) {
	repo := &imagev1alpha1.ImageRepository{Spec: imagev1alpha1.ImageRepositorySpec{Workspace: "acme"}}
	sec := PullSecret(repo, "acme", "harbor.example.com", "robot$acme", "tok")
	if sec.Name != wellknown.ImagePullSecretName || sec.Namespace != "acme" {
		t.Fatalf("secret = %s/%s", sec.Namespace, sec.Name)
	}
	if sec.Type != "kubernetes.io/dockerconfigjson" {
		t.Fatalf("type = %q", sec.Type)
	}
	body := sec.StringData[".dockerconfigjson"]
	if !strings.Contains(body, "harbor.example.com") || !strings.Contains(body, `"auth":`) {
		t.Fatalf("config = %s", body)
	}
	if twin := PullSecretFromStatus(repo, "acme", "h", "u", "p"); twin.Name != wellknown.DevBoxDockerConfigSecret {
		t.Fatalf("devbox twin = %q", twin.Name)
	}
}

func TestBuildPodPerMode(t *testing.T) {
	cases := []struct {
		mode  imagev1alpha1.ImageBuildMode
		image string
		arg   string
	}{
		{imagev1alpha1.BuildModeBuildKit, BuilderImage, "build"},
		{imagev1alpha1.BuildModeSnapshot, HelperImage, "snapshot"},
		{imagev1alpha1.BuildModeImport, HelperImage, "import"},
		{imagev1alpha1.BuildModeCommit, HelperImage, "commit"},
	}
	for _, tc := range cases {
		pod, err := BuildPod(testBuild(tc.mode))
		if err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if pod.Spec.Containers[0].Image != tc.image {
			t.Fatalf("%s: image = %q", tc.mode, pod.Spec.Containers[0].Image)
		}
		if pod.Spec.Containers[0].Args[0] != tc.arg {
			t.Fatalf("%s: args = %v", tc.mode, pod.Spec.Containers[0].Args)
		}
		if pod.Namespace != wellknown.BuildNamespace("acme") {
			t.Fatalf("%s: namespace = %q", tc.mode, pod.Namespace)
		}
		if pod.Labels[wellknown.LabelWorkloadKind] != wellknown.WorkloadImageBuild {
			t.Fatalf("%s: labels = %v", tc.mode, pod.Labels)
		}
	}
}

func TestBuildPodRejectsMissingSource(t *testing.T) {
	b := testBuild(imagev1alpha1.BuildModeSnapshot)
	b.Spec.SourceRef = ""
	if _, err := BuildPod(b); err == nil {
		t.Fatal("a snapshot without a source must fail before a pod is created")
	}
	b = testBuild(imagev1alpha1.BuildModeImport)
	b.Spec.BaseImage = ""
	if _, err := BuildPod(b); err == nil {
		t.Fatal("an import without a base image must fail before a pod is created")
	}
}

func TestParseResult(t *testing.T) {
	logs := "step 1/9\nstep 9/9\n" + `{"image":"harbor/acme/train:v3","digest":"sha256:abc","sizeBytes":42}` + "\n"
	res, ok := ParseResult(logs)
	if !ok || res.Digest != "sha256:abc" || res.SizeBytes != 42 {
		t.Fatalf("result = %+v ok=%v", res, ok)
	}
	if _, ok := ParseResult("nothing here"); ok {
		t.Fatal("output without a result line must not parse")
	}
}

func TestWarmDaemonSetSelectorTracksTheImage(t *testing.T) {
	img := &imagev1alpha1.ClusterImage{
		ObjectMeta: metav1.ObjectMeta{Name: "PyTorch 2.5"},
		Spec: imagev1alpha1.ClusterImageSpec{
			Image:  "harbor.example.com/library/pytorch:2.5",
			Warmup: imagev1alpha1.ImageWarmupSpec{Enabled: true, NodeSelector: map[string]string{"gpu": "h800"}},
		},
	}
	ds := WarmDaemonSet(img)
	if ds.Name != "kp-warm-pytorch-2-5" {
		t.Fatalf("name = %q", ds.Name)
	}
	if ds.Selector()["kubeport.scclabs.dev/warm-image"] != "pytorch-2-5" {
		t.Fatalf("selector = %v", ds.Selector())
	}
	if ds.NodeSelector["gpu"] != "h800" {
		t.Fatalf("node selector = %v", ds.NodeSelector)
	}
}
