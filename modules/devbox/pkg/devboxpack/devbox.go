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

// Package devboxpack is the devbox module's pure layer: it turns a DevBox spec
// plus its InstanceType and workspace keys into the pod and service that
// realize it. No client, no manager — which makes the pod shape unit-testable
// and keeps the reconciler to sequencing.
package devboxpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// PodName is the deterministic pod name of a devbox.
//
// Determinism matters more than uniqueness here: a suspend/start cycle reuses
// the name, so `kpctl devbox exec` keeps working across a restart.
func PodName(db *devboxv1alpha1.DevBox) string {
	return wellknown.SanitizeName(db.Name)
}

// SSHPort is the in-container sshd port. The gateway forwards to it.
const SSHPort = 2222

const (
	// DockerConfigDir is where the tenant registry push secret (config.json) is
	// mounted when spec.enableContainerBuild is true.
	DockerConfigDir = "/root/.docker"
	// ContainerBuildDir holds ephemeral rootless BuildKit state, layer cache,
	// and unix socket outside the persistent system-disk PVC so in-devbox builds
	// never bloat `devbox commit` snapshots.
	ContainerBuildDir = "/var/lib/kubeport/buildkit"
	// ContainerBuildConfigDir holds read-only rootless buildkitd.toml and
	// nerdctl.toml rendered by the devbox controller.
	ContainerBuildConfigDir = "/etc/kubeport/container-build"
	// ContainerBuildHost is the default rootless buildkitd unix socket URI.
	ContainerBuildHost = "unix://" + ContainerBuildDir + "/buildkitd.sock"
)

const (
	buildkitConfigTOML = `# Managed by kubeport devbox controller (spec.enableContainerBuild=true).
root = "/var/lib/kubeport/buildkit/state"

[worker.oci]
  enabled = true
  rootless = true
  noProcessSandbox = true
`
	nerdctlConfigTOML = `# Managed by kubeport devbox controller (spec.enableContainerBuild=true).
namespace = "kubeport"
snapshotter = "native"
cgroup_manager = "none"
`
)

// ContainerBuildConfigMapName is the ConfigMap holding rootless BuildKit and
// nerdctl configuration when spec.enableContainerBuild is true.
func ContainerBuildConfigMapName(db *devboxv1alpha1.DevBox) string {
	return wellknown.SanitizeName(db.Name) + "-container-build"
}

// ContainerBuildConfigMap builds the read-only ConfigMap containing rootless
// buildkitd.toml and nerdctl.toml for a devbox with container builds enabled.
func ContainerBuildConfigMap(db *devboxv1alpha1.DevBox) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ContainerBuildConfigMapName(db),
			Namespace: wellknown.WorkspaceNamespace(db.Spec.Workspace),
			Labels: map[string]string{
				wellknown.LabelWorkspace:               db.Spec.Workspace,
				"app.kubernetes.io/name":               "devbox",
				wellknown.LabelWorkloadKind + "-claim": db.Name,
			},
		},
		Data: map[string]string{
			"buildkitd.toml": buildkitConfigTOML,
			"nerdctl.toml":   nerdctlConfigTOML,
		},
	}
}

// DefaultShell is the entrypoint that keeps a devbox alive.
var DefaultShell = []string{"/bin/sh", "-c", "sleep infinity"}

// SSHDCommand runs sshd in the foreground after installing the injected keys.
//
// The keys arrive in a secret that is mounted read-only, so the container
// copies them to a writable location first; sshd refuses a group- or
// world-readable authorized_keys file, hence the chmod.
var SSHDCommand = []string{"/bin/sh", "-c", `
mkdir -p /root/.ssh && chmod 700 /root/.ssh
if [ -f /etc/kubeport/ssh/authorized_keys ]; then
  cat /etc/kubeport/ssh/authorized_keys > /root/.ssh/authorized_keys
  chmod 600 /root/.ssh/authorized_keys
fi
mkdir -p /run/sshd
exec /usr/sbin/sshd -D -e -p ` + strconv.Itoa(SSHPort)}

// Pod builds the devbox pod using only InstanceType placement.
func Pod(db *devboxv1alpha1.DevBox, it *workspacev1alpha1.InstanceTypeSpec) *corev1.Pod {
	return PodWithPool(db, nil, it)
}

