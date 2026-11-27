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

// WorkspaceSpec declares one isolated workspace: the single physical isolation,
// quota, storage, network, and metering boundary in a cluster.
type WorkspaceSpec struct {
	// DisplayName is the human readable workspace name shown in the console.
	DisplayName string `json:"displayName"`
	// Cohort names the ComputeCohort / Kueue cohort this workspace belongs to
	// (defaults at runtime and API create time to "root-gpu-pool" when present)
	// so peer queues can share elastic GPUs cleanly.
	// +optional
	Cohort string `json:"cohort,omitempty"`
	// ResourcePools is the shared physical pool allowlist evaluated when a workload
	// explicitly specifies spec.resourcePool or targets SharedDevBox pools (empty =
	// all shared pools). Managed "ondemand"/"spot" queues draw directly from Cohort.
	// +optional
	ResourcePools []string `json:"resourcePools,omitempty"`
	// Quota is the workspace-level hard ceiling enforced on top of every queue.
	// +optional
	Quota WorkspaceQuota `json:"quota,omitempty"`
	// StoragePools declares which Kubernetes StorageClassNames the workspace may
	// use across CloudDisk, SharedVolume, and DevBox.spec.storageClassName (empty = all).
	// +optional
	StoragePools []string `json:"storagePools,omitempty"`
	// Suspend freezes every workload in the workspace (pods=0) without deleting
	// persistent storage or metadata.
	// +optional
	Suspend bool `json:"suspend,omitempty"`
	// Network configures workspace-level outbound traffic limits, default
	// cross-workspace isolation, and gateway client-IP / tenancy mode.
	// +optional
	Network *WorkspaceNetworkSpec `json:"network,omitempty"`
	// ManagedQueues automatically materializes and reconciles the workspace's
	// managed "ondemand" and "spot" Queues against its ComputeQuotas and SpotQuota
	// (defaults to true when ComputeCohorts, ComputeQuotas, or SpotQuota are active).
	// +optional
	ManagedQueues *bool `json:"managedQueues,omitempty"`
	// ComputeQuotas declares per-accelerator logical guaranteed GPUs, borrowing
	// limits, and lending limits without binding physical nodes to this workspace.
	// +optional
	ComputeQuotas []WorkspaceComputeQuota `json:"computeQuotas,omitempty"`
	// SpotQuota configures the workspace's opportunistic Spot queue caps and
	// overflow tiers (ondemand idle -> tidal -> iaas-spot).
	// +optional
	SpotQuota *WorkspaceSpotQuota `json:"spotQuota,omitempty"`
}

// WorkspaceComputeQuota declares logical guaranteed and elastic limits for one
// accelerator family inside a ComputeCohort.
type WorkspaceComputeQuota struct {
	// GPUModel is the normalized accelerator family slug (e.g. "h800", "a100", "cpu").
	// +kubebuilder:validation:MinLength=1
	GPUModel string `json:"gpuModel"`
	// RDMA distinguishes RDMA-capable fabric nodes from non-RDMA nodes.
	// +optional
	RDMA bool `json:"rdma,omitempty"`
	// GuaranteedGPUs is the logical nominalQuota protected from eviction (0 = pure elastic).
	// +kubebuilder:validation:Minimum=0
	// +optional
	GuaranteedGPUs int32 `json:"guaranteedGPUs,omitempty"`
	// BorrowLimitGPUs caps additional GPUs borrowed from the shared cohort (nil = unlimited, 0 = forbid borrowing).
	// +kubebuilder:validation:Minimum=0
	// +optional
	BorrowLimitGPUs *int32 `json:"borrowLimitGPUs,omitempty"`
	// LendingLimitGPUs caps how many idle guaranteed GPUs may be lent out (nil = full lending, 0 = zero-wait exclusive).
	// +kubebuilder:validation:Minimum=0
	// +optional
	LendingLimitGPUs *int32 `json:"lendingLimitGPUs,omitempty"`
}

