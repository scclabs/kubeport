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

// ClusterImage is one publicly curated image built and cached inside a cluster.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=ci,categories=kubeport
// +kubebuilder:printcolumn:name="Image",type=string,JSONPath=`.spec.image`
// +kubebuilder:printcolumn:name="Scopes",type=string,JSONPath=`.spec.scopes`
// +kubebuilder:printcolumn:name="Warm",type=boolean,JSONPath=`.spec.warmup.enabled`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`
type ClusterImage struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ClusterImageSpec   `json:"spec,omitempty"`
	Status ClusterImageStatus `json:"status,omitempty"`
}

// ClusterImageSpec describes a catalogue entry.
type ClusterImageSpec struct {
	// DisplayName is the console label.
	DisplayName string `json:"displayName"`
	// Image is the fully qualified reference, digest-pinned when possible.
	Image string `json:"image"`
	// Scopes lists the workloads allowed to use it: devbox | train |
	// infer | rl | sandbox. An empty list means every scope.
	// +optional
	Scopes []string `json:"scopes,omitempty"`
	// Category groups the entry in the catalogue, e.g. "PyTorch" or "vLLM".
	// +optional
	Category string `json:"category,omitempty"`
	// Description is the markdown summary shown in the catalogue.
	// +optional
	Description string `json:"description,omitempty"`
	// Warmup keeps a node-local cache so first-start latency stays flat.
	// +optional
	Warmup ImageWarmupSpec `json:"warmup,omitempty"`
	// Registry points at the ImageRegistry objects that mirror this image.
	// +optional
	Registries []string `json:"registries,omitempty"`
	// DefaultEntrypoint / DefaultCommand are applied when a workload omits them.
	// +optional
	DefaultEntrypoint []string `json:"defaultEntrypoint,omitempty"`
	// +optional
	DefaultCommand []string `json:"defaultCommand,omitempty"`
	// RecommendedInstanceTypes helps the console preselect a flavor.
	// +optional
	RecommendedInstanceTypes []string `json:"recommendedInstanceTypes,omitempty"`
}

// ImageWarmupSpec requests agentless node pre-warming of an image.
type ImageWarmupSpec struct {
	// Enabled turns node pre-warming on.
	// +kubebuilder:default=false
	Enabled bool `json:"enabled,omitempty"`
	// NodeSelector restricts which nodes receive the pre-pull.
	// +optional
	NodeSelector map[string]string `json:"nodeSelector,omitempty"`
	// Cron re-syncs the cache on a schedule expressed in standard 5-field cron.
	// +optional
	Cron string `json:"cron,omitempty"`
}

// ClusterImageStatus reports digests and warm coverage.
type ClusterImageStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// Digest is the resolved image digest.
	// +optional
	Digest string `json:"digest,omitempty"`
	// SizeBytes is the compressed image size.
	// +optional
	SizeBytes int64 `json:"sizeBytes,omitempty"`
	// WarmNodes / TotalNodes report pre-pull coverage.
	// +optional
	WarmNodes int32 `json:"warmNodes,omitempty"`
	// +optional
	TotalNodes int32 `json:"totalNodes,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type ClusterImageList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ClusterImage `json:"items"`
}

// ImageRegistry is one Harbor instance registered as an image source.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=reg,categories=kubeport
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.spec.host`
// +kubebuilder:printcolumn:name="Default",type=boolean,JSONPath=`.spec.default`
type ImageRegistry struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ImageRegistrySpec   `json:"spec,omitempty"`
	Status ImageRegistryStatus `json:"status,omitempty"`
}

// ImageRegistrySpec is the connection contract for a registry.
type ImageRegistrySpec struct {
	// Host is the registry endpoint, e.g. harbor.example.com.
	Host string `json:"host"`
	// Insecure skips TLS verification (on-prem Harbor without a CA).
	// +optional
	Insecure bool `json:"insecure,omitempty"`
	// AdminSecretRef references the service-account credential secret.
	// +optional
	AdminSecretRef string `json:"adminSecretRef,omitempty"`
	// Default marks the registry used when a workload names none. Exactly one
	// registry should be default; kubeport defaults to the registry named "default".
	// +optional
	Default bool `json:"default,omitempty"`
	// Replicas lists peer registries this one syncs to.
	// +optional
	Replicas []ImageRegistryPeer `json:"replicas,omitempty"`
}

// ImageRegistryPeer is a replication target.
type ImageRegistryPeer struct {
	Name      string `json:"name"`
	Host      string `json:"host"`
	SecretRef string `json:"secretRef,omitempty"`
}

// ImageRegistryStatus reports reachability and capacity.
type ImageRegistryStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type ImageRegistryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ImageRegistry `json:"items"`
}

// ImageRepository is a per-tenant Harbor project with quota and retention.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=repo,categories=kubeport
// +kubebuilder:printcolumn:name="Registry",type=string,JSONPath=`.spec.registry`
// +kubebuilder:printcolumn:name="Project",type=string,JSONPath=`.spec.project`
// +kubebuilder:printcolumn:name="QuotaGiB",type=integer,JSONPath=`.spec.quotaGiB`
type ImageRepository struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ImageRepositorySpec   `json:"spec,omitempty"`
	Status ImageRepositoryStatus `json:"status,omitempty"`
}

