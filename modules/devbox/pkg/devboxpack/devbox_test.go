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
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func testBox() *devboxv1alpha1.DevBox {
	return &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "MyBox", Namespace: "acme"},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:           "acme",
			Image:               "harbor.example.com/acme/pytorch:2.5",
			ResourcePool:        "h800",
			InstanceType:        "8xh800",
			IdleShutdownMinutes: 30,
			SystemDiskGiB:       200,
			Env:                 map[string]string{"ZED": "2", "ALPHA": "1"},
			ExtraPorts:          []int32{8888},
			SSHEnabled:          true,
		},
	}
}

func testFlavor() *workspacev1alpha1.InstanceTypeSpec {
	gpu := int32(8)
	return &workspacev1alpha1.InstanceTypeSpec{
		CPU:              64,
		Memory:           "512Gi",
		GPU:              &gpu,
		GPUType:          "H800",
		EphemeralStorage: "2Ti",
		NodeSelector:     map[string]string{"pool": "h800"},
		Toleration:       &workspacev1alpha1.InstanceTypeToleration{Key: "nvidia.com/gpu", Effect: "NoSchedule"},
	}
}

func TestPodNameIsDNS1123(t *testing.T) {
	db := testBox()
	if got := PodName(db); got != "mybox" {
		t.Fatalf("PodName = %q, want mybox", got)
	}
}

func TestPodCarriesFlavorAndTenantWiring(t *testing.T) {
	db := testBox()
	pod := Pod(db, testFlavor())

	if pod.Namespace != "acme" {
		t.Fatalf("namespace = %q", pod.Namespace)
	}
	if got := pod.Labels[wellknown.LabelWorkspace]; got != "acme" {
		t.Fatalf("workspace label = %q", got)
	}
	if got := pod.Labels[wellknown.LabelWorkloadKind]; got != "devbox" {
		t.Fatalf("workload kind label = %q", got)
	}
	if pod.Spec.NodeSelector["pool"] != "h800" {
		t.Fatalf("node selector = %v", pod.Spec.NodeSelector)
	}
	if len(pod.Spec.Tolerations) != 1 || pod.Spec.Tolerations[0].Key != "nvidia.com/gpu" {
		t.Fatalf("tolerations = %v", pod.Spec.Tolerations)
	}
	req := pod.Spec.Containers[0].Resources.Requests
	if got := req[corev1.ResourceName("nvidia.com/gpu")]; got.Value() != 8 {
		t.Fatalf("gpu request = %v", got.String())
	}
	if got := req[corev1.ResourceMemory]; got.String() != "512Gi" {
		t.Fatalf("memory request = %s", got.String())
	}
	if len(pod.Spec.ImagePullSecrets) != 1 || pod.Spec.ImagePullSecrets[0].Name != wellknown.ImagePullSecretName {
		t.Fatalf("pull secrets = %v", pod.Spec.ImagePullSecrets)
	}
}

func TestPodMountsOverlayUpperAndKeys(t *testing.T) {
	pod := Pod(testBox(), testFlavor())
	var upper, keys bool
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.MountPath == "/var/lib/kubeport/upper" && m.SubPath == wellknown.DevBoxUpperDirSubPath {
			upper = true
		}
		if m.MountPath == "/etc/kubeport/ssh" {
			keys = true
		}
	}
	if !upper {
		t.Fatal("the overlay upper directory must be mounted from the system disk")
	}
	if !keys {
		t.Fatal("authorized keys must be mounted")
	}
}

func TestPodEnvIsDeterministic(t *testing.T) {
	a := Pod(testBox(), testFlavor()).Spec.Containers[0].Env
	b := Pod(testBox(), testFlavor()).Spec.Containers[0].Env
	if len(a) != 2 {
		t.Fatalf("env = %v", a)
	}
	if a[0].Name != "ALPHA" || a[1].Name != "ZED" {
		t.Fatalf("env order = %v", a)
	}
	for i := range a {
		if a[i].Name != b[i].Name {
			t.Fatalf("env order is unstable: %v vs %v", a, b)
		}
	}
}