// WorkspaceSpotQuota bounds opportunistic Spot queue consumption for one workspace.
type WorkspaceSpotQuota struct {
	// Enabled controls whether the workspace receives a managed "spot" Queue (defaults to true).
	// +optional
	Enabled *bool `json:"enabled,omitempty"`
	// AllowTidal includes *-tidal ResourceFlavors in the Spot waterfall (defaults to true).
	// +optional
	AllowTidal *bool `json:"allowTidal,omitempty"`
	// AllowIaaSSpot includes *-iaas-spot cloud spot ResourceFlavors at the tail of the waterfall.
	// +optional
	AllowIaaSSpot *bool `json:"allowIaaSSpot,omitempty"`
	// BorrowLimitByFlavor caps simultaneous Spot GPUs per hardware family key (e.g. "h800-rdma": 32).
	// +optional
	BorrowLimitByFlavor map[string]int32 `json:"borrowLimitByFlavor,omitempty"`
}

// WorkspaceNetworkSpec configures workspace-level outbound access control,
// default cross-workspace isolation, and gateway client-IP / tenancy mode.
type WorkspaceNetworkSpec struct {
	// EgressMode controls outbound traffic from workspace pods:
	// AllowAll (default: permits external traffic while enforcing cross-workspace & metadata guards),
	// Allowlist (deny external egress by default; permit only EgressAllowCIDRs / EgressAllowDomains),
	// Blocklist (permit external egress except EgressDenyCIDRs),
	// DenyAll (air-gapped: allow intra-workspace pods and CoreDNS only).
	// +kubebuilder:validation:Enum=AllowAll;Allowlist;Blocklist;DenyAll
	// +kubebuilder:default=AllowAll
	// +optional
	EgressMode string `json:"egressMode,omitempty"`
	// EgressAllowCIDRs lists outbound IP/CIDR allowlist entries (applied when EgressMode is Allowlist).
	// +optional
	EgressAllowCIDRs []string `json:"egressAllowCIDRs,omitempty"`
	// EgressAllowDomains lists outbound DNS/wildcard patterns (enforced via Cilium toFQDNs when EgressMode is Allowlist).
	// +optional
	EgressAllowDomains []string `json:"egressAllowDomains,omitempty"`
	// EgressDenyCIDRs lists outbound IP/CIDR blocklist entries (deny always overrides allow).
	// +optional
	EgressDenyCIDRs []string `json:"egressDenyCIDRs,omitempty"`
	// IsolateCrossWorkspace blocks east-west traffic between distinct Workspaces (defaults to true when nil).
	// +optional
	IsolateCrossWorkspace *bool `json:"isolateCrossWorkspace,omitempty"`
	// IngressAllowCIDRs restricts external client source IPs reaching this workspace's HTTP and SSH gateways.
	// +optional
	IngressAllowCIDRs []string `json:"ingressAllowCIDRs,omitempty"`
	// IngressDenyCIDRs blocks external client source IPs reaching this workspace's HTTP and SSH gateways (deny overrides allow).
	// +optional
	IngressDenyCIDRs []string `json:"ingressDenyCIDRs,omitempty"`
	// GatewayAccessMode controls whether this workspace accepts Shared gateways (default)
	// or exclusively its own Dedicated gateways (Dedicated).
	// +kubebuilder:validation:Enum=Shared;Dedicated
	// +kubebuilder:default=Shared
	// +optional
	GatewayAccessMode string `json:"gatewayAccessMode,omitempty"`
}

// WorkspaceQuota caps tenant consumption across every pool.
type WorkspaceQuota struct {
	// MaxPods caps simultaneously running pods in the workspace namespace (0 means unlimited).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxPods int32 `json:"maxPods,omitempty"`
	// MaxStorageGiB caps persistent and shared storage combined (0 means unlimited).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxStorageGiB int32 `json:"maxStorageGiB,omitempty"`
	// MaxDedicatedGateways caps dedicated HTTP and SSH gateways billed to this workspace (0 means unlimited, -1 disables).
	// +kubebuilder:validation:Minimum=-1
	// +optional
	MaxDedicatedGateways int32 `json:"maxDedicatedGateways,omitempty"`
}

