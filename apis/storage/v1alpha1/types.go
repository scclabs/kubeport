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

// +kubebuilder:validation:Enum=Lustre;GPFS;NFS;Local
type SharedVolumeBackend string

const (
	// BackendLustre is a Lustre parallel filesystem export.
	BackendLustre SharedVolumeBackend = "Lustre"
	// BackendGPFS is an IBM Storage Scale (GPFS) export.
	BackendGPFS SharedVolumeBackend = "GPFS"
	// BackendNFS is a plain NFS export.
	BackendNFS SharedVolumeBackend = "NFS"
	// BackendLocal is node-local NVMe aggregated by the CSI driver.
	BackendLocal SharedVolumeBackend = "Local"
)

// SharedVolume declares one cluster-wide high-performance shared filesystem.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=sv,categories=kubeport
// +kubebuilder:printcolumn:name="Backend",type=string,JSONPath=`.spec.backend`
// +kubebuilder:printcolumn:name="Class",type=string,JSONPath=`.spec.storageClassName`
// +kubebuilder:printcolumn:name="Capacity",type=string,JSONPath=`.status.capacity`
type SharedVolume struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SharedVolumeSpec   `json:"spec,omitempty"`
	Status SharedVolumeStatus `json:"status,omitempty"`
}

// SharedVolumeSpec is the parallel-storage export contract.
type SharedVolumeSpec struct {
	// DisplayName is the console label, e.g. "全闪并行存储 (Lustre)".
	DisplayName string `json:"displayName"`
	// Backend selects the filesystem driver.
	Backend SharedVolumeBackend `json:"backend"`
	// StorageClassName is the CSI StorageClass backing the volume.
	StorageClassName string `json:"storageClassName"`
	// MountPath is the conventional in-pod mount path, e.g. /mnt/shared.
	// +kubebuilder:default=/mnt/shared
	MountPath string `json:"mountPath,omitempty"`
	// Capacity is the advertised total capacity, e.g. "500Ti".
	// +optional
	Capacity string `json:"capacity,omitempty"`
	// Endpoints are the filesystem servers / MGS endpoints.
	// +optional
	Endpoints []string `json:"endpoints,omitempty"`
	// ReadOnly mounts the volume for every consumer.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
	// AllowedWorkspaces restricts which tenants may mount it (empty = all).
	// +optional
	AllowedWorkspaces []string `json:"allowedWorkspaces,omitempty"`
	// SubPathTemplate generates a per-tenant sub directory, e.g. "/tenants/{workspace}".
	// +optional
	SubPathTemplate string `json:"subPathTemplate,omitempty"`
}

// SharedVolumeStatus reports observed mount and capacity state.
type SharedVolumeStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	Capacity string `json:"capacity,omitempty"`
	// +optional
	Used string `json:"used,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type SharedVolumeList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SharedVolume `json:"items"`
}

// +kubebuilder:validation:Enum=pvc;hostpath
type CloudDiskType string

// CloudDisk is a personal persistent disk attached to devboxes and workloads.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=disk,categories=kubeport
// +kubebuilder:printcolumn:name="Size",type=string,JSONPath=`.spec.size`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Bound",type=string,JSONPath=`.status.boundTo`
type CloudDisk struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   CloudDiskSpec   `json:"spec,omitempty"`
	Status CloudDiskStatus `json:"status,omitempty"`
}

// CloudDiskSpec declares a persistent personal disk.
type CloudDiskSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// Owner is the human account the disk belongs to.
	// +optional
	Owner string `json:"owner,omitempty"`
	// Size is the requested capacity, e.g. "1Ti".
	Size string `json:"size"`
	// StorageClassName is the backing class; empty means the platform default.
	// +optional
	StorageClassName string `json:"storageClassName,omitempty"`
	// Type is pvc | hostpath.
	// +kubebuilder:default=pvc
	// +optional
	Type CloudDiskType `json:"type,omitempty"`
	// MountPath is the conventional in-pod mount path.
	// +kubebuilder:default=/mnt/disk
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// DeleteWithOwner removes the disk when the owning devbox is deleted.
	// +optional
	DeleteWithOwner bool `json:"deleteWithOwner,omitempty"`
}

// CloudDiskStatus reports binding state.
type CloudDiskStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	BoundTo string `json:"boundTo,omitempty"`
	// +optional
	PVCName string `json:"pvcName,omitempty"`
	// +optional
	UsedBytes int64 `json:"usedBytes,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type CloudDiskList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []CloudDisk `json:"items"`
}

