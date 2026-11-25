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

// Package imagebuild is the image module's pure layer: Harbor project naming,
// pull-secret shape, warm-cache daemonsets and the four build-mode pod specs.
// It holds no client, so every shape is unit testable.
package imagebuild

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"path"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// HelperImage is the platform helper that performs snapshot, import and
// commit work. It exists because those three modes are not a build: they copy
// or export an existing filesystem, which BuildKit cannot express.
//
// It is a variable, not a const, so the versioned release can pin the helper
// to the same tag as the operators it reports to: a build pod running `latest`
// against a `v1.4.0` control plane is how a status field quietly changes shape.
var HelperImage = "ghcr.io/scclabs/kubeport/image-helper:latest"

// SetHelperImage pins the helper tag. cmd/* call it from a --helper-image flag
// or the release stamp, so no manifest can select a different helper by accident.
func SetHelperImage(ref string) {
	if ref != "" {
		HelperImage = ref
	}
}

// PlaintextRegistries names registry hosts the helper must reach over HTTP.
//
// It is empty by default and set from the deployment's configuration, so the
// secure answer needs no decision and the exception is one explicit line. The
// case it exists for is a registry inside the cluster, on a pod network where
// the only certificate available would be one the helper cannot trust.
var PlaintextRegistries []string

// SetPlaintextRegistries configures the HTTP registry hosts passed to the helper.
func SetPlaintextRegistries(hosts []string) {
	PlaintextRegistries = hosts
}

// BuildServiceAccount is the account every build pod runs as.
//
// A dedicated account with no bindings, rather than the namespace default: a
// build runs a helper it did not write, so "what may this pod do to the API"
// has to have a recorded answer, and the answer is nothing.
const BuildServiceAccount = "kp-image-builder"

// BuilderImage is the rootless BuildKit builder.
//
// The tag is a published one: `v0.16-rootless` reads plausible and is what this
// said, but BuildKit never published it, so every build pod would have sat in
// ImagePullBackOff on a tag that cannot be resolved. Release tags carry the
// `-rootless` suffix on the version, not the other way round.
const BuilderImage = "moby/buildkit:v0.35.1-rootless"

// ProjectName is the Harbor project of a tenant.
//
// It always includes the sanitized workspace prefix so two tenants specifying
// the same spec.project (or one tenant targeting another's workspace name)
// never share or overwrite each other's Harbor project.
func ProjectName(repo *imagev1alpha1.ImageRepository) string {
	wsName := repo.Spec.Workspace
	if wsName == "" {
		wsName = repo.Namespace
	}
	ws := wellknown.SanitizeName(wsName)
	if repo.Spec.Project == "" {
		return ws
	}
	proj := wellknown.SanitizeName(repo.Spec.Project)
	if proj == "" || proj == ws {
		return ws
	}
	if strings.HasPrefix(proj, ws+"-") {
		return proj
	}
	return ws + "-" + proj
}

// RobotName is the least-privilege robot account of a tenant.
func RobotName(workspace string) string {
	return "robot$" + wellknown.SanitizeName(workspace)
}

// QuotaBytes converts the spec's GiB cap to Harbor's byte storage limit.
func QuotaBytes(repo *imagev1alpha1.ImageRepository) int64 {
	if repo.Spec.QuotaGiB <= 0 {
		return -1 // Harbor's "unlimited"
	}
	return int64(repo.Spec.QuotaGiB) << 30
}

// PullSecret builds the in-namespace docker config secret.
//
// The credential is the tenant robot account rather than the registry admin:
// a workload that mounts this secret can push only to its own project, which
// is the whole point of giving each tenant a project.
func PullSecret(repo *imagev1alpha1.ImageRepository, namespace, host, username, password string) *corev1.Secret {
	auth := base64.StdEncoding.EncodeToString([]byte(userPassword(username, password)))
	config := fmt.Sprintf(`{"auths":{%q:{"auth":%q}}}`, host, auth)
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{
			Name:      wellknown.ImagePullSecretName,
			Namespace: namespace,
			Labels: map[string]string{
				wellknown.LabelWorkspace:       repo.Spec.Workspace,
				"app.kubernetes.io/managed-by": "kubeport",
			},
		},
		Type:       corev1.SecretTypeDockerConfigJson,
		StringData: map[string]string{corev1.DockerConfigJsonKey: config},
	}
}

