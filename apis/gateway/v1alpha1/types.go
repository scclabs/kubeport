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

// SSHRouteSpec maps one external port to one workload target.
type SSHRouteSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// TargetKind is devbox | aicoder | infer | train | pod | service.
	// +kubebuilder:validation:Enum=devbox;aicoder;infer;train;pod;service
	TargetKind string `json:"targetKind"`
	// TargetName is the workload object name.
	TargetName string `json:"targetName"`
	// TargetNamespace is the workload namespace; defaults to the workspace.
	// +optional
	TargetNamespace string `json:"targetNamespace,omitempty"`
	// TargetPort is the container port that receives the traffic.
	// +kubebuilder:default=22
	// +optional
	TargetPort int32 `json:"targetPort,omitempty"`
	// Protocol is tcp | http | https.
	// +kubebuilder:validation:Enum=tcp;http;https
	// +kubebuilder:default=tcp
	// +optional
	Protocol string `json:"protocol,omitempty"`
	// Hostname is the requested DNS name on the gateway (HTTP routes only).
	// +optional
	Hostname string `json:"hostname,omitempty"`
	// PublicPort is the externally reachable port allocated by the gateway.
	// +optional
	PublicPort int32 `json:"publicPort,omitempty"`
	// AuthMode is public-key | token | none.
	// +kubebuilder:validation:Enum=public-key;token;none
	// +kubebuilder:default=public-key
	// +optional
	AuthMode string `json:"authMode,omitempty"`
}

// SSHRouteStatus is the materialized route.
type SSHRouteStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// Host / Port are the coordinates clients connect to.
	// +optional
	Host string `json:"host,omitempty"`
	// +optional
	Port int32 `json:"port,omitempty"`
	// +optional
	URL string `json:"url,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=sshrt,categories=kubeport
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.spec.targetName`
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.status.host`
// +kubebuilder:printcolumn:name="Port",type=integer,JSONPath=`.status.port`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`

// SSHRoute is one gateway port-to-workload mapping.
type SSHRoute struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SSHRouteSpec   `json:"spec,omitempty"`
	Status SSHRouteStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SSHRouteList contains a list of SSHRoute.
type SSHRouteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SSHRoute `json:"items"`
}

// SSHGatewaySpec declares the cluster's SSH and file-transfer gateway.
type SSHGatewaySpec struct {
	// Host is the externally advertised gateway host.
	Host string `json:"host"`
	// ListenPort is the gateway's SSH listen port.
	// +kubebuilder:default=22
	// +optional
	ListenPort int32 `json:"listenPort,omitempty"`
	// PortRange bounds the ports allocated to SSH routes, e.g. "30000-40000".
	// +kubebuilder:default="30000-40000"
	// +optional
	PortRange string `json:"portRange,omitempty"`
	// HostKeySecretRef names the gateway host key.
	// +optional
	HostKeySecretRef string `json:"hostKeySecretRef,omitempty"`
	// AuthorizedKeysSecretRef names the workspace-key broker secret.
	// +optional
	AuthorizedKeysSecretRef string `json:"authorizedKeysSecretRef,omitempty"`
	// FileTransfer configures the web upload/download service.
	// +optional
	FileTransfer *FileTransferSpec `json:"fileTransfer,omitempty"`
}

// FileTransferSpec configures the browser file channel.
type FileTransferSpec struct {
	// Enabled serves the web file manager.
	// +kubebuilder:default=true
	Enabled bool `json:"enabled,omitempty"`
	// MaxUploadSizeMiB caps a single upload.
	// +kubebuilder:default=10240
	// +optional
	MaxUploadSizeMiB int32 `json:"maxUploadSizeMiB,omitempty"`
	// IngressAnnotations are applied to the gateway Ingress.
	// +optional
	IngressAnnotations map[string]string `json:"ingressAnnotations,omitempty"`
}

// SSHGatewayStatus reports gateway health.
type SSHGatewayStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ActiveConnections int32 `json:"activeConnections,omitempty"`
	// +optional
	AllocatedPorts int32 `json:"allocatedPorts,omitempty"`
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=sshgw,categories=kubeport
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.spec.host`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`

// SSHGateway is the cluster-wide SSH routing and file-transfer gateway.
type SSHGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   SSHGatewaySpec   `json:"spec,omitempty"`
	Status SSHGatewayStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// SSHGatewayList contains a list of SSHGateway.
type SSHGatewayList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []SSHGateway `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&SSHGateway{}, &SSHGatewayList{},
		&SSHRoute{}, &SSHRouteList{},
	)
}