// WorkspaceQueueStatus summarizes one managed Queue materialized for a Workspace.
type WorkspaceQueueStatus struct {
	// Name is the managed Queue name ("ondemand" or "spot").
	Name string `json:"name"`
	// QueueClass distinguishes "OnDemand" from "Spot".
	// +optional
	QueueClass string `json:"queueClass,omitempty"`
	// State is Open | Closed | Suspended as projected by QueueReconciler.
	// +optional
	State string `json:"state,omitempty"`
	// RunningJobs counts currently admitted workloads on this queue.
	// +optional
	RunningJobs int32 `json:"runningJobs,omitempty"`
	// PendingJobs counts waiting workloads on this queue.
	// +optional
	PendingJobs int32 `json:"pendingJobs,omitempty"`
	// AdmittedGPU is the total GPU count reserved by admitted workloads.
	// +optional
	AdmittedGPU int32 `json:"admittedGPU,omitempty"`
}

// WorkspaceStatus reports the observed state of a tenant project.
type WorkspaceStatus struct {
	// Phase is Pending | Running | Suspended | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Namespace is the materialized tenant namespace.
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// EffectiveCohort is the resolved ComputeCohort backing this workspace.
	// +optional
	EffectiveCohort string `json:"effectiveCohort,omitempty"`
	// ManagedQueues reports the state and admission counters of managed queues ("ondemand", "spot").
	// +optional
	ManagedQueues []WorkspaceQueueStatus `json:"managedQueues,omitempty"`
	// AllocatedGPUs tracks currently admitted or running active non-Spot GPUs per
	// hardware family key (e.g. "h800-rdma", "h100").
	// +optional
	AllocatedGPUs map[string]int32 `json:"allocatedGPUs,omitempty"`
	// Conditions describe readiness of the namespace, authorized_keys, quota, network isolation, and managed queues.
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
// +kubebuilder:printcolumn:name="Display",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Cohort",type=string,JSONPath=`.status.effectiveCohort`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// Workspace is the cluster's single tenancy and isolation unit: quota, RBAC,
// storage, network, and metering boundary.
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
	//
	// Legacy physical-pinning option: prefer logical Workspace.spec.computeQuotas
	// inside a ComputeCohort instead of physically pinning nodes to workspaces.
	// +optional
	ReservedForWorkspaces []string `json:"reservedForWorkspaces,omitempty"`
	// RDMAEnabled marks the pool as having high-speed RDMA fabric for
	// distributed training and RL weight synchronization.
	// +optional
	RDMAEnabled bool `json:"rdmaEnabled,omitempty"`
	// AutoAllocate asks the ResourcePoolReconciler to automatically select and
	// claim idle whole nodes matching an InstanceType rather than relying solely
	// on a manual nodeSelector.
	//
	// Legacy physical-pinning option: prefer logical Workspace.spec.computeQuotas
	// for N+1 self-healing without binding physical servers to tenants.
	// +optional
	AutoAllocate *ResourcePoolAutoAllocate `json:"autoAllocate,omitempty"`
	// Availability declares node lifecycle and day-night tidal scheduling windows
	// independently from billingMode and workload preemptibility.
	// +optional
	Availability *ResourcePoolAvailabilitySpec `json:"availability,omitempty"`
	// Cohort names the ComputeCohort that aggregates this pool's live capacity.
	// +optional
	Cohort string `json:"cohort,omitempty"`
	// GPUModel records the normalized accelerator family slug (e.g. "h800", "cpu").
	// +optional
	GPUModel string `json:"gpuModel,omitempty"`
	// Provisioning declares the mutually exclusive physical provisioning tier
	// ("ondemand" | "tidal" | "iaas-spot" | "shared-devbox").
	// +kubebuilder:validation:Enum=ondemand;tidal;iaas-spot;shared-devbox
	// +optional
	Provisioning string `json:"provisioning,omitempty"`
	// HotSpareNodes overrides the N+1 hot-spare node reserve deducted from sellable
	// elastic capacity for this pool.
	// +kubebuilder:validation:Minimum=0
	// +optional
	HotSpareNodes *int32 `json:"hotSpareNodes,omitempty"`
	// AdmissionCheck names a Kueue AdmissionCheck (e.g. ProvisioningRequest)
	// attached to queues consuming this pool's flavor.
	// +optional
	AdmissionCheck string `json:"admissionCheck,omitempty"`
	// IaaSCapGPUs caps cloud autoscaler spot capacity advertised to the Cohort
	// when Provisioning is "iaas-spot".
	// +kubebuilder:validation:Minimum=0
	// +optional
	IaaSCapGPUs int32 `json:"iaasCapGPUs,omitempty"`
}