// PullSecretFromStatus mirrors the pull secret into the devbox docker config
// secret, which devboxes mount so `docker push` works without a login.
func PullSecretFromStatus(repo *imagev1alpha1.ImageRepository, namespace, host, username, password string) *corev1.Secret {
	sec := PullSecret(repo, namespace, host, username, password)
	sec.Name = wellknown.DevBoxDockerConfigSecret
	return sec
}

// WarmDaemonSet pre-pulls an image onto selected nodes.
//
// It is a DaemonSet of tiny sleep pods rather than a scheduled job because the
// kubelet pulls an image on the node where the pod is *bound*: the daemonset is
// the only way to make each node do the pull itself, and keeping one replica
// alive per node keeps the image from being evicted by the kubelet's GC.
func WarmDaemonSet(img *imagev1alpha1.ClusterImage) *DaemonSetSpec {
	return &DaemonSetSpec{
		Name:         "kp-warm-" + wellknown.SanitizeName(img.Name),
		Namespace:    wellknown.SystemNamespace,
		Image:        img.Spec.Image,
		NodeSelector: kubeutil.CopyMap(img.Spec.Warmup.NodeSelector),
		Labels: map[string]string{
			"kubeport.scclabs.dev/warm-image": wellknown.SanitizeName(img.Name),
			"app.kubernetes.io/managed-by":    "kubeport",
		},
	}
}

// DaemonSetSpec is the subset of a DaemonSet the warm cache needs. It is a
// plain struct so the shape is testable without constructing a full object.
type DaemonSetSpec struct {
	Name         string
	Namespace    string
	Image        string
	NodeSelector map[string]string
	Labels       map[string]string
}

// Selector is the label set tying the daemonset to its pods.
func (d DaemonSetSpec) Selector() map[string]string {
	return map[string]string{"kubeport.scclabs.dev/warm-image": d.Labels["kubeport.scclabs.dev/warm-image"]}
}

// BuildPodName names one build attempt.
func BuildPodName(build *imagev1alpha1.ImageBuild) string {
	return "kp-build-" + wellknown.SanitizeName(build.Name)
}

// BuildNamespace is the tenant build namespace, which isolates rootless
// BuildKit privileges and build-log RBAC from the tenant's workload namespace.
func BuildNamespace(build *imagev1alpha1.ImageBuild) string {
	ws := build.Spec.Workspace
	if ws == "" {
		ws = build.Namespace
	}
	return wellknown.BuildNamespace(ws)
}

// BuildContextConfigMapName names the ConfigMap holding inline or script
// build context files for one ImageBuild.
func BuildContextConfigMapName(build *imagev1alpha1.ImageBuild) string {
	return "kp-build-ctx-" + wellknown.SanitizeName(build.Name)
}

type inlineContextEntry struct {
	cmKey string
	rel   string
	body  string
}

