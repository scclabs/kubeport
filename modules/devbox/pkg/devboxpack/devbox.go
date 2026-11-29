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

// Package devboxpack turns DevBox CRs and resolved platform objects into
// Kubernetes Pods, Services, SSH host-key Secrets, and OverlayFS persistent
// system disk PVCs.
package devboxpack

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"path"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/intstr"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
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
	// DefaultCPU is used when no InstanceType is available.
	DefaultCPU = "2"
	// DefaultMemory is used when no InstanceType is available.
	DefaultMemory = "4Gi"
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

// DefaultSystemDiskStorageClass is the cluster-wide fallback StorageClass for
// DevBox system disks when spec.systemDisk.storageClassName is omitted.
// Overridable via KP_DEVBOX_SYSTEM_DISK_STORAGE_CLASS (SetDefaultSystemDiskStorageClass).
var DefaultSystemDiskStorageClass string

// SetDefaultSystemDiskStorageClass overrides the fallback StorageClass for new
// DevBox system disk PVCs. Empty clears the fallback.
func SetDefaultSystemDiskStorageClass(sc string) {
	DefaultSystemDiskStorageClass = strings.TrimSpace(sc)
}

// ExplicitSystemDiskStorageClass returns the StorageClass explicitly requested on
// db.Spec.SystemDisk, or empty string if omitted.
func ExplicitSystemDiskStorageClass(db *devboxv1alpha1.DevBox) string {
	if db == nil || db.Spec.SystemDisk == nil {
		return ""
	}
	return strings.TrimSpace(db.Spec.SystemDisk.StorageClassName)
}

// EffectiveSystemDiskStorageClass returns the StorageClass used when creating
// db's system disk PVC: explicit spec.systemDisk.storageClassName first, then
// DefaultSystemDiskStorageClass.
func EffectiveSystemDiskStorageClass(db *devboxv1alpha1.DevBox) string {
	if sc := ExplicitSystemDiskStorageClass(db); sc != "" {
		return sc
	}
	return strings.TrimSpace(DefaultSystemDiskStorageClass)
}

// BuildInput bundles the platform objects and defaults resolved by DevBoxReconciler.
type BuildInput struct {
	Workspace      string
	Image          string
	PoolName       string
	Pool           *workspacev1alpha1.ResourcePoolSpec
	InstanceType   string
	Flavor         *workspacev1alpha1.InstanceTypeSpec
	EffectiveQueue string
	Volumes        []ResolvedVolume
	Rebase         bool
}

// ResolvedVolume is one validated user PVC mount for a DevBox Pod.
type ResolvedVolume struct {
	Name      string
	ClaimName string
	MountPath string
	SubPath   string
	ReadOnly  bool
}

// WorkspaceName returns the effective workspace name for db.
func WorkspaceName(db *devboxv1alpha1.DevBox) string {
	if db == nil {
		return ""
	}
	if ws := strings.TrimSpace(db.Spec.Workspace); ws != "" {
		return ws
	}
	if ws := strings.TrimSpace(db.Labels[wellknown.LabelWorkspace]); ws != "" {
		return ws
	}
	return strings.TrimSpace(db.Namespace)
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
	if db.Spec.Access == nil || db.Spec.Access.SSH == nil || db.Spec.Access.SSH.Enabled == nil {
		return true
	}
	return *db.Spec.Access.SSH.Enabled
}

// SSHPublicKeys returns the configured OpenSSH public key lines.
func SSHPublicKeys(db *devboxv1alpha1.DevBox) []string {
	if db.Spec.Access == nil || db.Spec.Access.SSH == nil {
		return nil
	}
	return db.Spec.Access.SSH.PublicKeys
}

// AccessPorts returns the configured named ports exposed through the DevBox Service.
func AccessPorts(db *devboxv1alpha1.DevBox) []devboxv1alpha1.DevBoxPort {
	if db.Spec.Access == nil {
		return nil
	}
	return db.Spec.Access.Ports
}

// SSHPort returns the configured built-in SSH listening port (always DefaultSSHPort).
func SSHPort() int32 {
	return DefaultSSHPort
}

