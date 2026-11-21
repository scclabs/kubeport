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

// DevBoxSpec declares an interactive development machine.
//
// The persistent system disk is an overlay: an immutable lower layer from the
// image plus a writable upper layer kept in a PVC subPath ("upper"). Resizing
// the instance therefore never loses installed packages or code.
type DevBoxSpec struct {
	// Workspace is the owning tenant; the pod lands in that namespace.
	Workspace string `json:"workspace"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Owner is the human account the box belongs to (drives SSH key and idle policy).
	// +optional
	Owner string `json:"owner,omitempty"`
	// Image is the image reference, typically a ClusterImage entry.
	Image string `json:"image"`
	// ResourcePool is the scheduling pool.
	// +kubebuilder:validation:MinLength=1
	ResourcePool string `json:"resourcePool"`
	// InstanceType is the compute flavor. A zero-GPU flavor creates a free
	// CPU-only box.
	// +kubebuilder:validation:MinLength=1
	InstanceType string `json:"instanceType"`
	// Suspend controls the runtime state of the box. When set, it takes
	// precedence over StartSuspended so :start (suspend=false) can wake a box
	// created with startSuspended=true.
	// +optional
	Suspend *bool `json:"suspend,omitempty"`
	// StartSuspended creates the box without starting it (legacy initial flag;
	// overridden once spec.suspend is set).
	// +optional
	StartSuspended bool `json:"startSuspended,omitempty"`
	// IdleShutdownMinutes suspends the box after this much inactivity (0 = never).
	// +kubebuilder:default=30
	// +optional
	IdleShutdownMinutes int32 `json:"idleShutdownMinutes,omitempty"`
	// SystemDiskGiB is the upper-dir quota. It may only grow.
	// +optional
	SystemDiskGiB int32 `json:"systemDiskGiB,omitempty"`
	// StorageClassName backs the persistent system disk.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`
	// SSHPublicKeys are appended to the workspace's authorized keys.
	// +optional
	SSHPublicKeys []string `json:"sshPublicKeys,omitempty"`
	// Env is the environment for the shell / IDE entrypoint.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// Volumes mounts shared volumes, cloud disks and object stores.
	// +optional
	Volumes []DevBoxVolume `json:"volumes,omitempty"`
	// CPUSet requests exclusive (static) CPU pinning for latency-sensitive work.
	// +optional
	CPUSet bool `json:"cpuSet,omitempty"`
	// SSHEnabled exposes the box through the cluster SSH gateway.
	// +kubebuilder:default=true
	// +optional
	SSHEnabled bool `json:"sshEnabled,omitempty"`
	// ExtraPorts exposes additional TCP ports through the gateway (Jupyter, TensorBoard...).
	// +optional
	ExtraPorts []int32 `json:"extraPorts,omitempty"`
	// Command overrides the image entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args appends to the entrypoint arguments.
	// +optional
	Args []string `json:"args,omitempty"`
}

// DevBoxVolume mounts one storage object into a devbox.
type DevBoxVolume struct {
	// Kind is sharedVolume | cloudDisk | objectMount | publicData | pvc.
	// +kubebuilder:validation:Enum=sharedVolume;cloudDisk;objectMount;publicData;pvc
	Kind string `json:"kind"`
	// Name is the referenced object name.
	Name string `json:"name"`
	// MountPath overrides the object's conventional mount path.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SubPath mounts a sub directory of the volume.
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// ReadOnly mounts the volume read-only.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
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
	// SSHHost / SSHPort are the gateway coordinates for `kpctl devbox ssh`.
	// +optional
	SSHHost string `json:"sshHost,omitempty"`
	// +optional
	SSHPort int32 `json:"sshPort,omitempty"`
	// AccessURLs are exposed HTTP endpoints keyed by purpose (jupyter, tensorboard).
	// +optional
	AccessURLs map[string]string `json:"accessURLs,omitempty"`
	// SystemDiskUsedGiB is the upper-dir usage.
	// +optional
	SystemDiskUsedGiB int32 `json:"systemDiskUsedGiB,omitempty"`
	// LastActiveAt drives idle auto-shutdown.
	// +optional
	LastActiveAt *metav1.Time `json:"lastActiveAt,omitempty"`
	// Conditions describe pod readiness, volume mounting and SSH key injection.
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
// +kubebuilder:printcolumn:name="Instance",type=string,JSONPath=`.spec.instanceType`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="SSH",type=string,JSONPath=`.status.sshHost`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// DevBox is an interactive development machine with a persistent system disk.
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

// AICoderSpec declares the free coding-assistant instance.
type AICoderSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// Image defaults to the platform AICoder image (CPU-only).
	// +optional
	Image string `json:"image,omitempty"`
	// ResourcePool is the pool serving free instances.
	// +kubebuilder:default=free
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// InstanceType defaults to the 2C4G free flavor.
	// +kubebuilder:default="2c4g"
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// IdleShutdownMinutes suspends the instance after inactivity.
	// +kubebuilder:default=15
	// +optional
	IdleShutdownMinutes int32 `json:"idleShutdownMinutes,omitempty"`
	// Repositories is the git workspace mounted into the assistant.
	// +optional
	Repositories []string `json:"repositories,omitempty"`
}

// AICoderStatus is the observed AICoder state.
type AICoderStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// WebURL is the browser IDE / terminal URL embedded in the console drawer.
	// +optional
	WebURL string `json:"webURL,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=aic,categories=kubeport
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.webURL`

// AICoder is the free 2C4G assisted-coding instance.
type AICoder struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   AICoderSpec   `json:"spec,omitempty"`
	Status AICoderStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// AICoderList contains a list of AICoder.
type AICoderList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []AICoder `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&DevBox{}, &DevBoxList{},
		&AICoder{}, &AICoderList{},
	)
}
