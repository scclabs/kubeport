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

	corev1 "k8s.io/api/core/v1"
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
	if got := ProjectName(repo); got != "acme-ml-explicit" {
		t.Fatalf("explicit ProjectName = %q, want acme-ml-explicit", got)
	}
	// Cross-tenant collision guard: another workspace asking for the same project
	// name (or even targeting Acme_ML) gets its own workspace prefix.
	other := &imagev1alpha1.ImageRepository{
		Spec: imagev1alpha1.ImageRepositorySpec{Workspace: "Other_WS", Project: "acme-ml"},
	}
	if got := ProjectName(other); got != "other-ws-acme-ml" {
		t.Fatalf("cross-tenant ProjectName = %q, want other-ws-acme-ml", got)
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
		pod, err := BuildPod(testBuild(tc.mode), BuildSource{})
		if err != nil {
			t.Fatalf("%s: %v", tc.mode, err)
		}
		if pod.Spec.Containers[0].Image != tc.image {
			t.Fatalf("%s: image = %q", tc.mode, pod.Spec.Containers[0].Image)
		}
		if pod.Spec.Containers[0].Args[0] != tc.arg {
			t.Fatalf("%s: args = %v", tc.mode, pod.Spec.Containers[0].Args)
		}
		// A snapshot or commit mounts a tenant claim, and a claim can only be
		// mounted from its own namespace, so those modes run in the tenant's
		// namespace; BuildKit runs isolated in the build namespace.
		if pod.Namespace != BuildPodNamespace(testBuild(tc.mode)) {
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
	if _, err := BuildPod(b, BuildSource{}); err == nil {
		t.Fatal("a snapshot without a source must fail before a pod is created")
	}
	b = testBuild(imagev1alpha1.BuildModeImport)
	b.Spec.BaseImage = ""
	if _, err := BuildPod(b, BuildSource{}); err == nil {
		t.Fatal("an import without a base image must fail before a pod is created")
	}
}

func TestBuildPodMountsSnapshotSource(t *testing.T) {
	b := testBuild(imagev1alpha1.BuildModeSnapshot)
	pod, err := BuildPod(b, BuildSource{Claim: "box-1-system", SubPath: "upper"})
	if err != nil {
		t.Fatal(err)
	}
	var found, foundMeta bool
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.MountPath == "/source" {
			found = m.Name == "build-source" && m.SubPath == "upper"
		}
		if m.MountPath == "/source-meta" {
			foundMeta = m.Name == "build-source" && m.SubPath == wellknown.DevBoxMetaDirSubPath && m.ReadOnly
		}
	}
	if !found || !foundMeta {
		t.Fatalf("snapshot pod must mount /source (upper) and /source-meta (.meta RO); mounts = %v", pod.Spec.Containers[0].VolumeMounts)
	}
	sc := pod.Spec.Containers[0].SecurityContext
	if sc == nil || (sc.Privileged != nil && *sc.Privileged) {
		t.Fatal("snapshot helper must not run privileged")
	}
	if sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Fatal("snapshot helper must disable privilege escalation")
	}
	// The claim is the only source of truth the helper has: it must be the one
	// the devbox module created, not a name this module invents.
	if got := wellknown.DevBoxSystemDiskClaim("box-1"); got != "box-1-system" {
		t.Fatalf("claim naming drifted: %q", got)
	}
}

// TestBuildPodPinsSnapshotSourceNode pins the placement half of the snapshot
// contract: the source claim is ReadWriteOnce, so a helper pod that lands on
// another node waits on a volume it can never attach — silently, for the whole
// build timeout.
func TestBuildPodPinsSnapshotSourceNode(t *testing.T) {
	b := testBuild(imagev1alpha1.BuildModeSnapshot)
	pod, err := BuildPod(b, BuildSource{Claim: "box-1-system", SubPath: "upper", NodeName: "worker-1"})
	if err != nil {
		t.Fatal(err)
	}
	if pod.Spec.NodeName != "worker-1" {
		t.Fatalf("snapshot pod nodeName = %q, want worker-1", pod.Spec.NodeName)
	}
	// Without a resolved node the pod must stay schedulable rather than pinned
	// to the empty string, which no node matches.
	pod, err = BuildPod(b, BuildSource{Claim: "box-1-system", SubPath: "upper"})
	if err != nil {
		t.Fatal(err)
	}
	if pod.Spec.NodeName != "" {
		t.Fatalf("unpinned pod nodeName = %q, want empty", pod.Spec.NodeName)
	}
}