// ResourcePoolAvailabilityKind classifies the physical node lifecycle SLA of a ResourcePool.
// +kubebuilder:validation:Enum=AlwaysOn;Tidal
type ResourcePoolAvailabilityKind string

const (
	// ResourcePoolAvailabilityAlwaysOn marks a 24x7 resident physical pool.
	ResourcePoolAvailabilityAlwaysOn ResourcePoolAvailabilityKind = "AlwaysOn"
	// ResourcePoolAvailabilityTidal marks a pool whose nodes leave on a recurring schedule or external command.
	ResourcePoolAvailabilityTidal ResourcePoolAvailabilityKind = "Tidal"
)

// ResourcePoolDesiredState allows external cross-cluster orchestrators to override cron windows.
// +kubebuilder:validation:Enum=Auto;Online;Drain;Offline
type ResourcePoolDesiredState string

const (
	ResourcePoolDesiredAuto    ResourcePoolDesiredState = "Auto"
	ResourcePoolDesiredOnline  ResourcePoolDesiredState = "Online"
	ResourcePoolDesiredDrain   ResourcePoolDesiredState = "Drain"
	ResourcePoolDesiredOffline ResourcePoolDesiredState = "Offline"
)

// ResourcePoolAvailabilityState reports the reconciled operational window of a ResourcePool.
// +kubebuilder:validation:Enum=Online;PreDrain;Draining;Drained;Offline
type ResourcePoolAvailabilityState string

const (
	ResourcePoolAvailabilityStateOnline   ResourcePoolAvailabilityState = "Online"
	ResourcePoolAvailabilityStatePreDrain ResourcePoolAvailabilityState = "PreDrain"
	ResourcePoolAvailabilityStateDraining ResourcePoolAvailabilityState = "Draining"
	ResourcePoolAvailabilityStateDrained  ResourcePoolAvailabilityState = "Drained"
	ResourcePoolAvailabilityStateOffline  ResourcePoolAvailabilityState = "Offline"
)

// ResourcePoolAvailabilitySpec declares tidal schedules, pre-drain windows, and admission policy.
type ResourcePoolAvailabilitySpec struct {
	// Kind selects AlwaysOn (default) or Tidal.
	// +kubebuilder:validation:Enum=AlwaysOn;Tidal
	// +kubebuilder:default=AlwaysOn
	// +optional
	Kind ResourcePoolAvailabilityKind `json:"kind,omitempty"`
	// DesiredState selects Auto (cron-driven) or an explicit Online | Drain | Offline override.
	// +kubebuilder:validation:Enum=Auto;Online;Drain;Offline
	// +kubebuilder:default=Auto
	// +optional
	DesiredState ResourcePoolDesiredState `json:"desiredState,omitempty"`
	// Timezone is an IANA timezone name applied to Cron windows (defaults to Asia/Shanghai).
	// +kubebuilder:default=Asia/Shanghai
	// +optional
	Timezone string `json:"timezone,omitempty"`
	// OnlineCron opens the tidal pool window (e.g. "0 21 * * *").
	// +optional
	OnlineCron string `json:"onlineCron,omitempty"`
	// DrainStartCron starts the pre-drain / drain sequence (e.g. "30 7 * * *").
	// +optional
	DrainStartCron string `json:"drainStartCron,omitempty"`
	// OfflineCron marks the target node handoff deadline (e.g. "0 8 * * *").
	// +optional
	OfflineCron string `json:"offlineCron,omitempty"`
	// PreDrainSeconds holds new workloads without evicting running ones after drainStartCron.
	// +kubebuilder:validation:Minimum=0
	// +optional
	PreDrainSeconds *int32 `json:"preDrainSeconds,omitempty"`
	// GracePeriodSeconds sets the default SIGTERM checkpoint window injected into tidal workloads.
	// +kubebuilder:validation:Minimum=0
	// +optional
	GracePeriodSeconds *int32 `json:"gracePeriodSeconds,omitempty"`
	// AllowAutoAllocate overrides whether reserved whole-node autoAllocate may claim nodes from this pool.
	// +optional
	AllowAutoAllocate *bool `json:"allowAutoAllocate,omitempty"`
	// AllowedWorkloads restricts workload kinds admitted on this pool (defaults to train/rl on Tidal pools).
	// +optional
	AllowedWorkloads []string `json:"allowedWorkloads,omitempty"`
}

