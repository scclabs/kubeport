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

// Package devboxpack turns standalone DevBox CRs into Kubernetes Pods, Services,
// SSH host-key Secrets, and OverlayFS persistent system disk PVCs.
package devboxpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/devbox/pkg/initroot"
	"github.com/scclabs/kubeport/modules/devbox/pkg/sshhost"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const (
	// DefaultInitImage is the container image shipping kp-devbox-init.
	DefaultInitImage = "ghcr.io/scclabs/kubeport/kp-devbox-init:latest"

	// DefaultSystemDiskGiB is the default persistent system disk size in GiB.
	DefaultSystemDiskGiB int32 = 100
	// DefaultSSHPort is the default built-in SSH listening port.
	DefaultSSHPort int32 = 22
	// DefaultIdleShutdownMinutes is the default idle timeout.
	DefaultIdleShutdownMinutes int32 = 30
	// DefaultCPU is used when spec.resources.cpu is omitted.
	DefaultCPU = "2"
	// DefaultMemory is used when spec.resources.memory is omitted.
	DefaultMemory = "4Gi"
	// DefaultGPUResourceName is used when spec.resources.gpuResourceName is omitted.
	DefaultGPUResourceName = "nvidia.com/gpu"
	// DefaultShmRatio is the default /dev/shm fraction of container memory.
	DefaultShmRatio = "0.5"

	// InitVolumeName is the emptyDir holding the staged kp-devbox-init binary.
	InitVolumeName = "kp-init"
	// InitMountPath is where InitVolumeName is mounted in both init and main containers.
	InitMountPath = "/kp-init"
	// InitBinaryPath is the staged kp-devbox-init executable path inside the pod.
	InitBinaryPath = InitMountPath + "/kp-devbox-init"
	// InitContainerName is the init container that copies kp-devbox-init into InitVolumeName.
	InitContainerName = "kp-devbox-init-setup"

	// SystemDiskVolumeName is the Pod volume backed by the RWO system disk PVC.
	SystemDiskVolumeName = "system-disk"
	// SystemDiskMountPath is the host mount of the OverlayFS system disk PVC.
	SystemDiskMountPath = initroot.DefaultRootDisk
	// WorkspaceMountPath is the default persistent /workspace mount.
	WorkspaceMountPath = "/workspace"

	// TmpVolumeName is the ephemeral emptyDir mounted at /tmp.
	TmpVolumeName = "tmp"
	// VarTmpVolumeName is the ephemeral emptyDir mounted at /var/tmp.
	VarTmpVolumeName = "var-tmp"
	// ShmVolumeName is the memory-backed emptyDir mounted at /dev/shm.
	ShmVolumeName = "dshm"

	// SSHHostKeySecretSuffix is appended to the sanitized DevBox name for the SSH Secret.
	SSHHostKeySecretSuffix = "-hostkey"
	// SSHVolumeName is the Pod volume mounting the SSH Secret.
	SSHVolumeName = "ssh-hostkey"
	// SSHMountPath is the read-only Secret mount path visible to kp-devbox-init after pivot_root.
	SSHMountPath = initroot.SSHDir
	// SSHHostKeyDataKey is the Secret key holding the OpenSSH private ed25519 host key.
	SSHHostKeyDataKey = "ssh_host_ed25519_key"
	// SSHHostKeyPubDataKey is the Secret key holding the public ed25519 host key.
	SSHHostKeyPubDataKey = "ssh_host_ed25519_key.pub"
	// SSHAuthorizedKeysDataKey is the Secret key holding authorized OpenSSH public keys.
	SSHAuthorizedKeysDataKey = sshhost.SSHAuthorizedKeysFile

	// AnnotationRebase requests a one-shot OverlayFS upper/ reset on next start.
	AnnotationRebase = "devbox.scclabs.dev/rebase"

	labelDevBoxClaim = wellknown.LabelWorkloadKind + "-claim"
	labelAppName     = "app.kubernetes.io/name"
	capabilityAll    = corev1.Capability("ALL")
	minShmBytes      = int64(64 << 20)
)

// InitImage is the container image used for InitContainerName.
// Overridable via KP_DEVBOX_INIT_IMAGE (SetInitImage).
var InitImage = DefaultInitImage