// IdleShutdownMinutes returns the idle timeout in minutes (30 by default; 0 disables).
func IdleShutdownMinutes(db *devboxv1alpha1.DevBox) int32 {
	if db.Spec.Lifecycle == nil || db.Spec.Lifecycle.IdleShutdownMinutes == nil {
		return DefaultIdleShutdownMinutes
	}
	if *db.Spec.Lifecycle.IdleShutdownMinutes <= 0 {
		return 0
	}
	return *db.Spec.Lifecycle.IdleShutdownMinutes
}

// MaxRuntimeHours returns the maximum continuous runtime limit in hours (0 = unlimited).
func MaxRuntimeHours(db *devboxv1alpha1.DevBox) int32 {
	if db.Spec.Lifecycle == nil || db.Spec.Lifecycle.MaxRuntimeHours <= 0 {
		return 0
	}
	return db.Spec.Lifecycle.MaxRuntimeHours
}

// RetentionDaysAfterStop returns the number of days a paused DevBox system disk
// is retained before automatic deletion (0 = disabled).
func RetentionDaysAfterStop(db *devboxv1alpha1.DevBox) int32 {
	if db.Spec.SystemDisk == nil || db.Spec.SystemDisk.RetentionDaysAfterStop <= 0 {
		return 0
	}
	return db.Spec.SystemDisk.RetentionDaysAfterStop
}

// ServiceAppProtocol maps a DevBoxPort protocol to its Kubernetes Service appProtocol.
func ServiceAppProtocol(proto string) *string {
	switch strings.ToUpper(strings.TrimSpace(proto)) {
	case "", "HTTP":
		v := "http"
		return &v
	case "GRPC":
		v := "kubernetes.io/h2c"
		return &v
	default:
		return nil
	}
}

func endpointScheme(proto string) string {
	if strings.EqualFold(strings.TrimSpace(proto), "GRPC") {
		return "grpc"
	}
	return "http"
}

func isDNS1123PortName(name string) bool {
	if len(name) < 1 || len(name) > 15 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		isAlnum := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9')
		if !isAlnum && (c != '-' || i == 0 || i == len(name)-1) {
			return false
		}
	}
	return true
}

// ValidateEnv rejects oversized env maps and reserved KP_* / KUBEPORT_* overrides.
func ValidateEnv(db *devboxv1alpha1.DevBox) error {
	if len(db.Spec.Env) > 128 {
		return fmt.Errorf("spec.env has %d entries, max 128", len(db.Spec.Env))
	}
	keys := make([]string, 0, len(db.Spec.Env))
	for k := range db.Spec.Env {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		if strings.HasPrefix(k, "KP_") || strings.HasPrefix(k, "KUBEPORT_") {
			return fmt.Errorf("spec.env[%q] must not override reserved KP_* or KUBEPORT_* variables", k)
		}
	}
	return nil
}

// ValidateAccess validates spec.access SSH public keys and named exposed ports.
func ValidateAccess(db *devboxv1alpha1.DevBox) error {
	if len(SSHPublicKeys(db)) > 64 {
		return fmt.Errorf("spec.access.ssh.publicKeys has %d entries, max 64", len(SSHPublicKeys(db)))
	}
	ports := AccessPorts(db)
	if len(ports) > 16 {
		return fmt.Errorf("spec.access.ports has %d entries, max 16", len(ports))
	}
	seenNames := make(map[string]struct{}, len(ports))
	seenPorts := make(map[int32]struct{}, len(ports)+1)
	if SSHEnabled(db) {
		seenPorts[DefaultSSHPort] = struct{}{}
	}
	for _, p := range ports {
		if p.Name == "ssh" {
			return fmt.Errorf("spec.access.ports: port name %q is reserved", p.Name)
		}
		if !isDNS1123PortName(p.Name) {
			return fmt.Errorf("spec.access.ports[%q]: name must be a 1-15 char DNS-1123 label", p.Name)
		}
		if _, dup := seenNames[p.Name]; dup {
			return fmt.Errorf("spec.access.ports: duplicate port name %q", p.Name)
		}
		seenNames[p.Name] = struct{}{}
		if p.Port < 1 || p.Port > 65535 {
			return fmt.Errorf("spec.access.ports[%q]: port %d must be between 1 and 65535", p.Name, p.Port)
		}
		if _, dup := seenPorts[p.Port]; dup {
			if SSHEnabled(db) && p.Port == DefaultSSHPort {
				return fmt.Errorf("spec.access.ports[%q]: port %d conflicts with built-in SSH", p.Name, p.Port)
			}
			return fmt.Errorf("spec.access.ports[%q]: duplicate port %d", p.Name, p.Port)
		}
		seenPorts[p.Port] = struct{}{}
		switch strings.ToUpper(strings.TrimSpace(p.Protocol)) {
		case "", "HTTP", "GRPC":
		default:
			return fmt.Errorf("spec.access.ports[%q]: unsupported protocol %q (want HTTP or GRPC)", p.Name, p.Protocol)
		}
	}
	return nil
}

