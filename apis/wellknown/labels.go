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

package wellknown

const (
	// Domain is the platform-wide API group and metadata domain suffix.
	// Every CRD group is "{module}.scclabs.dev".
	Domain = "scclabs.dev"

	// SystemNamespace hosts kubeport control-plane components in a cluster.
	SystemNamespace = "kubeport-system"
	// HubNamespace is kept for backward compatibility.
	//
	// Deprecated: use SystemNamespace.
	HubNamespace = SystemNamespace
	// BuildNamespacePrefix is the suffix used by BuildNamespace.
	BuildNamespacePrefix = "-build"

	// Core group names, exposed for RBAC and API discovery clients.
	GroupWorkspace = "workspace." + Domain
	GroupImage     = "image." + Domain
	GroupStorage   = "storage." + Domain
	GroupCatalog   = "catalog." + Domain
	GroupDevbox    = "devbox." + Domain
	GroupTrain     = "train." + Domain
	GroupInfer     = "infer." + Domain
	GroupRL        = "rl." + Domain
	GroupSandbox   = "sandbox." + Domain
	GroupGateway   = "gateway." + Domain
	GroupMetering  = "metering." + Domain
)

const (
	// LabelWorkspace marks the owning workspace (the primary Namespace name).
	LabelWorkspace = "workspace.scclabs.dev/name"
	// LabelCohort marks the optional Kueue borrowing cohort for peer workspaces.
	LabelCohort = "workspace.scclabs.dev/cohort"
	// LabelCluster marks the logical compute cluster name attached to metering records.
	LabelCluster = "cluster.scclabs.dev/name"
	// LabelResourcePool selects the target resource pool.
	LabelResourcePool = "workspace.scclabs.dev/resource-pool"
	// LabelNodePool pins a physical Node to an explicit or dedicated ResourcePool.
	LabelNodePool = "kubeport.scclabs.dev/pool"
	// LabelAutoPool marks a physical Node grouped into an auto-managed homogeneous elastic ResourcePool.
	LabelAutoPool = "kubeport.scclabs.dev/auto-pool"
	// LabelNodeLifecycle classifies physical node availability (e.g. "tidal").
	LabelNodeLifecycle = "kubeport.scclabs.dev/node-lifecycle"
	// NodeLifecycleTidal marks nodes managed by a day-night tidal ResourcePool.
	NodeLifecycleTidal = "tidal"
	// LabelGPUModel is the canonical normalized GPU accelerator family on a Node (or "cpu").
	LabelGPUModel = "gpu.scclabs.dev/model"
	// LabelNetworkRDMA records whether a Node has RDMA fabric ("true" | "false").
	LabelNetworkRDMA = "network.scclabs.dev/rdma"
	// LabelCapacityProvisioning is the mutually exclusive physical provisioning key across all Kueue ResourceFlavors.
	LabelCapacityProvisioning = "capacity.scclabs.dev/provisioning"
	// LabelQueueClass distinguishes logical workspace queues ("ondemand" | "spot").
	LabelQueueClass = "workspace.scclabs.dev/queue-class"
	// Provisioning values carried by LabelCapacityProvisioning.
	ProvisioningOnDemand     = "ondemand"
	ProvisioningTidal        = "tidal"
	ProvisioningIaaSSpot     = "iaas-spot"
	ProvisioningSharedDevBox = "shared-devbox"
	// GPUModelCPU marks CPU-only nodes on LabelGPUModel.
	GPUModelCPU = "cpu"
	// TaintDedicatedPool is the node taint key enforced on workspace-dedicated ResourcePools.
	TaintDedicatedPool = "workspace.scclabs.dev/dedicated"
	// TaintTidalPool is the node taint key isolating tidal ResourcePool nodes from non-tidal workloads.
	TaintTidalPool = "workspace.scclabs.dev/tidal"
	// TaintTidalDraining marks tidal nodes entering PreDrain/Draining to block new scheduling.
	TaintTidalDraining = "workspace.scclabs.dev/tidal-draining"
	// TaintIaaSSpotPool is the node taint key isolating cloud provider spot VM nodes.
	TaintIaaSSpotPool = "capacity.scclabs.dev/iaas-spot"
	// TaintNodeWarming holds newly returned tidal nodes until readiness and hardware probes pass.
	TaintNodeWarming = "kubeport.scclabs.dev/node-warming"
	// LabelQueue selects the target queue inside a resource pool.
	LabelQueue = "workspace.scclabs.dev/queue"
	// LabelInstanceType records the selected compute instance type.
	LabelInstanceType = "workspace.scclabs.dev/instance-type"
	// LabelWorkloadKind classifies the workload: devbox | train |
	// infer | rl | sandbox | imagebuild.
	LabelWorkloadKind = "kubeport.scclabs.dev/workload-kind"
	// LabelInferService identifies pods and revisions belonging to an InferService.
	LabelInferService = "kubeport.scclabs.dev/service"
	// LabelInferReplica records the 0-based replica index on standalone infer pods.
	LabelInferReplica = "kubeport.scclabs.dev/replica"
	// LabelInferRevision records the pod-spec revision hash on infer pods and revisions.
	LabelInferRevision = "kubeport.scclabs.dev/revision"
	// LabelInferServing gates Service and InferencePool endpoint selection ("true" | "false").
	LabelInferServing = "kubeport.scclabs.dev/serving"
	// LabelInferIsolated marks an infer pod manually cordoned out of serving traffic ("true").
	LabelInferIsolated = "kubeport.scclabs.dev/isolated"
	// LabelInferTrack distinguishes stable vs canary serving pods ("stable" | "canary").
	LabelInferTrack = "kubeport.scclabs.dev/track"
	// LabelInferRole distinguishes prefill vs decode pods in disaggregated serving ("prefill" | "decode").
	LabelInferRole = "kubeport.scclabs.dev/role"
	// LabelBillingMode records how the workload is billed: subscription |
	// elastic | spot | free.
	LabelBillingMode = "metering.scclabs.dev/billing-mode"
	// LabelMetric records the billable dimension a UsageRecord reports, so a
	// tenant's usage can be selected by metric without reading every spec.
	LabelMetric = "metering.scclabs.dev/metric"
	// LabelClaim names the SandboxClaim that holds a sandbox, so the sandbox
	// pod and the claim that bills for it can be joined without a lookup.
	LabelClaim = "sandbox.scclabs.dev/claim"
	// LabelGatewayDataPlane marks namespaces hosting L4/L7 gateway data-plane pods
	// so baseline workspace ingress NetworkPolicies never isolate gateway traffic.
	LabelGatewayDataPlane = "gateway.scclabs.dev/data-plane"
	// LabelGatewayTenancy distinguishes shared vs dedicated gateway data-plane pods
	// ("shared" | "dedicated") for tenant-scoped ingress allowlisting.
	LabelGatewayTenancy = "gateway.scclabs.dev/tenancy"
	// LabelGatewayWorkspace binds a dedicated gateway's data-plane pods and objects
	// to its single owning workspace.
	LabelGatewayWorkspace = "gateway.scclabs.dev/workspace"
	// GatewayTenancyShared / GatewayTenancyDedicated are canonical LabelGatewayTenancy values.
	GatewayTenancyShared    = "shared"
	GatewayTenancyDedicated = "dedicated"
	// CloudMetadataCIDR is the standard cloud instance metadata endpoint CIDR blocked
	// by default in workspace egress policies to prevent SSRF credential theft.
	CloudMetadataCIDR = "169.254.169.254/32"

	// LabelKueueQueueName binds a workload or pod to a Kueue LocalQueue.
	LabelKueueQueueName = "kueue.x-k8s.io/queue-name"
	// LabelKueueMaxExecTimeSeconds caps a workload's active execution window in Kueue v1beta2+.
	LabelKueueMaxExecTimeSeconds = "kueue.x-k8s.io/max-exec-time-seconds"
	// AnnotationTidalCordoned marks nodes cordoned by ResourcePoolReconciler during tidal drain so only those nodes are uncordoned when returning online.
	AnnotationTidalCordoned = "workspace.scclabs.dev/tidal-cordoned"
	// LabelKueuePodGroupName groups multi-node pods into one atomic Kueue
	// PodGroup workload so all workers are admitted together without a second
	// pod scheduler. Kueue reads it from labels, not annotations.
	LabelKueuePodGroupName = "kueue.x-k8s.io/pod-group-name"
	// AnnotationKueuePodGroupTotalCount declares the exact member count of a
	// Kueue PodGroup.
	AnnotationKueuePodGroupTotalCount = "kueue.x-k8s.io/pod-group-total-count"
	// AnnotationKueueRetriableInGroup marks pod-group members as not retried
	// by Kueue. A group whose members are all terminal then finishes.
	AnnotationKueueRetriableInGroup = "kueue.x-k8s.io/retriable-in-group"
	// KueueUnretriable is the value that marks a pod group member unretriable.
	KueueUnretriable = "false"
	// FinalizerKueuePod is the finalizer Kueue puts on every pod it admits.
	// Kueue removes it only when the pod's group Workload is deleted or the
	// pod is finalized, so a deleting pod that still holds it blocks the group.
	FinalizerKueuePod = "kueue.x-k8s.io/managed"
)

