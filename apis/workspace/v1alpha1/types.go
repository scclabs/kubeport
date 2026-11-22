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

// TenantSpec declares a cluster-level organizational isolation and delegation
// boundary (company, department, or research group) that owns zero or more
// Workspaces on a single cluster.
type TenantSpec struct {
	// DisplayName is the human readable tenant name shown in the console.
	DisplayName string `json:"displayName"`
	// Admins lists the global login identities (e.g. "alice@acme") delegated
	// tenant-admin privileges to manage Workspaces and Queues inside this
	// Tenant without holding cluster-wide platform-admin credentials.
	// +optional
	Admins []string `json:"admins,omitempty"`
	// AllowedResourcePools restricts which cluster ResourcePools this tenant's
	// Workspaces may reference. Empty means any non-reserved pool is allowed.
	// +optional
	AllowedResourcePools []string `json:"allowedResourcePools,omitempty"`
	// AllowedStoragePools restricts which shared storage classes/volumes this
	// tenant's Workspaces may reference. Empty means any shared pool is allowed.
	// +optional
	AllowedStoragePools []string `json:"allowedStoragePools,omitempty"`
	// Quota sets tenant-wide aggregate ceilings enforced across all Workspaces
	// belonging to this Tenant.
	// +optional
	Quota TenantQuota `json:"quota,omitempty"`
	// Suspend freezes every Workspace owned by this Tenant (pods=0) while
	// preserving storage and each Workspace's own spec.suspend flag.
	// +optional
	Suspend bool `json:"suspend,omitempty"`
	// ExternalLabels carries opaque upstream CRM / billing / org metadata
	// echoed verbatim in API and metering responses.
	// +optional
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// TenantQuota caps aggregate consumption across all Workspaces of a Tenant.
type TenantQuota struct {
	// MaxWorkspaces caps how many Workspaces may belong to this Tenant (0 = unlimited).
	// +optional
	MaxWorkspaces int32 `json:"maxWorkspaces,omitempty"`
	// MaxGPU caps total nominal GPU cards allocated across all Queues in this Tenant (0 = unlimited).
	// +optional
	MaxGPU int32 `json:"maxGPU,omitempty"`
	// MaxGPUHoursPerMonth is the aggregate monthly GPU-hour ceiling (0 = unlimited).
	// +optional
	MaxGPUHoursPerMonth int32 `json:"maxGPUHoursPerMonth,omitempty"`
	// MaxStorageGiB caps total persistent and shared storage across the Tenant (0 = unlimited).
	// +optional
	MaxStorageGiB int32 `json:"maxStorageGiB,omitempty"`
	// MaxConcurrentJobs caps simultaneously running jobs across the Tenant (0 = unlimited).
	// +optional
	MaxConcurrentJobs int32 `json:"maxConcurrentJobs,omitempty"`
}

// TenantStatus reports observed aggregation and readiness for a Tenant.
type TenantStatus struct {
	// Phase is Pending | Active | Suspended | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Cohort is the Kueue Cohort name shared by Queues belonging to this Tenant.
	// +optional
	Cohort string `json:"cohort,omitempty"`
	// WorkspaceCount is the number of Workspaces currently attached to this Tenant.
	// +optional
	WorkspaceCount int32 `json:"workspaceCount,omitempty"`
	// Workspaces lists the sorted names of Workspaces belonging to this Tenant.
	// +optional
	Workspaces []string `json:"workspaces,omitempty"`
	// AllocatedGPU sums spec.nominalQuota across all Queues owned by this Tenant's Workspaces.
	// +optional
	AllocatedGPU int32 `json:"allocatedGPU,omitempty"`
	// Conditions describe RBAC, quota, and cascade-suspend state.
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
// +kubebuilder:resource:scope=Cluster,shortName=tn,categories=kubeport
// +kubebuilder:printcolumn:name="Display",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Workspaces",type=integer,JSONPath=`.status.workspaceCount`
// +kubebuilder:printcolumn:name="Suspended",type=boolean,JSONPath=`.spec.suspend`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Tenant is the cluster-scoped organizational boundary above Workspace: it
// delegates Workspace management to Tenant Admins, caps aggregate quotas,
// groups Kueue Queues into one borrowing Cohort, and enables tenant-wide freeze.
type Tenant struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TenantSpec   `json:"spec,omitempty"`
	Status TenantStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TenantList contains a list of Tenant.
type TenantList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Tenant `json:"items"`
}

// WorkspaceSpec declares one tenant project space.
type WorkspaceSpec struct {
	// DisplayName is the human readable project name shown in the console.
	DisplayName string `json:"displayName"`
	// Tenant names the owning Tenant CRD on this cluster. Empty keeps
	// single-tenant backward compatibility for standalone clusters.
	// +optional
	Tenant string `json:"tenant,omitempty"`
	// Members are the human accounts ("user" or "user@parenttenant") allowed
	// to act inside the workspace.
	// +optional
	Members []WorkspaceMember `json:"members,omitempty"`
	// ResourcePools lists the resource pools this tenant may draw from.
	// +optional
	ResourcePools []string `json:"resourcePools,omitempty"`
	// Quota is the tenant-level hard ceiling enforced on top of every queue.
	// +optional
	Quota WorkspaceQuota `json:"quota,omitempty"`
	// StoragePools declares which shared storage classes the tenant may mount.
	// +optional
	StoragePools []string `json:"storagePools,omitempty"`
	// ImageRegistry selects the tenant Harbor project used for private images.
	// +optional
	ImageRegistry string `json:"imageRegistry,omitempty"`
	// Suspend freezes every workload in the tenant without deleting it.
	// +optional
	Suspend bool `json:"suspend,omitempty"`
}

// WorkspaceMember is one person's membership and role in a workspace.
type WorkspaceMember struct {
	// Name is the global login identity, e.g. "zhangsan@acme".
	Name string `json:"name"`
	// Role is one of owner | admin | member | viewer.
	// +kubebuilder:validation:Enum=owner;admin;member;viewer
	Role string `json:"role"`
	// SSHPublicKeys are injected into authorized_keys of workloads this member creates.
	// +optional
	SSHPublicKeys []string `json:"sshPublicKeys,omitempty"`
}

// WorkspaceQuota caps tenant consumption across every pool.
type WorkspaceQuota struct {
	// MaxGPUHoursPerMonth is the monthly GPU-hour ceiling (0 means unlimited).
	// +optional
	MaxGPUHoursPerMonth int32 `json:"maxGPUHoursPerMonth,omitempty"`
	// MaxStorageGiB caps persistent and shared storage combined.
	// +optional
	MaxStorageGiB int32 `json:"maxStorageGiB,omitempty"`
	// MaxConcurrentJobs caps simultaneously running workloads.
	// +optional
	MaxConcurrentJobs int32 `json:"maxConcurrentJobs,omitempty"`
	// MaxSandboxConcurrency caps simultaneously claimed sandboxes.
	// +optional
	MaxSandboxConcurrency int32 `json:"maxSandboxConcurrency,omitempty"`
}

// WorkspaceStatus reports the observed state of a tenant project.
type WorkspaceStatus struct {
	// Phase is Pending | Running | Suspended | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Namespace is the materialized tenant namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// UsedGPUHoursThisMonth is the current billing-period consumption.
	// +optional
	UsedGPUHoursThisMonth int32 `json:"usedGPUHoursThisMonth,omitempty"`
	// Conditions describe readiness of the namespace, quota and RBAC objects.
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
// +kubebuilder:resource:scope=Cluster,shortName=ws,categories=kubeport
// +kubebuilder:printcolumn:name="Tenant",type=string,JSONPath=`.spec.tenant`
// +kubebuilder:printcolumn:name="Display",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Workspace is a tenant project: the unit of quota, RBAC, storage and billing.
type Workspace struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   WorkspaceSpec   `json:"spec,omitempty"`
	Status WorkspaceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// WorkspaceList contains a list of Workspace.
type WorkspaceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Workspace `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=rp,categories=kubeport
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="GPU",type=integer,JSONPath=`.status.totalGPU`
// +kubebuilder:printcolumn:name="Free",type=integer,JSONPath=`.status.freeGPU`

// ResourcePool is one schedulable pool of GPU nodes with a cost and tenancy profile.
type ResourcePool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ResourcePoolSpec   `json:"spec,omitempty"`
	Status ResourcePoolStatus `json:"status,omitempty"`
}

// ResourcePoolMode controls workload admission on a ResourcePool.
// +kubebuilder:validation:Enum=Dedicated;SharedDevBox
type ResourcePoolMode string

const (
	// ResourcePoolModeDedicated schedules exclusive workloads (DevBox, TrainJob, InferService, RLJob).
	ResourcePoolModeDedicated ResourcePoolMode = "Dedicated"
	// ResourcePoolModeSharedDevBox packs interactive DevBoxes onto shared nodes and forbids training/inference.
	ResourcePoolModeSharedDevBox ResourcePoolMode = "SharedDevBox"
)

// ResourcePoolSpec declares pool membership and cost policy.
type ResourcePoolSpec struct {
	// DisplayName is the console label, e.g. "H800 训练池".
	DisplayName string `json:"displayName"`
	// Mode selects Dedicated (all workloads) or SharedDevBox (interactive DevBox only).
	// +kubebuilder:default=Dedicated
	// +optional
	Mode ResourcePoolMode `json:"mode,omitempty"`
	// NodeSelector selects the nodes in this pool.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Taints are applied to member nodes so only pool workloads land on them.
	// +optional
	Taints []ResourcePoolTaint `json:"taints,omitempty"`
	// BillingMode is the default charge model for workloads in this pool.
	// +kubebuilder:validation:Enum=subscription;elastic;spot;free
	// +kubebuilder:default=subscription
	BillingMode string `json:"billingMode,omitempty"`
	// InstanceTypes lists the instance types offered by this pool.
	// +optional
	InstanceTypes []string `json:"instanceTypes,omitempty"`
	// ReservedForWorkspaces restricts the pool to these tenants (empty = shared).
	// +optional
	ReservedForWorkspaces []string `json:"reservedForWorkspaces,omitempty"`
	// RDMAEnabled marks the pool as having high-speed RDMA fabric for
	// distributed training and RL weight synchronization.
	// +optional
	RDMAEnabled bool `json:"rdmaEnabled,omitempty"`
	// PricePerGPUHour is the list price used by metering (unit is display currency).
	// +optional
	PricePerGPUHour string `json:"pricePerGPUHour,omitempty"`
}

// ResourcePoolTaint mirrors a node taint.
type ResourcePoolTaint struct {
	Key    string `json:"key"`
	Value  string `json:"value,omitempty"`
	Effect string `json:"effect"`
}

// ResourcePoolStatus is the observed capacity of a pool.
type ResourcePoolStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	TotalGPU int32 `json:"totalGPU,omitempty"`
	// +optional
	AllocatedGPU int32 `json:"allocatedGPU,omitempty"`
	// +optional
	FreeGPU int32 `json:"freeGPU,omitempty"`
	// HealthyNodes and TotalNodes report node readiness.
	// +optional
	HealthyNodes int32 `json:"healthyNodes,omitempty"`
	// +optional
	TotalNodes int32 `json:"totalNodes,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true

// ResourcePoolList contains a list of ResourcePool.
type ResourcePoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ResourcePool `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=queue,categories=kubeport
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.spec.resourcePool`
// +kubebuilder:printcolumn:name="State",type=string,JSONPath=`.status.state`
// +kubebuilder:printcolumn:name="Running",type=integer,JSONPath=`.status.runningJobs`
// +kubebuilder:printcolumn:name="Pending",type=integer,JSONPath=`.status.pendingJobs`

// Queue is the tenant-visible scheduling lane, projected onto a Kueue
// ClusterQueue so gang scheduling and fair sharing follow Kueue semantics.
type Queue struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   QueueSpec   `json:"spec,omitempty"`
	Status QueueStatus `json:"status,omitempty"`
}

// QueueSpec declares a queue's owning tenant, pool and nominal quota.
type QueueSpec struct {
	// Workspace is the owning tenant (namespace mirror).
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// ResourcePool is the pool this queue borrows from.
	// +kubebuilder:validation:MinLength=1
	ResourcePool string `json:"resourcePool"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// NominalQuota is the guaranteed GPU-card count for this tenant's queue.
	// +kubebuilder:default=8
	NominalQuota int32 `json:"nominalQuota"`
	// BorrowLimit allows bursting into the pool's free capacity.
	// +optional
	BorrowLimit int32 `json:"borrowLimit,omitempty"`
	// PriorityClass maps to the Kueue WorkloadPriorityClass name.
	// +optional
	PriorityClass string `json:"priorityClass,omitempty"`
	// PreemptionPolicy is one of Never | LowerPriority | LowerOrEqualPriority.
	// +kubebuilder:validation:Enum=Never;LowerPriority;LowerOrEqualPriority
	// +kubebuilder:default=LowerPriority
	PreemptionPolicy string `json:"preemptionPolicy,omitempty"`
}

// QueueStatus reflects the underlying Kueue ClusterQueue state.
type QueueStatus struct {
	// State is Open | Closed | Suspended.
	// +optional
	State string `json:"state,omitempty"`
	// +optional
	RunningJobs int32 `json:"runningJobs,omitempty"`
	// +optional
	PendingJobs int32 `json:"pendingJobs,omitempty"`
	// +optional
	AdmittedGPU int32 `json:"admittedGPU,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true

// QueueList contains a list of Queue.
type QueueList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Queue `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=it,categories=kubeport
// +kubebuilder:printcolumn:name="CPU",type=integer,JSONPath=`.spec.cpu`
// +kubebuilder:printcolumn:name="Memory",type=string,JSONPath=`.spec.memory`
// +kubebuilder:printcolumn:name="GPU",type=integer,JSONPath=`.spec.gpu`
// +kubebuilder:printcolumn:name="GPUType",type=string,JSONPath=`.spec.gpuType`

// InstanceType is the platform-wide instance specification used by devbox,
// train, infer, rl and sandbox alike. Conversion to corev1.ResourceList lives
// in modules/workspace/pkg/instancetype and stays a pure function.
type InstanceType struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InstanceTypeSpec   `json:"spec,omitempty"`
	Status InstanceTypeStatus `json:"status,omitempty"`
}

// InstanceTypeStatus makes a flavor's usability observable.
//
// Flavor validation has to be visible: a broken flavor used to surface as a
// mysterious pod failure inside whichever module consumed it, and the operator
// had no way to tell which of twelve flavors was at fault.
type InstanceTypeStatus struct {
	// Phase is Ready | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last validated generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// InstanceTypeSpec is the resource shape of one selectable flavor.
type InstanceTypeSpec struct {
	// DisplayName is the console label, e.g. "8×H800 + 2TB NVMe".
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// CPU is the requested CPU cores.
	// +kubebuilder:validation:Minimum=1
	CPU int32 `json:"cpu"`
	// Memory is the requested memory, either a plain byte count or a
	// Kubernetes quantity such as "64Gi".
	Memory string `json:"memory"`
	// GPU is the number of GPUs in this flavor.
	// +optional
	GPU *int32 `json:"gpu,omitempty"`
	// GPUType is the accelerator model, e.g. H800 | A100 | L40S.
	// +optional
	GPUType string `json:"gpuType,omitempty"`
	// GPUMemoryGiB is the per-card memory.
	// +optional
	GPUMemoryGiB int32 `json:"gpuMemoryGiB,omitempty"`
	// EphemeralStorage is the local scratch disk size, e.g. "2Ti".
	// +optional
	EphemeralStorage string `json:"ephemeralStorage,omitempty"`
	// SystemDiskGiB is the persistent system disk size for devboxes.
	// +optional
	SystemDiskGiB int32 `json:"systemDiskGiB,omitempty"`
	// CPUSetPinning asks the kubelet for exclusive (static) CPU allocation.
	// +optional
	CPUSetPinning bool `json:"cpuSetPinning,omitempty"`
	// RDMA requests one RDMA device via the rdma/hca extended resource.
	// +optional
	RDMA bool `json:"rdma,omitempty"`
	// NodeSelector pins the flavor to specific nodes.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Toleration carries the pool/bare-metal toleration this flavor requires.
	// +optional
	Toleration *InstanceTypeToleration `json:"toleration,omitempty"`
	// BillingFloorSeconds is the minimum billable duration of a workload.
	// +optional
	BillingFloorSeconds int32 `json:"billingFloorSeconds,omitempty"`
}

// InstanceTypeToleration mirrors a corev1.Toleration for the flavor.
type InstanceTypeToleration struct {
	Key      string `json:"key,omitempty"`
	Operator string `json:"operator,omitempty"`
	Value    string `json:"value,omitempty"`
	Effect   string `json:"effect,omitempty"`
}

// +kubebuilder:object:root=true

// InstanceTypeList contains a list of InstanceType.
type InstanceTypeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []InstanceType `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&Tenant{}, &TenantList{},
		&Workspace{}, &WorkspaceList{},
		&ResourcePool{}, &ResourcePoolList{},
		&Queue{}, &QueueList{},
		&InstanceType{}, &InstanceTypeList{},
		&SSHKey{}, &SSHKeyList{},
	)
}

