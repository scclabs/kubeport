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
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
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
			Workspace: "acme",
			Image:     "pytorch/pytorch:2.4.0@sha256:0123456789abcdef",
		},
	}
}

func baseInput() *BuildInput {
	return &BuildInput{
		Workspace:    "acme",
		Image:        "pytorch/pytorch:2.4.0@sha256:0123456789abcdef",
		PoolName:     "cpu-aux",
		Pool:         &workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningSharedDevBox},
		InstanceType: "cpu-4c8g",
		Flavor:       &workspacev1alpha1.InstanceTypeSpec{CPU: 4, Memory: "16Gi"},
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
	pod, err := Pod(db, baseInput())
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
	if len(pod.Spec.ImagePullSecrets) != 1 || pod.Spec.ImagePullSecrets[0].Name != wellknown.ImagePullSecretName {
		t.Fatalf("expected workspace imagePullSecret, got %+v", pod.Spec.ImagePullSecrets)
	}
}

func TestPodGPUAndRDMAAndQueueQoS(t *testing.T) {
	db := baseDevBox()
	db.Spec.Queue = wellknown.QueueOnDemand
	in := &BuildInput{
		Workspace:      "acme",
		Image:          "pytorch:2.5",
		InstanceType:   "h800-1x",
		EffectiveQueue: wellknown.QueueOnDemand,
		Flavor: &workspacev1alpha1.InstanceTypeSpec{
			CPU:     8,
			Memory:  "64Gi",
			GPU:     kubeutil.PtrTo(int32(1)),
			GPUType: "NVIDIA H800",
			RDMA:    true,
		},
	}
	pod, err := Pod(db, in)
	if err != nil {
		t.Fatalf("Pod: %v", err)
	}
	main := pod.Spec.Containers[0]
	for _, e := range main.Env {
		if e.Name == "NVIDIA_VISIBLE_DEVICES" {
			t.Fatalf("GPU pod should not force NVIDIA_VISIBLE_DEVICES=void, got %q", e.Value)
		}
	}
	if q := main.Resources.Limits[corev1.ResourceName(kubeutil.ResourceNVIDIA)]; q.Value() != 1 {
		t.Fatalf("expected 1 GPU limit, got %v", q)
	}
	if q := main.Resources.Limits[corev1.ResourceName(kubeutil.ResourceRDMA)]; q.Value() != 1 {
		t.Fatalf("expected 1 RDMA limit, got %v", q)
	}
	if pod.Spec.NodeSelector[wellknown.LabelGPUModel] != "h800" || pod.Spec.NodeSelector[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected logical queue nodeSelector: %+v", pod.Spec.NodeSelector)
	}
	if pod.Labels[wellknown.LabelKueueQueueName] != wellknown.QueueOnDemand ||
		pod.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassOnDemand ||
		pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingElastic {
		t.Fatalf("unexpected queue labels: %+v", pod.Labels)
	}
	if pod.Spec.PriorityClassName != wellknown.PriorityDevBox {
		t.Fatalf("PriorityClassName = %q, want %q", pod.Spec.PriorityClassName, wellknown.PriorityDevBox)
	}
}

func TestWorkspaceMountOverrideAndDisable(t *testing.T) {
	db := baseDevBox()
	in := baseInput()
	in.Volumes = []ResolvedVolume{{
		Name:      "vol-0",
		ClaimName: "team-code",
		MountPath: "/workspace",
		SubPath:   "alice/project",
	}}
	pod, err := Pod(db, in)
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
	db2.Spec.SystemDisk = &devboxv1alpha1.SystemDiskSpec{
		PersistWorkspace: kubeutil.PtrTo(false),
	}
	pod2, err := Pod(db2, baseInput())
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
	in := baseInput()
	in.Image = "ubuntu:24.04"
	podNormal, err := Pod(db, in)
	if err != nil {
		t.Fatalf("Pod(false): %v", err)
	}
	inRebase := *in
	inRebase.Rebase = true
	podRebase, err := Pod(db, &inRebase)
	if err != nil {
		t.Fatalf("Pod(true): %v", err)
	}
	if PodSpecHash(podNormal) != PodSpecHash(podRebase) {
		t.Fatal("PodSpecHash must ignore transient --rebase flag")
	}

	db.Status.ActiveImageDigest = "sha256:observed"
	podWithStatus, err := Pod(db, in)
	if err != nil {
		t.Fatalf("Pod with status digest: %v", err)
	}
	if PodSpecHash(podNormal) != PodSpecHash(podWithStatus) {
		t.Fatal("PodSpecHash must not depend on status.activeImageDigest")
	}
	for _, a := range podWithStatus.Spec.Containers[0].Args {
		if strings.HasPrefix(a, "--image-digest=") {
			t.Fatalf("tag-only image should not inject --image-digest, got %q", a)
		}
	}
}