// SetInitImage overrides the kp-devbox-init image reference when non-empty.
func SetInitImage(ref string) {
	if trimmed := strings.TrimSpace(ref); trimmed != "" {
		InitImage = trimmed
	}
}

// ResolvedVolume is one validated user PVC mount for a DevBox Pod.
type ResolvedVolume struct {
	Name      string
	ClaimName string
	MountPath string
	SubPath   string
	ReadOnly  bool
}

// SystemDiskClaimName returns the deterministic PVC name for db's persistent root disk.
func SystemDiskClaimName(db *devboxv1alpha1.DevBox) string {
	return wellknown.DevBoxSystemDiskClaim(db.Name)
}

// SSHHostKeySecretName returns the deterministic Secret name holding db's SSH host key and authorized_keys.
func SSHHostKeySecretName(db *devboxv1alpha1.DevBox) string {
	return wellknown.SanitizeName(db.Name) + SSHHostKeySecretSuffix
}

// IsSuspended reports whether db's spec requests suspension.
func IsSuspended(db *devboxv1alpha1.DevBox) bool {
	return db.Spec.Suspend != nil && *db.Spec.Suspend
}

// SSHEnabled reports whether built-in SSH access should be enabled (true by default).
func SSHEnabled(db *devboxv1alpha1.DevBox) bool {
	return db.Spec.SSH == nil || db.Spec.SSH.Enabled == nil || *db.Spec.SSH.Enabled
}

// SSHPort returns the configured SSH listening port, defaulting to DefaultSSHPort (22).
func SSHPort(db *devboxv1alpha1.DevBox) int32 {
	if db.Spec.SSH != nil && db.Spec.SSH.Port > 0 {
		return db.Spec.SSH.Port
	}
	return DefaultSSHPort
}

// ParseImageDigest extracts the "sha256:..." digest from an immutable image reference,
// returning "" for tag-only references so PodSpecHash remains independent of runtime status.
func ParseImageDigest(image string) string {
	idx := strings.LastIndex(image, "@sha256:")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(image[idx+1:])
}

// SelectorLabels returns the canonical selector labels stamped on a DevBox's Pod and Service.
func SelectorLabels(db *devboxv1alpha1.DevBox) map[string]string {
	return map[string]string{
		wellknown.LabelWorkloadKind: wellknown.WorkloadDevBox,
		labelDevBoxClaim:            db.Name,
		labelAppName:                db.Name,
	}
}

// PodLabels merges user/platform PodLabels and propagated metadata labels with SelectorLabels.
func PodLabels(db *devboxv1alpha1.DevBox) map[string]string {
	out := make(map[string]string, len(db.Spec.PodLabels)+6)
	maps.Copy(out, db.Spec.PodLabels)
	for _, k := range []string{
		wellknown.LabelWorkspace,
		wellknown.LabelResourcePool,
		wellknown.LabelInstanceType,
		wellknown.LabelBillingMode,
		wellknown.LabelQueue,
		wellknown.LabelKueueQueueName,
	} {
		if v := strings.TrimSpace(db.Labels[k]); v != "" {
			if _, exists := out[k]; !exists {
				out[k] = v
			}
		}
	}
	if q := strings.TrimSpace(db.Spec.Scheduling.QueueName); q != "" {
		out[wellknown.LabelKueueQueueName] = q
	}
	maps.Copy(out, SelectorLabels(db))
	return out
}

