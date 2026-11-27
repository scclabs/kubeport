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

package inferpack

import (
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
)

func TestValidateObjectMountsAndSidecarGeneration(t *testing.T) {
	svc := testService()
	svc.Spec.Volumes = []inferv1alpha1.InferVolume{
		{Kind: "objectMount", Name: "weights-bucket", SubPath: "qwen", MountPath: "/mnt/weights", ReadOnly: true},
	}
	om := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "weights-bucket", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace:           "acme",
			Type:                "s3",
			Endpoint:            "s3.example.com",
			Bucket:              "models",
			Prefix:              "releases",
			Region:              "cn-east-1",
			CredentialSecretRef: "s3-creds",
			CacheSizeGiB:        20,
			MemoryLimitMB:       1024,
			ExtraArgs:           []string{"--no-checksum"},
		},
	}

	resolved, err := ValidateObjectMounts(svc, map[string]*storagev1alpha1.ObjectMount{"weights-bucket": om})
	if err != nil {
		t.Fatalf("ValidateObjectMounts: %v", err)
	}
	if len(resolved) != 1 {
		t.Fatalf("expected 1 resolved mount, got %d", len(resolved))
	}
	if resolved[0].Prefix != "releases/qwen" || resolved[0].MountPath != "/mnt/weights" || !resolved[0].ReadOnly {
		t.Fatalf("unexpected resolved mount: %+v", resolved[0])
	}

	// Default Command unset: must NOT wrap entrypoint/args with sh -c, but MUST wire sidecar & HostToContainer mount.
	pod := PodWithOptions(svc, &PodBuildOptions{
		InstanceType: testFlavor(),
		ObjectMounts: resolved,
	})
	if len(pod.Spec.Containers[0].Command) != 0 {
		t.Fatalf("expected empty Command to remain unwrapped when unset, got %v", pod.Spec.Containers[0].Command)
	}
	if !slices.Equal(pod.Spec.Containers[0].Args, svc.Spec.Args) {
		t.Fatalf("expected Args preserved unchanged when Command empty, got %v", pod.Spec.Containers[0].Args)
	}
	if len(pod.Spec.InitContainers) != 1 {
		t.Fatalf("expected 1 geesefs native sidecar, got %d", len(pod.Spec.InitContainers))
	}
	sc := pod.Spec.InitContainers[0]
	if sc.RestartPolicy == nil || *sc.RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Fatalf("geesefs initContainer must use native sidecar RestartPolicy=Always")
	}
	if sc.SecurityContext == nil || sc.SecurityContext.Privileged == nil || !*sc.SecurityContext.Privileged {
		t.Fatalf("geesefs sidecar must be privileged")
	}
	var foundCacheVol, foundSharedHostToContainer bool
	for _, v := range pod.Spec.Volumes {
		if v.Name == "obj-cache-0" && v.EmptyDir != nil {
			foundCacheVol = true
		}
	}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == ObjectMountsVolumeName && m.MountPropagation != nil && *m.MountPropagation == corev1.MountPropagationHostToContainer {
			foundSharedHostToContainer = true
		}
	}
	if !foundCacheVol || !foundSharedHostToContainer {
		t.Fatalf("cacheVol=%v hostToContainer=%v", foundCacheVol, foundSharedHostToContainer)
	}

	// Explicit Command set: MUST prepend symlink prelude cleanly.
	svc.Spec.Command = []string{"python3", "-m", "vllm.entrypoints.openai.api_server"}
	podCmd := PodWithOptions(svc, &PodBuildOptions{
		InstanceType: testFlavor(),
		ObjectMounts: resolved,
	})
	if len(podCmd.Spec.Containers[0].Command) != 4 || podCmd.Spec.Containers[0].Command[0] != "/bin/sh" ||
		!strings.Contains(podCmd.Spec.Containers[0].Command[2], "ln -sfn") {
		t.Fatalf("expected symlink prelude wrapper on explicit Command, got %v", podCmd.Spec.Containers[0].Command)
	}
	if !slices.Contains(podCmd.Spec.Containers[0].Args, "--max-model-len") {
		t.Fatalf("expected original command + args preserved in wrapped args: %v", podCmd.Spec.Containers[0].Args)
	}
}

func TestValidateObjectMountsRejectsBadInputs(t *testing.T) {
	svc := testService()
	svc.Spec.Volumes = []inferv1alpha1.InferVolume{{Kind: "objectMount", Name: "missing"}}
	if _, err := ValidateObjectMounts(svc, nil); !errors.Is(err, ErrObjectMountNotFound) {
		t.Fatalf("expected ErrObjectMountNotFound, got %v", err)
	}

	om := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "bad", Namespace: "acme"},
		Spec:       storagev1alpha1.ObjectMountSpec{Endpoint: "s3.local", Bucket: "b", MountPath: "/mnt/models"},
	}
	svc.Spec.Volumes = []inferv1alpha1.InferVolume{{Kind: "objectMount", Name: "bad"}}
	if _, err := ValidateObjectMounts(svc, map[string]*storagev1alpha1.ObjectMount{"bad": om}); err == nil {
		t.Fatal("expected reserved /mnt/models mountPath to be rejected")
	}

	om.Spec.MountPath = "/mnt/ok"
	om.Spec.ExtraArgs = []string{"badarg"}
	if _, err := ValidateObjectMounts(svc, map[string]*storagev1alpha1.ObjectMount{"bad": om}); err == nil {
		t.Fatal("expected extraArg without leading '-' to be rejected")
	}
}

func TestGeeseFSImageEnvOverride(t *testing.T) {
	t.Setenv("KP_GEESEFS_IMAGE", "")
	if got := GeeseFSImage(); got != DefaultGeeseFSImage {
		t.Fatalf("default GeeseFSImage() = %q, want %q", got, DefaultGeeseFSImage)
	}
	t.Setenv("KP_GEESEFS_IMAGE", "  harbor.example.com/custom/geesefs:v2  ")
	if got := GeeseFSImage(); got != "harbor.example.com/custom/geesefs:v2" {
		t.Fatalf("override GeeseFSImage() = %q", got)
	}
}
