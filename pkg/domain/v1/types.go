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

// Package v1 defines strongly typed management, catalog, troubleshooting, and
// data-plane session DTOs for KubePort's stateless API gateway and OpenAPI 3.1
// contract. Business workload CRUD uses native Kubernetes CRDs via /v1/k8s/...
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
}

// CapabilitiesResponse describes installed operator modules and enabled
// gateway management/troubleshooting features for dynamic client/MCP adaptation.
type CapabilitiesResponse struct {
	Cluster  string           `json:"cluster"`
	Modules  map[string]bool  `json:"modules"`
	Features map[string]bool  `json:"features"`
	Defaults PlatformDefaults `json:"defaults"`
}

// StorageClassOption optionally curates one StorageClass in the Helm-declared
// allowlist. An empty class list exposes every cluster StorageClass.
type StorageClassOption struct {
	Name        string   `json:"name" yaml:"name"`
	DisplayName string   `json:"displayName,omitempty" yaml:"displayName,omitempty"`
	AccessModes []string `json:"accessModes,omitempty" yaml:"accessModes,omitempty"`
}

// StorageCatalogConfig is the optional storage catalog allowlist sourced from
// the Helm-managed kp-storage-config ConfigMap.
type StorageCatalogConfig struct {
	Classes []StorageClassOption `json:"classes,omitempty" yaml:"classes,omitempty"`
}

// ConditionView mirrors a standard Kubernetes condition in diagnostic views.
type ConditionView struct {
	Type    string `json:"type"`
	Status  string `json:"status"`
	Reason  string `json:"reason,omitempty"`
	Message string `json:"message,omitempty"`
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
	SupportedAccessModes []string `json:"supportedAccessModes,omitempty"`
	DefaultAccessMode    string   `json:"defaultAccessMode,omitempty"`
	AllowVolumeExpansion bool     `json:"allowVolumeExpansion"`
	VolumeBindingMode    string   `json:"volumeBindingMode,omitempty"`
	ReclaimPolicy        string   `json:"reclaimPolicy,omitempty"`
	IsDefault            bool     `json:"isDefault"`
	IsDefaultShared      bool     `json:"isDefaultShared,omitempty"`
}

// StorageClassListResponse lists the storage catalog visible to the caller.
type StorageClassListResponse struct {
	Items []StorageClassView `json:"items"`
	Total int                `json:"total"`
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