func inlineContextEntries(build *imagev1alpha1.ImageBuild) ([]inlineContextEntry, error) {
	if build.Spec.Mode == imagev1alpha1.BuildModeBaseImageScript {
		if build.Spec.BaseImage == "" {
			return nil, fmt.Errorf("BaseImageScript build needs spec.baseImage")
		}
		if strings.TrimSpace(build.Spec.BuildScript) == "" {
			return nil, fmt.Errorf("BaseImageScript build needs spec.buildScript")
		}
		dockerfile := fmt.Sprintf("FROM %s\nCOPY kp-build.sh /tmp/kp-build.sh\nRUN sh -e /tmp/kp-build.sh && rm -f /tmp/kp-build.sh\n",
			strings.TrimSpace(build.Spec.BaseImage))
		entries := []inlineContextEntry{
			{cmKey: "dockerfile", rel: "Dockerfile", body: dockerfile},
			{cmKey: "kp-build.sh", rel: "kp-build.sh", body: build.Spec.BuildScript},
		}
		if ctx := build.Spec.BuildContext; ctx != nil && len(ctx.InlineFiles) > 0 {
			keys := make([]string, 0, len(ctx.InlineFiles))
			for k := range ctx.InlineFiles {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for i, k := range keys {
				clean, err := CleanPath(k)
				if err != nil {
					return nil, fmt.Errorf("spec.buildContext.inlineFiles[%q]: %w", k, err)
				}
				if clean == "" || clean == "Dockerfile" || clean == "kp-build.sh" {
					continue
				}
				entries = append(entries, inlineContextEntry{
					cmKey: fmt.Sprintf("file-%d", i),
					rel:   clean,
					body:  ctx.InlineFiles[k],
				})
			}
		}
		return entries, nil
	}
	ctxSpec := build.Spec.BuildContext
	if ctxSpec == nil || len(ctxSpec.InlineFiles) == 0 {
		return nil, nil
	}
	if ctxSpec.Type != "" && !strings.EqualFold(ctxSpec.Type, "Inline") {
		return nil, nil
	}
	keys := make([]string, 0, len(ctxSpec.InlineFiles))
	for k := range ctxSpec.InlineFiles {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]inlineContextEntry, 0, len(keys))
	for i, k := range keys {
		clean, err := CleanPath(k)
		if err != nil {
			return nil, fmt.Errorf("spec.buildContext.inlineFiles[%q]: %w", k, err)
		}
		if clean == "" {
			return nil, fmt.Errorf("spec.buildContext.inlineFiles contains empty path")
		}
		entries = append(entries, inlineContextEntry{
			cmKey: fmt.Sprintf("file-%d", i),
			rel:   clean,
			body:  ctxSpec.InlineFiles[k],
		})
	}
	return entries, nil
}

// BuildContextConfigMap builds the ConfigMap holding materialized InlineFiles
// or synthesized BaseImageScript Dockerfile in the build pod's namespace.
// Returns (nil, nil) when no ConfigMap is needed for this mode.
func BuildContextConfigMap(build *imagev1alpha1.ImageBuild) (*corev1.ConfigMap, error) {
	entries, err := inlineContextEntries(build)
	if err != nil || len(entries) == 0 {
		return nil, err
	}
	data := make(map[string]string, len(entries))
	for _, e := range entries {
		data[e.cmKey] = e.body
	}
	ns := BuildPodNamespace(build)
	ws := build.Spec.Workspace
	if ws == "" {
		ws = build.Namespace
	}
	cm := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      BuildContextConfigMapName(build),
			Namespace: ns,
			Labels: map[string]string{
				wellknown.LabelWorkspace:           ws,
				wellknown.LabelWorkloadKind:        wellknown.WorkloadImageBuild,
				wellknown.LabelImageBuildName:      build.Name,
				wellknown.LabelImageBuildNamespace: build.Namespace,
				"app.kubernetes.io/managed-by":     "kubeport",
			},
		},
		Data: data,
	}
	return cm, nil
}

// BuildSource is the volume a snapshot or commit reads.
//
// The helper never talks to another pod: it is handed the filesystem as a
// volume, and the volume is the contract. The reconciler resolves which claim
// that is — the name alone would make the pod spec lie about what it exports.
type BuildSource struct {
	Claim   string
	SubPath string
	// NodeName is the node the claim's volume is attached to.
	//
	// A devbox system disk is ReadWriteOnce and, on a provisioner without
	// migration, lives on exactly one node. The helper pod has no other reason
	// to be anywhere, and a scheduler that places it elsewhere leaves it at
	// ContainerCreating on a volume it can never attach — for the whole
	// timeoutSeconds, reported as "build timed out" rather than as a placement
	// mistake. Empty means "unknown": the pod is left to the scheduler.
	NodeName string
}

