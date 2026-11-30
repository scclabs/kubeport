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

// Package v1 defines strongly typed product-domain request and response DTOs
// for KubePort's capability-aware composition gateway and OpenAPI 3.1 contract.
package v1

// PlatformDefaults summarizes cluster-level configuration discovered from
// kubeport-system ConfigMaps and cluster defaults.
type PlatformDefaults struct {
	StorageClass        string `json:"storageClass,omitempty"`
	SharedStorageClass  string `json:"sharedStorageClass,omitempty"`
	TrashRetention      string `json:"trashRetention,omitempty"`
	Registry            string `json:"registry,omitempty"`
	IngressDomain       string `json:"ingressDomain,omitempty"`
	IngressPort         int    `json:"ingressPort,omitempty"`
	SSHGatewayName      string `json:"sshGatewayName,omitempty"`
	SSHGatewayNamespace string `json:"sshGatewayNamespace,omitempty"`
	// DevBox northbound assembly and storage defaults.
	DevBoxHTTPEnabled          bool   `json:"devboxHttpEnabled,omitempty"`
	DevBoxHTTPParentName       string `json:"devboxHttpParentName,omitempty"`
	DevBoxHTTPParentNamespace  string `json:"devboxHttpParentNamespace,omitempty"`
	DevBoxDomain               string `json:"devboxDomain,omitempty"`
	DevBoxScheme               string `json:"devboxScheme,omitempty"`
	DevBoxPublicHTTPSPort      int    `json:"devboxPublicHttpsPort,omitempty"`
	DevBoxRootDiskStorageClass string `json:"devboxRootDiskStorageClass,omitempty"`
	DevBoxDefaultRootDiskSize  string `json:"devboxDefaultRootDiskSize,omitempty"`
}

// CapabilitiesResponse describes installed operator modules and enabled
// out-of-the-box gateway features for dynamic client/MCP adaptation.
type CapabilitiesResponse struct {
	Cluster  string           `json:"cluster"`
	Modules  map[string]bool  `json:"modules"`
	Features map[string]bool  `json:"features"`
	Defaults PlatformDefaults `json:"defaults"`
}

// StorageClassPolicy curates discovery metadata for one StorageClass. It is
// sourced from the Helm-managed kp-storage-config ConfigMap.
type StorageClassPolicy struct {
	Name          string   `json:"name" yaml:"name"`
	DisplayName   string   `json:"displayName,omitempty" yaml:"displayName,omitempty"`
	Description   string   `json:"description,omitempty" yaml:"description,omitempty"`
	Tier          string   `json:"tier,omitempty" yaml:"tier,omitempty"`
	AccessModes   []string `json:"accessModes,omitempty" yaml:"accessModes,omitempty"`
	UsableFor     []string `json:"usableFor,omitempty" yaml:"usableFor,omitempty"`
	MinSize       string   `json:"minSize,omitempty" yaml:"minSize,omitempty"`
	MaxSize       string   `json:"maxSize,omitempty" yaml:"maxSize,omitempty"`
	DefaultBlock  bool     `json:"defaultBlock,omitempty" yaml:"defaultBlock,omitempty"`
	DefaultShared bool     `json:"defaultShared,omitempty" yaml:"defaultShared,omitempty"`
}

// StorageCatalogConfig controls how the gateway advertises StorageClasses.
// Mode "auto" exposes every cluster StorageClass (minus Exclude and classes
// annotated enabled=false) and overlays Class metadata; mode "allowlist"
// exposes only Classes that also exist in the cluster.
type StorageCatalogConfig struct {
	Mode               string               `json:"mode,omitempty" yaml:"mode,omitempty" enum:"auto,allowlist"`
	DefaultBlockClass  string               `json:"defaultBlockClass,omitempty" yaml:"defaultBlockClass,omitempty"`
	DefaultSharedClass string               `json:"defaultSharedClass,omitempty" yaml:"defaultSharedClass,omitempty"`
	Exclude            []string             `json:"exclude,omitempty" yaml:"exclude,omitempty"`
	Classes            []StorageClassPolicy `json:"classes,omitempty" yaml:"classes,omitempty"`
}

// ResourceSpec specifies explicit CPU/memory/GPU resources when InstanceType
// is omitted or when workspace.scclabs.dev is disabled.
type ResourceSpec struct {
	CPU      string `json:"cpu,omitempty"`
	Memory   string `json:"memory,omitempty"`
	GPUs     int    `json:"gpus,omitempty"`
	GPUModel string `json:"gpuModel,omitempty"`
	RDMA     bool   `json:"rdma,omitempty"`
	ShmRatio string `json:"shmRatio,omitempty"`
}

// EnvVarSpec defines one container environment variable.
type EnvVarSpec struct {
	Name  string `json:"name"`
	Value string `json:"value,omitempty"`
}