// TestBuildPodHelperReservationFitsBesideItsSource pins the other half of the
// snapshot's scheduling: the helper used to reserve as much CPU as BuildKit,
// which no node hosting the devbox it reads had left. A Pending pod is not a
// failure the controller can name, so it read as a broken volume for the whole
// timeout.
func TestBuildPodHelperReservationFitsBesideItsSource(t *testing.T) {
	for _, mode := range []imagev1alpha1.ImageBuildMode{
		imagev1alpha1.BuildModeSnapshot, imagev1alpha1.BuildModeCommit, imagev1alpha1.BuildModeImport,
	} {
		pod, err := BuildPod(testBuild(mode), BuildSource{})
		if err != nil {
			t.Fatal(err)
		}
		cpu := pod.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU]
		if cpu.MilliValue() > 1000 {
			t.Fatalf("%s helper reserves %s CPU; a helper must fit beside the workload it reads", mode, cpu.String())
		}
	}
	buildkit, err := BuildPod(testBuild(imagev1alpha1.BuildModeBuildKit), BuildSource{})
	if err != nil {
		t.Fatal(err)
	}
	if cpu := buildkit.Spec.Containers[0].Resources.Requests[corev1.ResourceCPU]; cpu.MilliValue() < 1000 {
		t.Fatalf("BuildKit reserves %s CPU; compiling a Dockerfile wants a real box", cpu.String())
	}
}

// TestBuildPodNamespaceFollowsSource is the reason snapshots stopped hanging at
// ContainerCreating: Kubernetes resolves a claim name only inside the pod's own
// namespace, so a pod in {workspace}-build can never mount the devbox's disk.
func TestBuildPodNamespaceFollowsSource(t *testing.T) {
	cases := map[imagev1alpha1.ImageBuildMode]string{
		imagev1alpha1.BuildModeSnapshot: wellknown.WorkspaceNamespace("acme"),
		imagev1alpha1.BuildModeCommit:   wellknown.WorkspaceNamespace("acme"),
		imagev1alpha1.BuildModeBuildKit: wellknown.BuildNamespace("acme"),
		imagev1alpha1.BuildModeImport:   wellknown.BuildNamespace("acme"),
	}
	for mode, want := range cases {
		if got := BuildPodNamespace(testBuild(mode)); got != want {
			t.Fatalf("%s: namespace = %q, want %q", mode, got, want)
		}
	}
}

func TestBuildPodCommitUsesContextAsSource(t *testing.T) {
	b := testBuild(imagev1alpha1.BuildModeCommit)
	b.Spec.BuildContext = &imagev1alpha1.ImageBuildContext{Type: "PVC", PVCName: "wk-rootfs", SubPath: "rootfs"}
	pod, err := BuildPod(b, BuildSource{Claim: "wk-rootfs", SubPath: "rootfs"})
	if err != nil {
		t.Fatal(err)
	}
	var sources, contexts int
	for _, v := range pod.Spec.Containers[0].VolumeMounts {
		switch v.Name {
		case "build-source":
			sources++
			if v.MountPath != "/source" || v.SubPath != "rootfs" {
				t.Fatalf("source mount = %s/%s", v.MountPath, v.SubPath)
			}
		case "build-context":
			contexts++
		}
	}
	if sources != 1 || contexts != 0 {
		t.Fatalf("one volume must be one mount: source=%d context=%d", sources, contexts)
	}
}

