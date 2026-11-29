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
	// +kubebuilder:validation:MaxLength=128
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
	// +kubebuilder:validation:MaxItems=32
	// +optional
	Volumes []DevBoxVolume `json:"volumes,omitempty"`
	// Command overrides the image entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args appends to the entrypoint arguments.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env is the environment for the container entrypoint and SSH sessions.
	// KP_* and KUBEPORT_* variable prefixes are reserved.
	// +kubebuilder:validation:MaxProperties=128
	// +kubebuilder:validation:XValidation:rule="self.all(k, !k.startsWith('KP_') && !k.startsWith('KUBEPORT_'))",message="spec.env must not override reserved KP_* or KUBEPORT_* variables"
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// Access configures built-in SSH and named exposed TCP/HTTP/gRPC ports.
	// +optional
	Access *DevBoxAccess `json:"access,omitempty"`
	// Lifecycle configures idle auto-shutdown and maximum continuous runtime limits.
	// +optional
	Lifecycle *DevBoxLifecycle `json:"lifecycle,omitempty"`
	// Suspend controls the runtime state of the box (true = pod deleted, disk retained).
	// +optional
	Suspend *bool `json:"suspend,omitempty"`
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
	// RetentionDaysAfterStop automatically deletes the paused DevBox and its system disk
	// after this many days stopped (0 disables automatic release).
	// +kubebuilder:validation:Minimum=0
	// +optional
	RetentionDaysAfterStop int32 `json:"retentionDaysAfterStop,omitempty"`
}

// DevBoxAccess configures SSH and exposed ports for a DevBox.
type DevBoxAccess struct {
	// SSH configures the built-in SSH server.
	// +optional
	SSH *DevBoxSSHAccess `json:"ssh,omitempty"`
	// Ports exposes additional named ports through the devbox Service.
	// +listType=map
	// +listMapKey=name
	// +kubebuilder:validation:MaxItems=16
	// +kubebuilder:validation:XValidation:rule="self.all(p, p.name != 'ssh')",message="port name ssh is reserved"
	// +kubebuilder:validation:XValidation:rule="self.all(p, self.filter(q, q.port == p.port).size() == 1)",message="port numbers must be unique"
	// +optional
	Ports []DevBoxPort `json:"ports,omitempty"`
}

// DevBoxSSHAccess configures the built-in SSH server.
type DevBoxSSHAccess struct {
	// Enabled turns the built-in SSH server on or off (defaults to true on port 22).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// PublicKeys lists OpenSSH public keys authorized to log into this DevBox
	// (hot-reloaded into the instance secret without restarting the pod).
	// +listType=set
	// +kubebuilder:validation:MaxItems=64
	// +optional
	PublicKeys []string `json:"publicKeys,omitempty"`
}

// DevBoxPort defines one named port exposed through the DevBox Service.
type DevBoxPort struct {
	// Name identifies the exposed port (DNS-1123 label, max 15 chars).
	// +kubebuilder:validation:MinLength=1
	// +kubebuilder:validation:MaxLength=15
	// +kubebuilder:validation:Pattern=`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`
	Name string `json:"name"`
	// Port is the container and Service port number.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
	// Protocol is the application protocol (HTTP or GRPC; defaults to HTTP).
	// +kubebuilder:validation:Enum=HTTP;GRPC
	// +kubebuilder:default=HTTP
	// +optional
	Protocol string `json:"protocol,omitempty"`
}

// DevBoxLifecycle configures idle shutdown and runtime limits.
type DevBoxLifecycle struct {
	// IdleShutdownMinutes suspends the box after this much inactivity (defaults to 30; 0 disables).
	// +kubebuilder:validation:Minimum=0
	// +optional
	IdleShutdownMinutes *int32 `json:"idleShutdownMinutes,omitempty"`
	// MaxRuntimeHours suspends the box after running continuously for this many hours (0 = unlimited).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRuntimeHours int32 `json:"maxRuntimeHours,omitempty"`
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

// DevBoxStartingStep reports granular progress while phase is Starting.
// +kubebuilder:validation:Enum="";AllocatingResources;MountingStorage;PullingImage;StartingContainers
type DevBoxStartingStep string

const (
	StartingStepNone                DevBoxStartingStep = ""
	StartingStepAllocatingResources DevBoxStartingStep = "AllocatingResources"
	StartingStepMountingStorage     DevBoxStartingStep = "MountingStorage"
	StartingStepPullingImage        DevBoxStartingStep = "PullingImage"
	StartingStepStartingContainers  DevBoxStartingStep = "StartingContainers"
)

// DevBoxEndpoints holds the in-cluster service URLs for an active DevBox.
type DevBoxEndpoints struct {
	// SSH is the ssh:// endpoint URL when built-in SSH is enabled.
	// +optional
	SSH string `json:"ssh,omitempty"`
	// Ports maps each exposed spec.access.ports[] name to its http:// or grpc:// URL.
	// +optional
	Ports map[string]string `json:"ports,omitempty"`
}

// DevBoxStatus is the observed devbox lifecycle.
type DevBoxStatus struct {
	// Phase is Pending | Starting | Running | Stopping | Paused | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// StartingStep reports granular progress while Phase is Starting.
	// +optional
	StartingStep DevBoxStartingStep `json:"startingStep,omitempty"`
	// Message summarizes the current lifecycle state or failure reason.
	// +optional
	Message string `json:"message,omitempty"`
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
	// RebaseCount counts completed image rebase operations triggered via annotation.
	// +optional
	RebaseCount int32 `json:"rebaseCount,omitempty"`
	// SSHHost / SSHPort are the service coordinates for `kpctl devbox ssh`.
	// +optional
	SSHHost string `json:"sshHost,omitempty"`
	// +optional
	SSHPort int32 `json:"sshPort,omitempty"`
	// Endpoints holds the ssh:// and named port service URLs for this DevBox.
	// +optional
	Endpoints *DevBoxEndpoints `json:"endpoints,omitempty"`
	// SystemDiskUsedGiB is the provisioned system disk size.
	// +optional
	SystemDiskUsedGiB int32 `json:"systemDiskUsedGiB,omitempty"`
	// StartedAt records when the current active session first became Running.
	// +optional
	StartedAt *metav1.Time `json:"startedAt,omitempty"`
	// StoppedAt records when the DevBox entered Paused (pod removed).
	// +optional
	StoppedAt *metav1.Time `json:"stoppedAt,omitempty"`
	// ScheduledReleaseTime records StoppedAt + systemDisk.retentionDaysAfterStop.
	// +optional
	ScheduledReleaseTime *metav1.Time `json:"scheduledReleaseTime,omitempty"`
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
