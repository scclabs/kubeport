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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// DevBoxSpec declares a standalone interactive development machine.
//
// The persistent system disk is mounted as a real Linux OverlayFS root via
// kp-devbox-init (immutable image lower layer + persistent PVC upper/ layer),
// while /workspace is mounted as a separate PVC subPath so code survives image
// rebases and never bloats snapshot layers.
type DevBoxSpec struct {
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Image is the container image reference.
	// +kubebuilder:validation:MinLength=1
	Image string `json:"image"`
	// Command overrides the image entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args appends to the entrypoint arguments.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env is the environment for the container entrypoint and SSH sessions.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// Resources declares CPU, memory, GPU, and ephemeral/shm sizing.
	// +optional
	Resources DevBoxResources `json:"resources,omitempty"`
	// RootDisk configures the persistent OverlayFS system disk PVC.
	// +optional
	RootDisk RootDiskSpec `json:"rootDisk,omitempty"`
	// Volumes mounts standard Kubernetes PersistentVolumeClaims into the devbox.
	// +optional
	Volumes []DevBoxVolume `json:"volumes,omitempty"`
	// Suspend controls the runtime state of the box (true = pod deleted, disk retained).
	// +optional
	Suspend *bool `json:"suspend,omitempty"`
	// IdleShutdownMinutes suspends the box after this much inactivity (0 = never).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=30
	// +optional
	IdleShutdownMinutes int32 `json:"idleShutdownMinutes,omitempty"`
	// SSH configures built-in SSH server access (enabled by default on port 22).
	// +optional
	SSH *DevBoxSSH `json:"ssh,omitempty"`
	// ExtraPorts exposes additional TCP ports through the devbox Service (Jupyter, TensorBoard...).
	// +optional
	ExtraPorts []int32 `json:"extraPorts,omitempty"`
	// Scheduling configures Kubernetes-native pod placement, priority, queue, and pull secrets.
	// +optional
	Scheduling DevBoxScheduling `json:"scheduling,omitempty"`
	// PodLabels are propagated onto the materialized Pod and Service metadata.
	// +optional
	PodLabels map[string]string `json:"podLabels,omitempty"`
}

// DevBoxResources declares compute and temporary-storage sizing using Kubernetes quantities.
type DevBoxResources struct {
	// CPU is the requested/limited CPU cores (e.g. "4", "500m"; defaults to "2").
	// +optional
	CPU string `json:"cpu,omitempty"`
	// Memory is the requested/limited memory (e.g. "8Gi"; defaults to "4Gi").
	// +optional
	Memory string `json:"memory,omitempty"`
	// GPU is the accelerator count (0 means CPU-only with NVIDIA_VISIBLE_DEVICES=void).
	// +kubebuilder:validation:Minimum=0
	// +optional
	GPU int32 `json:"gpu,omitempty"`
	// GPUResourceName is the extended resource key for GPU (defaults to "nvidia.com/gpu").
	// +optional
	GPUResourceName string `json:"gpuResourceName,omitempty"`
	// EphemeralStorage is the requested/limited local ephemeral storage (e.g. "100Gi").
	// +optional
	EphemeralStorage string `json:"ephemeralStorage,omitempty"`
	// ShmRatio is the fraction of Memory given to /dev/shm (defaults to "0.5", floor 64Mi).
	// +kubebuilder:validation:Pattern=`^(0(\.[0-9]+)?|1(\.0+)?)$`
	// +optional
	ShmRatio string `json:"shmRatio,omitempty"`
	// TmpSizeLimit bounds the emptyDir volumes mounted at /tmp and /var/tmp.
	// +optional
	TmpSizeLimit string `json:"tmpSizeLimit,omitempty"`
	// Extra holds additional extended resource requests/limits (e.g. {"rdma/hca": "1"}).
	// +optional
	Extra map[string]string `json:"extra,omitempty"`
}

// RootDiskSpec configures the persistent OverlayFS system disk PVC.
type RootDiskSpec struct {
	// SizeGiB is the system disk capacity in GiB (defaults to 100). It may only grow.
	// +kubebuilder:validation:Minimum=0
	// +optional
	SizeGiB int32 `json:"sizeGiB,omitempty"`
	// StorageClassName backs the persistent system disk PVC.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`
	// PersistWorkspace mounts subPath "workspace" at /workspace outside upper/
	// (defaults to true unless a user volume targets /workspace).
	// +optional
	PersistWorkspace *bool `json:"persistWorkspace,omitempty"`
	// VolumeSnapshotClassName optionally names the CSI VolumeSnapshotClass for online snapshots.
	// +optional
	VolumeSnapshotClassName string `json:"volumeSnapshotClassName,omitempty"`
}

