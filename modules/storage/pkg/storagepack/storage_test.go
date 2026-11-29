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

package storagepack

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func TestClaimNameIsTheCrossModuleContract(t *testing.T) {
	// Workload modules mount these names verbatim; a change here breaks pods
	// in every other module, which is why the rule is tested rather than assumed.
	cases := map[string]string{
		ClaimName("cloudDisk", "Work Disk"):       "kp-clouddisk-work-disk",
		ClaimName("sharedVolume", "Fast_Scratch"): "kp-sharedvolume-fast-scratch",
		ClaimName("modelVersion", "qwen/v1"):      "kp-modelversion-qwen-v1",
	}
	for got, want := range cases {
		if got != want {
			t.Fatalf("claim name = %q, want %q", got, want)
		}
	}
}

func TestDiskClaimRequiresPositiveSize(t *testing.T) {
	disk := &storagev1alpha1.CloudDisk{
		ObjectMeta: metav1.ObjectMeta{Name: "work"},
		Spec:       storagev1alpha1.CloudDiskSpec{Workspace: "acme", Size: "0Gi"},
	}
	if _, err := DiskClaim(disk); err == nil {
		t.Fatal("a zero-size disk must be rejected")
	}
	disk.Spec.Size = "500Gi"
	claim, err := DiskClaim(disk)
	if err != nil {
		t.Fatalf("DiskClaim: %v", err)
	}
	if claim.Namespace != "acme" || claim.Name != "kp-clouddisk-work" {
		t.Fatalf("claim = %s/%s", claim.Namespace, claim.Name)
	}
	if got := claim.Spec.Resources.Requests.Storage().String(); got != "500Gi" {
		t.Fatalf("size = %s", got)
	}
}

func TestSharedVolumeAllowList(t *testing.T) {
	sv := &storagev1alpha1.SharedVolume{}
	if !AllowsWorkspace(sv, "anyone") {
		t.Fatal("an empty allow-list means every tenant")
	}
	sv.Spec.AllowedWorkspaces = []string{"acme"}
	if AllowsWorkspace(sv, "other") {
		t.Fatal("a listed volume must not leak to other tenants")
	}
	if !AllowsWorkspace(sv, "acme") {
		t.Fatal("the allowed tenant must be allowed")
	}
}

func TestValidateSharedVolume(t *testing.T) {
	sv := &storagev1alpha1.SharedVolume{Spec: storagev1alpha1.SharedVolumeSpec{
		Backend: storagev1alpha1.BackendLustre, StorageClassName: "lustre",
	}}
	if err := ValidateSharedVolume(sv); err != nil {
		t.Fatalf("ValidateSharedVolume: %v", err)
	}
	sv.Spec.Backend = "cephfs"
	if err := ValidateSharedVolume(sv); err == nil {
		t.Fatal("an unknown backend must be rejected")
	}
	sv.Spec.Backend = storagev1alpha1.BackendLustre
	sv.Spec.StorageClassName = ""
	if err := ValidateSharedVolume(sv); err == nil {
		t.Fatal("a volume without a storage class must be rejected")
	}
}

func TestValidateObjectMount(t *testing.T) {
	// Anonymous public bucket (no credentialSecretRef) + memoryLimitMB + valid extraArgs is valid.
	valid := &storagev1alpha1.ObjectMount{
		Spec: storagev1alpha1.ObjectMountSpec{
			Endpoint:      "https://s3.amazonaws.com",
			Bucket:        "open-datasets",
			MemoryLimitMB: 1024,
			ExtraArgs:     []string{"--stat-cache-ttl=30s"},
		},
	}
	if err := ValidateObjectMount(valid); err != nil {
		t.Fatalf("ValidateObjectMount valid anonymous spec: %v", err)
	}

	// Negative memoryLimitMB rejected.
	negMem := valid.DeepCopy()
	negMem.Spec.MemoryLimitMB = -1
	if err := ValidateObjectMount(negMem); err == nil {
		t.Fatalf("expected error for negative memoryLimitMB")
	}

	// Negative cacheSizeGiB rejected.
	negCache := valid.DeepCopy()
	negCache.Spec.CacheSizeGiB = -1
	if err := ValidateObjectMount(negCache); err == nil {
		t.Fatalf("expected error for negative cacheSizeGiB")
	}

	// Non-flag extraArg rejected.
	badArgs := valid.DeepCopy()
	badArgs.Spec.ExtraArgs = []string{"positional-arg"}
	if err := ValidateObjectMount(badArgs); err == nil {
		t.Fatalf("expected error for non-flag extraArg")
	}
}

func TestSyncPodUsesSharedVolumeWhenNamed(t *testing.T) {
	pd := &storagev1alpha1.PublicData{
		ObjectMeta: metav1.ObjectMeta{Name: "openwebtext"},
		Spec: storagev1alpha1.PublicDataSpec{
			Kind: "huggingface-dataset", Source: "hf://openwebtext", SharedVolume: "fast",
		},
	}
	pod := SyncPod(pd)
	if pod.Spec.Volumes[0].PersistentVolumeClaim.ClaimName != "kp-sharedvolume-fast" {
		t.Fatalf("claim = %q", pod.Spec.Volumes[0].PersistentVolumeClaim.ClaimName)
	}
	if pod.Name != "kp-sync-openwebtext" {
		t.Fatalf("pod name = %q", pod.Name)
	}
}

func TestSharedVolumeClaimAnnotations(t *testing.T) {
	sv := &storagev1alpha1.SharedVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "team-data"},
		Spec: storagev1alpha1.SharedVolumeSpec{
			Backend:          storagev1alpha1.BackendLustre,
			StorageClassName: "lustre",
			Capacity:         "2Ti",
			ReadOnly:         true,
			MountPath:        "/mnt/shared",
			SubPathTemplate:  "/tenants/{workspace}/",
		},
	}
	pvc := SharedVolumeClaim(sv, "Acme_Team")
	if pvc.Name != "kp-sharedvolume-team-data" {
		t.Fatalf("pvc name = %q", pvc.Name)
	}
	if got := pvc.Annotations[wellknown.AnnotationVolumeReadOnly]; got != "true" {
		t.Fatalf("read-only annotation = %q, want true", got)
	}
	if got := pvc.Annotations[wellknown.AnnotationVolumeDefaultMountPath]; got != "/mnt/shared" {
		t.Fatalf("default-mount-path annotation = %q, want /mnt/shared", got)
	}
	wantPrefix := "tenants/" + wellknown.SanitizeName("Acme_Team")
	if got := pvc.Annotations[wellknown.AnnotationVolumeSubPathPrefix]; got != wantPrefix {
		t.Fatalf("subpath-prefix annotation = %q, want %q", got, wantPrefix)
	}

	plain := SharedVolumeClaim(&storagev1alpha1.SharedVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "plain"},
		Spec:       storagev1alpha1.SharedVolumeSpec{Backend: storagev1alpha1.BackendLustre, StorageClassName: "lustre"},
	}, "acme")
	if len(plain.Annotations) != 0 {
		t.Fatalf("expected no annotations on plain SharedVolumeClaim, got %v", plain.Annotations)
	}
}
