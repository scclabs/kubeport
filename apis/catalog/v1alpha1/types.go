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

// CatalogVisibility controls who can read a catalogue entry.
// +kubebuilder:validation:Enum=public;workspace
type CatalogVisibility string

const (
	// VisibilityPublic is readable by every tenant.
	VisibilityPublic CatalogVisibility = "public"
	// VisibilityWorkspace is readable only by the owning tenant.
	VisibilityWorkspace CatalogVisibility = "workspace"
)

// Model is a model family with versioned weights.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=mdl,categories=kubeport
// +kubebuilder:printcolumn:name="Visibility",type=string,JSONPath=`.spec.visibility`
// +kubebuilder:printcolumn:name="Latest",type=string,JSONPath=`.status.latestVersion`
// +kubebuilder:printcolumn:name="Versions",type=integer,JSONPath=`.status.versionCount`
type Model struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModelSpec   `json:"spec,omitempty"`
	Status ModelStatus `json:"status,omitempty"`
}

// ModelSpec declares a model family entry.
type ModelSpec struct {
	// DisplayName is the console label.
	DisplayName string `json:"displayName"`
	// Workspace is the owning tenant (required when visibility is workspace).
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// Visibility is public | workspace.
	// +kubebuilder:default=workspace
	Visibility CatalogVisibility `json:"visibility,omitempty"`
	// Family groups related weights, e.g. "Qwen2.5".
	// +optional
	Family string `json:"family,omitempty"`
	// Modalities lists io modes: text | image | audio | video.
	// +optional
	Modalities []string `json:"modalities,omitempty"`
	// ParameterCount is the advertised parameter count, e.g. "72B".
	// +optional
	ParameterCount string `json:"parameterCount,omitempty"`
	// Description is the markdown summary.
	// +optional
	Description string `json:"description,omitempty"`
	// License is the upstream license identifier.
	// +optional
	License string `json:"license,omitempty"`
	// Tags are free-form search facets.
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// ModelStatus summarizes the family's versions.
type ModelStatus struct {
	// +optional
	LatestVersion string `json:"latestVersion,omitempty"`
	// +optional
	VersionCount int32 `json:"versionCount,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type ModelList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Model `json:"items"`
}

// ModelVersion pins one set of weights and its mount recipe.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=modelv,categories=kubeport
// +kubebuilder:printcolumn:name="Model",type=string,JSONPath=`.spec.model`
// +kubebuilder:printcolumn:name="Source",type=string,JSONPath=`.spec.source`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type ModelVersion struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ModelVersionSpec   `json:"spec,omitempty"`
	Status ModelVersionStatus `json:"status,omitempty"`
}

// +kubebuilder:validation:Enum=HF;S3;SharedVolume;OCI
type ArtifactSourceType string

const (
	// SourceHF pulls from Hugging Face.
	SourceHF ArtifactSourceType = "HF"
	// SourceS3 pulls from an S3-compatible bucket.
	SourceS3 ArtifactSourceType = "S3"
	// SourceSharedVolume references content already on a SharedVolume.
	SourceSharedVolume ArtifactSourceType = "SharedVolume"
	// SourceOCI references weights shipped as an OCI artifact.
	SourceOCI ArtifactSourceType = "OCI"
)

// ModelVersionSpec pins weights to a source and a mount location.
type ModelVersionSpec struct {
	// Model is the owning Model object name.
	Model string `json:"model"`
	// Version is the human version label, e.g. "v1" or "Q4_K_M".
	Version string `json:"version"`
	// SourceType selects the origin of the weights.
	SourceType ArtifactSourceType `json:"sourceType"`
	// Source is the origin reference (repo id, s3 URI, OCI ref).
	Source string `json:"source"`
	// Revision is the upstream commit / tag to pin.
	// +optional
	Revision string `json:"revision,omitempty"`
	// MountPath is where workloads find the weights once materialized.
	// +kubebuilder:default=/mnt/models
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SharedVolume places the content on this SharedVolume.
	// +optional
	SharedVolume string `json:"sharedVolume,omitempty"`
	// SizeGiB is the weight size.
	// +optional
	SizeGiB int32 `json:"sizeGiB,omitempty"`
	// Format is safetensors | gguf | onnx | huggingface.
	// +kubebuilder:validation:Enum=safetensors;gguf;onnx;huggingface
	// +optional
	Format string `json:"format,omitempty"`
	// PullPolicy is Always | IfNotPresent.
	// +kubebuilder:validation:Enum=Always;IfNotPresent
	// +kubebuilder:default=IfNotPresent
	// +optional
	PullPolicy string `json:"pullPolicy,omitempty"`
}

// ModelVersionStatus reports materialization.
type ModelVersionStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ResolvedRevision string `json:"resolvedRevision,omitempty"`
	// +optional
	SizeBytes int64 `json:"sizeBytes,omitempty"`
	// +optional
	MaterializedPath string `json:"materializedPath,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type ModelVersionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ModelVersion `json:"items"`
}

// Dataset is a training dataset family with versioned snapshots.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=ds,categories=kubeport
// +kubebuilder:printcolumn:name="Visibility",type=string,JSONPath=`.spec.visibility`
// +kubebuilder:printcolumn:name="Latest",type=string,JSONPath=`.status.latestVersion`
type Dataset struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DatasetSpec   `json:"spec,omitempty"`
	Status DatasetStatus `json:"status,omitempty"`
}