// PodWithPool builds the devbox pod with ResourcePool placement merged with
// InstanceType scheduling constraints, /dev/shm, persistent user directories,
// optional rootless container build wiring, and a deterministic pod-spec-hash
// annotation.
func PodWithPool(db *devboxv1alpha1.DevBox, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec) *corev1.Pod {
	return PodWithObjectMounts(db, pool, it, nil)
}

// PodWithObjectMounts builds the devbox pod with ResourcePool placement merged
// with InstanceType scheduling constraints, /dev/shm, persistent user
// directories, direct GeeseFS object storage sidecars (for kind=objectMount
// references), and a deterministic pod-spec-hash annotation.
func PodWithObjectMounts(
	db *devboxv1alpha1.DevBox,
	pool *workspacev1alpha1.ResourcePoolSpec,
	it *workspacev1alpha1.InstanceTypeSpec,
	objectMounts map[string]*storagev1alpha1.ObjectMount,
) *corev1.Pod {
	return PodWithVolumes(db, pool, it, objectMounts, nil)
}

// PodWithVolumes builds the devbox pod with validated ObjectMount and
// SharedVolume policies merged onto user volume mounts.
func PodWithVolumes(
	db *devboxv1alpha1.DevBox,
	pool *workspacev1alpha1.ResourcePoolSpec,
	it *workspacev1alpha1.InstanceTypeSpec,
	objectMounts map[string]*storagev1alpha1.ObjectMount,
	sharedVolumes map[string]*storagev1alpha1.SharedVolume,
) *corev1.Pod {
	ns := wellknown.WorkspaceNamespace(db.Spec.Workspace)
	labels := wellknown.WorkloadLabels(db.Spec.Workspace, db.Spec.ResourcePool, db.Spec.InstanceType, wellknown.WorkloadDevBox)
	labels["app.kubernetes.io/name"] = "devbox"
	labels[wellknown.LabelWorkloadKind+"-claim"] = db.Name

	var (
		volumes        []corev1.Volume
		mounts         []corev1.VolumeMount
		initContainers []corev1.Container
	)

	// Persistent system disk + overlay upper layer + user directories so
	// packages, shell config and workspace files survive restarts and resizes.
	volumes = append(volumes, corev1.Volume{
		Name: "system-disk",
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: SystemDiskClaimName(db)},
		},
	})
	mounts = append(mounts,
		corev1.VolumeMount{
			Name:      "system-disk",
			MountPath: "/var/lib/kubeport/upper",
			SubPath:   wellknown.DevBoxUpperDirSubPath,
		},
		corev1.VolumeMount{
			Name:      "system-disk",
			MountPath: "/root",
			SubPath:   "root",
		},
		corev1.VolumeMount{
			Name:      "system-disk",
			MountPath: "/home",
			SubPath:   "home",
		},
		corev1.VolumeMount{
			Name:      "system-disk",
			MountPath: "/workspace",
			SubPath:   "workspace",
		},
	)

	// SSH authorized keys collected by the workspace controller.
	keyVol, keyMount := kubeutil.SSHKeyVolume(wellknown.DevBoxAuthorizedKeysSecret)
	volumes = append(volumes, keyVol)
	mounts = append(mounts, keyMount)

	// Opt-in safe in-devbox container build (rootless BuildKit / nerdctl +
	// tenant registry push credentials). DevBox commit / snapshot does not
	// depend on this: it runs in a separate unprivileged image-helper pod.
	if db.Spec.EnableContainerBuild {
		volumes = append(volumes,
			corev1.Volume{
				Name: "docker-config",
				VolumeSource: corev1.VolumeSource{
					Secret: &corev1.SecretVolumeSource{
						SecretName: wellknown.DevBoxDockerConfigSecret,
						Optional:   kubeutil.PtrTo(true),
						Items: []corev1.KeyToPath{
							{Key: corev1.DockerConfigJsonKey, Path: "config.json"},
						},
					},
				},
			},
			corev1.Volume{
				Name: "container-build-config",
				VolumeSource: corev1.VolumeSource{
					ConfigMap: &corev1.ConfigMapVolumeSource{
						LocalObjectReference: corev1.LocalObjectReference{Name: ContainerBuildConfigMapName(db)},
						Optional:             kubeutil.PtrTo(true),
					},
				},
			},
			corev1.Volume{
				Name: "container-build",
				VolumeSource: corev1.VolumeSource{
					EmptyDir: &corev1.EmptyDirVolumeSource{},
				},
			},
		)
		mounts = append(mounts,
			corev1.VolumeMount{Name: "docker-config", MountPath: DockerConfigDir, ReadOnly: true},
			corev1.VolumeMount{Name: "container-build-config", MountPath: ContainerBuildConfigDir, ReadOnly: true},
			corev1.VolumeMount{Name: "container-build", MountPath: ContainerBuildDir},
		)
	}

	for i := range db.Spec.Volumes {
		name := fmt.Sprintf("user-%d", i)
		vol, mount := userVolume(name, &db.Spec.Volumes[i], db.Spec.Workspace, sharedVolumes)
		if vol == nil {
			continue
		}
		volumes = append(volumes, *vol)
		mounts = append(mounts, mount)
	}

	// Direct object storage mounts (kind=objectMount) are realized as
	// privileged GeeseFS native sidecars sharing a single EmptyDir whose
	// mounts propagate HostToContainer into the unprivileged main container.
	resolvedObjMounts := resolveObjectMountsBestEffort(db, objectMounts)
	if len(resolvedObjMounts) > 0 {
		hostToContainer := corev1.MountPropagationHostToContainer
		volumes = append(volumes, corev1.Volume{
			Name: ObjectMountsVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		})
		mounts = append(mounts, corev1.VolumeMount{
			Name:             ObjectMountsVolumeName,
			MountPath:        ObjectMountsBaseDir,
			MountPropagation: &hostToContainer,
		})
		for i := range resolvedObjMounts {
			sidecar, cacheVol := GeeseFSSidecar(&resolvedObjMounts[i])
			initContainers = append(initContainers, sidecar)
			if cacheVol != nil {
				volumes = append(volumes, *cacheVol)
			}
		}
	}

	var ports []corev1.ContainerPort
	if db.Spec.SSHEnabled {
		ports = append(ports, kubeutil.HTTPPort("ssh", SSHPort))
	}
	for _, p := range db.Spec.ExtraPorts {
		ports = append(ports, kubeutil.HTTPPort(fmt.Sprintf("p%d", p), p))
	}

	nodeSelector, tolerations := kubeutil.PlacementFor(pool, it)
	var resources corev1.ResourceList
	if it != nil {
		resources = kubeutil.ResourceList(it)
	}

	command := db.Spec.Command
	args := db.Spec.Args
	if db.Spec.SSHEnabled && len(command) == 0 {
		command = SSHDCommand
	}
	if len(command) == 0 {
		command = DefaultShell
	}
	command, args = wrapCommandWithObjectMountLinks(command, args, resolvedObjMounts)

	env := kubeutil.CopyMap(db.Spec.Env)
	if kubeutil.GPUs(it) == 0 {
		// Prevent CPU-only boxes (including 0-GPU boxes scheduled onto shared
		// GPU hosts with the nvidia runtime) from seeing host GPU devices.
		env = setDefaultEnv(env, "NVIDIA_VISIBLE_DEVICES", "void")
	}
	if db.Spec.EnableContainerBuild {
		env = setDefaultEnv(env, "KP_CONTAINER_BUILD", "1")
		env = setDefaultEnv(env, "DOCKER_CONFIG", DockerConfigDir)
		env = setDefaultEnv(env, "BUILDKIT_HOST", ContainerBuildHost)
		env = setDefaultEnv(env, "BUILDKITD_CONFIG", ContainerBuildConfigDir+"/buildkitd.toml")
		env = setDefaultEnv(env, "NERDCTL_TOML", ContainerBuildConfigDir+"/nerdctl.toml")
	}

	opts := &kubeutil.PodOptions{
		Name:                  PodName(db),
		Namespace:             ns,
		Labels:                labels,
		Image:                 db.Spec.Image,
		Command:               command,
		Args:                  args,
		Env:                   env,
		Resources:             resources,
		Ports:                 ports,
		Volumes:               volumes,
		Mounts:                mounts,
		InitContainers:        initContainers,
		NodeSelector:          nodeSelector,
		Tolerations:           tolerations,
		EnableShm:             true,
		Owner:                 db,
		RestartPolicy:         corev1.RestartPolicyAlways,
		ShareProcessNamespace: len(resolvedObjMounts) == 0,
	}
	pod := kubeutil.Pod(opts)
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(db.Spec.Workspace)
	if db.Spec.Queue != "" {
		pod.Labels[wellknown.LabelQueue] = db.Spec.Queue
		pod.Labels[wellknown.LabelKueueQueueName] = db.Spec.Queue
	}
	kubeutil.ApplyWorkloadQoSWithDefault(pod, pool, db.Spec.Priority, wellknown.PriorityDevBox, false)
	if db.Spec.EnableContainerBuild {
		// Rootless BuildKit (rootlesskit + newuidmap) requires user-namespace
		// syscalls and setuid helpers without privileged host access or host
		// container runtime sockets.
		pod.Spec.Containers[0].SecurityContext = &corev1.SecurityContext{
			Privileged:               kubeutil.PtrTo(false),
			AllowPrivilegeEscalation: kubeutil.PtrTo(true),
			SeccompProfile: &corev1.SeccompProfile{
				Type: corev1.SeccompProfileTypeUnconfined,
			},
		}
	}
	pod.Annotations = map[string]string{
		wellknown.AnnotationLastActiveAt: time.Now().UTC().Format(time.RFC3339),
		wellknown.AnnotationPodSpecHash:  PodSpecHash(pod),
	}

	if db.Spec.SystemDiskGiB > 0 {
		// Nothing to set on the pod: the quota is enforced by the PVC size.
		pod.Annotations["kubeport.scclabs.dev/system-disk-gib"] = strconv.Itoa(int(db.Spec.SystemDiskGiB))
	}
	return pod
}