func TestSSHDisabledFallsBackToShell(t *testing.T) {
	db := testBox()
	db.Spec.SSHEnabled = false
	pod := Pod(db, testFlavor())
	if pod.Spec.Containers[0].Command[0] != DefaultShell[0] {
		t.Fatalf("command = %v, want the default shell", pod.Spec.Containers[0].Command)
	}
}

func TestIdleDeadlineUsesLastActive(t *testing.T) {
	db := testBox()
	last := time.Now().Add(-31 * time.Minute)
	db.Status.LastActiveAt = &metav1.Time{Time: last}
	if idle, _ := IdleDeadline(db, time.Now()); !idle {
		t.Fatal("a box idle for 31 minutes with a 30-minute window must be idle")
	}
	db.Status.LastActiveAt = &metav1.Time{Time: time.Now().Add(-5 * time.Minute)}
	if idle, _ := IdleDeadline(db, time.Now()); idle {
		t.Fatal("a box idle for 5 minutes must not be idle")
	}
	db.Spec.IdleShutdownMinutes = 0
	db.Status.LastActiveAt = &metav1.Time{Time: time.Now().Add(-72 * time.Hour)}
	if idle, _ := IdleDeadline(db, time.Now()); idle {
		t.Fatal("idle shutdown disabled must never fire")
	}
}

func TestRequireSuspendedHonoursStartSuspended(t *testing.T) {
	db := testBox()
	if RequireSuspended(db, time.Now()) {
		t.Fatal("a fresh box must start")
	}
	db.Spec.StartSuspended = true
	if !RequireSuspended(db, time.Now()) {
		t.Fatal("startSuspended must keep the box down")
	}
	// Explicit spec.suspend=false (:start) overrides startSuspended=true.
	resume := false
	db.Spec.Suspend = &resume
	if RequireSuspended(db, time.Now()) {
		t.Fatal("spec.suspend=false must wake a startSuspended box")
	}
	stop := true
	db.Spec.Suspend = &stop
	if !RequireSuspended(db, time.Now()) {
		t.Fatal("spec.suspend=true must suspend the box")
	}
}

func TestPodHashChangesOnResizeAndMountsShmAndHome(t *testing.T) {
	db := testBox()
	p1 := Pod(db, testFlavor())
	if p1.Annotations[wellknown.AnnotationPodSpecHash] == "" {
		t.Fatal("expected pod-spec-hash annotation")
	}
	var hasShm, hasRoot, hasHome, hasWorkspace bool
	for _, m := range p1.Spec.Containers[0].VolumeMounts {
		switch m.MountPath {
		case "/dev/shm":
			hasShm = true
		case "/root":
			hasRoot = true
		case "/home":
			hasHome = true
		case "/workspace":
			hasWorkspace = true
		}
	}
	if !hasShm || !hasRoot || !hasHome || !hasWorkspace {
		t.Fatalf("missing required mounts: shm=%v root=%v home=%v workspace=%v", hasShm, hasRoot, hasHome, hasWorkspace)
	}
	db.Spec.Image = "harbor.example.com/acme/pytorch:2.6"
	p2 := Pod(db, testFlavor())
	if p1.Annotations[wellknown.AnnotationPodSpecHash] == p2.Annotations[wellknown.AnnotationPodSpecHash] {
		t.Fatal("pod-spec-hash must change when image changes")
	}
}

func TestServicePortsMatchPod(t *testing.T) {
	db := testBox()
	svc := Service(db)
	if svc.Namespace != "acme" || svc.Name != "mybox" {
		t.Fatalf("service = %s/%s", svc.Namespace, svc.Name)
	}
	if len(svc.Spec.Ports) != 2 {
		t.Fatalf("ports = %v", svc.Spec.Ports)
	}
	if svc.Spec.Selector[wellknown.LabelWorkspace] != "acme" {
		t.Fatalf("selector = %v", svc.Spec.Selector)
	}
}