func TestResolveVolumeMountAndSecurityGuards(t *testing.T) {
	db := baseDevBox()
	bad := []devboxv1alpha1.DevBoxVolume{
		{ClaimName: ""},
		{ClaimName: "pvc-1", SubPath: "../escape"},
		{ClaimName: "pvc-1", SubPath: "/abs"},
		{ClaimName: "pvc-1", MountPath: "relative"},
		{ClaimName: "pvc-1", MountPath: "/"},
		{ClaimName: "pvc-1", MountPath: "/mnt/.kp-rootdisk/foo"},
		{ClaimName: "pvc-1", MountPath: "/tmp"},
		{ClaimName: SystemDiskClaimName(db)},
	}
	for i, v := range bad {
		if _, err := ResolveVolumeMount(0, v, db, nil); err == nil {
			t.Errorf("case %d (%+v): expected validation error", i, v)
		}
	}

	svPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kp-sharedvolume-team-fs",
			Namespace: "acme",
			Annotations: map[string]string{
				wellknown.AnnotationVolumeDefaultMountPath: "/mnt/shared",
				wellknown.AnnotationVolumeSubPathPrefix:    "tenants/acme",
				wellknown.AnnotationVolumeReadOnly:         "true",
			},
		},
	}
	rvSV, err := ResolveVolumeMount(0, devboxv1alpha1.DevBoxVolume{ClaimName: "kp-sharedvolume-team-fs", SubPath: "experiments"}, db, svPVC)
	if err != nil {
		t.Fatalf("ResolveVolumeMount sharedVolume PVC: %v", err)
	}
	if rvSV.ClaimName != "kp-sharedvolume-team-fs" || rvSV.MountPath != "/mnt/shared" || rvSV.SubPath != "tenants/acme/experiments" || !rvSV.ReadOnly {
		t.Fatalf("unexpected sharedVolume mount: %+v", rvSV)
	}

	rvPD, err := ResolveVolumeMount(1, devboxv1alpha1.DevBoxVolume{ClaimName: "kp-publicdata-imagenet", MountPath: "/mnt/public/imagenet"}, db, nil)
	if err != nil {
		t.Fatalf("ResolveVolumeMount publicData PVC: %v", err)
	}
	if rvPD.ClaimName != "kp-publicdata-imagenet" || rvPD.MountPath != "/mnt/public/imagenet" || !rvPD.ReadOnly {
		t.Fatalf("unexpected publicData mount: %+v", rvPD)
	}

	rvPVC, err := ResolveVolumeMount(2, devboxv1alpha1.DevBoxVolume{ClaimName: "kp-clouddisk-scratch", MountPath: "/scratch"}, db, nil)
	if err != nil {
		t.Fatalf("ResolveVolumeMount cloudDisk PVC: %v", err)
	}
	if rvPVC.ClaimName != "kp-clouddisk-scratch" || rvPVC.MountPath != "/scratch" || rvPVC.ReadOnly {
		t.Fatalf("unexpected cloudDisk mount: %+v", rvPVC)
	}

	if err := ValidateResolvedVolumes([]ResolvedVolume{
		{ClaimName: "a", MountPath: "/data"},
		{ClaimName: "b", MountPath: "/data"},
	}); err == nil {
		t.Fatal("expected duplicate mountPath error")
	}
}