const (
	// AnnotationDisplayName is the human display name shown in the console.
	AnnotationDisplayName = "kubeport.scclabs.dev/display-name"
	// AnnotationCreatedBy records the principal ("user@tenant") that created the object.
	AnnotationCreatedBy = "kubeport.scclabs.dev/created-by"
	// AnnotationIdempotencyKey carries the client-supplied idempotency key so
	// retried create calls (kpctl --idempotency-key) resolve to one object.
	AnnotationIdempotencyKey = "kubeport.scclabs.dev/idempotency-key"
	// AnnotationAutoManaged marks an object (such as an InstanceType or elastic ResourcePool) that was
	// synthesized from live cluster hardware by an operator.
	AnnotationAutoManaged = "kubeport.scclabs.dev/auto-managed"
	// AnnotationManagedPoolTaints records the node taints managed per ResourcePool on a Node
	// so shrinking or deleting a dedicated pool strips only its own taints cleanly.
	AnnotationManagedPoolTaints = "workspace.scclabs.dev/managed-pool-taints"
	// AnnotationSuspendReason records why a devbox / service was auto-suspended.
	AnnotationSuspendReason = "kubeport.scclabs.dev/suspend-reason"
	// AnnotationTTLExpiresAt holds the RFC3339 deadline enforced by the sandbox TTL reaper.
	AnnotationTTLExpiresAt = "sandbox.scclabs.dev/ttl-expires-at"
	// AnnotationLastActiveAt holds the RFC3339 timestamp of the last user activity,
	// used by idle auto-shutdown on devboxes and warm-pool scaling.
	AnnotationLastActiveAt = "devbox.scclabs.dev/last-active-at"
	// AnnotationClaimedBy records the principal or agent that claimed a sandbox.
	AnnotationClaimedBy = "sandbox.scclabs.dev/claimed-by"
	// AnnotationClaimRef names the SandboxClaim a sandbox was spawned for.
	//
	// It duplicates status.claimRef on purpose. status is a subresource, so it
	// cannot be written in the same call that creates the sandbox: a freshly
	// spawned sandbox is briefly unclaimed as far as status reads go, and the
	// pool — whose reconcile runs on its own schedule — would count that as
	// spare capacity and prune the sandbox out from under the claim. Metadata
	// is written atomically with the object, so the pool sees the claim from
	// the first moment the sandbox exists.
	AnnotationClaimRef = "sandbox.scclabs.dev/claim-ref"
	// AnnotationFileMount names the directory under the file agent's volume root
	// where this SharedVolume is mounted. The file agent serves `kpctl storage ls`
	// and `cp` from those mounts; a volume without the annotation is addressed by
	// its own name, so an operator who mounts one conventionally needs no
	// annotation at all.
	AnnotationFileMount = "storage.scclabs.dev/file-mount"
	// AnnotationPodSpecHash records the deterministic digest of a controller's
	// desired PodSpec so running pods can be safely replaced on resize/spec change.
	AnnotationPodSpecHash = "kubeport.scclabs.dev/pod-spec-hash"
	// AnnotationInferPromoteRevision is set by :promote to advance a paused or
	// canary InferService rollout to the named revision ("*" means current target).
	AnnotationInferPromoteRevision = "infer.scclabs.dev/promote-revision"
	// AnnotationInferRollbackTo is set by :rollback to restore an InferService to
	// a prior ControllerRevision (revision hash, revision number, or "previous").
	AnnotationInferRollbackTo = "infer.scclabs.dev/rollback-to"
	// AnnotationTemplateHash records the digest of a SandboxPool template so idle
	// warm sandboxes are rolled when the pool image or settings change.
	AnnotationTemplateHash = "sandbox.scclabs.dev/template-hash"
	// AnnotationMaterializedDigest records the verified content digest written by
	// a catalog materializer so an empty Bound PVC is never mistaken for ready data.
	AnnotationMaterializedDigest = "catalog.scclabs.dev/materialized-digest"
	// LabelImageBuildName / LabelImageBuildNamespace link a BuildKit pod running in
	// `{workspace}-build` back to the ImageBuild submitted in `{workspace}`.
	LabelImageBuildName      = "image.scclabs.dev/build-name"
	LabelImageBuildNamespace = "image.scclabs.dev/build-namespace"

	// ExternalLabelAnnotationPrefix is the annotation key prefix used to pass
	// opaque upstream product metadata (such as product_id, order_id,
	// end_user_id, cost_center) through the product-agnostic single-cluster
	// engine and into UsageRecord metering outputs without interpretation.
	ExternalLabelAnnotationPrefix = "external.kubeport.scclabs.dev/"
	// AnnotationExternalLabels optionally holds a JSON object of opaque
	// upstream product labels when callers prefer a single annotation key.
	AnnotationExternalLabels = "kubeport.scclabs.dev/external-labels"
	// AnnotationDiagnosisCode carries the normalized platform diagnosis code
	// (e.g. OOM_KILLED, NODE_GPU_HARDWARE_FAULT) so upstream products never
	// have to parse raw Kubernetes Events.
	AnnotationDiagnosisCode = "kubeport.scclabs.dev/diagnosis-code"
)