// BuildEndpoints computes structured in-cluster service URLs for an active DevBox.
func BuildEndpoints(db *devboxv1alpha1.DevBox, host string) *devboxv1alpha1.DevBoxEndpoints {
	host = strings.TrimSpace(host)
	if host == "" {
		return nil
	}
	ep := &devboxv1alpha1.DevBoxEndpoints{}
	if SSHEnabled(db) {
		ep.SSH = fmt.Sprintf("ssh://%s:%d", host, SSHPort())
	}
	if ports := AccessPorts(db); len(ports) > 0 {
		ep.Ports = make(map[string]string, len(ports))
		for _, p := range ports {
			ep.Ports[p.Name] = fmt.Sprintf("%s://%s:%d", endpointScheme(p.Protocol), host, p.Port)
		}
	}
	if ep.SSH == "" && len(ep.Ports) == 0 {
		return nil
	}
	return ep
}

// DeriveStartingStep inspects a non-Ready Pod and returns the granular DevBoxStartingStep.
func DeriveStartingStep(pod *corev1.Pod) devboxv1alpha1.DevBoxStartingStep {
	if pod == nil || pod.Spec.NodeName == "" {
		return devboxv1alpha1.StartingStepAllocatingResources
	}
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodScheduled && cond.Status == corev1.ConditionFalse {
			return devboxv1alpha1.StartingStepAllocatingResources
		}
	}
	if len(pod.Status.InitContainerStatuses) == 0 && len(pod.Status.ContainerStatuses) == 0 {
		return devboxv1alpha1.StartingStepMountingStorage
	}
	for _, group := range [][]corev1.ContainerStatus{pod.Status.InitContainerStatuses, pod.Status.ContainerStatuses} {
		for i := range group {
			cs := &group[i]
			if cs.State.Waiting == nil {
				continue
			}
			switch cs.State.Waiting.Reason {
			case "Pulling", "ErrImagePull", "ImagePullBackOff", "InvalidImageName", "RegistryUnavailable":
				return devboxv1alpha1.StartingStepPullingImage
			}
		}
	}
	return devboxv1alpha1.StartingStepStartingContainers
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