// +kubebuilder:validation:Enum=S3;TOS;OSS;MinIO
type ObjectStoreType string

// ObjectMount mounts an S3-compatible bucket through a FUSE cache layer.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=om,categories=kubeport
// +kubebuilder:printcolumn:name="Type",type=string,JSONPath=`.spec.type`
// +kubebuilder:printcolumn:name="Bucket",type=string,JSONPath=`.spec.bucket`
// +kubebuilder:printcolumn:name="ReadOnly",type=boolean,JSONPath=`.spec.readOnly`
type ObjectMount struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ObjectMountSpec   `json:"spec,omitempty"`
	Status ObjectMountStatus `json:"status,omitempty"`
}

// ObjectMountSpec declares a bucket mount with optional local caching and GeeseFS tuning.
type ObjectMountSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// Type is the object store flavor.
	Type ObjectStoreType `json:"type"`
	// Endpoint is the service endpoint, e.g. s3.cn-north-1.amazonaws.com.cn.
	Endpoint string `json:"endpoint"`
	// Bucket is the bucket name.
	Bucket string `json:"bucket"`
	// Prefix narrows the mount to a key prefix.
	// +optional
	Prefix string `json:"prefix,omitempty"`
	// CredentialSecretRef names the secret with access-key / secret-key
	// (omit for anonymous public buckets).
	// +optional
	CredentialSecretRef string `json:"credentialSecretRef,omitempty"`
	// MountPath is the in-pod mount path.
	// +kubebuilder:default=/mnt/object
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// ReadOnly mounts the bucket read-only.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
	// CacheSizeGiB sizes the local disk read cache (0 disables disk caching).
	// +kubebuilder:validation:Minimum=0
	// +optional
	CacheSizeGiB int32 `json:"cacheSizeGiB,omitempty"`
	// MemoryLimitMB bounds GeeseFS's in-memory data cache (--memory-limit, default 1000).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MemoryLimitMB int32 `json:"memoryLimitMB,omitempty"`
	// ExtraArgs appends additional GeeseFS CLI flags (e.g. --no-checksum, --subdomain, --no-verify-ssl).
	// +optional
	ExtraArgs []string `json:"extraArgs,omitempty"`
	// Region is the object store region.
	// +optional
	Region string `json:"region,omitempty"`
}

// ObjectMountStatus reports mount health.
type ObjectMountStatus struct {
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
type ObjectMountList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ObjectMount `json:"items"`
}

// PublicData is a cluster-wide read-only dataset mirror available to all tenants.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=pd,categories=kubeport
// +kubebuilder:printcolumn:name="Kind",type=string,JSONPath=`.spec.kind`
// +kubebuilder:printcolumn:name="Source",type=string,JSONPath=`.spec.source`
// +kubebuilder:printcolumn:name="Size",type=string,JSONPath=`.status.size`
type PublicData struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   PublicDataSpec   `json:"spec,omitempty"`
	Status PublicDataStatus `json:"status,omitempty"`
}

// PublicDataSpec declares a read-only public dataset pool.
type PublicDataSpec struct {
	// DisplayName is the console label.
	DisplayName string `json:"displayName"`
	// Kind is one of hf-model | hf-dataset | webdataset | raw.
	// +kubebuilder:validation:Enum=hf-model;hf-dataset;webdataset;raw
	Kind string `json:"kind"`
	// Source is the upstream URI (hf://..., s3://..., https://...).
	Source string `json:"source"`
	// StorageClassName backs the read-only volume.
	StorageClassName string `json:"storageClassName,omitempty"`
	// MountPath is the conventional in-pod mount path.
	// +kubebuilder:default=/mnt/public
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SyncCron re-pulls upstream content on a schedule.
	// +optional
	SyncCron string `json:"syncCron,omitempty"`
	// SharedVolume mounts the content inside an existing SharedVolume instead
	// of a dedicated PVC.
	// +optional
	SharedVolume string `json:"sharedVolume,omitempty"`
}

// PublicDataStatus reports mirror readiness.
type PublicDataStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	Size string `json:"size,omitempty"`
	// +optional
	LastSyncTime *metav1.Time `json:"lastSyncTime,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
type PublicDataList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []PublicData `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&SharedVolume{}, &SharedVolumeList{},
		&CloudDisk{}, &CloudDiskList{},
		&ObjectMount{}, &ObjectMountList{},
		&PublicData{}, &PublicDataList{},
	)
}