func TestSelectDefaultImageInstanceTypeAndPool(t *testing.T) {
	imgs := []imagev1alpha1.ClusterImage{
		{ObjectMeta: metav1.ObjectMeta{Name: "a-generic"}, Spec: imagev1alpha1.ClusterImageSpec{Image: "ubuntu:24.04"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "z-pytorch"}, Spec: imagev1alpha1.ClusterImageSpec{Image: "pytorch:2.5", Scopes: []string{"devbox"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "b-infer"}, Spec: imagev1alpha1.ClusterImageSpec{Image: "vllm:latest", Scopes: []string{"infer"}}},
	}
	pickedImg, ok := SelectDefaultImage(imgs)
	if !ok || pickedImg != "pytorch:2.5" {
		t.Fatalf("SelectDefaultImage = (%q, %v), want (pytorch:2.5, true)", pickedImg, ok)
	}

	flavors := []workspacev1alpha1.InstanceType{
		{ObjectMeta: metav1.ObjectMeta{Name: "gpu-a100"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "64Gi", GPU: kubeutil.PtrTo(int32(1))}},
		{ObjectMeta: metav1.ObjectMeta{Name: "cpu-8c16g"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "16Gi"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c4g"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c8g"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "8Gi"}},
	}
	pickedIT, ok := SelectDefaultInstanceType(flavors, nil)
	if !ok || pickedIT.Name != "cpu-2c4g" {
		t.Fatalf("SelectDefaultInstanceType = (%+v, %v), want cpu-2c4g", pickedIT, ok)
	}

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       workspacev1alpha1.WorkspaceSpec{ResourcePools: []string{"cpu-aux", "gpu-ded", "gpu-shared"}},
	}
	pools := []workspacev1alpha1.ResourcePool{
		{ObjectMeta: metav1.ObjectMeta{Name: "cpu-aux"}, Spec: workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningSharedDevBox, InstanceTypes: []string{"cpu-2c4g", "cpu-8c16g"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "gpu-ded"}, Spec: workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningOnDemand, InstanceTypes: []string{"gpu-a100"}}},
		{ObjectMeta: metav1.ObjectMeta{Name: "gpu-shared"}, Spec: workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningSharedDevBox, InstanceTypes: []string{"gpu-a100"}}},
	}
	// Auto-picks SharedDevBox pool for gpu-a100 when no preference.
	p1, err := SelectCompatiblePool(ws, pools, "gpu-a100", "")
	if err != nil || p1 == nil || p1.Name != "gpu-shared" {
		t.Fatalf("SelectCompatiblePool = (%+v, %v), want gpu-shared", p1, err)
	}
	// Sticky preferred pool stays when compatible.
	p2, err := SelectCompatiblePool(ws, pools, "gpu-a100", "gpu-ded")
	if err != nil || p2 == nil || p2.Name != "gpu-ded" {
		t.Fatalf("SelectCompatiblePool sticky = (%+v, %v), want gpu-ded", p2, err)
	}
	// Cross-pool switch when preferredPool does not support new flavor.
	p3, err := SelectCompatiblePool(ws, pools, "cpu-2c4g", "gpu-ded")
	if err != nil || p3 == nil || p3.Name != "cpu-aux" {
		t.Fatalf("SelectCompatiblePool cross-pool = (%+v, %v), want cpu-aux", p3, err)
	}
}

func TestAuthorizedKeysDataMergesDedupesAndValidates(t *testing.T) {
	_, k1, _ := ed25519.GenerateKey(rand.Reader)
	s1, _ := ssh.NewSignerFromKey(k1)
	_, k2, _ := ed25519.GenerateKey(rand.Reader)
	s2, _ := ssh.NewSignerFromKey(k2)

	l1 := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s1.PublicKey())))
	l2 := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s2.PublicKey())))

	data, err := AuthorizedKeysData([]string{"# comment", "", l1, l1, l2})
	if err != nil {
		t.Fatalf("AuthorizedKeysData: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("expected 2 deduplicated keys, got %d (%q)", len(lines), string(data))
	}

	if _, err := AuthorizedKeysData([]string{"not-a-valid-ssh-key"}); err == nil {
		t.Fatal("expected error for invalid key line")
	}
}