// BuildPodNamespace is the namespace a build pod runs in.
//
// Snapshot and commit read a tenant volume, and a PersistentVolumeClaim is
// only mountable from a pod in its own namespace — there is no cross-namespace
// volume reference in Kubernetes at all. Those modes therefore run beside the
// volume they read, in the tenant's namespace. The isolation the build
// namespace buys is worth having for BuildKit, which executes a user-supplied
// Dockerfile; the helper does not run user code, and it reads a volume the
// tenant's own devbox already has mounted.
func BuildPodNamespace(build *imagev1alpha1.ImageBuild) string {
	ws := build.Spec.Workspace
	if ws == "" {
		ws = build.Namespace
	}
	switch build.Spec.Mode {
	case imagev1alpha1.BuildModeSnapshot, imagev1alpha1.BuildModeCommit:
		return wellknown.WorkspaceNamespace(ws)
	}
	return wellknown.BuildNamespace(ws)
}

// CleanPath validates a relative build path (subPath or Dockerfile path) to
// prevent directory traversal escapes outside the build context root.
func CleanPath(p string) (string, error) {
	if p == "" {
		return "", nil
	}
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("path %q contains null byte", p)
	}
	if strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("path %q must be relative", p)
	}
	parts := strings.Split(p, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("path %q must not contain parent traversal '..'", p)
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/"), nil
}