// ValidateVolumes validates db.Spec.Volumes and resolves defaults and mount conflicts.
func ValidateVolumes(db *devboxv1alpha1.DevBox) ([]ResolvedVolume, error) {
	if db == nil {
		return nil, fmt.Errorf("devbox is nil")
	}
	seenPaths := make(map[string]struct{}, len(db.Spec.Volumes))
	out := make([]ResolvedVolume, 0, len(db.Spec.Volumes))
	reservedPrefixes := []string{
		SystemDiskMountPath,
		InitMountPath,
		SSHMountPath,
		initroot.RunDirPrefix,
		"/proc",
		"/sys",
		"/dev",
		"/tmp",
		"/var/tmp",
	}

	for i, v := range db.Spec.Volumes {
		if err := kubeutil.RequireName("DevBox", "volumes.claimName", v.ClaimName); err != nil {
			return nil, err
		}
		sub, err := cleanSubPath(v.SubPath)
		if err != nil {
			return nil, fmt.Errorf("volumes[%d].subPath: %w", i, err)
		}
		mp := strings.TrimSpace(v.MountPath)
		if mp == "" {
			mp = "/mnt/" + wellknown.SanitizeName(v.ClaimName)
		}
		if !strings.HasPrefix(mp, "/") {
			return nil, fmt.Errorf("volumes[%d].mountPath %q must be absolute", i, mp)
		}
		cleanMP := path.Clean(mp)
		if cleanMP == "/" {
			return nil, fmt.Errorf("volumes[%d].mountPath cannot be %q", i, "/")
		}
		for _, prefix := range reservedPrefixes {
			if cleanMP == prefix || strings.HasPrefix(cleanMP, prefix+"/") {
				return nil, fmt.Errorf("volumes[%d].mountPath %q conflicts with reserved system path %q", i, cleanMP, prefix)
			}
		}
		if _, dup := seenPaths[cleanMP]; dup {
			return nil, fmt.Errorf("volumes[%d].mountPath %q is mounted more than once", i, cleanMP)
		}
		seenPaths[cleanMP] = struct{}{}
		out = append(out, ResolvedVolume{
			Name:      fmt.Sprintf("vol-%d", i),
			ClaimName: v.ClaimName,
			MountPath: cleanMP,
			SubPath:   sub,
			ReadOnly:  v.ReadOnly,
		})
	}
	return out, nil
}

func cleanSubPath(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", nil
	}
	if strings.ContainsRune(trimmed, 0) {
		return "", fmt.Errorf("contains NUL byte")
	}
	normalized := strings.ReplaceAll(trimmed, "\\", "/")
	if strings.HasPrefix(normalized, "/") {
		return "", fmt.Errorf("%q must be relative", raw)
	}
	cleaned := path.Clean(normalized)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
		return "", fmt.Errorf("%q cannot escape root", raw)
	}
	if cleaned == "." {
		return "", nil
	}
	return cleaned, nil
}

// PersistWorkspace reports whether subPath "workspace" from the system disk should
// be mounted at /workspace outside OverlayFS upper/.
func PersistWorkspace(db *devboxv1alpha1.DevBox, vols []ResolvedVolume) bool {
	if db.Spec.RootDisk.PersistWorkspace != nil && !*db.Spec.RootDisk.PersistWorkspace {
		return false
	}
	for _, v := range vols {
		if v.MountPath == WorkspaceMountPath {
			return false
		}
	}
	return true
}