// DevBoxVolume mounts one standard Kubernetes PersistentVolumeClaim into a devbox.
type DevBoxVolume struct {
	// ClaimName is the PersistentVolumeClaim name in the same namespace.
	// +kubebuilder:validation:MinLength=1
	ClaimName string `json:"claimName"`
	// MountPath is the absolute path inside the devbox (defaults to /mnt/<claimName>).
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SubPath mounts a sub directory of the PVC.
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// ReadOnly mounts the PVC read-only.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
}

// DevBoxSSH configures the built-in SSH server inside the devbox.
type DevBoxSSH struct {
	// Enabled turns SSH access on (defaults to true).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// Port is the SSH listening port (defaults to 22).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port int32 `json:"port,omitempty"`
	// AuthorizedKeysSecretRef names a Secret in the same namespace containing an
	// "authorized_keys" entry. Updates hot-reload without restarting the pod.
	// +optional
	AuthorizedKeysSecretRef string `json:"authorizedKeysSecretRef,omitempty"`
	// AuthorizedKeys are additional inline OpenSSH public keys permitted to log in.
	// +optional
	AuthorizedKeys []string `json:"authorizedKeys,omitempty"`
	// Shell overrides the default login shell for SSH sessions (e.g. /bin/bash).
	// +optional
	Shell string `json:"shell,omitempty"`
}

// DevBoxScheduling holds Kubernetes-native scheduling and pull settings.
type DevBoxScheduling struct {
	// NodeSelector constrains which nodes the pod may schedule on.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Tolerations allow scheduling onto tainted nodes.
	// +optional
	Tolerations []DevBoxToleration `json:"tolerations,omitempty"`
	// PriorityClassName sets pod PriorityClassName.
	// +optional
	PriorityClassName string `json:"priorityClassName,omitempty"`
	// RuntimeClassName selects the container runtime class (e.g. nvidia, kata).
	// +optional
	RuntimeClassName string `json:"runtimeClassName,omitempty"`
	// QueueName sets the standard Kueue queue label (kueue.x-k8s.io/queue-name).
	// +optional
	QueueName string `json:"queueName,omitempty"`
	// ImagePullSecrets lists Secret names used to pull the container image.
	// +optional
	ImagePullSecrets []string `json:"imagePullSecrets,omitempty"`
}

// DevBoxToleration mirrors corev1.Toleration without pulling k8s.io/api into apis/.
type DevBoxToleration struct {
	// +optional
	Key string `json:"key,omitempty"`
	// +kubebuilder:validation:Enum=Equal;Exists
	// +optional
	Operator string `json:"operator,omitempty"`
	// +optional
	Value string `json:"value,omitempty"`
	// +kubebuilder:validation:Enum=NoSchedule;PreferNoSchedule;NoExecute
	// +optional
	Effect string `json:"effect,omitempty"`
}

// DevBoxStatus is the observed devbox lifecycle.
type DevBoxStatus struct {
	// Phase is Pending | Starting | Running | Paused | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// PodName is the running pod.
	// +optional
	PodName string `json:"podName,omitempty"`
	// PodSpecHash is the digest of the currently materialized pod specification.
	// +optional
	PodSpecHash string `json:"podSpecHash,omitempty"`
	// NodeName is the scheduled node.
	// +optional
	NodeName string `json:"nodeName,omitempty"`
	// RootDiskPVC is the generated persistent system disk PVC name.
	// +optional
	RootDiskPVC string `json:"rootDiskPVC,omitempty"`
	// ActiveImage is the container image reference currently in use.
	// +optional
	ActiveImage string `json:"activeImage,omitempty"`
	// ActiveImageDigest is the observed immutable image digest of the running container.
	// +optional
	ActiveImageDigest string `json:"activeImageDigest,omitempty"`
	// SSHHost / SSHPort are the gateway/service coordinates for `kpctl devbox ssh`.
	// +optional
	SSHHost string `json:"sshHost,omitempty"`
	// +optional
	SSHPort int32 `json:"sshPort,omitempty"`
	// SystemDiskUsedGiB is the provisioned system disk size.
	// +optional
	SystemDiskUsedGiB int32 `json:"systemDiskUsedGiB,omitempty"`
	// LastActiveAt drives idle auto-shutdown.
	// +optional
	LastActiveAt *metav1.Time `json:"lastActiveAt,omitempty"`
	// Conditions describe pod readiness, disk binding, volume validation and SSH key setup.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last reconciled generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=db,categories=kubeport
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="SSH",type=string,JSONPath=`.status.sshHost`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// DevBox is an interactive development machine with an OverlayFS persistent system disk.
type DevBox struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DevBoxSpec   `json:"spec,omitempty"`
	Status DevBoxStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// DevBoxList contains a list of DevBox.
type DevBoxList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DevBox `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&DevBox{}, &DevBoxList{},
	)
}