func setDefaultEnv(env map[string]string, key, value string) map[string]string {
	if env == nil {
		env = map[string]string{}
	}
	if _, set := env[key]; !set {
		env[key] = value
	}
	return env
}

// PodSpecHash computes a deterministic 16-hex-character digest of the pod's
// pool/flavor labels and scheduling/container specification so cross-pool
// resize, flavor, image, or mount changes trigger a controlled pod replacement.
func PodSpecHash(pod *corev1.Pod) string {
	payload := struct {
		Pool         string         `json:"pool,omitempty"`
		Queue        string         `json:"queue,omitempty"`
		BillingMode  string         `json:"billingMode,omitempty"`
		InstanceType string         `json:"instanceType,omitempty"`
		Spec         corev1.PodSpec `json:"spec"`
	}{
		Pool:         pod.Labels[wellknown.LabelResourcePool],
		Queue:        pod.Labels[wellknown.LabelKueueQueueName],
		BillingMode:  pod.Labels[wellknown.LabelBillingMode],
		InstanceType: pod.Labels[wellknown.LabelInstanceType],
		Spec:         pod.Spec,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// Service builds the ClusterIP service the SSH gateway and port forwards use,
// or returns nil when neither SSH nor ExtraPorts are requested.
func Service(db *devboxv1alpha1.DevBox) *corev1.Service {
	var ports []corev1.ServicePort
	if db.Spec.SSHEnabled {
		ports = append(ports, kubeutil.ServicePort("ssh", SSHPort))
	}
	for _, p := range db.Spec.ExtraPorts {
		ports = append(ports, kubeutil.ServicePort(fmt.Sprintf("p%d", p), p))
	}
	if len(ports) == 0 {
		return nil
	}
	labels := map[string]string{
		wellknown.LabelWorkspace:               db.Spec.Workspace,
		"app.kubernetes.io/name":               "devbox",
		wellknown.LabelWorkloadKind + "-claim": db.Name,
	}
	return kubeutil.ServiceFor(PodName(db), wellknown.WorkspaceNamespace(db.Spec.Workspace), labels, ports, db)
}

// SystemDiskClaimName is the PVC holding the devbox overlay upper layer.
func SystemDiskClaimName(db *devboxv1alpha1.DevBox) string {
	return wellknown.DevBoxSystemDiskClaim(db.Name)
}

// SystemDiskClaim builds the PVC for the overlay upper layer.
func SystemDiskClaim(db *devboxv1alpha1.DevBox) *corev1.PersistentVolumeClaim {
	size := db.Spec.SystemDiskGiB
	if size <= 0 {
		size = 100
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      SystemDiskClaimName(db),
			Namespace: wellknown.WorkspaceNamespace(db.Spec.Workspace),
			Labels: map[string]string{
				wellknown.LabelWorkspace: db.Spec.Workspace,
				"app.kubernetes.io/name": "devbox",
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: kubeutil.MustQuantity(strconv.Itoa(int(size)) + "Gi")},
			},
		},
	}
	if db.Spec.StorageClassName != "" {
		sc := db.Spec.StorageClassName
		pvc.Spec.StorageClassName = &sc
	}
	return pvc
}

