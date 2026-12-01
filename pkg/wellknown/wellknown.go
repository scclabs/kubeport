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

// Package wellknown holds API-gateway metadata constants and label helpers
// shared by kp-apiserver and kpctl without importing any Kubernetes CRD modules.
package wellknown

import (
	"encoding/json"
	"fmt"
	"maps"
	"strings"
)

const (
	// AnnotationCreatedBy records the authenticated principal that created a resource.
	AnnotationCreatedBy = "kubeport.scclabs.dev/created-by"

	// AnnotationIdempotencyKey records the caller-supplied Idempotency-Key on creates/applies.
	AnnotationIdempotencyKey = "kubeport.scclabs.dev/idempotency-key"

	// AnnotationIdempotencyHash records the canonical SHA-256 request payload digest for stateless idempotency.
	AnnotationIdempotencyHash = "kubeport.scclabs.dev/idempotency-hash"

	// AnnotationParentGen records the owning parent's metadata.generation on companion resources.
	AnnotationParentGen = "kubeport.scclabs.dev/parent-generation"

	// AnnotationSpecSnapshot optionally stores a high-level input summary for lossless readback.
	AnnotationSpecSnapshot = "kubeport.scclabs.dev/spec-input"

	// AnnotationSuspendReason records an operator-supplied reason when suspending via :suspend.
	AnnotationSuspendReason = "kubeport.scclabs.dev/suspend-reason"

	// AnnotationDiagnosisCode carries an optional machine-readable failure code set by controllers.
	AnnotationDiagnosisCode = "kubeport.scclabs.dev/diagnosis-code"

	// LabelDisplayName carries a human-friendly display label on resources that
	// have no native displayName field (for example a degraded Namespace).
	LabelDisplayName = "kubeport.scclabs.dev/display-name"

	// AnnotationSSHCIDRs carries the comma-separated source CIDR allowlist a
	// DevBox contributes to its projected SSHRoute.
	AnnotationSSHCIDRs = "kubeport.scclabs.dev/ssh-cidrs"

	// AnnotationParentNamespace records the namespace of the owning parent for
	// cluster-scoped projections such as ImagePrewarm.
	AnnotationParentNamespace = "kubeport.scclabs.dev/parent-namespace"

	// AnnotationPrewarm marks an ImageBuild whose successful image should be
	// prewarmed on feasible nodes.
	AnnotationPrewarm = "kubeport.scclabs.dev/prewarm"

	// AnnotationRuntime records the TrainTask runtime preset used for scheduling
	// and debugging context.
	AnnotationRuntime = "kubeport.scclabs.dev/runtime"

	// AnnotationSSHIdentityHash identifies which SSH gateway identity key was
	// merged into a DevBox's authorized keys.
	AnnotationSSHIdentityHash = "kubeport.scclabs.dev/ssh-identity-key-hash"

	// ExternalLabelAnnotationPrefix stores opaque upstream product labels as
	// annotations with key "external.kubeport.scclabs.dev/<key>".
	ExternalLabelAnnotationPrefix = "external.kubeport.scclabs.dev/"

	// AnnotationExternalLabels holds JSON-encoded external labels submitted by upstream callers.
	AnnotationExternalLabels = "kubeport.scclabs.dev/external-labels"

	// Ownership and high-level composition provenance labels.
	LabelManagedBy    = "kubeport.scclabs.dev/managed-by"    // "kp-apiserver"
	LabelInstanceType = "kubeport.scclabs.dev/instance-type" // source InstanceType name
	LabelResourcePool = "kubeport.scclabs.dev/resource-pool" // source ResourcePool name
	LabelVolumeState  = "kubeport.scclabs.dev/volume-state"  // "Active" | "Trashed"
	LabelVolumeRole   = "kubeport.scclabs.dev/volume-role"   // "data" | "rootdisk" | "modelcache"
	LabelParentKind   = "kubeport.scclabs.dev/parent-kind"   // owning domain resource kind
	LabelParentName   = "kubeport.scclabs.dev/parent-name"   // owning domain resource name

	// ManagedByValue is the standard value for LabelManagedBy.
	ManagedByValue = "kp-apiserver"

	// VolumeStateActive and VolumeStateTrashed are the canonical LabelVolumeState values.
	VolumeStateActive  = "Active"
	VolumeStateTrashed = "Trashed"

	// VolumeRole constants classify PersistentVolumeClaims in a namespace.
	VolumeRoleData       = "data"
	VolumeRoleRootDisk   = "rootdisk"
	VolumeRoleModelCache = "modelcache"

	// Operator integration metadata (aligned with voltrash, fileserver, devbox, and workspace).
	AnnotationTrashedAt          = "voltrash.scclabs.dev/trashed-at"
	AnnotationExpireAt           = "voltrash.scclabs.dev/expire-at"
	AnnotationTrashRetention     = "voltrash.scclabs.dev/retention"
	LabelFileServerIgnore        = "fileserver.scclabs.dev/ignore"
	AnnotationFileServerLastAct  = "fileserver.scclabs.dev/last-active"
	AnnotationDevBoxAction       = "devbox.scclabs.dev/action"
	LabelDevBoxName              = "devbox.scclabs.dev/devbox"
	LabelWorkspaceName           = "workspace.scclabs.dev/name"
	LabelWorkspaceLegacy         = "workspace.scclabs.dev/project"
	LabelKueueQueueName          = "kueue.x-k8s.io/queue-name"
	LabelDefaultFileServerExpose = "kubeport.scclabs.dev/expose-fileserver"

	// Pod selector labels the :logs/:exec/:diagnose resolver honours on top of
	// ownerReferences and upstream controller labels. Operators may set them to
	// pin a Pod to a workload, role, worker rank or replica index.
	LabelPodJob     = "kubeport.scclabs.dev/job"
	LabelPodService = "kubeport.scclabs.dev/service"
	LabelPodRole    = "kubeport.scclabs.dev/role"
	LabelPodRank    = "kubeport.scclabs.dev/rank"
	LabelPodReplica = "kubeport.scclabs.dev/replica"

	// Namespace-scoped singleton resource names.
	ManagedFileServerName = "default"
	DefaultSystemNS       = "kubeport-system"
	WorkspacePlatformCM   = "workspace-platform"
	FileServerConfigCM    = "kp-fileserver-config"
	StorageConfigCM       = "kp-storage-config"

	// Split Server-Side Apply field managers.
	FieldManagerCore         = "kp-apiserver-core"
	FieldManagerInstanceType = "kp-apiserver-instancetype"
	FieldManagerProjection   = "kp-apiserver-projection"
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

// ExtractExternalLabels reads opaque upstream product labels from an object's
// annotations. Both JSON-encoded AnnotationExternalLabels and per-key
// ExternalLabelAnnotationPrefix annotations are supported; per-key annotations
// take precedence on key conflicts. Returns nil when no external labels exist.
func ExtractExternalLabels(annotations map[string]string) map[string]string {
	if len(annotations) == 0 {
		return nil
	}
	var out map[string]string
	if raw := strings.TrimSpace(annotations[AnnotationExternalLabels]); raw != "" {
		var parsed map[string]string
		if err := json.Unmarshal([]byte(raw), &parsed); err == nil && len(parsed) > 0 {
			out = make(map[string]string, len(parsed))
			for k, v := range parsed {
				if k != "" {
					out[k] = v
				}
			}
		}
	}
	for k, v := range annotations {
		if !strings.HasPrefix(k, ExternalLabelAnnotationPrefix) {
			continue
		}
		short := strings.TrimPrefix(k, ExternalLabelAnnotationPrefix)
		if short == "" {
			continue
		}
		if out == nil {
			out = map[string]string{}
		}
		out[short] = v
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// ApplyExternalLabels writes opaque upstream product labels into an annotation
// map using ExternalLabelAnnotationPrefix, returning the updated map without
// mutating the caller's input map.
func ApplyExternalLabels(annotations, external map[string]string) map[string]string {
	if len(external) == 0 {
		return annotations
	}
	out := make(map[string]string, len(annotations)+len(external))
	maps.Copy(out, annotations)
	for k, v := range external {
		if k == "" {
			continue
		}
		out[ExternalLabelAnnotationPrefix+k] = v
	}
	return out
}

// ValidateExternalLabels enforces bounded key/value limits on opaque upstream labels.
func ValidateExternalLabels(labels map[string]string) error {
	if len(labels) > 32 {
		return fmt.Errorf("externalLabels exceeds maximum of 32 keys")
	}
	for k, v := range labels {
		if k == "" || len(k) > 63 {
			return fmt.Errorf("invalid externalLabels key %q: must be 1..63 characters", k)
		}
		for i := range len(k) {
			c := k[i]
			valid := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
			if !valid {
				return fmt.Errorf("invalid externalLabels key %q: allowed characters [A-Za-z0-9_.-]", k)
			}
		}
		if len(v) > 256 {
			return fmt.Errorf("externalLabels[%q] exceeds 256 bytes", k)
		}
	}
	return nil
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