// BuildPod renders the pod that performs one ImageBuild.
//
// Each mode maps onto a different helper invocation, but all modes share a
// single pod shape and a single log-based status contract: the helper prints
// its result as one JSON line on stdout (or termination-log), which the
// reconciler reads back into status.
func BuildPod(build *imagev1alpha1.ImageBuild, source BuildSource) (*corev1.Pod, error) {
	if build.Spec.BuildContext != nil {
		if _, err := CleanPath(build.Spec.BuildContext.SubPath); err != nil {
			return nil, fmt.Errorf("spec.buildContext.subPath: %w", err)
		}
		if _, err := CleanPath(build.Spec.BuildContext.Dockerfile); err != nil {
			return nil, fmt.Errorf("spec.buildContext.dockerfile: %w", err)
		}
	}
	args, err := buildArgs(build)
	if err != nil {
		return nil, err
	}
	image := BuilderImage
	if build.Spec.Mode != imagev1alpha1.BuildModeBuildKit && build.Spec.Mode != imagev1alpha1.BuildModeBaseImageScript {
		image = HelperImage
	}
	ns := BuildPodNamespace(build)
	var owner metav1.Object
	if build.Namespace == ns {
		owner = build
	}
	opts := &kubeutil.PodOptions{
		Name:          BuildPodName(build),
		Namespace:     ns,
		Labels:        workloadLabels(build),
		Image:         image,
		Args:          args,
		Env:           buildEnv(build),
		Resources:     buildResources(build),
		RestartPolicy: corev1.RestartPolicyNever,
		Owner:         owner,
	}
	ws := build.Spec.Workspace
	if ws == "" {
		ws = build.Namespace
	}
	pod := kubeutil.Pod(opts)
	pod.Spec.ServiceAccountName = BuildServiceAccount
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(ws)

	if build.Spec.Mode == imagev1alpha1.BuildModeBuildKit || build.Spec.Mode == imagev1alpha1.BuildModeBaseImageScript {
		pod.Spec.Containers[0].Command = []string{"/bin/sh", "-ec", buildkitEntrypointScript}
	}

	// The helper pushes, so it needs the registry credential the tenant already
	// has for pulling: the same secret, mounted as a docker config. Optional
	// because a namespace whose secret has not been emitted yet must still run
	// a build — the helper then falls back to anonymous for a plaintext
	// registry, and names the missing credential for a real one.
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
		Name: "docker-config",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: wellknown.ImagePullSecretName,
				Optional:   kubeutil.PtrTo(true),
				Items: []corev1.KeyToPath{
					{Key: corev1.DockerConfigJsonKey, Path: "config.json"},
				},
			},
		},
	})
	pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts,
		corev1.VolumeMount{Name: "docker-config", MountPath: "/var/run/kubeport/dockerconfig", ReadOnly: true})
	pod.Spec.Containers[0].Env = append(pod.Spec.Containers[0].Env, corev1.EnvVar{
		Name: "DOCKER_CONFIG", Value: "/var/run/kubeport/dockerconfig",
	})
	inlineEntries, err := inlineContextEntries(build)
	if err != nil {
		return nil, err
	}
	if len(inlineEntries) > 0 {
		items := make([]corev1.KeyToPath, 0, len(inlineEntries))
		for _, e := range inlineEntries {
			items = append(items, corev1.KeyToPath{Key: e.cmKey, Path: e.rel})
		}
		pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
			Name: "inline-context",
			VolumeSource: corev1.VolumeSource{
				ConfigMap: &corev1.ConfigMapVolumeSource{
					LocalObjectReference: corev1.LocalObjectReference{Name: BuildContextConfigMapName(build)},
					Items:                items,
				},
			},
		})
		pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts,
			corev1.VolumeMount{Name: "inline-context", MountPath: "/workspace", ReadOnly: true})
	}
	// A commit may take its source from the build context: the spec names the
	// volume holding the workload's root filesystem, and that same volume is
	// the /source mount below. Mounting it twice under two paths would make the
	// pod spec read as two sources.
	ctxSpec := build.Spec.BuildContext
	contextIsSource := build.Spec.Mode == imagev1alpha1.BuildModeCommit && source.Claim != "" &&
		ctxSpec != nil && ctxSpec.PVCName == source.Claim
	if ctxSpec != nil && ctxSpec.Type == "PVC" && ctxSpec.PVCName != "" && !contextIsSource {
		pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
			Name: "build-context",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: ctxSpec.PVCName},
			},
		})
		mount := "/workspace"
		if cleanSub, _ := CleanPath(ctxSpec.SubPath); cleanSub != "" {
			mount = "/workspace/" + cleanSub
		}
		pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts,
			corev1.VolumeMount{Name: "build-context", MountPath: mount})
	}
	if build.Spec.Mode == imagev1alpha1.BuildModeSnapshot || build.Spec.Mode == imagev1alpha1.BuildModeCommit {
		// The helper reads the source filesystem directly: a snapshot reads the
		// devbox upper dir, a commit reads the running container's rootfs. It
		// gets there through a mounted volume, so the pod spec shows exactly
		// which claim becomes an image.
		if source.Claim != "" {
			pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
				Name: "build-source",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: source.Claim},
				},
			})
			pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts,
				corev1.VolumeMount{Name: "build-source", MountPath: "/source", SubPath: source.SubPath})
			if build.Spec.Mode == imagev1alpha1.BuildModeSnapshot {
				pod.Spec.Containers[0].VolumeMounts = append(pod.Spec.Containers[0].VolumeMounts,
					corev1.VolumeMount{Name: "build-source", MountPath: "/source-meta", SubPath: wellknown.DevBoxMetaDirSubPath, ReadOnly: true})
			}
			// Pinned rather than merely preferred: a ReadWriteOnce volume that is
			// already attached elsewhere cannot be mounted a second time, so a pod
			// scheduled to the wrong node never starts and never fails on its own.
			// NodeName is set instead of a nodeSelector because the node running
			// the devbox need not satisfy this build's own selector.
			pod.Spec.NodeName = source.NodeName
		}
		pod.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{
			AllowPrivilegeEscalation: kubeutil.PtrTo(false),
		}
	}
	return pod, nil
}

// buildResources is the pod's reservation, which kubeutil.Pod makes a hard
// limit as well.
//
// BuildKit compiles a user's Dockerfile and gets the larger box. The helper
// copies a filesystem and streams it to a registry: it is I/O bound, and its
// old 4-CPU reservation made a snapshot unschedulable on a node that also
// hosts a devbox — the pod sat Pending until the build timed out, which reads
// exactly like a broken volume.
func buildResources(build *imagev1alpha1.ImageBuild) corev1.ResourceList {
	if build.Spec.Mode == imagev1alpha1.BuildModeBuildKit || build.Spec.Mode == imagev1alpha1.BuildModeBaseImageScript {
		return corev1.ResourceList{
			corev1.ResourceCPU:    kubeutil.MustQuantity("4"),
			corev1.ResourceMemory: kubeutil.MustQuantity("8Gi"),
		}
	}
	return corev1.ResourceList{
		corev1.ResourceCPU:    kubeutil.MustQuantity("500m"),
		corev1.ResourceMemory: kubeutil.MustQuantity("1Gi"),
	}
}