// IdleDeadline reports whether the box has been idle past its configured
// window, and the timestamp that should drive that decision.
func IdleDeadline(db *devboxv1alpha1.DevBox, now time.Time) (bool, time.Time) {
	if db.Spec.IdleShutdownMinutes <= 0 {
		return false, time.Time{}
	}
	// A box with neither a creation stamp nor a recorded activity has simply
	// not been observed yet; treating that as "infinitely idle" would suspend
	// every devbox on its first reconcile.
	last := db.CreationTimestamp.Time
	if last.IsZero() {
		last = now
	}
	if db.Status.LastActiveAt != nil {
		last = db.Status.LastActiveAt.Time
	}
	if db.Spec.IdleShutdownMinutes == 0 {
		return false, last
	}
	deadline := last.Add(time.Duration(db.Spec.IdleShutdownMinutes) * time.Minute)
	return now.After(deadline), deadline
}

// RequireSuspended reports whether the box should currently have no pod.
//
// When spec.suspend is set explicitly (:stop/:start), it overrides the initial
// startSuspended flag so a box created suspended can be started cleanly.
func RequireSuspended(db *devboxv1alpha1.DevBox, now time.Time) bool {
	if db.Spec.Suspend != nil {
		if *db.Spec.Suspend {
			return true
		}
	} else if db.Spec.StartSuspended {
		return true
	}
	idle, _ := IdleDeadline(db, now)
	return idle
}

