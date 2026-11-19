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

// Package v1alpha1 contains the cluster.scclabs.dev/v1alpha1 API — the
// multi-cluster registration contract consumed by kp-hub.
// +kubebuilder:object:generate=true
// +groupName=cluster.scclabs.dev
package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:Enum=Direct;Tunnel
type ClusterConnectMode string

const (
	// ConnectDirect dials the spoke APIServer over an existing VPC peering,
	// private link or leased line using a least-privilege kubeconfig.
	ConnectDirect ClusterConnectMode = "Direct"
	// ConnectTunnel requires kp-cluster-agent to dial back into kp-hub over
	// mTLS, so the spoke exposes no inbound port at all.
	ConnectTunnel ClusterConnectMode = "Tunnel"
)

// +kubebuilder:validation:Enum=Pending;Ready;Unhealthy;Unknown;Deleting
type ClusterPhase string

const (
	ClusterPending   ClusterPhase = "Pending"
	ClusterReady     ClusterPhase = "Ready"
	ClusterUnhealthy ClusterPhase = "Unhealthy"
	ClusterUnknown   ClusterPhase = "Unknown"
	ClusterDeleting  ClusterPhase = "Deleting"
)

// ManagedClusterSpec declares one compute cluster registered with kp-hub.
type ManagedClusterSpec struct {
	// DisplayName is the human label shown in the cluster switcher,
	// e.g. "华北一区 (H800 智算池)".
	// +kubebuilder:validation:MinLength=1
	DisplayName string `json:"displayName"`
	// Region is the coarse geo/network zone used for aggregation and latency routing.
	Region string `json:"region"`
	// ConnectMode selects how kp-hub reaches the spoke APIServer.
	// +kubebuilder:default=Direct
	ConnectMode ClusterConnectMode `json:"connectMode"`
	// APIServerURL is the spoke APIServer address (Direct mode only).
	APIServerURL string `json:"apiServerURL,omitempty"`
	// KubeConfigSecretRef names a secret in the hub namespace holding a
	// least-privilege ServiceAccount kubeconfig (Direct mode only).
	KubeConfigSecretRef string `json:"kubeConfigSecretRef,omitempty"`
	// Tunnel declares the reverse-tunnel parameters (Tunnel mode only).
	// +optional
	Tunnel *ClusterTunnelSpec `json:"tunnel,omitempty"`
	// HarborExternalURL advertises the spoke's Harbor endpoint to the console
	// and kpctl so image references resolve without manual discovery.
	HarborExternalURL string `json:"harborExternalURL,omitempty"`
	// SSHGatewayHostPort is the "host:port" of the spoke's SSH gateway.
	SSHGatewayHostPort string `json:"sshGatewayHostPort,omitempty"`
	// EnabledCapabilities lists the modules the spoke runs so the hub can
	// hide unsupported operations: devbox, train, infer, rl, sandbox.
	// +optional
	EnabledCapabilities []string `json:"enabledCapabilities,omitempty"`
	// Labels are copied onto hub-side aggregation entries to support
	// pool affinity and cost attribution.
	// +optional
	Labels map[string]string `json:"labels,omitempty"`
}

// ClusterTunnelSpec is the Tunnel-mode handshake and keepalive contract.
type ClusterTunnelSpec struct {
	// HubURL is the kp-hub base URL the agent dials, e.g. https://hub.example.com.
	HubURL string `json:"hubURL"`
	// BootstrapSecretRef names the one-time registration token in the spoke's
	// system namespace. It is consumed (and invalidated) on first successful join.
	BootstrapSecretRef string `json:"bootstrapSecretRef,omitempty"`
	// TLSSecretRef names the mTLS client certificate the agent presents.
	TLSSecretRef string `json:"tlsSecretRef,omitempty"`
	// NamespaceSelector restricts which spoke namespaces the tunnel may proxy
	// to; empty means every namespace authorized by RBAC.
	// +optional
	NamespaceSelector *metav1.LabelSelector `json:"namespaceSelector,omitempty"`
}

// ManagedClusterStatus is the hub's observed view of a spoke.
type ManagedClusterStatus struct {
	// Phase is the connection health summary.
	// +optional
	Phase ClusterPhase `json:"phase,omitempty"`
	// Conditions carry the detailed connection / credential / version checks.
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// KubernetesVersion is the spoke's reported server version.
	// +optional
	KubernetesVersion string `json:"kubernetesVersion,omitempty"`
	// AgentVersion is the running kp-cluster-agent build.
	// +optional
	AgentVersion string `json:"agentVersion,omitempty"`
	// LastHeartbeatAt is when the hub last heard from the spoke.
	// +optional
	LastHeartbeatAt *metav1.Time `json:"lastHeartbeatAt,omitempty"`
	// HeartbeatCount is the sequence number of the last heartbeat the agent
	// answered on the current connection. It resets when the agent reconnects,
	// so a stalled link is visible as an unchanging count rather than only as
	// an ageing timestamp — the hub records it from the answer to its own poll,
	// never from a health probe.
	// +optional
	HeartbeatCount int64 `json:"heartbeatCount,omitempty"`
	// AgentStartedAt is when the agent process started, as the agent reported
	// it. Comparing it with HeartbeatCount's reset tells a reconnect apart from
	// a restart without either side having to log.
	// +optional
	AgentStartedAt *metav1.Time `json:"agentStartedAt,omitempty"`
	// AgentSilent is true when an agent is connected but has not answered a
	// heartbeat poll for longer than the hub's silence threshold. It is the state
	// the console and `kpctl cluster list` need to separate "connected and
	// working" from "connected but wedged", which a connectivity phase alone
	// cannot express.
	// +optional
	AgentSilent bool `json:"agentSilent,omitempty"`
	// NodeCount and AvailableGPU mirror cheap inventory used by the console
	// switcher before the full informer cache has synced.
	// +optional
	NodeCount int32 `json:"nodeCount,omitempty"`
	// +optional
	AvailableGPU int32 `json:"availableGPU,omitempty"`
	// ObservedGeneration is the last generation reconciled by kp-hub.
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=mc,categories=kubeport
// +kubebuilder:printcolumn:name="Display",type=string,JSONPath=`.spec.displayName`
// +kubebuilder:printcolumn:name="Region",type=string,JSONPath=`.spec.region`
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.connectMode`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Version",type=string,JSONPath=`.status.kubernetesVersion`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// ManagedCluster registers one compute cluster with kp-hub so that every
// authenticated user and AI agent can operate it through one endpoint.
type ManagedCluster struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   ManagedClusterSpec   `json:"spec,omitempty"`
	Status ManagedClusterStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// ManagedClusterList contains a list of ManagedCluster.
type ManagedClusterList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []ManagedCluster `json:"items"`
}

func init() {
	SchemeBuilder.Register(&ManagedCluster{}, &ManagedClusterList{})
}