// ResourcePoolAutoAllocate instructs the controller to automatically select and
// claim idle whole nodes matching InstanceType into this ResourcePool.
type ResourcePoolAutoAllocate struct {
	// InstanceType names the whole-node flavor (spec.isResourceSpec=true) used to
	// match eligible idle nodes.
	// +kubebuilder:validation:MinLength=1
	InstanceType string `json:"instanceType"`
	// NodeCount is the target number of whole nodes to claim.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=256
	NodeCount int32 `json:"nodeCount"`
}

// ResourcePoolTaint mirrors a node taint.
type ResourcePoolTaint struct {
	Key   string `json:"key"`
	Value string `json:"value,omitempty"`
	// +kubebuilder:validation:Enum=NoSchedule;PreferNoSchedule;NoExecute
	Effect string `json:"effect"`
}

// ResourcePoolNodeSlot summarizes remaining schedulable and reclaimable capacity
// on one Ready, uncordoned node so multi-GPU availability avoids fragmentation overcounts.
type ResourcePoolNodeSlot struct {
	// Node is the Kubernetes Node name.
	Node string `json:"node"`
	// TotalCPU is whole allocatable CPU cores reported for this node.
	// +optional
	TotalCPU int32 `json:"totalCPU,omitempty"`
	// FreeCPU is unrequested allocatable CPU cores on this node.
	// +optional
	FreeCPU int32 `json:"freeCPU,omitempty"`
	// ReclaimableSpotCPU is CPU requested by reclaimable Spot/Tidal pods on this node.
	// +optional
	ReclaimableSpotCPU int32 `json:"reclaimableSpotCPU,omitempty"`
	// TotalMemoryGiB is allocatable memory in GiB on this node.
	// +optional
	TotalMemoryGiB int32 `json:"totalMemoryGiB,omitempty"`
	// FreeMemoryGiB is unrequested allocatable memory in GiB on this node.
	// +optional
	FreeMemoryGiB int32 `json:"freeMemoryGiB,omitempty"`
	// ReclaimableSpotMemoryGiB is memory requested by reclaimable Spot/Tidal pods in GiB.
	// +optional
	ReclaimableSpotMemoryGiB int32 `json:"reclaimableSpotMemoryGiB,omitempty"`
	// FreeGPU is unrequested allocatable GPUs on this node.
	// +optional
	FreeGPU int32 `json:"freeGPU,omitempty"`
	// ReclaimableSpotGPU is GPUs requested by reclaimable low-priority Spot/Tidal pods.
	// +optional
	ReclaimableSpotGPU int32 `json:"reclaimableSpotGPU,omitempty"`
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
	// ReclaimableSpotGPU counts GPUs held by reclaimable Spot/Tidal pods on this pool's nodes.
	// +optional
	ReclaimableSpotGPU int32 `json:"reclaimableSpotGPU,omitempty"`
	// HealthyNodes and TotalNodes report node readiness.
	// +optional
	HealthyNodes int32 `json:"healthyNodes,omitempty"`
	// +optional
	TotalNodes int32 `json:"totalNodes,omitempty"`
	// AllocatedNodes lists the node names claimed for this pool via spec.autoAllocate.
	// +optional
	AllocatedNodes []string `json:"allocatedNodes,omitempty"`
	// NodeSlots records per-node remaining and reclaimable capacity for discrete startable slot calculation.
	// +optional
	NodeSlots []ResourcePoolNodeSlot `json:"nodeSlots,omitempty"`
	// AvailabilityState reports Online | PreDrain | Draining | Drained | Offline.
	// +optional
	AvailabilityState ResourcePoolAvailabilityState `json:"availabilityState,omitempty"`
	// SchedulableNodes counts Ready, uncordoned nodes without warming or draining taints.
	// +optional
	SchedulableNodes int32 `json:"schedulableNodes,omitempty"`
	// SchedulableGPU counts allocatable GPUs on currently schedulable nodes.
	// +optional
	SchedulableGPU int32 `json:"schedulableGPU,omitempty"`
	// DrainingWorkloads counts active workload pods or VolumeAttachments blocking handoff.
	// +optional
	DrainingWorkloads int32 `json:"drainingWorkloads,omitempty"`
	// NextTransitionAt reports the next cron-scheduled availability transition timestamp.
	// +optional
	NextTransitionAt *metav1.Time `json:"nextTransitionAt,omitempty"`
	// +listType=map
	// +listMapKey=type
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
// +kubebuilder:resource:shortName=q,categories=kubeport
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

// QueueQuotaMode controls how a Queue projects its ClusterQueue nominalQuota.
// +kubebuilder:validation:Enum=Static;DynamicPool
type QueueQuotaMode string

const (
	// QueueQuotaModeStatic uses spec.nominalQuota verbatim.
	QueueQuotaModeStatic QueueQuotaMode = "Static"
	// QueueQuotaModeDynamicPool tracks the pool's live status.schedulableGPU (clamped by nominalQuota when > 0).
	QueueQuotaModeDynamicPool QueueQuotaMode = "DynamicPool"
)

// QueueSpec declares a queue's owning tenant, pool/flavors, and nominal quota.
type QueueSpec struct {
	// Workspace is the owning tenant (namespace mirror).
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// ResourcePool is the legacy single pool this queue draws from (optional when Flavors is set).
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// NominalQuota is the guaranteed GPU-card count for this tenant's queue.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=8
	// +optional
	NominalQuota int32 `json:"nominalQuota,omitempty"`
	// BorrowLimit allows bursting into the pool's free capacity.
	// +kubebuilder:validation:Minimum=0
	// +optional
	BorrowLimit int32 `json:"borrowLimit,omitempty"`
	// PriorityClass maps to the Kueue WorkloadPriorityClass name.
	// +optional
	PriorityClass string `json:"priorityClass,omitempty"`
	// PreemptionPolicy is one of Never | LowerPriority | LowerOrEqualPriority.
	// +kubebuilder:validation:Enum=Never;LowerPriority;LowerOrEqualPriority
	// +kubebuilder:default=LowerPriority
	// +optional
	PreemptionPolicy string `json:"preemptionPolicy,omitempty"`
	// QuotaMode selects Static (default) or DynamicPool (syncs live schedulableGPU from the pool).
	// +kubebuilder:validation:Enum=Static;DynamicPool
	// +kubebuilder:default=Static
	// +optional
	QuotaMode QueueQuotaMode `json:"quotaMode,omitempty"`
	// FallbackPools lists ordered secondary ResourcePools for multi-flavor overflow scheduling.
	// +optional
	FallbackPools []string `json:"fallbackPools,omitempty"`
	// QueueClass selects the scheduling profile ("OnDemand" | "Spot" | "Tidal" | "Custom").
	// +kubebuilder:validation:Enum=OnDemand;Spot;Tidal;Custom
	// +kubebuilder:default=Custom
	// +optional
	QueueClass string `json:"queueClass,omitempty"`
	// Cohort overrides the Kueue Cohort name this queue joins (defaults to Workspace.spec.cohort).
	// +optional
	Cohort string `json:"cohort,omitempty"`
	// Flavors declares explicit per-ResourceFlavor nominal, borrow, and lending quotas
	// (supports nominalQuota: 0 and multi-flavor waterfalls inside one ClusterQueue).
	// +optional
	Flavors []QueueFlavorQuota `json:"flavors,omitempty"`
	// BorrowMaxPriorityThreshold bounds which peer workloads may be preempted while
	// borrowing cohort quota (e.g. -100 protects full-price workloads while evicting Spot/Tidal).
	// +optional
	BorrowMaxPriorityThreshold *int32 `json:"borrowMaxPriorityThreshold,omitempty"`
	// FlavorFungibility configures Kueue multi-flavor search behavior when borrowing/preempting.
	// +optional
	FlavorFungibility *QueueFlavorFungibility `json:"flavorFungibility,omitempty"`
	// AdmissionChecks names Kueue AdmissionChecks applied to this ClusterQueue.
	// +optional
	AdmissionChecks []string `json:"admissionChecks,omitempty"`
}

// QueueFlavorQuota declares per-flavor quota bounds in a Queue.
type QueueFlavorQuota struct {
	// Name is the Kueue ResourceFlavor name (e.g. "h800-rdma-ondemand").
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// NominalQuota is the guaranteed GPU count for this flavor (0 for pure elastic or Spot).
	// +kubebuilder:validation:Minimum=0
	NominalQuota int32 `json:"nominalQuota,omitempty"`
	// BorrowLimit caps additional GPUs borrowed from the Cohort for this flavor (nil = unlimited).
	// +kubebuilder:validation:Minimum=0
	// +optional
	BorrowLimit *int32 `json:"borrowLimit,omitempty"`
	// LendingLimit caps idle guaranteed GPUs lent out to the Cohort (nil = unlimited, 0 = exclusive).
	// +kubebuilder:validation:Minimum=0
	// +optional
	LendingLimit *int32 `json:"lendingLimit,omitempty"`
}

// QueueFlavorFungibility controls Kueue flavorFungibility search order.
type QueueFlavorFungibility struct {
	// WhenCanBorrow controls whether Kueue stops searching or tries the next flavor when borrowing.
	// +kubebuilder:validation:Enum=MayStopSearch;TryNextFlavor
	// +optional
	WhenCanBorrow string `json:"whenCanBorrow,omitempty"`
	// WhenCanPreempt controls whether Kueue stops searching or tries the next flavor when preempting.
	// +kubebuilder:validation:Enum=MayStopSearch;TryNextFlavor
	// +optional
	WhenCanPreempt string `json:"whenCanPreempt,omitempty"`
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
	// AdmittedByFlavor reports active GPU reservations per Kueue ResourceFlavor name.
	// +optional
	AdmittedByFlavor map[string]int32 `json:"admittedByFlavor,omitempty"`
	// +listType=map
	// +listMapKey=type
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
	// +kubebuilder:validation:Minimum=0
	// +optional
	GPU *int32 `json:"gpu,omitempty"`
	// GPUType is the accelerator model, e.g. H800 | A100 | L40S.
	// +optional
	GPUType string `json:"gpuType,omitempty"`
	// GPUMemoryGiB is the per-card memory.
	// +kubebuilder:validation:Minimum=0
	// +optional
	GPUMemoryGiB int32 `json:"gpuMemoryGiB,omitempty"`
	// EphemeralStorage is the local scratch disk size, e.g. "2Ti".
	// +optional
	EphemeralStorage string `json:"ephemeralStorage,omitempty"`
	// SystemDiskGiB is the persistent system disk size for devboxes.
	// +kubebuilder:validation:Minimum=0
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
	// IsResourceSpec marks the maximum whole-node hardware flavor used by a
	// ResourcePool as its upper-bound resource specification.
	// +optional
	IsResourceSpec bool `json:"isResourceSpec,omitempty"`
}

// InstanceTypeToleration mirrors a corev1.Toleration for the flavor.
type InstanceTypeToleration struct {
	Key string `json:"key,omitempty"`
	// +kubebuilder:validation:Enum=Equal;Exists
	// +optional
	Operator string `json:"operator,omitempty"`
	Value    string `json:"value,omitempty"`
	// +kubebuilder:validation:Enum=NoSchedule;PreferNoSchedule;NoExecute
	// +optional
	Effect string `json:"effect,omitempty"`
}

// +kubebuilder:object:root=true

// InstanceTypeList contains a list of InstanceType.
type InstanceTypeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []InstanceType `json:"items"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=cc,categories=kubeport
// +kubebuilder:printcolumn:name="Display",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Parent",type=string,JSONPath=`.spec.parentCohort`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ComputeCohort aggregates cluster-wide unallocated elastic GPU capacity, N+1
// hot-spare reserves, and dynamic tidal capacity into a single Kueue Cohort.
type ComputeCohort struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ComputeCohortSpec   `json:"spec,omitempty"`
	Status ComputeCohortStatus `json:"status,omitempty"`
}

// ComputeCohortSpec declares cohort topology, hot-spare defaults, and IaaS spot caps.
type ComputeCohortSpec struct {
	// DisplayName is the console label for this shared compute pool.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// ParentCohort optionally links this cohort under a parent ComputeCohort tree.
	// +optional
	ParentCohort string `json:"parentCohort,omitempty"`
	// HotSpareDefaults sets N+1 physical node reserve counts per on-demand flavor.
	// +optional
	HotSpareDefaults *ComputeCohortHotSpareSpec `json:"hotSpareDefaults,omitempty"`
	// IaaSSpotCapGPUs sets default cloud spot autoscaler GPU caps by flavor name when no ResourcePool overrides it.
	// +optional
	IaaSSpotCapGPUs map[string]int32 `json:"iaasSpotCapGPUs,omitempty"`
}

// ComputeCohortHotSpareSpec configures N+1 physical redundancy reserves.
type ComputeCohortHotSpareSpec struct {
	// DefaultNodes is the default number of whole nodes held back per on-demand GPU family (0 disables).
	// +kubebuilder:validation:Minimum=0
	// +optional
	DefaultNodes int32 `json:"defaultNodes,omitempty"`
	// PerFlavorNodes overrides DefaultNodes for specific ResourceFlavor names.
	// +optional
	PerFlavorNodes map[string]int32 `json:"perFlavorNodes,omitempty"`
}

// ComputeCohortStatus publishes reconciled capacity, hot-spare buffers, and invariant health.
type ComputeCohortStatus struct {
	// Phase is Ready | Degraded | Oversubscribed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Flavors reports per-ResourceFlavor live capacity, guarantees, and cohort pool headroom.
	// +optional
	Flavors []CohortFlavorStatus `json:"flavors,omitempty"`
	// Conditions summarize capacity safety invariants and Kueue Cohort projection health.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last reconciled generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// CohortFlavorStatus reports reconciled capacity accounting for one ResourceFlavor.
type CohortFlavorStatus struct {
	Flavor                string `json:"flavor"`
	GPUModel              string `json:"gpuModel"`
	RDMA                  bool   `json:"rdma,omitempty"`
	Provisioning          string `json:"provisioning"`
	HealthyNodes          int32  `json:"healthyNodes,omitempty"`
	SchedulableGPUs       int32  `json:"schedulableGPUs,omitempty"`
	HotSpareGPUs          int32  `json:"hotSpareGPUs,omitempty"`
	ReservedWorkspaceGPUs int32  `json:"reservedWorkspaceGPUs,omitempty"`
	EffectiveCohortGPUs   int32  `json:"effectiveCohortGPUs,omitempty"`
	SellableGuaranteeGPUs int32  `json:"sellableGuaranteeGPUs,omitempty"`
	DegradedShortfallGPUs int32  `json:"degradedShortfallGPUs,omitempty"`
}

// +kubebuilder:object:root=true

// ComputeCohortList contains a list of ComputeCohort.
type ComputeCohortList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ComputeCohort `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&Workspace{}, &WorkspaceList{},
		&ResourcePool{}, &ResourcePoolList{},
		&Queue{}, &QueueList{},
		&InstanceType{}, &InstanceTypeList{},
		&SSHKey{}, &SSHKeyList{},
		&ComputeCohort{}, &ComputeCohortList{},
	)
}

// SSHKey is a user's public key registered once via kp-apiserver and injected into
// workloads running in the workspace, without re-uploading it.
//
// The workspace module aggregates all SSHKey objects in the workspace's
// namespace into the tenant's authorized_keys secret, which DevBox already mounts.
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
	// Owner identifies the user or key owner label, e.g. "alice@acme".
	Owner string `json:"owner"`
	// Type is the key algorithm. It is derived when omitted and validated
	// against the public key's own prefix, so a mismatch is rejected rather
	// than silently stored.
	// +kubebuilder:validation:Enum=ssh-ed25519;ssh-rsa;ecdsa-sha2-nistp256;ecdsa-sha2-nistp384;ecdsa-sha2-nistp521;sk-ssh-ed25519@openssh.com;sk-ecdsa-sha2-nistp256@openssh.com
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
