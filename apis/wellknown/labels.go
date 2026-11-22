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

	// SystemNamespace hosts every kubeport control-plane component on a
	// spoke (compute) cluster.
	SystemNamespace = "kubeport-system"
	// HubNamespace hosts the global aggregation control plane (kp-hub).
	HubNamespace = "kubeport-system"
	// BuildNamespacePrefix is the suffix used by BuildNamespace.
	BuildNamespacePrefix = "-build"

	// Core group names, exposed for RBAC and API discovery clients.
	GroupCluster   = "cluster." + Domain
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
	// LabelTenant marks the owning Tenant organizational boundary.
	LabelTenant = "workspace.scclabs.dev/tenant"
	// LabelWorkspace marks the owning tenant project (the primary Namespace name).
	LabelWorkspace = "workspace.scclabs.dev/name"
	// LabelCluster marks the compute cluster / availability zone the object lives in.
	LabelCluster = "cluster.scclabs.dev/name"
	// LabelResourcePool selects the target resource pool.
	LabelResourcePool = "workspace.scclabs.dev/resource-pool"
	// LabelQueue selects the target queue inside a resource pool.
	LabelQueue = "workspace.scclabs.dev/queue"
	// LabelInstanceType records the selected compute instance type.
	LabelInstanceType = "workspace.scclabs.dev/instance-type"
	// LabelWorkloadKind classifies the workload: devbox | train |
	// infer | rl | sandbox | imagebuild.
	LabelWorkloadKind = "kubeport.scclabs.dev/workload-kind"
	// LabelBillingMode records how the workload is billed: subscription |
	// elastic | spot | free.
	LabelBillingMode = "metering.scclabs.dev/billing-mode"
	// LabelMetric records the billable dimension a UsageRecord reports, so a
	// tenant's usage can be selected by metric without reading every spec.
	LabelMetric = "metering.scclabs.dev/metric"
	// LabelClaim names the SandboxClaim that holds a sandbox, so the sandbox
	// pod and the claim that bills for it can be joined without a lookup.
	LabelClaim = "sandbox.scclabs.dev/claim"

	// Legacy label names kept for migrating objects off the pre-monorepo
	// repositories; controllers must tolerate them on read and never write them.
	LabelLegacyWorkspace    = "workspace.wutz.io/name"
	LabelLegacyResourcePool = "workspace.wutz.io/resource-pool"
	LabelLegacyInstanceType = "workspace.wutz.io/instance-type"
)

const (
	// AnnotationDisplayName is the human display name shown in the console.
	AnnotationDisplayName = "kubeport.scclabs.dev/display-name"
	// AnnotationCreatedBy records the principal ("user@tenant") that created the object.
	AnnotationCreatedBy = "kubeport.scclabs.dev/created-by"
	// AnnotationIdempotencyKey carries the client-supplied idempotency key so
	// retried create calls (kpctl --idempotency-key) resolve to one object.
	AnnotationIdempotencyKey = "kubeport.scclabs.dev/idempotency-key"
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

// Standard workload diagnosis codes surfaced across single-cluster and fleet APIs.
const (
	DiagOK                         = "OK"
	DiagOOMKilled                  = "OOM_KILLED"
	DiagImageAuthFailed            = "IMAGE_AUTH_FAILED"
	DiagImagePullBackOff           = "IMAGE_PULL_BACKOFF"
	DiagNCCLTimeout                = "NCCL_TIMEOUT"
	DiagRDMADeviceError            = "RDMA_DEVICE_ERROR"
	DiagQuotaPreempted             = "QUOTA_PREEMPTED"
	DiagNodeGPUFault               = "NODE_GPU_HARDWARE_FAULT"
	DiagWorkspaceSuspended         = "WORKSPACE_SUSPENDED"
	DiagLiveCommitRequiresSnapshot = "LIVE_COMMIT_REQUIRES_SNAPSHOT"
	DiagDiffSizeExceeded           = "DIFF_SIZE_EXCEEDED"
)

const (
	// FileAgentServiceName is the in-cluster service the hub proxies volume
	// reads and writes through. It is fixed so the hub never has to discover it.
	FileAgentServiceName = "kp-fileagent"
	// FileAgentPort is the file agent's listen port.
	FileAgentPort = 8080
)

const (
	// FinalizerTenant guards cleanup of Tenant-scoped RBAC objects on deletion.
	FinalizerTenant = "workspace.scclabs.dev/tenant-finalizer"
	// FinalizerWorkspace guards deletion ordering of a tenant namespace.
	FinalizerWorkspace = "workspace.scclabs.dev/finalizer"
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
	// DevBoxAuthorizedKeysSecret is the workspace secret holding the merged
	// SSH authorized_keys injected into every devbox instance.
	DevBoxAuthorizedKeysSecret = "kubeport-ssh-authorized-keys"
	// ClusterAgentTLSSecretName holds the client certificate a tunnel-mode
	// kp-cluster-agent presents to kp-hub.
	ClusterAgentTLSSecretName = "kubeport-cluster-agent-tls"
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
)
