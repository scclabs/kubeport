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

package catalogpack

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
)

func TestClaimNamesMatchTheStorageContract(t *testing.T) {
	// storagepack.ClaimName("modelVersion", x) must agree; a divergence makes
	// an infer pod mount a claim the catalog never created.
	if ModelClaim("Qwen 2.5") != "kp-modelversion-qwen-2-5" {
		t.Fatalf("model claim = %q", ModelClaim("Qwen 2.5"))
	}
	if DatasetClaim("wiki/v2") != "kp-datasetversion-wiki-v2" {
		t.Fatalf("dataset claim = %q", DatasetClaim("wiki/v2"))
	}
}

func TestLatestVersionIsNumericAndStable(t *testing.T) {
	if got := LatestVersion([]string{"v9", "v10", "v2"}); got != "v10" {
		t.Fatalf("LatestVersion = %q, want v10 (numeric, not lexical)", got)
	}
	if got := LatestVersion(nil); got != "" {
		t.Fatalf("empty LatestVersion = %q", got)
	}
}

func TestMaterializedPath(t *testing.T) {
	if got := MaterializedPath("/mnt/models/", "v1"); got != "/mnt/models/v1" {
		t.Fatalf("path = %q", got)
	}
}

func TestNeedMaterialization(t *testing.T) {
	if NeedMaterialization(catalogv1alpha1.SourceSharedVolume, "Always", false) {
		t.Fatal("shared-volume content is already materialized")
	}
	if !NeedMaterialization(catalogv1alpha1.SourceHF, "IfNotPresent", false) {
		t.Fatal("an unbound claim needs a pull")
	}
	if !NeedMaterialization(catalogv1alpha1.SourceHF, "Always", true) {
		t.Fatal("pullPolicy Always must re-pull a bound claim")
	}
	if NeedMaterialization(catalogv1alpha1.SourceHF, "IfNotPresent", true) {
		t.Fatal("a bound claim with IfNotPresent must not re-pull")
	}
}

func TestValidateModelVersion(t *testing.T) {
	v := &catalogv1alpha1.ModelVersion{Spec: catalogv1alpha1.ModelVersionSpec{
		Model: "qwen", Version: "v1", SourceType: catalogv1alpha1.SourceHF, Source: "Qwen/Qwen2.5-72B",
	}}
	if err := ValidateModelVersion(v); err != nil {
		t.Fatalf("ValidateModelVersion: %v", err)
	}
	v.Spec.SourceType = catalogv1alpha1.SourceSharedVolume
	if err := ValidateModelVersion(v); err == nil {
		t.Fatal("a SharedVolume source needs spec.sharedVolume")
	}
	v.Spec.SourceType = "FTP"
	if err := ValidateModelVersion(v); err == nil {
		t.Fatal("an unknown source type must be rejected")
	}
}

func TestValidateModelVisibility(t *testing.T) {
	m := &catalogv1alpha1.Model{Spec: catalogv1alpha1.ModelSpec{
		DisplayName: "Qwen", Visibility: catalogv1alpha1.VisibilityWorkspace,
	}}
	if err := ValidateModel(m); err == nil {
		t.Fatal("a workspace-visible model needs an owner")
	}
	m.Spec.Workspace = "acme"
	if err := ValidateModel(m); err != nil {
		t.Fatalf("ValidateModel: %v", err)
	}
	m.Spec.Visibility = catalogv1alpha1.VisibilityPublic
	m.ObjectMeta = metav1.ObjectMeta{Name: "qwen"}
	if err := ValidateModel(m); err != nil {
		t.Fatalf("public ValidateModel: %v", err)
	}
}

func TestMaterializePodDeterministicEnv(t *testing.T) {
	pod := MaterializePod("pull", "acme", "kp-modelversion-x", "HF", "org/model", "rev1", "/mnt/models")
	names := make([]string, 0, len(pod.Spec.Containers[0].Env))
	for _, e := range pod.Spec.Containers[0].Env {
		names = append(names, e.Name)
	}
	for i := 1; i < len(names); i++ {
		if names[i-1] >= names[i] {
			t.Fatalf("env is not sorted: %v", names)
		}
	}
	if pod.Spec.Containers[0].VolumeMounts[0].MountPath != "/mnt/models" {
		t.Fatalf("mount = %q", pod.Spec.Containers[0].VolumeMounts[0].MountPath)
	}
}