// ComputeResources translates DevBoxResources into container resource limits/requests
// and sizing for /dev/shm and optional /tmp emptyDir limits.
func ComputeResources(res *devboxv1alpha1.DevBoxResources) (limits corev1.ResourceList, shmSize, tmpLimit *resource.Quantity, err error) {
	cpuStr := strings.TrimSpace(res.CPU)
	if cpuStr == "" {
		cpuStr = DefaultCPU
	}
	cpuQ, err := kubeutil.Quantity(cpuStr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resources.cpu: %w", err)
	}
	if cpuQ.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("resources.cpu %q must be positive", cpuStr)
	}

	memStr := strings.TrimSpace(res.Memory)
	if memStr == "" {
		memStr = DefaultMemory
	}
	memQ, err := kubeutil.Quantity(memStr)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("resources.memory: %w", err)
	}
	if memQ.Sign() <= 0 {
		return nil, nil, nil, fmt.Errorf("resources.memory %q must be positive", memStr)
	}

	limits = corev1.ResourceList{
		corev1.ResourceCPU:    cpuQ,
		corev1.ResourceMemory: memQ,
	}

	if ephStr := strings.TrimSpace(res.EphemeralStorage); ephStr != "" {
		ephQ, qErr := kubeutil.Quantity(ephStr)
		if qErr != nil {
			return nil, nil, nil, fmt.Errorf("resources.ephemeralStorage: %w", qErr)
		}
		if ephQ.Sign() <= 0 {
			return nil, nil, nil, fmt.Errorf("resources.ephemeralStorage %q must be positive", ephStr)
		}
		limits[corev1.ResourceEphemeralStorage] = ephQ
	}

	if res.GPU < 0 {
		return nil, nil, nil, fmt.Errorf("resources.gpu must be non-negative")
	}
	if res.GPU > 0 {
		gpuRes := strings.TrimSpace(res.GPUResourceName)
		if gpuRes == "" {
			gpuRes = DefaultGPUResourceName
		}
		limits[corev1.ResourceName(gpuRes)] = *resource.NewQuantity(int64(res.GPU), resource.DecimalSI)
	}

	for k, v := range res.Extra {
		name := strings.TrimSpace(k)
		if name == "" {
			return nil, nil, nil, fmt.Errorf("resources.extra key must not be empty")
		}
		q, qErr := kubeutil.Quantity(strings.TrimSpace(v))
		if qErr != nil {
			return nil, nil, nil, fmt.Errorf("resources.extra[%q]: %w", k, qErr)
		}
		if q.Sign() <= 0 {
			return nil, nil, nil, fmt.Errorf("resources.extra[%q] = %q must be positive", k, v)
		}
		limits[corev1.ResourceName(name)] = q
	}

	ratioStr := strings.TrimSpace(res.ShmRatio)
	if ratioStr == "" {
		ratioStr = DefaultShmRatio
	}
	ratio, pErr := strconv.ParseFloat(ratioStr, 64)
	if pErr != nil || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 || ratio > 1 {
		return nil, nil, nil, fmt.Errorf("resources.shmRatio %q must be between 0 and 1", ratioStr)
	}
	if ratioStr == DefaultShmRatio {
		shmSize = kubeutil.ShmSizeForMemory(memQ)
	} else {
		bytes := int64(math.Round(float64(memQ.Value()) * ratio))
		if bytes < minShmBytes {
			bytes = minShmBytes
		}
		shmSize = resource.NewQuantity(bytes, resource.BinarySI)
	}

	if tmpStr := strings.TrimSpace(res.TmpSizeLimit); tmpStr != "" {
		tmpQ, qErr := kubeutil.Quantity(tmpStr)
		if qErr != nil {
			return nil, nil, nil, fmt.Errorf("resources.tmpSizeLimit: %w", qErr)
		}
		if tmpQ.Sign() <= 0 {
			return nil, nil, nil, fmt.Errorf("resources.tmpSizeLimit %q must be positive", tmpStr)
		}
		tmpLimit = &tmpQ
	}

	return limits, shmSize, tmpLimit, nil
}

// AuthorizedKeysData merges, deduplicates, and validates OpenSSH public key lines
// from an optional workspace/user Secret and inline spec.ssh.authorizedKeys.
func AuthorizedKeysData(secretData []byte, inline []string) ([]byte, error) {
	rawLines := make([]string, 0, len(inline)+4)
	if len(secretData) > 0 {
		rawLines = append(rawLines, strings.Split(string(secretData), "\n")...)
	}
	rawLines = append(rawLines, inline...)

	deduped := make([]string, 0, len(rawLines))
	seen := make(map[string]struct{}, len(rawLines))
	for _, line := range rawLines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if _, dup := seen[trimmed]; dup {
			continue
		}
		seen[trimmed] = struct{}{}
		deduped = append(deduped, trimmed)
	}
	if len(deduped) == 0 {
		return nil, nil
	}
	if _, err := sshhost.AuthorizedKeys(deduped); err != nil {
		return nil, err
	}
	return []byte(strings.Join(deduped, "\n") + "\n"), nil
}

// SystemDiskGiB returns the effective persistent root disk size in GiB.
func SystemDiskGiB(db *devboxv1alpha1.DevBox) int32 {
	if db.Spec.RootDisk.SizeGiB > 0 {
		return db.Spec.RootDisk.SizeGiB
	}
	return DefaultSystemDiskGiB
}

// SystemDiskPVC returns the RWO PersistentVolumeClaim backing db's OverlayFS root disk.
func SystemDiskPVC(db *devboxv1alpha1.DevBox) *corev1.PersistentVolumeClaim {
	qty := *resource.NewQuantity(int64(SystemDiskGiB(db))<<30, resource.BinarySI)
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:            SystemDiskClaimName(db),
			Namespace:       db.Namespace,
			Labels:          PodLabels(db),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(db)},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: qty},
			},
		},
	}
	if sc := strings.TrimSpace(db.Spec.RootDisk.StorageClassName); sc != "" {
		pvc.Spec.StorageClassName = kubeutil.PtrTo(sc)
	}
	return pvc
}