// VolumeMountSpec mounts an active namespace PersistentVolumeClaim.
type VolumeMountSpec struct {
	Name      string `json:"name"`
	MountPath string `json:"mountPath"`
	SubPath   string `json:"subPath,omitempty"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
}

// ModelMountSpec mounts a ModelCache artifact by name.
type ModelMountSpec struct {
	ModelCache string `json:"modelCache"`
	MountPath  string `json:"mountPath"`
	Namespace  string `json:"namespace,omitempty"`
}

// ConditionView mirrors a standard Kubernetes condition in domain read views.
type ConditionView struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
}

// --- Workspaces & InstanceTypes ---

// WorkspaceSharedVolumeSpec configures the workspace's default shared volume.
type WorkspaceSharedVolumeSpec struct {
	Enabled          bool   `json:"enabled"`
	Size             string `json:"size,omitempty"`
	StorageClassName string `json:"storageClassName,omitempty"`
}

// WorkspaceCreateRequest provisions or updates a Workspace CR.
type WorkspaceCreateRequest struct {
	Name           string                     `json:"name"`
	DisplayName    string                     `json:"displayName,omitempty"`
	Namespace      string                     `json:"namespace,omitempty"`
	ResourcePools  []string                   `json:"resourcePools,omitempty"`
	StoragePools   []string                   `json:"storagePools,omitempty"`
	SharedVolume   *WorkspaceSharedVolumeSpec `json:"sharedVolume,omitempty"`
	TrashRetention string                     `json:"trashRetention,omitempty"`
	DeletionPolicy string                     `json:"deletionPolicy,omitempty" enum:"Retain,Delete"`
	MaxPods        *int                       `json:"maxPods,omitempty"`
	MaxStorageGiB  *int                       `json:"maxStorageGiB,omitempty"`
	ExternalLabels map[string]string          `json:"externalLabels,omitempty"`
}

// WorkspaceView is the projected Workspace response.
type WorkspaceView struct {
	Name           string            `json:"name"`
	Namespace      string            `json:"namespace,omitempty"`
	DisplayName    string            `json:"displayName,omitempty"`
	Phase          string            `json:"phase,omitempty"`
	ClusterQueue   string            `json:"clusterQueue,omitempty"`
	LocalQueue     string            `json:"localQueue,omitempty"`
	SharedVolume   string            `json:"sharedVolume,omitempty"`
	ResourcePools  []string          `json:"resourcePools,omitempty"`
	AllocatedGPUs  map[string]int64  `json:"allocatedGPUs,omitempty"`
	Conditions     []ConditionView   `json:"conditions,omitempty"`
	CreatedAt      string            `json:"createdAt,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// InstanceTypeView describes a compute flavor plus real-time node slot availability.
type InstanceTypeView struct {
	Name             string   `json:"name"`
	DisplayName      string   `json:"displayName,omitempty"`
	CPU              string   `json:"cpu"`
	Memory           string   `json:"memory"`
	GPUs             int      `json:"gpus"`
	GPUModel         string   `json:"gpuModel,omitempty"`
	GPUMemoryGiB     int      `json:"gpuMemoryGiB,omitempty"`
	RDMA             bool     `json:"rdma"`
	SharedMemory     string   `json:"sharedMemory,omitempty"`
	SystemDiskGiB    int      `json:"systemDiskGiB,omitempty"`
	ResourcePools    []string `json:"resourcePools,omitempty"`
	SchedulableCount int      `json:"schedulableCount"`
	Phase            string   `json:"phase,omitempty"`
}

// StorageClassView is the curated storage catalog entry exposed to tenants.
// It intentionally never carries the underlying CSI parameters, which may
// contain cluster identifiers or storage credentials.
type StorageClassView struct {
	Name                 string   `json:"name"`
	DisplayName          string   `json:"displayName,omitempty"`
	Description          string   `json:"description,omitempty"`
	Tier                 string   `json:"tier,omitempty"`
	Provisioner          string   `json:"provisioner,omitempty"`
	SupportedAccessModes []string `json:"supportedAccessModes,omitempty"`
	DefaultAccessMode    string   `json:"defaultAccessMode,omitempty"`
	UsableFor            []string `json:"usableFor,omitempty"`
	AllowVolumeExpansion bool     `json:"allowVolumeExpansion"`
	VolumeBindingMode    string   `json:"volumeBindingMode,omitempty"`
	ReclaimPolicy        string   `json:"reclaimPolicy,omitempty"`
	IsDefaultBlock       bool     `json:"isDefaultBlock"`
	IsDefaultShared      bool     `json:"isDefaultShared"`
	MinSize              string   `json:"minSize,omitempty"`
	MaxSize              string   `json:"maxSize,omitempty"`
}

// StorageClassListResponse lists the storage catalog visible to the caller.
type StorageClassListResponse struct {
	Items []StorageClassView `json:"items"`
	Total int                `json:"total"`
}

// --- Volumes & FileServer ---

// VolumeCreateRequest creates a namespace data PersistentVolumeClaim and syncs FileServer.
type VolumeCreateRequest struct {
	Name               string            `json:"name"`
	Size               string            `json:"size"`
	StorageClass       string            `json:"storageClass,omitempty"`
	AccessMode         string            `json:"accessMode,omitempty" enum:"ReadWriteMany,ReadWriteOnce,ReadOnlyMany"`
	ExposeInFileServer *bool             `json:"exposeInFileServer,omitempty"`
	DisplayName        string            `json:"displayName,omitempty"`
	Description        string            `json:"description,omitempty"`
	ExternalLabels     map[string]string `json:"externalLabels,omitempty"`
}

// VolumeUpdateRequest patches mutable volume metadata without replacing the PVC.
type VolumeUpdateRequest struct {
	DisplayName        *string `json:"displayName,omitempty"`
	Description        *string `json:"description,omitempty"`
	ExposeInFileServer *bool   `json:"exposeInFileServer,omitempty"`
}

// VolumeExpandRequest grows a volume's storage request.
type VolumeExpandRequest struct {
	Size string `json:"size"`
}

// VolumeView projects a namespace data PVC along with active mounts and trash metadata.
type VolumeView struct {
	Name               string            `json:"name"`
	Namespace          string            `json:"namespace"`
	DisplayName        string            `json:"displayName,omitempty"`
	Description        string            `json:"description,omitempty"`
	State              string            `json:"state"`
	Phase              string            `json:"phase,omitempty"`
	Size               string            `json:"size,omitempty"`
	RequestedSize      string            `json:"requestedSize,omitempty"`
	Capacity           string            `json:"capacity,omitempty"`
	Resizing           bool              `json:"resizing"`
	StorageClass       string            `json:"storageClass,omitempty"`
	AccessModes        []string          `json:"accessModes,omitempty"`
	VolumeBindingMode  string            `json:"volumeBindingMode,omitempty"`
	ReclaimPolicy      string            `json:"reclaimPolicy,omitempty"`
	ExposeInFileServer bool              `json:"exposeInFileServer"`
	MountedBy          []string          `json:"mountedBy,omitempty"`
	ReferencedBy       []string          `json:"referencedBy,omitempty"`
	Conditions         []ConditionView   `json:"conditions,omitempty"`
	TrashedAt          string            `json:"trashedAt,omitempty"`
	PurgeAfter         string            `json:"purgeAfter,omitempty"`
	CreatedAt          string            `json:"createdAt,omitempty"`
	ExternalLabels     map[string]string `json:"externalLabels,omitempty"`
}

// VolumeSummary aggregates namespace storage consumption for list responses.
type VolumeSummary struct {
	ActiveCount        int     `json:"activeCount"`
	TrashedCount       int     `json:"trashedCount"`
	ActiveCapacityGiB  float64 `json:"activeCapacityGiB"`
	TrashedCapacityGiB float64 `json:"trashedCapacityGiB"`
	QuotaLimitGiB      float64 `json:"quotaLimitGiB,omitempty"`
	QuotaUsedGiB       float64 `json:"quotaUsedGiB,omitempty"`
	QuotaRemainingGiB  float64 `json:"quotaRemainingGiB,omitempty"`
}

// VolumeListResponse lists namespace volumes together with capacity summary.
type VolumeListResponse struct {
	Items   []VolumeView  `json:"items"`
	Total   int           `json:"total"`
	State   string        `json:"state"`
	Summary VolumeSummary `json:"summary"`
}

// FileSessionRequest mints a short-lived STS session for namespace FileServer access.
type FileSessionRequest struct {
	Scope      string `json:"scope,omitempty" enum:"files:rw,files:ro"`
	TTLSeconds int64  `json:"ttlSeconds,omitempty"`
}

// FileSessionMount describes one accessible volume subpath inside FileServer.
type FileSessionMount struct {
	Name     string `json:"name"`
	Claim    string `json:"claimName"`
	Path     string `json:"path"`
	ReadOnly bool   `json:"readOnly,omitempty"`
}

// FileSessionResponse returns the FileServer endpoint and Ed25519 STS JWT.
type FileSessionResponse struct {
	Namespace       string             `json:"namespace"`
	URL             string             `json:"url,omitempty"`
	AuthMode        string             `json:"authMode,omitempty"`
	FileServerPhase string             `json:"fileServerPhase,omitempty"`
	AccessToken     string             `json:"accessToken"`
	TokenType       string             `json:"tokenType"`
	ExpiresAt       string             `json:"expiresAt,omitempty"`
	Mounts          []FileSessionMount `json:"mounts,omitempty"`
}

// --- DevBoxes ---

// DevBoxSSHConfig configures SSH access and companion SSHRoute projection.
type DevBoxSSHConfig struct {
	Enabled        bool     `json:"enabled"`
	AuthorizedKeys []string `json:"authorizedKeys,omitempty"`
	SourceCIDRs    []string `json:"sourceCIDRs,omitempty"`
	Username       string   `json:"username,omitempty"`
}

// DevBoxPort exposes an HTTP/gRPC port from a DevBox.
type DevBoxPort struct {
	Name     string `json:"name"`
	Port     int    `json:"port"`
	Protocol string `json:"protocol,omitempty" enum:"HTTP,GRPC"`
}

// DevBoxRootDiskSpec configures the overlay root disk.
type DevBoxRootDiskSpec struct {
	Size                   string `json:"size,omitempty"`
	StorageClassName       string `json:"storageClassName,omitempty"`
	RetentionDaysAfterStop *int   `json:"retentionDaysAfterStop,omitempty"`
}

// DevBoxRootDiskView projects the bound root disk and its retention policy.
type DevBoxRootDiskView struct {
	PVCName                string `json:"pvcName,omitempty"`
	Size                   string `json:"size,omitempty"`
	StorageClassName       string `json:"storageClassName,omitempty"`
	RetentionDaysAfterStop *int   `json:"retentionDaysAfterStop,omitempty"`
}

// DevBoxCreateRequest creates or updates a DevBox with composed InstanceType,
// storage, and SSH. Model weights are mounted as namespace PVCs through volumes.
type DevBoxCreateRequest struct {
	Name                string              `json:"name"`
	DisplayName         string              `json:"displayName,omitempty"`
	Image               string              `json:"image"`
	InstanceType        string              `json:"instanceType,omitempty"`
	ResourcePool        string              `json:"resourcePool,omitempty"`
	Resources           *ResourceSpec       `json:"resources,omitempty"`
	RootDisk            *DevBoxRootDiskSpec `json:"rootDisk,omitempty"`
	Volumes             []VolumeMountSpec   `json:"volumes,omitempty"`
	Command             []string            `json:"command,omitempty"`
	Args                []string            `json:"args,omitempty"`
	Env                 []EnvVarSpec        `json:"env,omitempty"`
	SSH                 *DevBoxSSHConfig    `json:"ssh,omitempty"`
	Ports               []DevBoxPort        `json:"ports,omitempty"`
	IdleShutdownMinutes int                 `json:"idleShutdownMinutes,omitempty"`
	MaxRuntimeHours     int                 `json:"maxRuntimeHours,omitempty"`
	ExternalLabels      map[string]string   `json:"externalLabels,omitempty"`
}

// DevBoxResizeRequest resizes a DevBox using a new InstanceType or explicit resources.
type DevBoxResizeRequest struct {
	InstanceType string        `json:"instanceType,omitempty"`
	ResourcePool string        `json:"resourcePool,omitempty"`
	Resources    *ResourceSpec `json:"resources,omitempty"`
}

// DevBoxCommitRequest snapshots a DevBox into an OCI image via DevBoxCommit.
type DevBoxCommitRequest struct {
	Repository  string   `json:"repository"`
	Tag         string   `json:"tag,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Compression string   `json:"compression,omitempty" enum:"zstd,gzip,zstd:chunked"`
	Consistency string   `json:"consistency,omitempty" enum:"Sync,Freeze,OfflineOnly"`
	Prewarm     bool     `json:"prewarm,omitempty"`
	Rebase      bool     `json:"rebase,omitempty"`
	Author      string   `json:"author,omitempty"`
	Comment     string   `json:"comment,omitempty"`
}

// DevBoxCommitView describes a DevBoxCommit job triggered by :commit.
type DevBoxCommitView struct {
	CommitName  string   `json:"commitName"`
	DevBoxName  string   `json:"devboxName"`
	Namespace   string   `json:"namespace"`
	Repository  string   `json:"repository"`
	Tags        []string `json:"tags,omitempty"`
	Phase       string   `json:"phase,omitempty"`
	Digest      string   `json:"digest,omitempty"`
	PrewarmName string   `json:"prewarmName,omitempty"`
}

// DevBoxView aggregates DevBox status, resource binding, volumes, and SSHRoute command.
type DevBoxView struct {
	Name           string              `json:"name"`
	Namespace      string              `json:"namespace"`
	DisplayName    string              `json:"displayName,omitempty"`
	Image          string              `json:"image"`
	InstanceType   string              `json:"instanceType,omitempty"`
	ResourcePool   string              `json:"resourcePool,omitempty"`
	PowerState     string              `json:"powerState,omitempty"`
	Phase          string              `json:"phase,omitempty"`
	StartingStep   string              `json:"startingStep,omitempty"`
	Message        string              `json:"message,omitempty"`
	NodeName       string              `json:"nodeName,omitempty"`
	PodName        string              `json:"podName,omitempty"`
	RootDisk       *DevBoxRootDiskView `json:"rootDisk,omitempty"`
	Resources      *ResourceSpec       `json:"resources,omitempty"`
	Volumes        []VolumeMountSpec   `json:"volumes,omitempty"`
	SSHCommand     string              `json:"sshCommand,omitempty"`
	SSHRouteName   string              `json:"sshRouteName,omitempty"`
	Endpoints      map[string]any      `json:"endpoints,omitempty"`
	Conditions     []ConditionView     `json:"conditions,omitempty"`
	CreatedAt      string              `json:"createdAt,omitempty"`
	ExternalLabels map[string]string   `json:"externalLabels,omitempty"`
}

// --- ImageBuilds ---

// ImageBuildGitSource builds from a Git repository.
type ImageBuildGitSource struct {
	URL            string `json:"url"`
	Revision       string `json:"revision,omitempty"`
	ContextPath    string `json:"contextPath,omitempty"`
	DockerfilePath string `json:"dockerfilePath,omitempty"`
}

// ImageBuildCreateRequest submits a rootless BuildKit ImageBuild.
type ImageBuildCreateRequest struct {
	Name                 string               `json:"name"`
	OutputImage          string               `json:"outputImage"`
	Registry             string               `json:"registry,omitempty"`
	CredentialsSecretRef string               `json:"credentialsSecretRef,omitempty"`
	Dockerfile           string               `json:"dockerfile,omitempty"`
	Git                  *ImageBuildGitSource `json:"git,omitempty"`
	BaseImage            string               `json:"baseImage,omitempty"`
	Script               string               `json:"script,omitempty"`
	Prewarm              bool                 `json:"prewarm,omitempty"`
	ExternalLabels       map[string]string    `json:"externalLabels,omitempty"`
}

// ImageBuildView projects ImageBuild status.
type ImageBuildView struct {
	Name           string            `json:"name"`
	Namespace      string            `json:"namespace"`
	OutputImage    string            `json:"outputImage,omitempty"`
	Phase          string            `json:"phase,omitempty"`
	Digest         string            `json:"digest,omitempty"`
	Images         []string          `json:"images,omitempty"`
	Message        string            `json:"message,omitempty"`
	StartTime      string            `json:"startTime,omitempty"`
	CompletionTime string            `json:"completionTime,omitempty"`
	PrewarmName    string            `json:"prewarmName,omitempty"`
	CreatedAt      string            `json:"createdAt,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// --- Models ---

// ModelCacheMountInfo describes the resolved zero-copy storage location of a cached model.
type ModelCacheMountInfo struct {
	Mode      string `json:"mode,omitempty"`
	ClaimName string `json:"claimName,omitempty"`
	SubPath   string `json:"subPath,omitempty"`
	HostPath  string `json:"hostPath,omitempty"`
}

// ModelView aggregates ModelArtifact / ModelRepository / ModelCache state.
type ModelView struct {
	Name         string               `json:"name"`
	Namespace    string               `json:"namespace"`
	Repository   string               `json:"repository,omitempty"`
	VersionTag   string               `json:"versionTag,omitempty"`
	ArtifactType string               `json:"artifactType,omitempty"`
	OCIDigest    string               `json:"ociDigest,omitempty"`
	OCIReference string               `json:"ociReference,omitempty"`
	Stage        string               `json:"stage,omitempty"`
	CacheState   string               `json:"cacheState"`
	CacheName    string               `json:"cacheName,omitempty"`
	MountSpec    *ModelCacheMountInfo `json:"mountSpec,omitempty"`
	CreatedAt    string               `json:"createdAt,omitempty"`
}

// ModelCacheRequest triggers or updates a ModelCache warmup job.
type ModelCacheRequest struct {
	Strategy            string `json:"strategy,omitempty" enum:"SharedFilesystem,NodeLocalNVMe,ImageVolume"`
	EnableP2P           bool   `json:"enableP2P,omitempty"`
	TTLHoursAfterUnused int    `json:"ttlHoursAfterUnused,omitempty"`
	CachePoolName       string `json:"cachePoolName,omitempty"`
	PVCName             string `json:"pvcName,omitempty"`
}

// ModelRegisterRequest registers an externally published OCI/ModelPack artifact
// so it can be cached, mounted, and referenced like an exported artifact.
type ModelRegisterRequest struct {
	Name           string            `json:"name"`
	Repository     string            `json:"repository"`
	VersionTag     string            `json:"versionTag,omitempty"`
	OCIDigest      string            `json:"ociDigest"`
	ArtifactType   string            `json:"artifactType,omitempty" enum:"FullWeight,LoRAAdapter,DraftModel"`
	Stage          string            `json:"stage,omitempty" enum:"Staging,Verified,Production"`
	Description    string            `json:"description,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// ModelExportRequest archives files from a PVC volume into ModelHub OCI registry.
type ModelExportRequest struct {
	Name             string            `json:"name,omitempty"`
	SourceVolume     string            `json:"sourceVolume"`
	SubPath          string            `json:"subPath,omitempty"`
	TargetArtifact   string            `json:"targetArtifact,omitempty"`
	TargetRepository string            `json:"targetRepository,omitempty"`
	VersionTag       string            `json:"versionTag,omitempty"`
	ArtifactType     string            `json:"artifactType,omitempty" enum:"FullWeight,LoRAAdapter,DraftModel"`
	InitialStage     string            `json:"initialStage,omitempty" enum:"Staging,Verified,Production"`
	IncludePatterns  []string          `json:"includePatterns,omitempty"`
	ExcludePatterns  []string          `json:"excludePatterns,omitempty"`
	ExternalLabels   map[string]string `json:"externalLabels,omitempty"`
}

// ModelExportView projects a ModelExport job.
type ModelExportView struct {
	Name             string            `json:"name"`
	Namespace        string            `json:"namespace"`
	SourceVolume     string            `json:"sourceVolume,omitempty"`
	TargetRepository string            `json:"targetRepository,omitempty"`
	VersionTag       string            `json:"versionTag,omitempty"`
	Phase            string            `json:"phase,omitempty"`
	ArtifactName     string            `json:"artifactName,omitempty"`
	ExportedDigest   string            `json:"exportedDigest,omitempty"`
	Message          string            `json:"message,omitempty"`
	CreatedAt        string            `json:"createdAt,omitempty"`
	ExternalLabels   map[string]string `json:"externalLabels,omitempty"`
}

// --- Distributed Training & Benchmarks ---

// TrainTaskCreateRequest submits a TrainTask with InstanceType, ModelCache, and Kueue expansion.
type TrainTaskCreateRequest struct {
	Name                    string            `json:"name"`
	Description             string            `json:"description,omitempty"`
	Runtime                 string            `json:"runtime,omitempty"`
	Image                   string            `json:"image"`
	Command                 []string          `json:"command"`
	WorkingDir              string            `json:"workingDir,omitempty"`
	Workers                 int               `json:"workers,omitempty"`
	InstanceType            string            `json:"instanceType,omitempty"`
	ResourcePool            string            `json:"resourcePool,omitempty"`
	Resources               *ResourceSpec     `json:"resources,omitempty"`
	Preemptible             bool              `json:"preemptible,omitempty"`
	QueueName               string            `json:"queueName,omitempty"`
	Env                     []EnvVarSpec      `json:"env,omitempty"`
	Volumes                 []VolumeMountSpec `json:"volumes,omitempty"`
	ModelMounts             []ModelMountSpec  `json:"modelMounts,omitempty"`
	MaxRetries              *int              `json:"maxRetries,omitempty"`
	MaxPreemptions          *int              `json:"maxPreemptions,omitempty"`
	MaxRuntimeSeconds       *int              `json:"maxRuntimeSeconds,omitempty"`
	QueueTimeoutSeconds     *int              `json:"queueTimeoutSeconds,omitempty"`
	AutoRestart             *bool             `json:"autoRestart,omitempty"`
	TTLSecondsAfterFinished *int              `json:"ttlSecondsAfterFinished,omitempty"`
	ExternalLabels          map[string]string `json:"externalLabels,omitempty"`
}

// TrainTaskView projects a TrainTask CR.
type TrainTaskView struct {
	Name           string            `json:"name"`
	Namespace      string            `json:"namespace"`
	Description    string            `json:"description,omitempty"`
	Image          string            `json:"image"`
	Workers        int               `json:"workers,omitempty"`
	InstanceType   string            `json:"instanceType,omitempty"`
	QueueName      string            `json:"queueName,omitempty"`
	DesiredState   string            `json:"desiredState,omitempty"`
	Phase          string            `json:"phase,omitempty"`
	Reason         string            `json:"reason,omitempty"`
	Message        string            `json:"message,omitempty"`
	RestartCount   int               `json:"restartCount,omitempty"`
	RunID          int               `json:"runID,omitempty"`
	Conditions     []ConditionView   `json:"conditions,omitempty"`
	CreatedAt      string            `json:"createdAt,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// SweepSpec defines hyperparameter search for TrainTaskGroup.
type SweepSpec struct {
	Strategy  string              `json:"strategy,omitempty" enum:"Grid,Random"`
	EnvKeys   []string            `json:"envKeys"`
	Values    map[string][]string `json:"values"`
	MaxTrials int                 `json:"maxTrials,omitempty"`
	Seed      int64               `json:"seed,omitempty"`
}

// TrainGroupMemberSpec specifies one explicit member in a TrainTaskGroup.
type TrainGroupMemberSpec struct {
	Name string                 `json:"name"`
	Spec TrainTaskCreateRequest `json:"spec"`
}

// TrainTaskGroupCreateRequest submits a TrainTaskGroup sweep or member batch.
type TrainTaskGroupCreateRequest struct {
	Name           string                  `json:"name"`
	MaxParallelism int                     `json:"maxParallelism,omitempty"`
	Template       *TrainTaskCreateRequest `json:"template,omitempty"`
	Sweep          *SweepSpec              `json:"sweep,omitempty"`
	Members        []TrainGroupMemberSpec  `json:"members,omitempty"`
	ExternalLabels map[string]string       `json:"externalLabels,omitempty"`
}

// TrainTaskTrialView summarizes one child trial of a TrainTaskGroup sweep.
type TrainTaskTrialView struct {
	Name         string `json:"name"`
	Phase        string `json:"phase,omitempty"`
	DesiredState string `json:"desiredState,omitempty"`
	Message      string `json:"message,omitempty"`
}

// TrainTaskGroupView projects a TrainTaskGroup CR.
type TrainTaskGroupView struct {
	Name           string               `json:"name"`
	Namespace      string               `json:"namespace"`
	Phase          string               `json:"phase,omitempty"`
	TotalTasks     int                  `json:"totalTasks,omitempty"`
	RunningTasks   int                  `json:"runningTasks,omitempty"`
	SucceededTasks int                  `json:"succeededTasks,omitempty"`
	FailedTasks    int                  `json:"failedTasks,omitempty"`
	QueuedTasks    int                  `json:"queuedTasks,omitempty"`
	Conditions     []ConditionView      `json:"conditions,omitempty"`
	Trials         []TrainTaskTrialView `json:"trials,omitempty"`
	CreatedAt      string               `json:"createdAt,omitempty"`
	ExternalLabels map[string]string    `json:"externalLabels,omitempty"`
}

// BenchmarkCreateRequest submits a BenchmarkSuite with optional preset defaults.
type BenchmarkCreateRequest struct {
	Name           string            `json:"name"`
	Preset         string            `json:"preset,omitempty" enum:"nccl,storage"`
	Nodes          int               `json:"nodes,omitempty"`
	WorkerCounts   []int             `json:"workerCounts,omitempty"`
	InstanceType   string            `json:"instanceType,omitempty"`
	ResourcePool   string            `json:"resourcePool,omitempty"`
	Resources      *ResourceSpec     `json:"resources,omitempty"`
	Image          string            `json:"image,omitempty"`
	Command        []string          `json:"command,omitempty"`
	Env            []EnvVarSpec      `json:"env,omitempty"`
	Volumes        []VolumeMountSpec `json:"volumes,omitempty"`
	QueueName      string            `json:"queueName,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// BenchmarkView projects a BenchmarkSuite CR.
type BenchmarkView struct {
	Name           string            `json:"name"`
	Namespace      string            `json:"namespace"`
	Image          string            `json:"image"`
	InstanceType   string            `json:"instanceType,omitempty"`
	WorkerCounts   []int             `json:"workerCounts,omitempty"`
	Phase          string            `json:"phase,omitempty"`
	CurrentWorkers int               `json:"currentWorkers,omitempty"`
	BestMetric     map[string]any    `json:"bestMetric,omitempty"`
	Conditions     []ConditionView   `json:"conditions,omitempty"`
	CreatedAt      string            `json:"createdAt,omitempty"`
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// --- InferenceServices & MaaS 5-in-1 Composition ---

// InferenceAutoscalingSpec configures KEDA autoscaling on InferenceService.
type InferenceAutoscalingSpec struct {
	MinReplicas                    *int `json:"minReplicas,omitempty"`
	MaxReplicas                    int  `json:"maxReplicas"`
	ScaleUpQueueDepthThreshold     int  `json:"scaleUpQueueDepthThreshold,omitempty"`
	ScaleUpKVCacheThresholdPercent int  `json:"scaleUpKVCacheThresholdPercent,omitempty"`
	StabilizationWindowSeconds     int  `json:"stabilizationWindowSeconds,omitempty"`
}

// InferenceRouteSpec configures the projected ModelRoute companion CR.
type InferenceRouteSpec struct {
	Enabled          bool   `json:"enabled"`
	ModelName        string `json:"modelName,omitempty"`
	Visibility       string `json:"visibility,omitempty" enum:"Public,TenantPrivate"`
	GatewayName      string `json:"gatewayName,omitempty"`
	GatewayNamespace string `json:"gatewayNamespace,omitempty"`
	RequireAuth      bool   `json:"requireAuth,omitempty"`
}

// InferenceRateLimitSpec configures the projected TokenRateLimitPolicy companion CR.
type InferenceRateLimitSpec struct {
	Enabled                   bool   `json:"enabled"`
	DefaultTier               string `json:"defaultTier,omitempty"`
	RequestsPerMinute         int    `json:"requestsPerMinute,omitempty"`
	TokensPerMinute           int    `json:"tokensPerMinute,omitempty"`
	MaxConcurrentStreams      int    `json:"maxConcurrentStreams,omitempty"`
	MaxOutputTokensPerRequest int    `json:"maxOutputTokensPerRequest,omitempty"`
}

// InferenceLoRASpec configures one projected LoRABinding companion CR.
type InferenceLoRASpec struct {
	Name              string `json:"name,omitempty"`
	ArtifactName      string `json:"artifactName"`
	ArtifactNamespace string `json:"artifactNamespace,omitempty"`
	ExposedModelName  string `json:"exposedModelName"`
}

// InferenceCreateRequest creates or patches a composed InferenceService bundle.
type InferenceCreateRequest struct {
	Name                 string                    `json:"name"`
	DisplayName          string                    `json:"displayName,omitempty"`
	Engine               string                    `json:"engine,omitempty" enum:"vllm,sglang,triton"`
	Image                string                    `json:"image"`
	ExtraArgs            []string                  `json:"extraArgs,omitempty"`
	Env                  []EnvVarSpec              `json:"env,omitempty"`
	MaxModelLen          int                       `json:"maxModelLen,omitempty"`
	GPUMemoryUtilization string                    `json:"gpuMemoryUtilization,omitempty"`
	InstanceType         string                    `json:"instanceType,omitempty"`
	ResourcePool         string                    `json:"resourcePool,omitempty"`
	Resources            *ResourceSpec             `json:"resources,omitempty"`
	Preemptible          bool                      `json:"preemptible,omitempty"`
	QueueName            string                    `json:"queueName,omitempty"`
	Replicas             *int                      `json:"replicas,omitempty"`
	WorkersPerReplica    int                       `json:"workersPerReplica,omitempty"`
	TensorParallelSize   int                       `json:"tensorParallelSize,omitempty"`
	PipelineParallelSize int                       `json:"pipelineParallelSize,omitempty"`
	TopologyMode         string                    `json:"topologyMode,omitempty" enum:"Auto,SingleNode,MultiNode,Disaggregated"`
	ModelMounts          []ModelMountSpec          `json:"modelMounts,omitempty"`
	Volumes              []VolumeMountSpec         `json:"volumes,omitempty"`
	Autoscaling          *InferenceAutoscalingSpec `json:"autoscaling,omitempty"`
	Route                *InferenceRouteSpec       `json:"route,omitempty"`
	RateLimit            *InferenceRateLimitSpec   `json:"rateLimit,omitempty"`
	LoRAAdapters         []InferenceLoRASpec       `json:"loraAdapters,omitempty"`
	ExternalLabels       map[string]string         `json:"externalLabels,omitempty"`
}

// InferenceScaleRequest scales an InferenceService's replica count.
type InferenceScaleRequest struct {
	Replicas int `json:"replicas"`
}

// InferenceRolloutRequest advances a RolloutChannel or rollout strategy action.
type InferenceRolloutRequest struct {
	Action              string `json:"action,omitempty"`
	Strategy            string `json:"strategy,omitempty" enum:"RollingUpdate,Canary,ManualBatch"`
	CanaryWeight        *int   `json:"canaryWeight,omitempty"`
	TrainTaskName       string `json:"trainTaskName,omitempty"`
	TargetPolicyVersion string `json:"targetPolicyVersion,omitempty"`
	Protocol            string `json:"protocol,omitempty" enum:"nccl-rdma,nixl-rdma"`
}

// InferenceView aggregates InferenceService status plus ModelRoute, rate limits, and LoRAs.
type InferenceView struct {
	Name               string                  `json:"name"`
	Namespace          string                  `json:"namespace"`
	DisplayName        string                  `json:"displayName,omitempty"`
	Engine             string                  `json:"engine,omitempty"`
	Image              string                  `json:"image,omitempty"`
	InstanceType       string                  `json:"instanceType,omitempty"`
	DesiredState       string                  `json:"desiredState,omitempty"`
	Phase              string                  `json:"phase,omitempty"`
	DesiredReplicas    int                     `json:"desiredReplicas,omitempty"`
	ReadyReplicas      int                     `json:"readyReplicas,omitempty"`
	InferencePoolName  string                  `json:"inferencePoolName,omitempty"`
	EPPServiceEndpoint string                  `json:"eppServiceEndpoint,omitempty"`
	URL                string                  `json:"url,omitempty"`
	Route              *InferenceRouteSpec     `json:"route,omitempty"`
	RateLimit          *InferenceRateLimitSpec `json:"rateLimit,omitempty"`
	LoRAAdapters       []InferenceLoRASpec     `json:"loraAdapters,omitempty"`
	Conditions         []ConditionView         `json:"conditions,omitempty"`
	Message            string                  `json:"message,omitempty"`
	CreatedAt          string                  `json:"createdAt,omitempty"`
	ExternalLabels     map[string]string       `json:"externalLabels,omitempty"`
}

// --- Metering Usage & Workload Diagnose ---

// UsageMetrics reports aggregated resource consumption over a time window.
type UsageMetrics struct {
	CPUCoreHours    float64 `json:"cpuCoreHours"`
	MemoryGiBHours  float64 `json:"memoryGiBHours"`
	GPUHours        float64 `json:"gpuHours"`
	RDMAHours       float64 `json:"rdmaHours"`
	StorageGiBHours float64 `json:"storageGiBHours"`
	RunningHours    float64 `json:"runningHours"`
	EstimatedCost   float64 `json:"estimatedCost,omitempty"`
}

// UsageBucket groups UsageMetrics by workload, kind, or instanceType.
type UsageBucket struct {
	Key     string       `json:"key"`
	Kind    string       `json:"kind,omitempty"`
	Metrics UsageMetrics `json:"metrics"`
	Records int          `json:"records"`
}

// UsageQueryResponse returns namespace metering aggregation.
type UsageQueryResponse struct {
	Namespace   string        `json:"namespace"`
	From        string        `json:"from,omitempty"`
	To          string        `json:"to,omitempty"`
	GroupBy     string        `json:"groupBy"`
	Totals      UsageMetrics  `json:"totals"`
	Buckets     []UsageBucket `json:"buckets"`
	RecordCount int           `json:"recordCount"`
}

// QueueDiagnosis summarizes Kueue admission state for a workload.
type QueueDiagnosis struct {
	WorkloadName string `json:"workloadName"`
	QueueName    string `json:"queueName,omitempty"`
	Admitted     bool   `json:"admitted"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
}

// ContainerDiagnosis summarizes one container's runtime & termination state.
type ContainerDiagnosis struct {
	Name             string   `json:"name"`
	Ready            bool     `json:"ready"`
	RestartCount     int32    `json:"restartCount"`
	State            string   `json:"state,omitempty"`
	Reason           string   `json:"reason,omitempty"`
	ExitCode         *int32   `json:"exitCode,omitempty"`
	PreviousCrashLog []string `json:"previousCrashLog,omitempty"`
}

// PodDiagnosis summarizes an owned Pod in the workload tree.
type PodDiagnosis struct {
	Name       string               `json:"name"`
	NodeName   string               `json:"nodeName,omitempty"`
	Phase      string               `json:"phase"`
	Reason     string               `json:"reason,omitempty"`
	Message    string               `json:"message,omitempty"`
	Containers []ContainerDiagnosis `json:"containers,omitempty"`
}

// EventDiagnosis captures a Warning event on the workload resource tree.
type EventDiagnosis struct {
	InvolvedKind string `json:"involvedKind,omitempty"`
	InvolvedName string `json:"involvedName,omitempty"`
	Reason       string `json:"reason,omitempty"`
	Message      string `json:"message,omitempty"`
	Count        int32  `json:"count,omitempty"`
	LastSeen     string `json:"lastSeen,omitempty"`
}

// DiagnoseResponse provides 4-dimensional troubleshooting context for any workload.
type DiagnoseResponse struct {
	Kind       string           `json:"kind"`
	Name       string           `json:"name"`
	Namespace  string           `json:"namespace"`
	Phase      string           `json:"phase,omitempty"`
	Reason     string           `json:"reason,omitempty"`
	Message    string           `json:"message,omitempty"`
	Conditions []ConditionView  `json:"conditions,omitempty"`
	Queue      *QueueDiagnosis  `json:"queue,omitempty"`
	Pods       []PodDiagnosis   `json:"pods,omitempty"`
	Events     []EventDiagnosis `json:"events,omitempty"`
	Hints      []string         `json:"hints,omitempty"`
}