func TestBuildPodForwardsPlaintextRegistries(t *testing.T) {
	t.Cleanup(func() { SetPlaintextRegistries(nil) })
	SetPlaintextRegistries([]string{"registry.kp.svc:5000"})
	pod, err := BuildPod(testBuild(imagev1alpha1.BuildModeImport), BuildSource{})
	if err != nil {
		t.Fatal(err)
	}
	var got string
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Name == "KP_PLAINTEXT_REGISTRIES" {
			got = e.Value
		}
	}
	if got != "registry.kp.svc:5000" {
		t.Fatalf("KP_PLAINTEXT_REGISTRIES = %q", got)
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

// TestBuildPodMountsRegistryCredential pins how a build authenticates a push:
// the tenant's pull secret, mounted as a docker config the helper reads. The
// mount is optional on purpose — a namespace whose secret has not been emitted
// must still start, and a plaintext registry serves anonymously.
func TestBuildPodMountsRegistryCredential(t *testing.T) {
	pod, err := BuildPod(testBuild(imagev1alpha1.BuildModeSnapshot), BuildSource{Claim: "box-1-system", SubPath: "upper"})
	if err != nil {
		t.Fatal(err)
	}
	var secret *corev1.SecretVolumeSource
	for i := range pod.Spec.Volumes {
		if pod.Spec.Volumes[i].Name == "docker-config" {
			secret = pod.Spec.Volumes[i].Secret
		}
	}
	if secret == nil {
		t.Fatal("build pod has no docker-config volume; a push to a real registry has no credential")
	}
	if secret.SecretName != wellknown.ImagePullSecretName || secret.Optional == nil || !*secret.Optional {
		t.Fatalf("secret = %s optional = %v", secret.SecretName, secret.Optional)
	}
	if len(secret.Items) != 1 || secret.Items[0].Key != corev1.DockerConfigJsonKey || secret.Items[0].Path != "config.json" {
		t.Fatalf("items = %+v, want .dockerconfigjson -> config.json", secret.Items)
	}
	var dockerConfig string
	for _, env := range pod.Spec.Containers[0].Env {
		if env.Name == "DOCKER_CONFIG" {
			dockerConfig = env.Value
		}
	}
	if dockerConfig != "/var/run/kubeport/dockerconfig" {
		t.Fatalf("DOCKER_CONFIG = %q, want the mount path", dockerConfig)
	}
}

func TestBuildPodMaterializesBaseImageScriptAndInlineContext(t *testing.T) {
	b := testBuild(imagev1alpha1.BuildModeBaseImageScript)
	b.Spec.BuildScript = "pip install vllm"
	cm, err := BuildContextConfigMap(b)
	if err != nil || cm == nil {
		t.Fatalf("BuildContextConfigMap(BaseImageScript): err=%v cm=%v", err, cm)
	}
	if !strings.Contains(cm.Data["dockerfile"], "FROM pytorch/pytorch:2.5") {
		t.Fatalf("synthesized Dockerfile missing FROM: %s", cm.Data["dockerfile"])
	}
	pod, err := BuildPod(b, BuildSource{})
	if err != nil {
		t.Fatalf("BuildPod(BaseImageScript): %v", err)
	}
	if len(pod.Spec.Containers[0].Command) == 0 || pod.Spec.Containers[0].Args[0] != "build" {
		t.Fatalf("unexpected BuildKit command/args: cmd=%v args=%v", pod.Spec.Containers[0].Command, pod.Spec.Containers[0].Args)
	}
	if !strings.Contains(pod.Spec.Containers[0].Command[2], "buildctl-daemonless.sh") {
		t.Fatalf("expected buildctl-daemonless.sh wrapper, got %q", pod.Spec.Containers[0].Command[2])
	}

	inline := testBuild(imagev1alpha1.BuildModeBuildKit)
	inline.Spec.BuildContext = &imagev1alpha1.ImageBuildContext{
		Type: "Inline",
		InlineFiles: map[string]string{
			"Dockerfile":    "FROM alpine",
			"src/helper.py": "print('ok')",
		},
	}
	cm2, err := BuildContextConfigMap(inline)
	if err != nil || cm2 == nil {
		t.Fatalf("BuildContextConfigMap(Inline): err=%v cm=%v", err, cm2)
	}
	pod2, err := BuildPod(inline, BuildSource{})
	if err != nil {
		t.Fatalf("BuildPod(Inline): %v", err)
	}
	var mounted bool
	for _, vm := range pod2.Spec.Containers[0].VolumeMounts {
		if vm.Name == "inline-context" && vm.MountPath == "/workspace" {
			mounted = true
		}
	}
	if !mounted {
		t.Fatalf("expected inline-context mounted at /workspace, got %+v", pod2.Spec.Containers[0].VolumeMounts)
	}
}
