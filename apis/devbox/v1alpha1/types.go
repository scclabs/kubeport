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

// DevBoxSpec declares an interactive AI development machine.
//
// The persistent system disk is mounted as a real Linux OverlayFS root via
// kp-devbox-init (immutable image lower layer + persistent PVC upper/ layer),
// while /workspace is mounted as a separate PVC subPath so code survives image
// rebases and never bloats snapshot layers.
// +kubebuilder:validation:XValidation:rule="((!has(self.systemDisk) || !has(self.systemDisk.storageClassName) || size(self.systemDisk.storageClassName) == 0) && (!has(oldSelf.systemDisk) || !has(oldSelf.systemDisk.storageClassName) || size(oldSelf.systemDisk.storageClassName) == 0)) || (has(self.systemDisk) && has(self.systemDisk.storageClassName) && has(oldSelf.systemDisk) && has(oldSelf.systemDisk.storageClassName) && self.systemDisk.storageClassName == oldSelf.systemDisk.storageClassName)",message="systemDisk.storageClassName is immutable after creation"
// +kubebuilder:validation:XValidation:rule="!has(oldSelf.systemDisk) || !has(oldSelf.systemDisk.sizeGiB) || oldSelf.systemDisk.sizeGiB == 0 || (has(self.systemDisk) && has(self.systemDisk.sizeGiB) && self.systemDisk.sizeGiB >= oldSelf.systemDisk.sizeGiB)",message="systemDisk.sizeGiB may only grow"
type DevBoxSpec struct {
	// Workspace is the owning tenant workspace (defaults to metadata.namespace).
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Image is the container image reference (optional; defaults to the cluster default devbox ClusterImage).
	// +optional
	Image string `json:"image,omitempty"`
	// InstanceType names the compute flavor (optional; defaults to the smallest compatible CPU flavor).
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// ResourcePool names the target resource pool (optional; auto-selected or routed via Queue).
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// Queue binds the DevBox to a Kueue LocalQueue (defaults to workspace "ondemand" queue when present; "spot" is rejected).
	// +optional
	Queue string `json:"queue,omitempty"`
	// Priority overrides the pod PriorityClassName (defaults to kp-devbox).
	// +optional
	Priority string `json:"priority,omitempty"`
	// SystemDisk configures the persistent OverlayFS system disk PVC (<devbox>-system).
	// +optional
	SystemDisk *SystemDiskSpec `json:"systemDisk,omitempty"`
	// ShmRatio is the fraction of Memory given to /dev/shm (defaults to "0.5", floor 64Mi).
	// +kubebuilder:validation:Pattern=`^(0(\.[0-9]+)?|1(\.0+)?)$`
	// +optional
	ShmRatio string `json:"shmRatio,omitempty"`
	// Volumes mounts existing Kubernetes PersistentVolumeClaims in the same namespace.
	// +optional
	Volumes []DevBoxVolume `json:"volumes,omitempty"`
	// Command overrides the image entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args appends to the entrypoint arguments.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env is the environment for the container entrypoint and SSH sessions.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// ExtraPorts exposes additional TCP ports through the devbox Service (Jupyter, TensorBoard...).
	// +optional
	ExtraPorts []int32 `json:"extraPorts,omitempty"`
	// SSHEnabled turns the built-in SSH server on or off (defaults to true on port 22).
	// +optional
	SSHEnabled *bool `json:"sshEnabled,omitempty"`
	// SSHPublicKeys lists OpenSSH public keys authorized to log into this DevBox
	// (hot-reloaded into the instance secret without restarting the pod).
	// +optional
	SSHPublicKeys []string `json:"sshPublicKeys,omitempty"`
	// Suspend controls the runtime state of the box (true = pod deleted, disk retained).
	// +optional
	Suspend *bool `json:"suspend,omitempty"`
	// IdleShutdownMinutes suspends the box after this much inactivity (0 = never).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=30
	// +optional
	IdleShutdownMinutes int32 `json:"idleShutdownMinutes,omitempty"`
}

// SystemDiskSpec configures the persistent OverlayFS system disk PVC (<devbox>-system).
type SystemDiskSpec struct {
	// SizeGiB sets the persistent OverlayFS system disk capacity in GiB
	// (0 inherits InstanceType.spec.systemDiskGiB or defaults to 100GiB). It may only grow.
	// +kubebuilder:validation:Minimum=0
	// +optional
	SizeGiB int32 `json:"sizeGiB,omitempty"`
	// StorageClassName optionally overrides the RWO block StorageClass backing the system disk PVC.
	// Empty uses the operator default (KP_DEVBOX_SYSTEM_DISK_STORAGE_CLASS) or cluster default.
	// Immutable after creation.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`
	// PersistWorkspace mounts subPath "workspace" at /workspace outside OverlayFS upper/
	// (defaults to true unless a user volume targets /workspace).
	// +optional
	PersistWorkspace *bool `json:"persistWorkspace,omitempty"`
}

// DevBoxVolume mounts an existing Kubernetes PersistentVolumeClaim in the same namespace into a DevBox.
type DevBoxVolume struct {
	// ClaimName is the PersistentVolumeClaim name in the same namespace.
	// +kubebuilder:validation:MinLength=1
	ClaimName string `json:"claimName"`
	// MountPath is the absolute path inside the devbox (defaults to PVC default mount path or /mnt/<claimName>).
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SubPath mounts a relative subdirectory inside the PVC.
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// ReadOnly mounts the PVC read-only.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
}

// DevBoxStatus is the observed devbox lifecycle.
type DevBoxStatus struct {
	// Phase is Pending | Starting | Running | Paused | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// ResourcePool is the effective resource pool resolved by the controller.
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// InstanceType is the effective compute flavor resolved by the controller.
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// Queue is the effective Kueue LocalQueue bound to this DevBox.
	// +optional
	Queue string `json:"queue,omitempty"`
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
	// SSHHost / SSHPort are the service coordinates for `kpctl devbox ssh`.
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
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.status.resourcePool`
// +kubebuilder:printcolumn:name="Flavor",type=string,JSONPath=`.status.instanceType`
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.status.activeImage`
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