// SSHKey is a user's public key registered once at the hub and injected into
// every workload the user creates, in any cluster, without re-uploading it.
//
// It lives in the workspace group so it shares the tenant's authorization
// model: the key belongs to a Workspace and its owner names the member
// (a WorkspaceMember.Name, e.g. "alice@acme"). The workspace module merges
// every key whose owner is a member into the tenant's authorized_keys secret,
// which is the same artifact DevBox already mounts.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=sk,categories=kubeport
// +kubebuilder:printcolumn:name="Owner",type=string,JSONPath=`.spec.owner`
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Fingerprint",type=string,JSONPath=`.status.fingerprint`
type SSHKey struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SSHKeySpec   `json:"spec,omitempty"`
	Status SSHKeyStatus `json:"status,omitempty"`
}

// SSHKeySpec is the key material and its owner.
type SSHKeySpec struct {
	// Owner is the WorkspaceMember.Name that owns the key, e.g. "alice@acme".
	Owner string `json:"owner"`
	// Type is the key algorithm. It is derived when omitted and validated
	// against the public key's own prefix, so a mismatch is rejected rather
	// than silently stored.
	// +kubebuilder:validation:Enum=ssh-ed25519;ssh-rsa;ecdsa-sha2-nistp256;ecdsa-sha2-nistp384;ecdsa-sha2-nistp521
	// +optional
	Type string `json:"type,omitempty"`
	// PublicKey is one authorized_keys line, e.g. "ssh-ed25519 AAAA... user@host".
	PublicKey string `json:"publicKey"`
	// Comment is the optional trailing comment, kept for display.
	// +optional
	Comment string `json:"comment,omitempty"`
}

// SSHKeyStatus is the observed fingerprint.
type SSHKeyStatus struct {
	// Fingerprint is the SHA-256 fingerprint in OpenSSH form (SHA256:...).
	// +optional
	Fingerprint string `json:"fingerprint,omitempty"`
	// Conditions report whether the key parsed and whether its declared type
	// matches the key body.
	// +optional
	// +listType=map
	// +listMapKey=type
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last reconciled generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true

// SSHKeyList is the list wire form.
type SSHKeyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SSHKey `json:"items"`
}