// ImageRepositorySpec declares a tenant project on a registry.
type ImageRepositorySpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// Registry is the ImageRegistry object name.
	Registry string `json:"registry"`
	// Project is the Harbor project name; defaults to the workspace name.
	Project string `json:"project"`
	// QuotaGiB caps storage usage (0 means the registry default).
	// +kubebuilder:validation:Minimum=0
	// +optional
	QuotaGiB int32 `json:"quotaGiB,omitempty"`
	// RetentionDays purges tags older than this many days (0 keeps everything).
	// +kubebuilder:validation:Minimum=0
	// +optional
	RetentionDays int32 `json:"retentionDays,omitempty"`
	// Public makes the project anonymously readable.
	// +optional
	Public bool `json:"public,omitempty"`
}

// ImageRepositoryStatus reports quota usage and the generated credentials.
type ImageRepositoryStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	UsedGiB int32 `json:"usedGiB,omitempty"`
	// PullSecretName is the materialized in-namespace pull secret.
	// +optional
	PullSecretName string `json:"pullSecretName,omitempty"`
	// RobotAccount is the Harbor robot account name bound to the tenant.
	// +optional
	RobotAccount string `json:"robotAccount,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type ImageRepositoryList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ImageRepository `json:"items"`
}

// +kubebuilder:validation:Enum=BuildKit;Snapshot;Import;Commit;BaseImageScript
type ImageBuildMode string

const (
	// BuildModeBuildKit runs a Buildfile inside the tenant "-build" namespace.
	BuildModeBuildKit ImageBuildMode = "BuildKit"
	// BuildModeSnapshot exports a devbox system disk as an image.
	BuildModeSnapshot ImageBuildMode = "Snapshot"
	// BuildModeImport pulls and mirrors an external image from another registry.
	BuildModeImport ImageBuildMode = "Import"
	// BuildModeCommit commits a running workload's rootfs via the commit helper.
	BuildModeCommit ImageBuildMode = "Commit"
	// BuildModeBaseImageScript synthesizes a Dockerfile from BaseImage + BuildScript.
	BuildModeBaseImageScript ImageBuildMode = "BaseImageScript"
)

// ImageBuild executes one of the image production modes.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ib,categories=kubeport
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.status.image`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Started",type=date,JSONPath=`.status.startTime`
type ImageBuild struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ImageBuildSpec   `json:"spec,omitempty"`
	Status ImageBuildStatus `json:"status,omitempty"`
}

// ImageBuildSpec is a declarative, resumable image production request.
type ImageBuildSpec struct {
	// Workspace is the owning tenant (also selects the "-build" namespace).
	Workspace string `json:"workspace"`
	// Mode selects the production path.
	Mode ImageBuildMode `json:"mode"`
	// TargetImage is the destination reference, e.g. harbor.example.com/acme/train:v3.
	TargetImage string `json:"targetImage"`
	// Registry is the ImageRegistry used to push the result.
	// +optional
	Registry string `json:"registry,omitempty"`
	// BaseImage is the starting image (BuildKit / Import / BaseImageScript modes).
	// +optional
	BaseImage string `json:"baseImage,omitempty"`
	// BuildScript is the shell script executed on top of BaseImage in BaseImageScript mode.
	// +optional
	BuildScript string `json:"buildScript,omitempty"`
	// BuildContext is the source of the build context (BuildKit mode).
	// +optional
	BuildContext *ImageBuildContext `json:"buildContext,omitempty"`
	// SourceRef names the devbox / workload being snapshotted (Snapshot / Commit).
	// +optional
	SourceRef string `json:"sourceRef,omitempty"`
	// InstanceType is the build instance flavor.
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// ReplicateTo mirrors the result to these registries after success.
	// +optional
	ReplicateTo []string `json:"replicateTo,omitempty"`
	// Platform is the target platform, e.g. linux/amd64.
	// +optional
	Platform string `json:"platform,omitempty"`
	// TimeoutSeconds hard-bounds a build run.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=3600
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
}

// ImageBuildContext retrieves the build context from git, PVC or inline files.
type ImageBuildContext struct {
	// Type is one of Git | PVC | Inline.
	// +kubebuilder:validation:Enum=Git;PVC;Inline
	Type string `json:"type"`
	// GitURL / GitRef for Type=Git.
	// +optional
	GitURL string `json:"gitURL,omitempty"`
	// +optional
	GitRef string `json:"gitRef,omitempty"`
	// PVCName / SubPath for Type=PVC.
	// +optional
	PVCName string `json:"pvcName,omitempty"`
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// Dockerfile is the relative path to the build file.
	// +kubebuilder:default=Dockerfile
	// +optional
	Dockerfile string `json:"dockerfile,omitempty"`
	// InlineFiles holds small contexts directly in the object.
	// +optional
	InlineFiles map[string]string `json:"inlineFiles,omitempty"`
}

// ImageBuildStatus is the build lifecycle and result.
type ImageBuildStatus struct {
	// Phase is Pending | Building | Succeeded | Failed | Canceled.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Image is the digest-pinned result reference.
	// +optional
	Image string `json:"image,omitempty"`
	// +optional
	Digest string `json:"digest,omitempty"`
	// +optional
	SizeBytes int64 `json:"sizeBytes,omitempty"`
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`
	// LogTail is the last chunk of build output, surfaced to kpctl on failure.
	// +optional
	LogTail string `json:"logTail,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type ImageBuildList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ImageBuild `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&ClusterImage{}, &ClusterImageList{},
		&ImageRegistry{}, &ImageRegistryList{},
		&ImageRepository{}, &ImageRepositoryList{},
		&ImageBuild{}, &ImageBuildList{},
	)
}