// Service returns the ClusterIP Service fronting db's SSH and extra ports.
func Service(db *devboxv1alpha1.DevBox) *corev1.Service {
	var ports []corev1.ServicePort
	seen := map[int32]struct{}{}
	if SSHEnabled(db) {
		p := SSHPort(db)
		seen[p] = struct{}{}
		ports = append(ports, kubeutil.ServicePort("ssh", p))
	}
	for _, p := range db.Spec.ExtraPorts {
		if p <= 0 || p > 65535 {
			continue
		}
		if _, dup := seen[p]; dup {
			continue
		}
		seen[p] = struct{}{}
		ports = append(ports, kubeutil.ServicePort(fmt.Sprintf("port-%d", p), p))
	}
	svc := kubeutil.ServiceFor(db.Name, db.Namespace, SelectorLabels(db), ports, db)
	svc.Labels = PodLabels(db)
	return svc
}

// StartCommand returns the user process argv supervised by kp-devbox-init.
func StartCommand(db *devboxv1alpha1.DevBox) []string {
	if len(db.Spec.Command) > 0 {
		out := make([]string, 0, len(db.Spec.Command)+len(db.Spec.Args))
		out = append(out, db.Spec.Command...)
		out = append(out, db.Spec.Args...)
		return out
	}
	return slices.Clone(initroot.DefaultCommand)
}

func initArgs(db *devboxv1alpha1.DevBox, rebase bool) []string {
	userCmd := StartCommand(db)
	args := make([]string, 0, 10+len(userCmd))
	args = append(args,
		"--root="+SystemDiskMountPath,
		"--image-ref="+db.Spec.Image,
	)
	if digest := ParseImageDigest(db.Spec.Image); digest != "" {
		args = append(args, "--image-digest="+digest)
	}
	if rebase {
		args = append(args, "--rebase")
	}
	if SSHEnabled(db) {
		args = append(args,
			fmt.Sprintf("--ssh-listen=:%d", SSHPort(db)),
			"--ssh-host-key="+SSHMountPath+"/"+SSHHostKeyDataKey,
			"--ssh-authorized-keys="+SSHMountPath+"/"+SSHAuthorizedKeysDataKey,
		)
		if db.Spec.SSH != nil && strings.TrimSpace(db.Spec.SSH.Shell) != "" {
			args = append(args, "--ssh-shell="+strings.TrimSpace(db.Spec.SSH.Shell))
		}
	}
	args = append(args, "--")
	args = append(args, userCmd...)
	return args
}