// Standard workload diagnosis codes surfaced across the KubePort APIs.
const (
	DiagOK                         = "OK"
	DiagOOMKilled                  = "OOM_KILLED"
	DiagImageAuthFailed            = "IMAGE_AUTH_FAILED"
	DiagImagePullBackOff           = "IMAGE_PULL_BACKOFF"
	DiagNCCLTimeout                = "NCCL_TIMEOUT"
	DiagRDMADeviceError            = "RDMA_DEVICE_ERROR"
	DiagQuotaPreempted             = "QUOTA_PREEMPTED"
	DiagTidalReclaimed             = "TIDAL_RECLAIMED"
	DiagNodeGPUFault               = "NODE_GPU_HARDWARE_FAULT"
	DiagWorkspaceSuspended         = "WORKSPACE_SUSPENDED"
	DiagLiveCommitRequiresSnapshot = "LIVE_COMMIT_REQUIRES_SNAPSHOT"
	DiagDiffSizeExceeded           = "DIFF_SIZE_EXCEEDED"
)

const (
	// FileAgentServiceName is the in-cluster service kp-apiserver proxies volume
	// reads and writes through. It is fixed so kp-apiserver never has to discover it.
	FileAgentServiceName = "kp-fileagent"
	// FileAgentPort is the file agent's listen port.
	FileAgentPort = 8080
)