// buildkitEntrypointScript runs rootless buildctl-daemonless.sh while keeping
// Container.Args[0] = "build", captures the pushed digest from BuildKit's
// metadata JSON, and emits the single-line Result JSON contract.
const buildkitEntrypointScript = `mkdir -p /tmp/kp-meta
buildctl-daemonless.sh "$0" "$@"
digest=""
if [ -f /tmp/kp-meta/meta.json ]; then
  digest=$(sed -n 's/.*"containerimage\.digest"[[:space:]]*:[[:space:]]*"\([^"]*\)".*/\1/p' /tmp/kp-meta/meta.json | head -n1)
fi
line=$(printf '{"image":"%s","digest":"%s","sizeBytes":0}' "$KP_BUILD_TARGET" "$digest")
printf '\n%s\n' "$line"
printf '%s' "$line" > /dev/termination-log 2>/dev/null || true`

// buildArgs is the mode-specific helper contract.
func buildArgs(build *imagev1alpha1.ImageBuild) ([]string, error) {
	target := build.Spec.TargetImage
	switch build.Spec.Mode {
	case imagev1alpha1.BuildModeBuildKit:
		return buildKitArgs(build, target), nil
	case imagev1alpha1.BuildModeBaseImageScript:
		if build.Spec.BaseImage == "" {
			return nil, fmt.Errorf("BaseImageScript build needs spec.baseImage")
		}
		if strings.TrimSpace(build.Spec.BuildScript) == "" {
			return nil, fmt.Errorf("BaseImageScript build needs spec.buildScript")
		}
		args := []string{
			"build", "--frontend", "dockerfile.v0",
			"--local", "context=/workspace",
			"--local", "dockerfile=/workspace",
			"--output", buildKitOutputSpec(target),
			"--metadata-file", "/tmp/kp-meta/meta.json",
		}
		if build.Spec.Platform != "" {
			args = append(args, "--opt", "platform="+build.Spec.Platform)
		}
		return args, nil
	case imagev1alpha1.BuildModeSnapshot:
		if build.Spec.SourceRef == "" {
			return nil, fmt.Errorf("snapshot build needs spec.sourceRef naming the devbox")
		}
		return []string{"snapshot", "--source", build.Spec.SourceRef, "--target", target}, nil
	case imagev1alpha1.BuildModeImport:
		if build.Spec.BaseImage == "" {
			return nil, fmt.Errorf("import build needs spec.baseImage to mirror")
		}
		return []string{"import", "--source", build.Spec.BaseImage, "--target", target}, nil
	case imagev1alpha1.BuildModeCommit:
		if build.Spec.SourceRef == "" {
			return nil, fmt.Errorf("commit build needs spec.sourceRef naming the workload")
		}
		return []string{"commit", "--source", build.Spec.SourceRef, "--target", target}, nil
	default:
		return nil, fmt.Errorf("unsupported build mode %q", build.Spec.Mode)
	}
}

func buildKitOutputSpec(target string) string {
	out := "type=image,name=" + target + ",push=true"
	host, _, _ := strings.Cut(target, "/")
	for _, p := range PlaintextRegistries {
		if strings.TrimSpace(p) == host && host != "" {
			return out + ",registry.insecure=true"
		}
	}
	return out
}