// Pod builds the DevBox Pod running kp-devbox-init as PID 1 over an OverlayFS root disk.
func Pod(db *devboxv1alpha1.DevBox, rebase bool) (*corev1.Pod, error) {
	if err := kubeutil.RequireName("DevBox", "image", db.Spec.Image); err != nil {
		return nil, err
	}
	vols, err := ValidateVolumes(db)
	if err != nil {
		return nil, err
	}
	limits, shmSize, tmpLimit, err := ComputeResources(&db.Spec.Resources)
	if err != nil {
		return nil, err
	}

	envMap := make(map[string]string, len(db.Spec.Env)+4)
	envMap["HOME"] = "/root"
	if db.Spec.Resources.GPU == 0 {
		envMap["NVIDIA_VISIBLE_DEVICES"] = "void"
	}
	maps.Copy(envMap, db.Spec.Env)
	envMap["KP_DEVBOX_BASE_IMAGE"] = db.Spec.Image
	if digest := ParseImageDigest(db.Spec.Image); digest != "" {
		envMap["KP_DEVBOX_BASE_IMAGE_DIGEST"] = digest
	} else {
		delete(envMap, "KP_DEVBOX_BASE_IMAGE_DIGEST")
	}

	mounts := []corev1.VolumeMount{
		{Name: InitVolumeName, MountPath: InitMountPath},
		{Name: SystemDiskVolumeName, MountPath: SystemDiskMountPath},
	}
	if PersistWorkspace(db, vols) {
		mounts = append(mounts, corev1.VolumeMount{
			Name:      SystemDiskVolumeName,
			MountPath: WorkspaceMountPath,
			SubPath:   wellknown.DevBoxWorkspaceSubPath,
		})
	}
	mounts = append(mounts,
		corev1.VolumeMount{Name: TmpVolumeName, MountPath: "/tmp"},
		corev1.VolumeMount{Name: VarTmpVolumeName, MountPath: "/var/tmp"},
		corev1.VolumeMount{Name: ShmVolumeName, MountPath: "/dev/shm"},
	)

	podVols := []corev1.Volume{
		{
			Name:         InitVolumeName,
			VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
		},
		{
			Name: SystemDiskVolumeName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: SystemDiskClaimName(db)},
			},
		},
		{
			Name: TmpVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: tmpLimit},
			},
		},
		{
			Name: VarTmpVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{SizeLimit: tmpLimit},
			},
		},
		{
			Name: ShmVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium:    corev1.StorageMediumMemory,
					SizeLimit: shmSize,
				},
			},
		},
	}

	if SSHEnabled(db) {
		mounts = append(mounts, corev1.VolumeMount{
			Name:      SSHVolumeName,
			MountPath: SSHMountPath,
			ReadOnly:  true,
		})
		podVols = append(podVols, corev1.Volume{
			Name: SSHVolumeName,
			VolumeSource: corev1.VolumeSource{
				Secret: &corev1.SecretVolumeSource{
					SecretName:  SSHHostKeySecretName(db),
					DefaultMode: kubeutil.PtrTo(int32(0o400)),
				},
			},
		})
	}

	for _, rv := range vols {
		mounts = append(mounts, corev1.VolumeMount{
			Name:      rv.Name,
			MountPath: rv.MountPath,
			SubPath:   rv.SubPath,
			ReadOnly:  rv.ReadOnly,
		})
		podVols = append(podVols, corev1.Volume{
			Name: rv.Name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: rv.ClaimName,
					ReadOnly:  rv.ReadOnly,
				},
			},
		})
	}

	var ports []corev1.ContainerPort
	seenPorts := map[int32]struct{}{}
	var readiness *corev1.Probe
	if SSHEnabled(db) {
		p := SSHPort(db)
		seenPorts[p] = struct{}{}
		ports = append(ports, kubeutil.HTTPPort("ssh", p))
		readiness = &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(p)},
			},
			InitialDelaySeconds: 1,
			PeriodSeconds:       5,
			FailureThreshold:    6,
		}
	}
	for _, p := range db.Spec.ExtraPorts {
		if p <= 0 || p > 65535 {
			continue
		}
		if _, dup := seenPorts[p]; dup {
			continue
		}
		seenPorts[p] = struct{}{}
		ports = append(ports, kubeutil.HTTPPort(fmt.Sprintf("port-%d", p), p))
	}

	tolerations := make([]corev1.Toleration, 0, len(db.Spec.Scheduling.Tolerations))
	for _, t := range db.Spec.Scheduling.Tolerations {
		tolerations = append(tolerations, corev1.Toleration{
			Key:      t.Key,
			Operator: corev1.TolerationOperator(t.Operator),
			Value:    t.Value,
			Effect:   corev1.TaintEffect(t.Effect),
		})
	}

	var pullSecrets []corev1.LocalObjectReference
	seenPull := map[string]struct{}{}
	for _, s := range db.Spec.Scheduling.ImagePullSecrets {
		name := strings.TrimSpace(s)
		if name == "" {
			continue
		}
		if _, dup := seenPull[name]; dup {
			continue
		}
		seenPull[name] = struct{}{}
		pullSecrets = append(pullSecrets, corev1.LocalObjectReference{Name: name})
	}

	var runtimeClass *string
	if rc := strings.TrimSpace(db.Spec.Scheduling.RuntimeClassName); rc != "" {
		runtimeClass = kubeutil.PtrTo(rc)
	}

	initContainer := corev1.Container{
		Name:            InitContainerName,
		Image:           InitImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Args:            []string{"--install=" + InitBinaryPath},
		SecurityContext: &corev1.SecurityContext{
			RunAsUser:                kubeutil.PtrTo(int64(0)),
			AllowPrivilegeEscalation: kubeutil.PtrTo(false),
			ReadOnlyRootFilesystem:   kubeutil.PtrTo(true),
			Capabilities:             &corev1.Capabilities{Drop: []corev1.Capability{capabilityAll}},
		},
		VolumeMounts: []corev1.VolumeMount{
			{Name: InitVolumeName, MountPath: InitMountPath},
		},
	}

	mainContainer := corev1.Container{
		Name:            "main",
		Image:           db.Spec.Image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{InitBinaryPath},
		Args:            initArgs(db, rebase),
		Env:             kubeutil.EnvVars(envMap),
		Resources: corev1.ResourceRequirements{
			Limits:   limits,
			Requests: limits,
		},
		Ports:          ports,
		ReadinessProbe: readiness,
		VolumeMounts:   mounts,
		SecurityContext: &corev1.SecurityContext{
			RunAsUser:                kubeutil.PtrTo(int64(0)),
			AllowPrivilegeEscalation: kubeutil.PtrTo(false),
			ReadOnlyRootFilesystem:   kubeutil.PtrTo(false),
			Capabilities: &corev1.Capabilities{
				Drop: []corev1.Capability{capabilityAll},
				Add: []corev1.Capability{
					"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID", "KILL", "MKNOD",
					"NET_BIND_SERVICE", "SETGID", "SETUID", "SYS_ADMIN", "SYS_CHROOT",
				},
			},
		},
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:            db.Name,
			Namespace:       db.Namespace,
			Labels:          PodLabels(db),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(db)},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  kubeutil.PtrTo(false),
			EnableServiceLinks:            kubeutil.PtrTo(false),
			ShareProcessNamespace:         kubeutil.PtrTo(false),
			TerminationGracePeriodSeconds: kubeutil.PtrTo(int64(35)),
			SecurityContext: &corev1.PodSecurityContext{
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined},
			},
			InitContainers:    []corev1.Container{initContainer},
			Containers:        []corev1.Container{mainContainer},
			Volumes:           podVols,
			NodeSelector:      kubeutil.CopyMap(db.Spec.Scheduling.NodeSelector),
			Tolerations:       tolerations,
			PriorityClassName: strings.TrimSpace(db.Spec.Scheduling.PriorityClassName),
			RuntimeClassName:  runtimeClass,
			ImagePullSecrets:  pullSecrets,
		},
	}
	return pod, nil
}