// userVolume converts one PVC-backed DevBoxVolume into a pod volume and mount.
//
// Direct object storage mounts (kind=objectMount) are handled separately by
// GeeseFS native sidecars; cloudDisk is not supported.
func userVolume(name string, v *devboxv1alpha1.DevBoxVolume, workspace string, sharedVolumes map[string]*storagev1alpha1.SharedVolume) (*corev1.Volume, corev1.VolumeMount) {
	mountPath := v.MountPath
	switch v.Kind {
	case "pvc":
		if mountPath == "" {
			mountPath = "/mnt/" + v.Name
		}
		vol := &corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: v.Name, ReadOnly: v.ReadOnly},
			},
		}
		return vol, corev1.VolumeMount{Name: name, MountPath: mountPath, SubPath: v.SubPath, ReadOnly: v.ReadOnly}
	case "sharedVolume":
		var sv *storagev1alpha1.SharedVolume
		if sharedVolumes != nil {
			sv = sharedVolumes[v.Name]
		}
		effMount, effSubPath, effRO := kubeutil.EffectiveSharedVolumeMount(sv, workspace, v.Name, mountPath, v.SubPath, v.ReadOnly)
		claim := "kp-sharedvolume-" + wellknown.SanitizeName(v.Name)
		vol := &corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: effRO},
			},
		}
		return vol, corev1.VolumeMount{Name: name, MountPath: effMount, SubPath: effSubPath, ReadOnly: effRO}
	case "publicData":
		if mountPath == "" {
			mountPath = "/mnt/" + v.Name
		}
		// These are materialized as a PVC by the storage module; the devbox
		// only consumes the resulting claim so the modules stay independent.
		claim := "kp-" + strings.ToLower(v.Kind) + "-" + wellknown.SanitizeName(v.Name)
		vol := &corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: v.ReadOnly},
			},
		}
		return vol, corev1.VolumeMount{Name: name, MountPath: mountPath, SubPath: v.SubPath, ReadOnly: v.ReadOnly}
	default:
		return nil, corev1.VolumeMount{}
	}
}

// SortedEnvKeys is a small helper so tests and callers see a stable order.
func SortedEnvKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