func buildKitArgs(build *imagev1alpha1.ImageBuild, target string) []string {
	args := []string{
		"build", "--frontend", "dockerfile.v0",
		"--output", buildKitOutputSpec(target),
		"--metadata-file", "/tmp/kp-meta/meta.json",
	}
	ctx := build.Spec.BuildContext
	if ctx != nil && strings.EqualFold(ctx.Type, "Git") && ctx.GitURL != "" {
		gitCtx := ctx.GitURL
		if ctx.GitRef != "" {
			gitCtx += "#" + ctx.GitRef
		}
		args = append(args, "--opt", "context="+gitCtx)
	} else {
		contextDir := "/workspace"
		if ctx != nil {
			if cleanSub, _ := CleanPath(ctx.SubPath); cleanSub != "" {
				contextDir = path.Join("/workspace", cleanSub)
			}
		}
		dockerfileDir := contextDir
		dockerfileName := ""
		if ctx != nil {
			if cleanDF, _ := CleanPath(ctx.Dockerfile); cleanDF != "" {
				dockerfileDir = path.Dir(path.Join(contextDir, cleanDF))
				dockerfileName = path.Base(cleanDF)
			}
		}
		args = append(args, "--local", "context="+contextDir, "--local", "dockerfile="+dockerfileDir)
		if dockerfileName != "" {
			args = append(args, "--opt", "filename="+dockerfileName)
		}
	}
	if build.Spec.Platform != "" {
		args = append(args, "--opt", "platform="+build.Spec.Platform)
	}
	return args
}

// buildEnv passes the build context through the environment rather than
// through many positional flags, so the helper's CLI stays stable.
func buildEnv(build *imagev1alpha1.ImageBuild) map[string]string {
	env := map[string]string{
		"KP_BUILD_MODE":   string(build.Spec.Mode),
		"KP_BUILD_TARGET": build.Spec.TargetImage,
	}
	if build.Spec.BaseImage != "" {
		env["KP_BUILD_BASE"] = build.Spec.BaseImage
	}
	if build.Spec.BuildScript != "" {
		env["KP_BUILD_SCRIPT"] = build.Spec.BuildScript
	}
	if build.Spec.Platform != "" {
		env["KP_BUILD_PLATFORM"] = build.Spec.Platform
	}
	if ctx := build.Spec.BuildContext; ctx != nil {
		env["KP_BUILD_CONTEXT_TYPE"] = ctx.Type
		if ctx.GitURL != "" {
			env["KP_BUILD_GIT_URL"] = ctx.GitURL
		}
		if ctx.GitRef != "" {
			env["KP_BUILD_GIT_REF"] = ctx.GitRef
		}
		if ctx.Dockerfile != "" {
			env["KP_BUILD_DOCKERFILE"] = ctx.Dockerfile
		}
	}
	if build.Spec.TimeoutSeconds > 0 {
		env["KP_BUILD_TIMEOUT"] = strconv.Itoa(int(build.Spec.TimeoutSeconds))
	}
	// Forwarded, not derived: the helper is the process that opens the
	// connection, so this is the environment where the setting has to arrive.
	if len(PlaintextRegistries) > 0 {
		env["KP_PLAINTEXT_REGISTRIES"] = strings.Join(PlaintextRegistries, ",")
	}
	return env
}

// workloadLabels are carried by every build pod and reported in status.
func workloadLabels(build *imagev1alpha1.ImageBuild) map[string]string {
	ws := build.Spec.Workspace
	if ws == "" {
		ws = build.Namespace
	}
	return map[string]string{
		wellknown.LabelWorkspace:           ws,
		wellknown.LabelWorkloadKind:        wellknown.WorkloadImageBuild,
		wellknown.LabelImageBuildName:      build.Name,
		wellknown.LabelImageBuildNamespace: build.Namespace,
		"kubeport.scclabs.dev/build":       build.Name,
		"app.kubernetes.io/name":           "imagebuild",
	}
}

// Result is the one-line JSON the helper prints on success.
type Result struct {
	Image     string `json:"image"`
	Digest    string `json:"digest"`
	SizeBytes int64  `json:"sizeBytes"`
}

// ParseResult extracts the result line from build logs.
//
// The helper may print progress; only the last line that parses as a Result is
// authoritative, and its absence on a succeeded pod is a failure rather than an
// empty success.
func ParseResult(log string) (*Result, bool) {
	lines := strings.Split(log, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") {
			continue
		}
		var r Result
		if err := json.Unmarshal([]byte(line), &r); err != nil || r.Image == "" {
			continue
		}
		return &r, true
	}
	return nil, false
}

// userPassword is the basic-auth payload of a docker config entry.
func userPassword(user, password string) string {
	return user + ":" + password
}