// SelectDefaultImage picks the default ClusterImage usable for devbox workloads.
// Images that explicitly list "devbox" in spec.scopes rank ahead of wildcard images.
func SelectDefaultImage(images []imagev1alpha1.ClusterImage) (string, bool) {
	type candidate struct {
		name     string
		image    string
		explicit bool
	}
	var cands []candidate
	for i := range images {
		ci := &images[i]
		img := strings.TrimSpace(ci.Spec.Image)
		if img == "" {
			continue
		}
		explicit := false
		allowed := len(ci.Spec.Scopes) == 0
		for _, s := range ci.Spec.Scopes {
			if strings.EqualFold(strings.TrimSpace(s), wellknown.WorkloadDevBox) {
				allowed = true
				explicit = true
				break
			}
		}
		if allowed {
			cands = append(cands, candidate{name: ci.Name, image: img, explicit: explicit})
		}
	}
	if len(cands) == 0 {
		return "", false
	}
	slices.SortFunc(cands, func(a, b candidate) int {
		if a.explicit != b.explicit {
			if a.explicit {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.name, b.name)
	})
	return cands[0].image, true
}

// SelectDefaultInstanceType chooses the smallest compatible CPU InstanceType (falling
// back to the smallest GPU flavor only when no CPU flavor exists).
func SelectDefaultInstanceType(flavors []workspacev1alpha1.InstanceType, pool *workspacev1alpha1.ResourcePoolSpec) (*workspacev1alpha1.InstanceType, bool) {
	var cands []workspacev1alpha1.InstanceType
	for i := range flavors {
		f := &flavors[i]
		if pool != nil && len(pool.InstanceTypes) > 0 && !slices.Contains(pool.InstanceTypes, f.Name) {
			continue
		}
		cands = append(cands, *f)
	}
	if len(cands) == 0 {
		return nil, false
	}
	slices.SortFunc(cands, func(a, b workspacev1alpha1.InstanceType) int {
		gpuA, gpuB := kubeutil.GPUs(&a.Spec), kubeutil.GPUs(&b.Spec)
		if (gpuA == 0) != (gpuB == 0) {
			if gpuA == 0 {
				return -1
			}
			return 1
		}
		if c := cmp.Compare(gpuA, gpuB); c != 0 {
			return c
		}
		if c := cmp.Compare(a.Spec.CPU, b.Spec.CPU); c != 0 {
			return c
		}
		memA := kubeutil.MustQuantity(a.Spec.Memory)
		memB := kubeutil.MustQuantity(b.Spec.Memory)
		if c := memA.Cmp(memB); c != 0 {
			return c
		}
		return cmp.Compare(a.Name, b.Name)
	})
	picked := cands[0]
	return &picked, true
}

// SelectCompatiblePool chooses an accessible, online ResourcePool matching ws and flavorName.
// When preferredPool is non-empty and still compatible, it is preserved so same-family resizes
// stay on the current pool. Returns (nil, nil) only when the cluster has zero ResourcePools.
func SelectCompatiblePool(ws *workspacev1alpha1.Workspace, pools []workspacev1alpha1.ResourcePool, flavorName, preferredPool string) (*workspacev1alpha1.ResourcePool, error) {
	if len(pools) == 0 {
		return nil, nil
	}
	var cands []workspacev1alpha1.ResourcePool
	for i := range pools {
		p := &pools[i]
		if err := kubeutil.ValidatePoolAccess(ws, p, wellknown.WorkloadDevBox); err != nil {
			continue
		}
		if !kubeutil.IsPoolAcceptingNewWorkloads(p) {
			continue
		}
		if flavorName != "" && len(p.Spec.InstanceTypes) > 0 && !slices.Contains(p.Spec.InstanceTypes, flavorName) {
			continue
		}
		cands = append(cands, *p)
	}
	if len(cands) == 0 {
		wsName := ""
		if ws != nil {
			wsName = ws.Name
		}
		return nil, fmt.Errorf("no accessible resourcePool matches workspace %q and instanceType %q", wsName, flavorName)
	}
	if preferredPool != "" {
		for i := range cands {
			if cands[i].Name == preferredPool {
				picked := cands[i]
				return &picked, nil
			}
		}
	}
	slices.SortFunc(cands, func(a, b workspacev1alpha1.ResourcePool) int {
		provA := kubeutil.EffectivePoolProvisioning(&a.Spec)
		provB := kubeutil.EffectivePoolProvisioning(&b.Spec)
		sharedA := provA == wellknown.ProvisioningSharedDevBox
		sharedB := provB == wellknown.ProvisioningSharedDevBox
		if sharedA != sharedB {
			if sharedA {
				return -1
			}
			return 1
		}
		spotA := provA == wellknown.ProvisioningIaaSSpot
		spotB := provB == wellknown.ProvisioningIaaSSpot
		if spotA != spotB {
			if !spotA {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	picked := cands[0]
	return &picked, nil
}

// SelectorLabels returns the canonical selector labels stamped on a DevBox's Pod and Service.
func SelectorLabels(db *devboxv1alpha1.DevBox) map[string]string {
	return map[string]string{
		wellknown.LabelWorkloadKind: wellknown.WorkloadDevBox,
		labelDevBoxClaim:            db.Name,
		labelAppName:                db.Name,
	}
}

// PodLabels returns the canonical workload, queue, billing, and selector labels for a DevBox.
func PodLabels(db *devboxv1alpha1.DevBox, in *BuildInput) map[string]string {
	var inVal BuildInput
	if in != nil {
		inVal = *in
	}
	wsName := strings.TrimSpace(inVal.Workspace)
	if wsName == "" {
		wsName = WorkspaceName(db)
	}
	poolName := strings.TrimSpace(inVal.PoolName)
	if poolName == "" {
		poolName = strings.TrimSpace(db.Spec.ResourcePool)
	}
	itName := strings.TrimSpace(inVal.InstanceType)
	if itName == "" {
		itName = strings.TrimSpace(db.Spec.InstanceType)
	}
	queueName := strings.TrimSpace(inVal.EffectiveQueue)
	if queueName == "" {
		queueName = strings.TrimSpace(db.Spec.Queue)
	}

	out := make(map[string]string, 10)
	maps.Copy(out, wellknown.WorkloadLabels(wsName, poolName, itName, wellknown.WorkloadDevBox))
	if inVal.Pool != nil {
		if kubeutil.EffectivePoolProvisioning(inVal.Pool) == wellknown.ProvisioningIaaSSpot {
			out[wellknown.LabelBillingMode] = wellknown.BillingSpot
		} else {
			out[wellknown.LabelBillingMode] = wellknown.BillingElastic
		}
	}
	if queueName != "" {
		out[wellknown.LabelQueue] = queueName
		out[wellknown.LabelKueueQueueName] = queueName
	}
	maps.Copy(out, SelectorLabels(db))
	return out
}

// ResolveVolumeMount validates and converts one DevBoxVolume (referencing a
// PersistentVolumeClaim in db.Namespace) into a concrete PVC mount. When pvc is
// non-nil, platform projection annotations (storage.scclabs.dev/*) enforce
// read-only access, tenant subPath prefixes, and default mount paths.
func ResolveVolumeMount(
	idx int,
	v devboxv1alpha1.DevBoxVolume,
	db *devboxv1alpha1.DevBox,
	pvc *corev1.PersistentVolumeClaim,
) (ResolvedVolume, error) {
	if err := kubeutil.RequireName("DevBox", fmt.Sprintf("volumes[%d].claimName", idx), v.ClaimName); err != nil {
		return ResolvedVolume{}, err
	}
	if db != nil && v.ClaimName == SystemDiskClaimName(db) {
		return ResolvedVolume{}, fmt.Errorf("volumes[%d].claimName %q cannot mount DevBox system disk PVC directly", idx, v.ClaimName)
	}
	sub, err := cleanSubPath(v.SubPath)
	if err != nil {
		return ResolvedVolume{}, fmt.Errorf("volumes[%d].subPath: %w", idx, err)
	}

	claim := v.ClaimName
	mp := strings.TrimSpace(v.MountPath)
	ro := v.ReadOnly
	if strings.HasPrefix(claim, "kp-publicdata-") {
		ro = true
	}
	if pvc != nil {
		if strings.EqualFold(strings.TrimSpace(pvc.Annotations[wellknown.AnnotationVolumeReadOnly]), "true") {
			ro = true
		}
		if prefixRaw := strings.TrimLeft(strings.TrimSpace(pvc.Annotations[wellknown.AnnotationVolumeSubPathPrefix]), "/"); prefixRaw != "" {
			prefix, pErr := cleanSubPath(prefixRaw)
			if pErr != nil {
				return ResolvedVolume{}, fmt.Errorf("volumes[%d] platform subPath prefix: %w", idx, pErr)
			}
			if prefix != "" {
				if sub == "" {
					sub = prefix
				} else {
					sub = path.Join(prefix, sub)
				}
			}
		}
		if mp == "" {
			mp = strings.TrimSpace(pvc.Annotations[wellknown.AnnotationVolumeDefaultMountPath])
		}
	}
	if mp == "" {
		mp = "/mnt/" + wellknown.SanitizeName(claim)
	}

	if !strings.HasPrefix(mp, "/") {
		return ResolvedVolume{}, fmt.Errorf("volumes[%d].mountPath %q must be absolute", idx, mp)
	}
	cleanMP := path.Clean(mp)
	if cleanMP == "/" {
		return ResolvedVolume{}, fmt.Errorf("volumes[%d].mountPath cannot be %q", idx, "/")
	}
	for _, prefix := range []string{
		SystemDiskMountPath,
		InitMountPath,
		SSHMountPath,
		initroot.RunDirPrefix,
		"/proc",
		"/sys",
		"/dev",
		"/tmp",
		"/var/tmp",
	} {
		if cleanMP == prefix || strings.HasPrefix(cleanMP, prefix+"/") {
			return ResolvedVolume{}, fmt.Errorf("volumes[%d].mountPath %q conflicts with reserved system path %q", idx, cleanMP, prefix)
		}
	}

	return ResolvedVolume{
		Name:      fmt.Sprintf("vol-%d", idx),
		ClaimName: claim,
		MountPath: cleanMP,
		SubPath:   sub,
		ReadOnly:  ro,
	}, nil
}

// ValidateResolvedVolumes checks for duplicate mount paths across resolved volumes.
func ValidateResolvedVolumes(vols []ResolvedVolume) error {
	seen := make(map[string]struct{}, len(vols))
	for i, v := range vols {
		if _, dup := seen[v.MountPath]; dup {
			return fmt.Errorf("volumes[%d].mountPath %q is mounted more than once", i, v.MountPath)
		}
		seen[v.MountPath] = struct{}{}
	}
	return nil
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
	if db.Spec.SystemDisk != nil && db.Spec.SystemDisk.PersistWorkspace != nil && !*db.Spec.SystemDisk.PersistWorkspace {
		return false
	}
	for _, v := range vols {
		if v.MountPath == WorkspaceMountPath {
			return false
		}
	}
	return true
}

// ComputeResources converts an optional InstanceTypeSpec and DevBox.spec.shmRatio
// into container resource limits/requests, /dev/shm size, and whether GPU is attached.
func ComputeResources(db *devboxv1alpha1.DevBox, flavor *workspacev1alpha1.InstanceTypeSpec) (limits corev1.ResourceList, shmSize *resource.Quantity, isGPU bool, err error) {
	if flavor != nil {
		limits = kubeutil.ResourceList(flavor)
		if _, ok := limits[corev1.ResourceCPU]; !ok {
			limits[corev1.ResourceCPU] = kubeutil.MustQuantity(DefaultCPU)
		}
		if _, ok := limits[corev1.ResourceMemory]; !ok {
			limits[corev1.ResourceMemory] = kubeutil.MustQuantity(DefaultMemory)
		}
		isGPU = kubeutil.GPUs(flavor) > 0
	} else {
		limits = corev1.ResourceList{
			corev1.ResourceCPU:    kubeutil.MustQuantity(DefaultCPU),
			corev1.ResourceMemory: kubeutil.MustQuantity(DefaultMemory),
		}
	}

	memQ := limits[corev1.ResourceMemory]
	ratioStr := strings.TrimSpace(db.Spec.ShmRatio)
	if ratioStr == "" {
		ratioStr = DefaultShmRatio
	}
	ratio, pErr := strconv.ParseFloat(ratioStr, 64)
	if pErr != nil || math.IsNaN(ratio) || math.IsInf(ratio, 0) || ratio < 0 || ratio > 1 {
		return nil, nil, false, fmt.Errorf("shmRatio %q must be between 0 and 1", ratioStr)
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
	return limits, shmSize, isGPU, nil
}

// AuthorizedKeysData deduplicates and validates OpenSSH public key lines from
// spec.access.ssh.publicKeys.
func AuthorizedKeysData(inline []string) ([]byte, error) {
	deduped := make([]string, 0, len(inline))
	seen := make(map[string]struct{}, len(inline))
	for _, line := range inline {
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
func SystemDiskGiB(db *devboxv1alpha1.DevBox, flavor *workspacev1alpha1.InstanceTypeSpec) int32 {
	if db.Spec.SystemDisk != nil && db.Spec.SystemDisk.SizeGiB > 0 {
		return db.Spec.SystemDisk.SizeGiB
	}
	if flavor != nil && flavor.SystemDiskGiB > 0 {
		return flavor.SystemDiskGiB
	}
	return DefaultSystemDiskGiB
}

// SystemDiskPVC returns the RWO PersistentVolumeClaim backing db's OverlayFS root disk.
func SystemDiskPVC(db *devboxv1alpha1.DevBox, in *BuildInput) *corev1.PersistentVolumeClaim {
	var flavor *workspacev1alpha1.InstanceTypeSpec
	if in != nil {
		flavor = in.Flavor
	}
	qty := *resource.NewQuantity(int64(SystemDiskGiB(db, flavor))<<30, resource.BinarySI)
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:            SystemDiskClaimName(db),
			Namespace:       db.Namespace,
			Labels:          PodLabels(db, in),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(db)},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes: []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: qty},
			},
		},
	}
	if sc := EffectiveSystemDiskStorageClass(db); sc != "" {
		pvc.Spec.StorageClassName = kubeutil.PtrTo(sc)
	}
	return pvc
}

// Service returns the ClusterIP Service fronting db's SSH and extra ports.
func Service(db *devboxv1alpha1.DevBox, in *BuildInput) *corev1.Service {
	var ports []corev1.ServicePort
	seen := map[int32]struct{}{}
	if SSHEnabled(db) {
		p := SSHPort()
		seen[p] = struct{}{}
		ports = append(ports, kubeutil.ServicePort("ssh", p))
	}
	for _, p := range AccessPorts(db) {
		if p.Port <= 0 || p.Port > 65535 || p.Name == "" || p.Name == "ssh" {
			continue
		}
		if _, dup := seen[p.Port]; dup {
			continue
		}
		seen[p.Port] = struct{}{}
		sp := kubeutil.ServicePort(p.Name, p.Port)
		sp.AppProtocol = ServiceAppProtocol(p.Protocol)
		ports = append(ports, sp)
	}
	svc := kubeutil.ServiceFor(db.Name, db.Namespace, SelectorLabels(db), ports, db)
	svc.Labels = PodLabels(db, in)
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

func initArgs(db *devboxv1alpha1.DevBox, imageRef string, rebase bool) []string {
	userCmd := StartCommand(db)
	args := make([]string, 0, 10+len(userCmd))
	args = append(args,
		"--root="+SystemDiskMountPath,
		"--image-ref="+imageRef,
	)
	if digest := ParseImageDigest(imageRef); digest != "" {
		args = append(args, "--image-digest="+digest)
	}
	if rebase {
		args = append(args, "--rebase")
	}
	if SSHEnabled(db) {
		args = append(args,
			fmt.Sprintf("--ssh-listen=:%d", SSHPort()),
			"--ssh-host-key="+SSHMountPath+"/"+SSHHostKeyDataKey,
			"--ssh-authorized-keys="+SSHMountPath+"/"+SSHAuthorizedKeysDataKey,
		)
	}
	args = append(args, "--")
	args = append(args, userCmd...)
	return args
}

// Pod builds the DevBox Pod running kp-devbox-init as PID 1 over an OverlayFS root disk.
func Pod(db *devboxv1alpha1.DevBox, in *BuildInput) (*corev1.Pod, error) {
	var inVal BuildInput
	if in != nil {
		inVal = *in
	}
	image := strings.TrimSpace(inVal.Image)
	if image == "" {
		image = strings.TrimSpace(db.Spec.Image)
	}
	if err := kubeutil.RequireName("DevBox", "image", image); err != nil {
		return nil, err
	}
	if err := ValidateResolvedVolumes(inVal.Volumes); err != nil {
		return nil, err
	}
	limits, shmSize, isGPU, err := ComputeResources(db, inVal.Flavor)
	if err != nil {
		return nil, err
	}

	wsName := strings.TrimSpace(inVal.Workspace)
	if wsName == "" {
		wsName = WorkspaceName(db)
	}
	effQueue := strings.TrimSpace(inVal.EffectiveQueue)
	if effQueue == "" {
		effQueue = strings.TrimSpace(db.Spec.Queue)
	}

	envMap := make(map[string]string, len(db.Spec.Env)+4)
	envMap["HOME"] = "/root"
	if !isGPU {
		envMap["NVIDIA_VISIBLE_DEVICES"] = "void"
	}
	maps.Copy(envMap, db.Spec.Env)
	envMap["KP_DEVBOX_BASE_IMAGE"] = image
	if digest := ParseImageDigest(image); digest != "" {
		envMap["KP_DEVBOX_BASE_IMAGE_DIGEST"] = digest
	} else {
		delete(envMap, "KP_DEVBOX_BASE_IMAGE_DIGEST")
	}

	mounts := []corev1.VolumeMount{
		{Name: InitVolumeName, MountPath: InitMountPath},
		{Name: SystemDiskVolumeName, MountPath: SystemDiskMountPath},
	}
	if PersistWorkspace(db, inVal.Volumes) {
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
				EmptyDir: &corev1.EmptyDirVolumeSource{},
			},
		},
		{
			Name: VarTmpVolumeName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{},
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

	for _, rv := range inVal.Volumes {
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
		p := SSHPort()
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
	for _, p := range AccessPorts(db) {
		if p.Port <= 0 || p.Port > 65535 || p.Name == "" || p.Name == "ssh" {
			continue
		}
		if _, dup := seenPorts[p.Port]; dup {
			continue
		}
		seenPorts[p.Port] = struct{}{}
		ports = append(ports, kubeutil.HTTPPort(p.Name, p.Port))
	}

	nodeSelector, tolerations := kubeutil.PlacementForQueue(inVal.Pool, inVal.Flavor, effQueue)
	var pullSecrets []corev1.LocalObjectReference
	if wsName != "" {
		pullSecrets = kubeutil.ImagePullSecrets(wsName)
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
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command:         []string{InitBinaryPath},
		Args:            initArgs(db, image, inVal.Rebase),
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
			Labels:          PodLabels(db, in),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(db)},
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 corev1.RestartPolicyNever,
			AutomountServiceAccountToken:  kubeutil.PtrTo(false),
			EnableServiceLinks:            kubeutil.PtrTo(false),
			ShareProcessNamespace:         kubeutil.PtrTo(false),
			TerminationGracePeriodSeconds: kubeutil.EffectiveTerminationGracePeriod(kubeutil.PtrTo(int64(35)), inVal.Pool),
			SecurityContext: &corev1.PodSecurityContext{
				SeccompProfile: &corev1.SeccompProfile{Type: corev1.SeccompProfileTypeUnconfined},
			},
			InitContainers:   []corev1.Container{initContainer},
			Containers:       []corev1.Container{mainContainer},
			Volumes:          podVols,
			NodeSelector:     nodeSelector,
			Tolerations:      tolerations,
			ImagePullSecrets: pullSecrets,
		},
	}
	kubeutil.EnforceQueueQoS(pod, inVal.Pool, effQueue, strings.TrimSpace(db.Spec.Priority), wellknown.PriorityDevBox, false)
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
	minutes := IdleShutdownMinutes(db)
	if minutes <= 0 {
		return false, last
	}
	deadline = last.Add(time.Duration(minutes) * time.Minute)
	return !now.Before(deadline), deadline
}

// MaxRuntimeDeadline computes whether db's continuous runtime limit has expired.
func MaxRuntimeDeadline(db *devboxv1alpha1.DevBox, now time.Time) (expired bool, deadline time.Time) {
	hours := MaxRuntimeHours(db)
	if hours <= 0 || db.Status.StartedAt == nil || db.Status.StartedAt.IsZero() {
		return false, time.Time{}
	}
	deadline = db.Status.StartedAt.Add(time.Duration(hours) * time.Hour)
	return !now.Before(deadline), deadline
}

// RequireSuspended reports whether the DevBox should currently have no running Pod.
func RequireSuspended(db *devboxv1alpha1.DevBox, now time.Time) bool {
	if IsSuspended(db) {
		return true
	}
	if expired, _ := IdleDeadline(db, now); expired {
		return true
	}
	expired, _ := MaxRuntimeDeadline(db, now)
	return expired
}
