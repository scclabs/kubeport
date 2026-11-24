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

// +kubebuilder:validation:Enum=gvisor;kata;runc-rootless
type SandboxRuntimeClass string

// SandboxPoolSpec declares a warm pool of isolated sandboxes.
type SandboxPoolSpec struct {
	// Workspace is the owning tenant.
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Image is the sandbox base image; a warmup-enabled ClusterImage keeps
	// pod start latency flat.
	Image string `json:"image"`
	// RuntimeClassName selects the isolation boundary.
	// +kubebuilder:default=gvisor
	// +optional
	RuntimeClassName SandboxRuntimeClass `json:"runtimeClassName,omitempty"`
	// WarmPoolSize is the number of idle, ready sandboxes kept resident so a
	// claim is satisfied in milliseconds.
	// +kubebuilder:validation:Minimum=0
	WarmPoolSize int32 `json:"warmPoolSize"`
	// MaxPoolSize caps concurrent sandboxes including claimed ones.
	// +kubebuilder:validation:Minimum=1
	MaxPoolSize int32 `json:"maxPoolSize"`
	// InstanceType is the per-sandbox flavor, usually a light CPU shape such
	// as 2C4G, or a sliced-GPU shape for GUI / simulation work.
	InstanceType string `json:"instanceType"`
	// DefaultTTLSeconds force-destroys a claimed sandbox when its TTL elapses,
	// so leaked claims cannot hold capacity.
	// +kubebuilder:default=1800
	// +kubebuilder:validation:Minimum=0
	// +optional
	DefaultTTLSeconds int32 `json:"defaultTTLSeconds,omitempty"`
	// NetworkMode is none | egress-allowlist | egress-open. The default denies
	// public egress unless an allowlist is declared.
	// +kubebuilder:validation:Enum=none;egress-allowlist;egress-open
	// +kubebuilder:default=egress-allowlist
	// +optional
	NetworkMode string `json:"networkMode,omitempty"`
	// EgressAllowlist is the IP CIDR allowlist (and optional FQDN globs noted in
	// status conditions when NetworkPolicy cannot enforce DNS globs).
	// +optional
	EgressAllowlist []string `json:"egressAllowlist,omitempty"`
	// ResourcePool is the scheduling pool.
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// IdleSnapshot snapshots a released sandbox's state for fast resume.
	// +optional
	IdleSnapshot bool `json:"idleSnapshot,omitempty"`
	// Env is the default sandbox environment.
	// +optional
	Env map[string]string `json:"env,omitempty"`
}

// SandboxPoolStatus reports pool utilization.
type SandboxPoolStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// Warm is the number of idle, ready sandboxes.
	// +optional
	Warm int32 `json:"warm,omitempty"`
	// Claimed is the number of claimed sandboxes.
	// +optional
	Claimed int32 `json:"claimed,omitempty"`
	// Total is warm + claimed.
	// +optional
	Total int32 `json:"total,omitempty"`
	// ClaimsPerSecond is the recent claim throughput.
	// +optional
	ClaimsPerSecond string `json:"claimsPerSecond,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=sp,categories=kubeport
// +kubebuilder:printcolumn:name="Runtime",type=string,JSONPath=`.spec.runtimeClassName`
// +kubebuilder:printcolumn:name="Warm",type=integer,JSONPath=`.status.warm`
// +kubebuilder:printcolumn:name="Claimed",type=integer,JSONPath=`.status.claimed`
// +kubebuilder:printcolumn:name="Total",type=integer,JSONPath=`.status.total`

// SandboxPool is a dense, pre-warmed pool of isolated execution environments.
type SandboxPool struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SandboxPoolSpec   `json:"spec,omitempty"`
	Status SandboxPoolStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SandboxPoolList contains a list of SandboxPool.
type SandboxPoolList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SandboxPool `json:"items"`
}

// Sandbox is one claimable execution environment.
// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=sbx,categories=kubeport
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.spec.pool`
// +kubebuilder:printcolumn:name="Claimed",type=string,JSONPath=`.status.claimRef`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.status.expiresAt`
type Sandbox struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SandboxSpec   `json:"spec,omitempty"`
	Status SandboxStatus `json:"status,omitempty"`
}