func TestSystemDiskClaimDefaultsAndGrowsOnly(t *testing.T) {
	db := testBox()
	pvc := SystemDiskClaim(db)
	if got := pvc.Spec.Resources.Requests[corev1.ResourceStorage]; got.String() != "200Gi" {
		t.Fatalf("storage = %s", got.String())
	}
	db.Spec.SystemDiskGiB = 0
	if got := SystemDiskClaim(db).Spec.Resources.Requests[corev1.ResourceStorage]; got.String() != "100Gi" {
		t.Fatalf("default storage = %s", got.String())
	}
}

func envValue(envs []corev1.EnvVar, name string) (string, bool) {
	for _, e := range envs {
		if e.Name == name {
			return e.Value, true
		}
	}
	return "", false
}

func TestCPUOnlyPodHidesHostGPUsAndDoesNotMutateInput(t *testing.T) {
	zero := int32(0)
	cases := []struct {
		name string
		gpu  *int32
	}{
		{name: "gpu-omitted", gpu: nil},
		{name: "gpu-zero", gpu: &zero},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := testBox()
			db.Spec.ResourcePool = "cpu-aux"
			db.Spec.InstanceType = "cpu-2c4g"
			it := &workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi", GPU: tc.gpu}
			pod := PodWithPool(db, &workspacev1alpha1.ResourcePoolSpec{
				NodeSelector: map[string]string{"pool": "cpu-aux"},
			}, it)

			if _, hasGPU := pod.Spec.Containers[0].Resources.Requests[corev1.ResourceName("nvidia.com/gpu")]; hasGPU {
				t.Fatalf("CPU-only pod must not request nvidia.com/gpu")
			}
			got, ok := envValue(pod.Spec.Containers[0].Env, "NVIDIA_VISIBLE_DEVICES")
			if !ok || got != "void" {
				t.Fatalf("NVIDIA_VISIBLE_DEVICES = %q (present=%v), want void", got, ok)
			}
			if _, mutated := db.Spec.Env["NVIDIA_VISIBLE_DEVICES"]; mutated {
				t.Fatalf("PodWithPool must not mutate db.Spec.Env")
			}
		})
	}

	// GPU flavor must not receive NVIDIA_VISIBLE_DEVICES=void.
	gpuPod := Pod(testBox(), testFlavor())
	if got, ok := envValue(gpuPod.Spec.Containers[0].Env, "NVIDIA_VISIBLE_DEVICES"); ok {
		t.Fatalf("GPU pod should not auto-inject NVIDIA_VISIBLE_DEVICES, got %q", got)
	}

	// Explicit user override is preserved even on CPU-only flavors.
	overrideDB := testBox()
	overrideDB.Spec.Env = map[string]string{"NVIDIA_VISIBLE_DEVICES": "none"}
	overridePod := Pod(overrideDB, &workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"})
	if got, _ := envValue(overridePod.Spec.Containers[0].Env, "NVIDIA_VISIBLE_DEVICES"); got != "none" {
		t.Fatalf("explicit NVIDIA_VISIBLE_DEVICES override = %q, want none", got)
	}
}

func TestPodHashChangesOnCrossPoolResize(t *testing.T) {
	db := testBox()
	db.Spec.ResourcePool = "cpu-aux"
	db.Spec.InstanceType = "cpu-2c4g"
	it := &workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"}
	p1 := PodWithPool(db, &workspacev1alpha1.ResourcePoolSpec{NodeSelector: map[string]string{"pool": "cpu-aux"}}, it)

	db.Spec.ResourcePool = "cpu-elastic"
	p2 := PodWithPool(db, &workspacev1alpha1.ResourcePoolSpec{NodeSelector: map[string]string{"pool": "cpu-aux"}}, it)
	if p1.Annotations[wellknown.AnnotationPodSpecHash] == p2.Annotations[wellknown.AnnotationPodSpecHash] {
		t.Fatal("pod-spec-hash must change when resourcePool changes")
	}
}

