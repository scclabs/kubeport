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

package devboxpack

import (
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func baseDevBox() *devboxv1alpha1.DevBox {
	return &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "box-1",
			Namespace: "acme",
			UID:       "uid-1",
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Image: "pytorch/pytorch:2.4.0@sha256:0123456789abcdef",
			Resources: devboxv1alpha1.DevBoxResources{
				CPU:    "4",
				Memory: "16Gi",
			},
		},
	}
}

func mountPaths(pod *corev1.Pod) map[string]corev1.VolumeMount {
	out := make(map[string]corev1.VolumeMount, len(pod.Spec.Containers[0].VolumeMounts))
	for _, vm := range pod.Spec.Containers[0].VolumeMounts {
		out[vm.MountPath] = vm
	}
	return out
}

func TestPodOverlayAndDefaultMounts(t *testing.T) {
	db := baseDevBox()
	pod, err := Pod(db, false)
	if err != nil {
		t.Fatalf("Pod: %v", err)
	}
	if len(pod.Spec.InitContainers) != 1 || pod.Spec.InitContainers[0].Name != InitContainerName {
		t.Fatalf("InitContainers = %+v", pod.Spec.InitContainers)
	}
	if len(pod.Spec.InitContainers[0].Command) != 0 {
		t.Fatalf("InitContainer Command should be empty so image entrypoint runs, got %v", pod.Spec.InitContainers[0].Command)
	}
	main := pod.Spec.Containers[0]
	if main.SecurityContext.Privileged != nil && *main.SecurityContext.Privileged {
		t.Fatal("main container must not run Privileged=true")
	}
	if pod.Spec.SecurityContext == nil || pod.Spec.SecurityContext.SeccompProfile == nil ||
		pod.Spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeUnconfined {
		t.Fatalf("expected pod seccomp Unconfined for pivot_root, got %+v", pod.Spec.SecurityContext)
	}

	mounts := mountPaths(pod)
	if m, ok := mounts[SystemDiskMountPath]; !ok || m.SubPath != "" {
		t.Fatalf("missing system disk mount %s: %+v", SystemDiskMountPath, mounts)
	}
	if m, ok := mounts[WorkspaceMountPath]; !ok || m.SubPath != wellknown.DevBoxWorkspaceSubPath {
		t.Fatalf("expected /workspace mounted from subPath workspace, got %+v", m)
	}
	for _, tempPath := range []string{"/tmp", "/var/tmp", "/dev/shm", SSHMountPath, InitMountPath} {
		if _, ok := mounts[tempPath]; !ok {
			t.Fatalf("expected mount at %s, got %+v", tempPath, mounts)
		}
	}
	for _, forbidden := range []string{"/root", "/home"} {
		if _, ok := mounts[forbidden]; ok {
			t.Fatalf("%s must stay inside OverlayFS upper/, not mounted separately", forbidden)
		}
	}
	// Default SSH port is 22 and NVRM is hidden when GPU=0.
	if len(main.Ports) != 1 || main.Ports[0].ContainerPort != 22 {
		t.Fatalf("main ports = %+v, want [22]", main.Ports)
	}
	foundVoidGPU := false
	for _, e := range main.Env {
		if e.Name == "NVIDIA_VISIBLE_DEVICES" && e.Value == "void" {
			foundVoidGPU = true
		}
	}
	if !foundVoidGPU {
		t.Fatal("expected NVIDIA_VISIBLE_DEVICES=void when GPU == 0")
	}
}

func TestWorkspaceMountOverrideAndDisable(t *testing.T) {
	db := baseDevBox()
	db.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{{
		ClaimName: "team-code",
		MountPath: "/workspace",
		SubPath:   "alice/project",
	}}
	pod, err := Pod(db, false)
	if err != nil {
		t.Fatalf("Pod with /workspace PVC override: %v", err)
	}
	mounts := mountPaths(pod)
	if mounts["/workspace"].Name == SystemDiskVolumeName {
		t.Fatalf("expected user PVC to override system disk /workspace mount, got %+v", mounts["/workspace"])
	}
	if mounts["/workspace"].SubPath != "alice/project" {
		t.Fatalf("expected subPath alice/project, got %+v", mounts["/workspace"])
	}

	db2 := baseDevBox()
	db2.Spec.RootDisk.PersistWorkspace = kubeutil.PtrTo(false)
	pod2, err := Pod(db2, false)
	if err != nil {
		t.Fatalf("Pod with PersistWorkspace=false: %v", err)
	}
	if _, ok := mountPaths(pod2)["/workspace"]; ok {
		t.Fatal("expected no /workspace mount when persistWorkspace=false")
	}
}