const (
	// FinalizerWorkspace guards deletion ordering of a workspace namespace.
	FinalizerWorkspace = "workspace.scclabs.dev/finalizer"
	// FinalizerResourcePool strips controller-managed dedicated taints from Nodes on pool deletion.
	FinalizerResourcePool = "workspace.scclabs.dev/resourcepool-cleanup"
	// FinalizerImageBuild guards remote build execution until the image is committed.
	FinalizerImageBuild = "image.scclabs.dev/finalizer"
	// FinalizerStorage guards volume release / snapshot-taking on deletion.
	FinalizerStorage = "storage.scclabs.dev/finalizer"
	// FinalizerDevbox guards upper-dir snapshotting before a devbox disappears.
	FinalizerDevbox = "devbox.scclabs.dev/finalizer"
	// FinalizerTrainJob guards gang cleanup before a training job disappears.
	FinalizerTrainJob = "train.scclabs.dev/finalizer"
	// FinalizerRL guards RL role cleanup before a job disappears; a trainer
	// left running would keep a checkpoint writer alive with no owner.
	FinalizerRL = "rl.scclabs.dev/finalizer"
	// FinalizerSandbox guards sandbox pool capacity accounting on deletion.
	FinalizerSandbox = "sandbox.scclabs.dev/finalizer"
	// FinalizerMetering guards flushing the final usage window before an object is gone.
	FinalizerMetering = "metering.scclabs.dev/finalizer"
)

