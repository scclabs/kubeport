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

// Package wellknown holds metadata constants shared across kp-apiserver,
// caches, compilers, and boundary checks without importing operator Go modules.
package wellknown

const (
	// AnnotationCreatedBy records the authenticated principal that created a
	// resource through the whitelisted Kubernetes API passthrough.
	AnnotationCreatedBy = "kubeport.scclabs.dev/created-by"

	// AnnotationAccessModes optionally overrides the PVC access modes advertised
	// for a StorageClass (comma-separated, e.g. "ReadWriteMany,ReadWriteOnce").
	AnnotationAccessModes = "kubeport.scclabs.dev/access-modes"

	// Volume classification labels read by overview and volume diagnostics.
	LabelVolumeState = "kubeport.scclabs.dev/volume-state" // "Active" | "Trashed"
	LabelVolumeRole  = "kubeport.scclabs.dev/volume-role"  // "data" | "rootdisk" | "modelcache"

	// VolumeStateTrashed marks a PVC managed by voltrash.
	VolumeStateTrashed = "Trashed"

	// VolumeRole constants classify PersistentVolumeClaims in a namespace.
	VolumeRoleRootDisk   = "rootdisk"
	VolumeRoleModelCache = "modelcache"

	// Workspace identity & governance metadata keys (workspace.scclabs.dev).
	LabelWorkspaceName              = "workspace.scclabs.dev/name"
	WorkspaceIdentityTierLabel      = "workspace.scclabs.dev/identity-tier"
	WorkspaceAccessNamespaceLabel   = "workspace.scclabs.dev/access-namespace"
	WorkspaceAccessRoleLabel        = "workspace.scclabs.dev/access-role"
	WorkspaceInstanceTypeKey        = "workspace.scclabs.dev/instance-type"
	WorkspaceSubjectAnnotation      = "workspace.scclabs.dev/subject"
	WorkspaceSuspendedAnnotation    = "workspace.scclabs.dev/suspended"
	WorkspaceAccessFrozenAnnotation = "workspace.scclabs.dev/access-frozen"
	WorkspaceExpiresAtAnnotation    = "workspace.scclabs.dev/expires-at"

	// Operator integration metadata read by diagnostics, overview, and file sessions.
	AnnotationTrashedAt         = "voltrash.scclabs.dev/trashed-at"
	AnnotationExpireAt          = "voltrash.scclabs.dev/expire-at"
	LabelFileServerIgnore       = "fileserver.scclabs.dev/ignore"
	LabelFileServerName         = "fileserver.scclabs.dev/fileserver"
	AnnotationFileServerLastAct = "fileserver.scclabs.dev/last-active"
	LabelDevBoxName             = "devbox.scclabs.dev/devbox"
	LabelInferenceDeployment    = "inference.scclabs.dev/deployment"
	LabelInferenceRole          = "inference.scclabs.dev/role"

	// Harbor OCI image catalog annotations (image.scclabs.dev).
	AnnotationImageCategory         = "image.scclabs.dev/category"
	AnnotationImageFramework        = "image.scclabs.dev/framework"
	AnnotationImageFrameworkVersion = "image.scclabs.dev/frameworkVersion"
	AnnotationImageCUDA             = "image.scclabs.dev/cuda"
	AnnotationImagePython           = "image.scclabs.dev/python"
	AnnotationImageMinDriverVersion = "image.scclabs.dev/minDriverVersion"
	AnnotationImageDisplayName      = "image.scclabs.dev/displayName"
	AnnotationImageDescription      = "image.scclabs.dev/description"

	// Pod selector labels honoured by the :logs/:exec/:diagnose resolver on top
	// of ownerReferences and upstream controller labels.
	LabelPodJob     = "kubeport.scclabs.dev/job"
	LabelPodService = "kubeport.scclabs.dev/service"
	LabelPodRole    = "kubeport.scclabs.dev/role"
	LabelPodRank    = "kubeport.scclabs.dev/rank"
	LabelPodReplica = "kubeport.scclabs.dev/replica"

	// Namespace-scoped singleton resource names and system ConfigMaps.
	ManagedFileServerName = "default"
	DefaultSystemNS       = "kubeport-system"
	WorkspacePlatformCM   = "workspace-platform"
	StorageConfigCM       = "kp-storage-config"
)