func TestEffectiveSystemDiskStorageClassAndSize(t *testing.T) {
	t.Cleanup(func() { SetDefaultSystemDiskStorageClass("") })

	db := baseDevBox()
	SetDefaultSystemDiskStorageClass("gp3-default")
	if got := EffectiveSystemDiskStorageClass(db); got != "gp3-default" {
		t.Fatalf("EffectiveSystemDiskStorageClass default = %q, want gp3-default", got)
	}
	if got := ExplicitSystemDiskStorageClass(db); got != "" {
		t.Fatalf("ExplicitSystemDiskStorageClass = %q, want empty", got)
	}
	pvcDefault := SystemDiskPVC(db, baseInput())
	if pvcDefault.Spec.StorageClassName == nil || *pvcDefault.Spec.StorageClassName != "gp3-default" {
		t.Fatalf("PVC StorageClassName = %v, want gp3-default", pvcDefault.Spec.StorageClassName)
	}

	db.Spec.SystemDisk = &devboxv1alpha1.SystemDiskSpec{
		SizeGiB:          250,
		StorageClassName: "local-nvme",
	}
	if got := EffectiveSystemDiskStorageClass(db); got != "local-nvme" {
		t.Fatalf("EffectiveSystemDiskStorageClass explicit = %q, want local-nvme", got)
	}
	pvcExplicit := SystemDiskPVC(db, baseInput())
	if pvcExplicit.Spec.StorageClassName == nil || *pvcExplicit.Spec.StorageClassName != "local-nvme" {
		t.Fatalf("PVC explicit StorageClassName = %v, want local-nvme", pvcExplicit.Spec.StorageClassName)
	}
	if got := SystemDiskGiB(db, nil); got != 250 {
		t.Fatalf("SystemDiskGiB = %d, want 250", got)
	}
}

func TestPodLabelsAndServicePorts(t *testing.T) {
	db := baseDevBox()
	db.Spec.Access = &devboxv1alpha1.DevBoxAccess{
		Ports: []devboxv1alpha1.DevBoxPort{{Name: "jupyter", Port: 8888, Protocol: "HTTP"}},
	}
	in := baseInput()
	in.EffectiveQueue = "dev-q"

	pod, err := Pod(db, in)
	if err != nil {
		t.Fatalf("Pod: %v", err)
	}
	if pod.Labels[wellknown.LabelWorkspace] != "acme" ||
		pod.Labels[wellknown.LabelResourcePool] != "cpu-aux" ||
		pod.Labels[wellknown.LabelInstanceType] != "cpu-4c8g" ||
		pod.Labels[wellknown.LabelKueueQueueName] != "dev-q" ||
		pod.Labels[wellknown.LabelWorkloadKind] != wellknown.WorkloadDevBox ||
		pod.Labels[labelDevBoxClaim] != "box-1" {
		t.Fatalf("unexpected pod labels: %+v", pod.Labels)
	}
	svc := Service(db, in)
	if len(svc.Spec.Ports) != 2 || svc.Spec.Ports[0].Port != 22 || svc.Spec.Ports[1].Port != 8888 {
		t.Fatalf("unexpected service ports: %+v", svc.Spec.Ports)
	}
}

func TestIdleDeadlineAndSuspension(t *testing.T) {
	now := time.Date(2026, 5, 1, 12, 0, 0, 0, time.UTC)
	db := baseDevBox()
	db.CreationTimestamp = metav1.NewTime(now.Add(-45 * time.Minute))
	var thirty int32 = 30
	db.Spec.Lifecycle = &devboxv1alpha1.DevBoxLifecycle{IdleShutdownMinutes: &thirty}
	if !RequireSuspended(db, now) {
		t.Fatal("expected expired idle deadline to require suspension")
	}

	db.Status.LastActiveAt = kubeutil.PtrTo(metav1.NewTime(now.Add(-5 * time.Minute)))
	if RequireSuspended(db, now) {
		t.Fatal("recent activity should keep DevBox running")
	}

	var zero int32
	db.Spec.Lifecycle = &devboxv1alpha1.DevBoxLifecycle{IdleShutdownMinutes: &zero}
	db.Status.LastActiveAt = kubeutil.PtrTo(metav1.NewTime(now.Add(-5 * time.Hour)))
	if RequireSuspended(db, now) {
		t.Fatal("idleShutdownMinutes=0 should never auto-suspend")
	}
}