// Fixed object names. These names are a cross-module contract: modules/image
// produces them, modules/{devbox,train,infer,rl,sandbox} consume them.
const (
	// DefaultImageRegistryName is the ClusterImage registry that every workload
	// binds to when the user selects no explicit registry.
	DefaultImageRegistryName = "default"
	// ImagePullSecretName is the per-workspace secret holding registry
	// credentials so workloads pull tenant images without interactive login.
	ImagePullSecretName = "kubeport-registry-pull"
	// DevBoxDockerConfigSecret is the docker config secret mounted into devboxes
	// so `docker push` / `crane` inside the box authenticate out of the box.
	DevBoxDockerConfigSecret = "kubeport-docker-config"
	// DevBoxUpperDirSubPath is the subPath of the persistent system disk that
	// holds the writable overlay upper directory.
	DevBoxUpperDirSubPath = "upper"
	// DevBoxWorkDirSubPath is the subPath of the persistent system disk holding
	// the OverlayFS workdir (must reside on the same filesystem as upper/).
	DevBoxWorkDirSubPath = "work"
	// DevBoxMergedDirSubPath is the subPath where the OverlayFS root is merged
	// before pivot_root.
	DevBoxMergedDirSubPath = "merged"
	// DevBoxMetaDirSubPath is the subPath holding base-image and opaque-dir
	// metadata shared between devbox init and snapshot image builds.
	DevBoxMetaDirSubPath = ".meta"
	// DevBoxWorkspaceSubPath is the subPath of the persistent system disk
	// mounted at /workspace outside upper/ so user code survives rebases and
	// does not bloat snapshots.
	DevBoxWorkspaceSubPath = "workspace"
	// DevBoxOpaqueIndexFile is the filename inside .meta/ listing directories
	// with overlay.opaque=y for unprivileged snapshot exports.
	DevBoxOpaqueIndexFile = "opaque-dirs.json"
	// DevBoxBaseImageFile is the filename inside .meta/ pinning the base image
	// ref and digest against which upper/ was created.
	DevBoxBaseImageFile = "base-image.json"
	// DevBoxAuthorizedKeysSecret is the workspace secret holding the merged
	// SSH authorized_keys injected into every devbox instance.
	DevBoxAuthorizedKeysSecret = "kubeport-ssh-authorized-keys"
)

// Workload kinds carried by LabelWorkloadKind.
const (
	WorkloadDevBox     = "devbox"
	WorkloadTrain      = "train"
	WorkloadInfer      = "infer"
	WorkloadRL         = "rl"
	WorkloadSandbox    = "sandbox"
	WorkloadImageBuild = "imagebuild"
)

// Billing modes carried by LabelBillingMode.
const (
	BillingSubscription = "subscription"
	BillingElastic      = "elastic"
	BillingSpot         = "spot"
	BillingFree         = "free"
)

// Standard platform PriorityClass names for mixed-workload and preemptible scheduling.
const (
	PriorityInferHigh         = "kp-infer-high"
	PriorityDevBox            = "kp-devbox"
	PriorityTrain             = "kp-train"
	PriorityTidalBatch        = "kp-tidal-batch"
	PrioritySpotOpportunistic = "kp-spot-opportunistic"
)

// Default scheduling, cohort, and queue-class contract constants.
const (
	// DefaultComputeCohort is the cluster-wide default ComputeCohort name.
	DefaultComputeCohort = "root-gpu-pool"
	// DefaultBorrowMaxPriorityThreshold isolates full-price elastic workloads (> -100)
	// from cross-tenant borrowing preemption while allowing preemptible Spot/Tidal (<= -100) eviction.
	DefaultBorrowMaxPriorityThreshold int32 = -100
	// QueueOnDemand and QueueSpot are the two managed Workspace LocalQueue names.
	QueueOnDemand      = "ondemand"
	QueueSpot          = "spot"
	QueueClassOnDemand = "ondemand"
	QueueClassSpot     = "spot"
)

// Phase is the platform-wide lifecycle vocabulary. Every CRD status.phase
// uses one of these strings so kpctl, the web console and AI agents can
// reason about any workload without kind-specific knowledge.
type Phase = string

const (
	PhasePending   Phase = "Pending"
	PhaseStarting  Phase = "Starting"
	PhaseRunning   Phase = "Running"
	PhasePaused    Phase = "Paused"
	PhaseStopping  Phase = "Stopping"
	PhaseStopped   Phase = "Stopped"
	PhaseSucceeded Phase = "Succeeded"
	PhaseFailed    Phase = "Failed"
	PhaseDeleting  Phase = "Deleting"
	PhaseDraining  Phase = "Draining"
	PhaseOffline   Phase = "Offline"
)