// PodSpecHash returns a deterministic digest over pod.Spec after stripping the
// transient --rebase flag so one-shot rebases do not look like spec drift.
func PodSpecHash(pod *corev1.Pod) string {
	if pod == nil {
		return ""
	}
	specCopy := pod.Spec.DeepCopy()
	if len(specCopy.Containers) > 0 {
		filtered := make([]string, 0, len(specCopy.Containers[0].Args))
		for _, a := range specCopy.Containers[0].Args {
			if a == "--rebase" {
				continue
			}
			filtered = append(filtered, a)
		}
		specCopy.Containers[0].Args = filtered
	}
	raw, _ := json.Marshal(specCopy)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

// IdleDeadline computes whether db's idle shutdown timeout has expired.
func IdleDeadline(db *devboxv1alpha1.DevBox, now time.Time) (expired bool, deadline time.Time) {
	last := db.CreationTimestamp.Time
	if last.IsZero() {
		last = now
	}
	if db.Status.LastActiveAt != nil {
		last = db.Status.LastActiveAt.Time
	}
	if db.Spec.IdleShutdownMinutes <= 0 {
		return false, last
	}
	deadline = last.Add(time.Duration(db.Spec.IdleShutdownMinutes) * time.Minute)
	return !now.Before(deadline), deadline
}

// RequireSuspended reports whether the DevBox should currently have no running Pod.
func RequireSuspended(db *devboxv1alpha1.DevBox, now time.Time) bool {
	if IsSuspended(db) {
		return true
	}
	expired, _ := IdleDeadline(db, now)
	return expired
}

// SortedEnvKeys returns map keys in deterministic lexicographical order.
func SortedEnvKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