// SandboxSpec binds a sandbox to its pool.
type SandboxSpec struct {
	// Pool is the owning SandboxPool object name.
	Pool string `json:"pool"`
	// Workspace is the tenant that ends up owning the claim.
	// +optional
	Workspace string `json:"workspace,omitempty"`
}

// SandboxStatus is the sandbox lifecycle projection.
type SandboxStatus struct {
	// Phase is Warm | Claimed | Running | Releasing | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// ClaimRef is the SandboxClaim that currently holds it (empty when warm).
	// +optional
	ClaimRef string `json:"claimRef,omitempty"`
	// PodName is the backing pod.
	// +optional
	PodName string `json:"podName,omitempty"`
	// NodeName is the backing node.
	// +optional
	NodeName string `json:"nodeName,omitempty"`
	// ClaimedAt / ExpiresAt bound the TTL reaper.
	// +optional
	ClaimedAt *metav1.Time `json:"claimedAt,omitempty"`
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// SnapshotImage is the saved state image used for resume.
	// +optional
	SnapshotImage string `json:"snapshotImage,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true

// SandboxList contains a list of Sandbox.
type SandboxList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []Sandbox `json:"items"`
}

// SandboxClaimSpec is an AI agent's request for an isolated sandbox.
type SandboxClaimSpec struct {
	// Pool is the SandboxPool to claim from.
	Pool string `json:"pool"`
	// Workspace is the claiming tenant.
	Workspace string `json:"workspace"`
	// TTLSeconds is the claim lifetime; the claim is released automatically
	// when it elapses (0 falls back to the pool default).
	// +kubebuilder:validation:Minimum=0
	// +optional
	TTLSeconds int32 `json:"ttlSeconds,omitempty"`
	// Env overrides the pool environment for this claim.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// WaitPolicy is Immediate | WaitForWarm (queue for a warm slot up to TTL).
	// +kubebuilder:validation:Enum=Immediate;WaitForWarm
	// +kubebuilder:default=WaitForWarm
	// +optional
	WaitPolicy string `json:"waitPolicy,omitempty"`
	// BootstrapFiles are written into the sandbox before the claim is Ready.
	// +optional
	BootstrapFiles map[string]string `json:"bootstrapFiles,omitempty"`
	// Command overrides the sandbox entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Released asks the controller to return this claim's sandbox to the pool
	// early, instead of waiting for TTLSeconds to elapse. The claim object is
	// kept for audit; the controller moves it to phase Released.
	// +optional
	Released bool `json:"released,omitempty"`
}

// SandboxClaimStatus is the claim lifecycle and the handle agents use.
type SandboxClaimStatus struct {
	// Phase is Pending | Bound | Running | Released | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// SandboxName is the bound Sandbox object.
	// +optional
	SandboxName string `json:"sandboxName,omitempty"`
	// ExecEndpoint is the WebSocket exec URL kpctl / MCP use to run commands.
	// +optional
	ExecEndpoint string `json:"execEndpoint,omitempty"`
	// UploadEndpoint is the HTTP file upload/download URL.
	// +optional
	UploadEndpoint string `json:"uploadEndpoint,omitempty"`
	// ExpiresAt is the enforced release deadline.
	// +optional
	ExpiresAt *metav1.Time `json:"expiresAt,omitempty"`
	// Conditions report why the claim is in its current phase.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// ObservedGeneration is the last reconciled generation.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=sc,categories=kubeport
// +kubebuilder:printcolumn:name="Pool",type=string,JSONPath=`.spec.pool`
// +kubebuilder:printcolumn:name="Sandbox",type=string,JSONPath=`.status.sandboxName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Expires",type=date,JSONPath=`.status.expiresAt`

// SandboxClaim is a millisecond-scale lease on an isolated sandbox.
type SandboxClaim struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SandboxClaimSpec   `json:"spec,omitempty"`
	Status SandboxClaimStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SandboxClaimList contains a list of SandboxClaim.
type SandboxClaimList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SandboxClaim `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&SandboxPool{}, &SandboxPoolList{},
		&Sandbox{}, &SandboxList{},
		&SandboxClaim{}, &SandboxClaimList{},
	)
}