func TestPodHashIgnoresTransientRebaseAndStatusDigest(t *testing.T) {
	db := baseDevBox()
	db.Spec.Image = "ubuntu:24.04"
	podNormal, err := Pod(db, false)
	if err != nil {
		t.Fatalf("Pod(false): %v", err)
	}
	podRebase, err := Pod(db, true)
	if err != nil {
		t.Fatalf("Pod(true): %v", err)
	}
	if PodSpecHash(podNormal) != PodSpecHash(podRebase) {
		t.Fatal("PodSpecHash must ignore transient --rebase flag")
	}

	// Observed status digest updates must not shift pod spec hash either.
	db.Status.ActiveImageDigest = "sha256:observed"
	podWithStatus, err := Pod(db, false)
	if err != nil {
		t.Fatalf("Pod with status digest: %v", err)
	}
	if PodSpecHash(podNormal) != PodSpecHash(podWithStatus) {
		t.Fatal("PodSpecHash must not depend on status.activeImageDigest")
	}
	for _, a := range podWithStatus.Spec.Containers[0].Args {
		if strings.HasPrefix(a, "--image-digest=") {
			t.Fatalf("tag-only spec.image should not inject --image-digest, got %q", a)
		}
	}
}

func TestValidateVolumesRejectsInvalidSpecs(t *testing.T) {
	bad := []devboxv1alpha1.DevBoxVolume{
		{ClaimName: ""},
		{ClaimName: "pvc-1", SubPath: "../escape"},
		{ClaimName: "pvc-1", SubPath: "/abs"},
		{ClaimName: "pvc-1", MountPath: "relative"},
		{ClaimName: "pvc-1", MountPath: "/"},
		{ClaimName: "pvc-1", MountPath: "/mnt/.kp-rootdisk/foo"},
		{ClaimName: "pvc-1", MountPath: "/tmp"},
	}
	for i, v := range bad {
		db := baseDevBox()
		db.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{v}
		if _, err := ValidateVolumes(db); err == nil {
			t.Errorf("case %d (%+v): expected validation error", i, v)
		}
	}

	// Duplicate resolved mountPath.
	dbDup := baseDevBox()
	dbDup.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{ClaimName: "a", MountPath: "/data"},
		{ClaimName: "b", MountPath: "/data/"},
	}
	if _, err := ValidateVolumes(dbDup); err == nil {
		t.Fatal("expected duplicate mountPath error")
	}
}

func TestAuthorizedKeysDataMergesDedupesAndValidates(t *testing.T) {
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	s1, _ := ssh.NewSignerFromKey(k1)
	_, k2, _ := ed25519.GenerateKey(rand.Reader)
	s2, _ := ssh.NewSignerFromKey(k2)

	l1 := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s1.PublicKey())))
	l2 := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s2.PublicKey())))

	data, err := AuthorizedKeysData([]byte("# comment\n"+l1+"\n\n"), []string{l1, l2})
	if err != nil {
		t.Fatalf("AuthorizedKeysData: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 deduplicated keys, got %d (%q)", len(lines), string(data))
	}

	if _, err := AuthorizedKeysData([]byte("not-a-valid-ssh-key"), nil); err == nil {
		t.Fatal("expected error for invalid key line")
	}
}

func TestPodLabelsPropagatePlatformAndQueueLabels(t *testing.T) {
	db := baseDevBox()
	db.Labels = map[string]string{wellknown.LabelWorkspace: "acme"}
	db.Spec.PodLabels = map[string]string{"custom": "v1"}
	db.Spec.Scheduling.QueueName = "default-q"
	db.Spec.ExtraPorts = []int32{8888, 22, 8888}

	pod, err := Pod(db, false)
	if err != nil {
		t.Fatalf("Pod: %v", err)
	}
	if pod.Labels[wellknown.LabelWorkspace] != "acme" ||
		pod.Labels[wellknown.LabelKueueQueueName] != "default-q" ||
		pod.Labels[wellknown.LabelWorkloadKind] != wellknown.WorkloadDevBox ||
		pod.Labels[labelDevBoxClaim] != "box-1" ||
		pod.Labels["custom"] != "v1" {
		t.Fatalf("unexpected pod labels: %+v", pod.Labels)
	}
	svc := Service(db)
	if len(svc.Spec.Ports) != 2 || svc.Spec.Ports[0].Port != 22 || svc.Spec.Ports[1].Port != 8888 {
		t.Fatalf("unexpected service ports: %+v", svc.Spec.Ports)
	}
}

func TestIdleDeadlineAndSuspension(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	db := baseDevBox()
	db.CreationTimestamp = metav1.NewTime(now.Add(-45 * time.Minute))
	db.Spec.IdleShutdownMinutes = 30
	if !RequireSuspended(db, now) {
		t.Fatal("expected expired idle deadline to require suspension")
	}

	db.Status.LastActiveAt = kubeutil.PtrTo(metav1.NewTime(now.Add(-5 * time.Minute)))
	if RequireSuspended(db, now) {
		t.Fatal("recent activity should keep DevBox running")
	}

	db.Spec.IdleShutdownMinutes = 0
	db.Status.LastActiveAt = kubeutil.PtrTo(metav1.NewTime(now.Add(-5 * time.Hour)))
	if RequireSuspended(db, now) {
		t.Fatal("idleShutdownMinutes=0 should never auto-suspend")
	}
}
