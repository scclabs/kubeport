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

// Package wellknown holds API-gateway metadata constants shared by kp-apiserver
// and kpctl without importing any Kubernetes CRD modules.
package wellknown

import (
	"maps"
	"strings"
)

const (
	// AnnotationCreatedBy records the authenticated principal that created a
	// resource through the whitelisted Kubernetes API passthrough.
	AnnotationCreatedBy = "kubeport.scclabs.dev/created-by"

	// Volume classification labels read by overview and volume diagnostics.
	LabelVolumeState = "kubeport.scclabs.dev/volume-state" // "Active" | "Trashed"
	LabelVolumeRole  = "kubeport.scclabs.dev/volume-role"  // "data" | "rootdisk" | "modelcache"

	// VolumeStateActive and VolumeStateTrashed are the canonical LabelVolumeState values.
	VolumeStateActive  = "Active"
	VolumeStateTrashed = "Trashed"

	// VolumeRole constants classify PersistentVolumeClaims in a namespace.
	VolumeRoleData       = "data"
	VolumeRoleRootDisk   = "rootdisk"
	VolumeRoleModelCache = "modelcache"

	// Operator integration metadata read by diagnostics, overview, and file sessions.
	AnnotationTrashedAt         = "voltrash.scclabs.dev/trashed-at"
	AnnotationExpireAt          = "voltrash.scclabs.dev/expire-at"
	LabelFileServerIgnore       = "fileserver.scclabs.dev/ignore"
	AnnotationFileServerLastAct = "fileserver.scclabs.dev/last-active"
	LabelDevBoxName             = "devbox.scclabs.dev/devbox"
	LabelWorkspaceName          = "workspace.scclabs.dev/name"
	LabelWorkspaceLegacy        = "workspace.scclabs.dev/project"

	// Pod selector labels the :logs/:exec/:diagnose resolver honours on top of
	// ownerReferences and upstream controller labels. Operators may set them to
	// pin a Pod to a workload, role, worker rank or replica index.
	LabelPodJob     = "kubeport.scclabs.dev/job"
	LabelPodService = "kubeport.scclabs.dev/service"
	LabelPodRole    = "kubeport.scclabs.dev/role"
	LabelPodRank    = "kubeport.scclabs.dev/rank"
	LabelPodReplica = "kubeport.scclabs.dev/replica"

	// Namespace-scoped singleton resource names and system ConfigMaps.
	ManagedFileServerName = "default"
	DefaultSystemNS       = "kubeport-system"
	WorkspacePlatformCM   = "workspace-platform"
	FileServerConfigCM    = "kp-fileserver-config"
	StorageConfigCM       = "kp-storage-config"
)

// SanitizeName lowercases a human string into a DNS-1123 label fragment,
// collapsing every run of disallowed characters to a single dash.
func SanitizeName(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	lastDash := false
	for _, r := range strings.ToLower(s) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
			lastDash = false
		default:
			if !lastDash {
				b.WriteByte('-')
				lastDash = true
			}
		}
	}
	return strings.Trim(b.String(), "-")
}

// CloneStringMap returns a shallow copy of m, or nil if m is empty.
func CloneStringMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	maps.Copy(out, m)
	return out
}