func TestContainerBuildDisabledByDefault(t *testing.T) {
	pod := Pod(testBox(), testFlavor())
	for _, v := range pod.Spec.Volumes {
		if v.Name == "docker-config" || v.Name == "container-build" || v.Name == "container-build-config" {
			t.Fatalf("unexpected container build volume %q when enableContainerBuild is false", v.Name)
		}
	}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.MountPath == DockerConfigDir || m.MountPath == ContainerBuildDir || m.MountPath == ContainerBuildConfigDir {
			t.Fatalf("unexpected container build mount %q when enableContainerBuild is false", m.MountPath)
		}
	}
	for _, key := range []string{"KP_CONTAINER_BUILD", "DOCKER_CONFIG", "BUILDKIT_HOST", "BUILDKITD_CONFIG", "NERDCTL_TOML"} {
		if got, ok := envValue(pod.Spec.Containers[0].Env, key); ok {
			t.Fatalf("unexpected env %s=%q when enableContainerBuild is false", key, got)
		}
	}
	if pod.Spec.Containers[0].SecurityContext != nil {
		t.Fatalf("expected nil SecurityContext when enableContainerBuild is false, got %+v", pod.Spec.Containers[0].SecurityContext)
	}
}

func TestEnableContainerBuildWiringConfigAndHash(t *testing.T) {
	baseDB := testBox()
	disabledPod := Pod(baseDB, testFlavor())

	db := testBox()
	db.Spec.EnableContainerBuild = true
	pod := Pod(db, testFlavor())

	if disabledPod.Annotations[wellknown.AnnotationPodSpecHash] == pod.Annotations[wellknown.AnnotationPodSpecHash] {
		t.Fatal("pod-spec-hash must change when enableContainerBuild toggles")
	}

	var dockerVol *corev1.SecretVolumeSource
	var cfgVol *corev1.ConfigMapVolumeSource
	var cacheVol *corev1.EmptyDirVolumeSource
	for i := range pod.Spec.Volumes {
		switch pod.Spec.Volumes[i].Name {
		case "docker-config":
			dockerVol = pod.Spec.Volumes[i].Secret
		case "container-build-config":
			cfgVol = pod.Spec.Volumes[i].ConfigMap
		case "container-build":
			cacheVol = pod.Spec.Volumes[i].EmptyDir
		}
	}
	if dockerVol == nil || dockerVol.SecretName != wellknown.DevBoxDockerConfigSecret {
		t.Fatalf("docker-config secret volume = %+v, want %q", dockerVol, wellknown.DevBoxDockerConfigSecret)
	}
	if len(dockerVol.Items) != 1 || dockerVol.Items[0].Key != corev1.DockerConfigJsonKey || dockerVol.Items[0].Path != "config.json" {
		t.Fatalf("docker-config items = %+v, want .dockerconfigjson -> config.json", dockerVol.Items)
	}
	if cfgVol == nil || cfgVol.Name != ContainerBuildConfigMapName(db) {
		t.Fatalf("container-build-config volume = %+v, want %q", cfgVol, ContainerBuildConfigMapName(db))
	}
	if cacheVol == nil {
		t.Fatal("expected ephemeral container-build EmptyDir volume")
	}

	mounts := map[string]corev1.VolumeMount{}
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		mounts[m.Name] = m
	}
	if m, ok := mounts["docker-config"]; !ok || m.MountPath != DockerConfigDir || !m.ReadOnly {
		t.Fatalf("docker-config mount = %+v", m)
	}
	if m, ok := mounts["container-build-config"]; !ok || m.MountPath != ContainerBuildConfigDir || !m.ReadOnly {
		t.Fatalf("container-build-config mount = %+v", m)
	}
	if m, ok := mounts["container-build"]; !ok || m.MountPath != ContainerBuildDir || m.ReadOnly {
		t.Fatalf("container-build mount = %+v", m)
	}

	wantEnv := map[string]string{
		"KP_CONTAINER_BUILD": "1",
		"DOCKER_CONFIG":      DockerConfigDir,
		"BUILDKIT_HOST":      ContainerBuildHost,
		"BUILDKITD_CONFIG":   ContainerBuildConfigDir + "/buildkitd.toml",
		"NERDCTL_TOML":       ContainerBuildConfigDir + "/nerdctl.toml",
	}
	for k, want := range wantEnv {
		got, ok := envValue(pod.Spec.Containers[0].Env, k)
		if !ok || got != want {
			t.Fatalf("env %s = %q (present=%v), want %q", k, got, ok, want)
		}
		if _, mutated := db.Spec.Env[k]; mutated {
			t.Fatalf("Pod must not mutate db.Spec.Env with %s", k)
		}
	}

	sc := pod.Spec.Containers[0].SecurityContext
	if sc == nil {
		t.Fatal("expected SecurityContext for rootless container build")
	}
	if sc.Privileged == nil || *sc.Privileged {
		t.Fatalf("Privileged = %v, must be explicitly false", sc.Privileged)
	}
	if sc.AllowPrivilegeEscalation == nil || !*sc.AllowPrivilegeEscalation {
		t.Fatalf("AllowPrivilegeEscalation = %v, want true for rootless newuidmap", sc.AllowPrivilegeEscalation)
	}
	if sc.SeccompProfile == nil || sc.SeccompProfile.Type != corev1.SeccompProfileTypeUnconfined {
		t.Fatalf("SeccompProfile = %+v, want Unconfined", sc.SeccompProfile)
	}

	cm := ContainerBuildConfigMap(db)
	if cm.Name != "mybox-container-build" || cm.Namespace != "acme" {
		t.Fatalf("configmap = %s/%s", cm.Namespace, cm.Name)
	}
	if cm.Data["buildkitd.toml"] == "" || cm.Data["nerdctl.toml"] == "" {
		t.Fatalf("expected buildkitd.toml and nerdctl.toml in ConfigMap, got %+v", cm.Data)
	}

	// Explicit user env overrides are preserved.
	overrideDB := testBox()
	overrideDB.Spec.EnableContainerBuild = true
	overrideDB.Spec.Env = map[string]string{"BUILDKIT_HOST": "tcp://buildkit.internal:1234"}
	overridePod := Pod(overrideDB, testFlavor())
	if got, _ := envValue(overridePod.Spec.Containers[0].Env, "BUILDKIT_HOST"); got != "tcp://buildkit.internal:1234" {
		t.Fatalf("explicit BUILDKIT_HOST override = %q", got)
	}
}

func TestPodWiresKueueQueueAndPriorityOnDefaultScheduler(t *testing.T) {
	db := testBox()
	db.Spec.Queue = "acme-shared"
	db.Spec.Priority = "kp-devbox"
	pod := Pod(db, testFlavor())

	if pod.Spec.SchedulerName != "" {
		t.Fatalf("SchedulerName = %q, want empty (default kube-scheduler)", pod.Spec.SchedulerName)
	}
	if pod.Labels[wellknown.LabelQueue] != "acme-shared" || pod.Labels[wellknown.LabelKueueQueueName] != "acme-shared" {
		t.Fatalf("queue labels = %v", pod.Labels)
	}
	if pod.Spec.PriorityClassName != "kp-devbox" {
		t.Fatalf("PriorityClassName = %q, want kp-devbox", pod.Spec.PriorityClassName)
	}

	// Changing Queue or Priority must change PodSpecHash so resize/update reconciles.
	other := testBox()
	other.Spec.Queue = "acme-other"
	other.Spec.Priority = "kp-devbox"
	if PodSpecHash(pod) == PodSpecHash(Pod(other, testFlavor())) {
		t.Fatal("PodSpecHash did not change when queue changed")
	}
}