// DatasetSpec declares a dataset family, including RL trajectory corpora.
type DatasetSpec struct {
	// DisplayName is the console label.
	DisplayName string `json:"displayName"`
	// Workspace is the owning tenant (required when visibility is workspace).
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// Visibility is public | workspace.
	// +kubebuilder:default=workspace
	Visibility CatalogVisibility `json:"visibility,omitempty"`
	// Kind is pretrain | sft | rl-trajectory | eval | raw.
	// +kubebuilder:validation:Enum=pretrain;sft;rl-trajectory;eval;raw
	// +kubebuilder:default=sft
	Kind string `json:"kind,omitempty"`
	// Task is the task family, e.g. "code" or "math".
	// +optional
	Task string `json:"task,omitempty"`
	// Description is the markdown summary.
	// +optional
	Description string `json:"description,omitempty"`
	// Tags are free-form search facets.
	// +optional
	Tags []string `json:"tags,omitempty"`
}

// DatasetStatus summarizes versions.
type DatasetStatus struct {
	// +optional
	LatestVersion string `json:"latestVersion,omitempty"`
	// +optional
	VersionCount int32 `json:"versionCount,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type DatasetList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Dataset `json:"items"`
}

// DatasetVersion pins one dataset snapshot.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=dsv,categories=kubeport
// +kubebuilder:printcolumn:name="Dataset",type=string,JSONPath=`.spec.dataset`
// +kubebuilder:printcolumn:name="Samples",type=integer,JSONPath=`.status.samples`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
type DatasetVersion struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   DatasetVersionSpec   `json:"spec,omitempty"`
	Status DatasetVersionStatus `json:"status,omitempty"`
}

// DatasetVersionSpec pins a dataset snapshot to a source and mount location.
type DatasetVersionSpec struct {
	// Dataset is the owning Dataset object name.
	Dataset string `json:"dataset"`
	// Version is the human version label.
	Version string `json:"version"`
	// SourceType selects the origin.
	SourceType ArtifactSourceType `json:"sourceType"`
	// Source is the origin reference.
	Source string `json:"source"`
	// Revision pins the upstream revision.
	// +optional
	Revision string `json:"revision,omitempty"`
	// MountPath is where workloads find the data once materialized.
	// +kubebuilder:default=/mnt/datasets
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SharedVolume places the content on this SharedVolume.
	// +optional
	SharedVolume string `json:"sharedVolume,omitempty"`
	// Format is parquet | jsonl | webdataset | arrow.
	// +kubebuilder:validation:Enum=parquet;jsonl;webdataset;arrow
	// +optional
	Format string `json:"format,omitempty"`
	// SizeGiB is the snapshot size.
	// +optional
	SizeGiB int32 `json:"sizeGiB,omitempty"`
	// Checksum is the sha256 of the manifest, enabling dedup across regions.
	// +optional
	Checksum string `json:"checksum,omitempty"`
}

// DatasetVersionStatus reports materialization.
type DatasetVersionStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	Samples int64 `json:"samples,omitempty"`
	// +optional
	SizeBytes int64 `json:"sizeBytes,omitempty"`
	// +optional
	MaterializedPath string `json:"materializedPath,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type DatasetVersionList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []DatasetVersion `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&Model{}, &ModelList{},
		&ModelVersion{}, &ModelVersionList{},
		&Dataset{}, &DatasetList{},
		&DatasetVersion{}, &DatasetVersionList{},
	)
}
