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
	// TargetKind is devbox | infer | train | pod | service.
	// +kubebuilder:validation:Enum=devbox;infer;train;pod;service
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

// NetworkAccessPolicySpec declares a workspace-scoped network access allowlist
// or blocklist rule compiled into Kubernetes NetworkPolicy objects.
type NetworkAccessPolicySpec struct {
	// Workspace is the owning tenant workspace.
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// DisplayName is an optional human-readable label shown in the console.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Description explains why this rule exists.
	// +optional
	Description string `json:"description,omitempty"`
	// Mode selects Allowlist (permit matching traffic) or Blocklist (deny matching traffic).
	// +kubebuilder:validation:Enum=Allowlist;Blocklist
	// +kubebuilder:default=Allowlist
	Mode string `json:"mode"`
	// Direction selects Egress, Ingress, or Both.
	// +kubebuilder:validation:Enum=Egress;Ingress;Both
	// +kubebuilder:default=Egress
	// +optional
	Direction string `json:"direction,omitempty"`
	// CIDRs lists IP addresses or CIDR ranges enforced via NetworkPolicy IPBlock.
	// +optional
	CIDRs []string `json:"cidrs,omitempty"`
	// Domains lists DNS names or wildcard patterns (e.g. "*.huggingface.co")
	// recorded for L7/FQDN gateways. Standard Kubernetes NetworkPolicy enforces CIDRs.
	// +optional
	Domains []string `json:"domains,omitempty"`
	// Ports restricts Allowlist rules to the listed destination/target port numbers.
	// +optional
	Ports []int32 `json:"ports,omitempty"`
	// Protocol selects TCP, UDP, or All for Ports (defaults to TCP).
	// +kubebuilder:validation:Enum=TCP;UDP;All
	// +kubebuilder:default=TCP
	// +optional
	Protocol string `json:"protocol,omitempty"`
	// Disabled suspends enforcement of this policy without deleting its spec.
	// +optional
	Disabled bool `json:"disabled,omitempty"`
}

// NetworkAccessPolicyStatus reports validation and NetworkPolicy materialization.
type NetworkAccessPolicyStatus struct {
	// Phase is Running | Disabled | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// EffectiveCIDRCount is the number of validated CIDR rules enforced by NetworkPolicy.
	// +optional
	EffectiveCIDRCount int32 `json:"effectiveCIDRCount,omitempty"`
	// UnenforcedDomainCount is the number of domain entries requiring an L7/FQDN CNI.
	// +optional
	UnenforcedDomainCount int32 `json:"unenforcedDomainCount,omitempty"`
	// NetworkPolicies names the Kubernetes NetworkPolicy objects materialized in the workspace.
	// +optional
	NetworkPolicies []string `json:"networkPolicies,omitempty"`
	// Conditions describe validation and enforcement state.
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
// +kubebuilder:resource:shortName=nap,categories=kubeport
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Direction",type=string,JSONPath=`.spec.direction`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="CIDRs",type=integer,JSONPath=`.status.effectiveCIDRCount`

// NetworkAccessPolicy is a workspace-scoped network allowlist or blocklist rule.
type NetworkAccessPolicy struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   NetworkAccessPolicySpec   `json:"spec,omitempty"`
	Status NetworkAccessPolicyStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// NetworkAccessPolicyList contains a list of NetworkAccessPolicy.
type NetworkAccessPolicyList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []NetworkAccessPolicy `json:"items"`
}

// HTTPGatewaySpec declares a cluster-wide L7 HTTP/HTTPS entry point backed by
// either Kubernetes Ingress or Kubernetes Gateway API (gateway.networking.k8s.io/v1).
type HTTPGatewaySpec struct {
	// DisplayName is an optional human-readable label shown in the console.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Driver selects Ingress (networking.k8s.io/v1) or GatewayAPI (gateway.networking.k8s.io/v1).
	// +kubebuilder:validation:Enum=Ingress;GatewayAPI
	// +kubebuilder:default=Ingress
	Driver string `json:"driver"`
	// IngressClassName selects the IngressClass when Driver is Ingress.
	// +optional
	IngressClassName string `json:"ingressClassName,omitempty"`
	// GatewayClassName selects the GatewayClass when Driver is GatewayAPI.
	// +optional
	GatewayClassName string `json:"gatewayClassName,omitempty"`
	// Namespace is the target namespace where a GatewayAPI Gateway is materialized
	// (defaults to kubeport-system).
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// BaseDomain is the default base domain used to derive hostnames when an
	// IngressRoute omits spec.host.
	// +optional
	BaseDomain string `json:"baseDomain,omitempty"`
	// HTTPPort is the HTTP listener port (defaults to 80).
	// +kubebuilder:default=80
	// +optional
	HTTPPort int32 `json:"httpPort,omitempty"`
	// HTTPSPort is the HTTPS listener port (defaults to 443).
	// +kubebuilder:default=443
	// +optional
	HTTPSPort int32 `json:"httpsPort,omitempty"`
	// TLSSecretRef names the default TLS Secret used for HTTPS termination.
	// +optional
	TLSSecretRef string `json:"tlsSecretRef,omitempty"`
	// AllowedWorkspaces restricts which workspaces may attach IngressRoutes
	// (empty allows all workspaces).
	// +optional
	AllowedWorkspaces []string `json:"allowedWorkspaces,omitempty"`
	// DefaultAnnotations are merged into every Ingress / HTTPRoute attached to this gateway.
	// +optional
	DefaultAnnotations map[string]string `json:"defaultAnnotations,omitempty"`
}

// HTTPGatewayStatus reports L7 gateway readiness and attached route count.
type HTTPGatewayStatus struct {
	// Phase is Running | Pending | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// AttachedRoutes counts live IngressRoutes referencing this gateway.
	// +optional
	AttachedRoutes int32 `json:"attachedRoutes,omitempty"`
	// MaterializedObject names the backing Kubernetes resource (e.g. Gateway/kubeport-system/default).
	// +optional
	MaterializedObject string `json:"materializedObject,omitempty"`
	// Conditions describe gateway readiness and programming state.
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
// +kubebuilder:resource:scope=Cluster,shortName=httpgw,categories=kubeport
// +kubebuilder:printcolumn:name="Driver",type=string,JSONPath=`.spec.driver`
// +kubebuilder:printcolumn:name="Domain",type=string,JSONPath=`.spec.baseDomain`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Routes",type=integer,JSONPath=`.status.attachedRoutes`

// HTTPGateway is a cluster-wide L7 Ingress / Gateway API controller entry point.
type HTTPGateway struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   HTTPGatewaySpec   `json:"spec,omitempty"`
	Status HTTPGatewayStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// HTTPGatewayList contains a list of HTTPGateway.
type HTTPGatewayList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []HTTPGateway `json:"items"`
}

// IngressRouteSpec declares a workspace-scoped HTTP/HTTPS route compiled into
// either a Kubernetes Ingress or a Gateway API HTTPRoute.
type IngressRouteSpec struct {
	// Workspace is the owning tenant workspace.
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// DisplayName is an optional human-readable label shown in the console.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// GatewayRef names the cluster HTTPGateway to bind against (defaults to "default").
	// +optional
	GatewayRef string `json:"gatewayRef,omitempty"`
	// Driver selects Auto (inherit HTTPGateway), Ingress, or GatewayAPI.
	// +kubebuilder:validation:Enum=Auto;Ingress;GatewayAPI
	// +kubebuilder:default=Auto
	// +optional
	Driver string `json:"driver,omitempty"`
	// IngressClassName overrides the IngressClass when materialized as an Ingress.
	// +optional
	IngressClassName string `json:"ingressClassName,omitempty"`
	// GatewayNamespace overrides the parent Gateway namespace for GatewayAPI routes.
	// +optional
	GatewayNamespace string `json:"gatewayNamespace,omitempty"`
	// Host is the HTTP hostname; derived from HTTPGateway.spec.baseDomain when omitted.
	// +optional
	Host string `json:"host,omitempty"`
	// Path is the HTTP match path (defaults to "/").
	// +kubebuilder:default="/"
	// +optional
	Path string `json:"path,omitempty"`
	// PathType selects Prefix or Exact path matching (defaults to Prefix).
	// +kubebuilder:validation:Enum=Prefix;Exact
	// +kubebuilder:default=Prefix
	// +optional
	PathType string `json:"pathType,omitempty"`
	// TargetKind selects infer | devbox | service (defaults to infer).
	// +kubebuilder:validation:Enum=infer;devbox;service
	// +kubebuilder:default=infer
	// +optional
	TargetKind string `json:"targetKind,omitempty"`
	// TargetName is the backing Kubernetes Service name in the workspace namespace.
	// +kubebuilder:validation:MinLength=1
	TargetName string `json:"targetName"`
	// TargetPort is the Service port (defaults to 8000 for infer, 8080 otherwise).
	// +optional
	TargetPort int32 `json:"targetPort,omitempty"`
	// TLSEnabled enables HTTPS termination for this route.
	// +optional
	TLSEnabled bool `json:"tlsEnabled,omitempty"`
	// TLSSecretName names the workspace TLS Secret for Ingress TLS termination.
	// +optional
	TLSSecretName string `json:"tlsSecretName,omitempty"`
	// AuthMode declares the edge authentication mode (none | sts-jwt | api-key).
	// +kubebuilder:validation:Enum=none;sts-jwt;api-key
	// +kubebuilder:default=none
	// +optional
	AuthMode string `json:"authMode,omitempty"`
	// Annotations carries additional annotations applied to the materialized Ingress or HTTPRoute.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
	// Disabled suspends routing without deleting this resource.
	// +optional
	Disabled bool `json:"disabled,omitempty"`
}

// IngressRouteStatus reports route compilation and reachability.
type IngressRouteStatus struct {
	// Phase is Running | Pending | Disabled | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// EffectiveDriver is the resolved driver (Ingress or GatewayAPI).
	// +optional
	EffectiveDriver string `json:"effectiveDriver,omitempty"`
	// ResolvedHost is the effective hostname bound on the route.
	// +optional
	ResolvedHost string `json:"resolvedHost,omitempty"`
	// URL is the externally reachable HTTP/HTTPS endpoint.
	// +optional
	URL string `json:"url,omitempty"`
	// MaterializedObject names the backing Ingress or HTTPRoute object.
	// +optional
	MaterializedObject string `json:"materializedObject,omitempty"`
	// Conditions describe route validation and programming state.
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
// +kubebuilder:resource:shortName=ingrt,categories=kubeport
// +kubebuilder:printcolumn:name="Driver",type=string,JSONPath=`.status.effectiveDriver`
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.status.resolvedHost`
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.spec.targetName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`

// IngressRoute exposes a workspace workload via Kubernetes Ingress or Gateway API HTTPRoute.
type IngressRoute struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   IngressRouteSpec   `json:"spec,omitempty"`
	Status IngressRouteStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// IngressRouteList contains a list of IngressRoute.
type IngressRouteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []IngressRoute `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&SSHGateway{}, &SSHGatewayList{},
		&SSHRoute{}, &SSHRouteList{},
		&NetworkAccessPolicy{}, &NetworkAccessPolicyList{},
		&HTTPGateway{}, &HTTPGatewayList{},
		&IngressRoute{}, &IngressRouteList{},
	)
}
