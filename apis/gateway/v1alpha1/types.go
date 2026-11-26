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

// Gateway tenancy modes for HTTPGateway and SSHGateway.
const (
	// TenancyModeShared serves multiple workspaces on a cluster-shared gateway.
	TenancyModeShared = "Shared"
	// TenancyModeDedicated binds a billable gateway exclusively to one workspace.
	TenancyModeDedicated = "Dedicated"
)

// SSHRouteSpec maps one external port to one workload target.
type SSHRouteSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// GatewayRef optionally selects a specific SSHGateway (shared or dedicated).
	// When omitted, prefers an active Dedicated SSHGateway owned by Workspace,
	// falling back to the cluster Shared SSHGateway.
	// +optional
	GatewayRef string `json:"gatewayRef,omitempty"`
	// TargetKind is devbox | infer | train | pod | service.
	// +kubebuilder:validation:Enum=devbox;infer;train;pod;service
	TargetKind string `json:"targetKind"`
	// TargetName is the workload object name.
	TargetName string `json:"targetName"`
	// TargetNamespace is the workload namespace; defaults to the workspace.
	// +optional
	TargetNamespace string `json:"targetNamespace,omitempty"`
	// TargetPort is the container port that receives the traffic.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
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
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	PublicPort int32 `json:"publicPort,omitempty"`
	// AuthMode is public-key | token | none.
	// +kubebuilder:validation:Enum=public-key;token;none
	// +kubebuilder:default=public-key
	// +optional
	AuthMode string `json:"authMode,omitempty"`
	// AllowedCIDRs restricts incoming client IPs for this route (intersected with workspace NetworkAccessPolicy).
	// +optional
	AllowedCIDRs []string `json:"allowedCIDRs,omitempty"`
	// DeniedCIDRs blocks incoming client IPs for this route (merged with workspace NetworkAccessPolicy, deny overrides allow).
	// +optional
	DeniedCIDRs []string `json:"deniedCIDRs,omitempty"`
}

// SSHRouteStatus is the materialized route.
type SSHRouteStatus struct {
	// Phase is Running | Pending | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// GatewayName reports the resolved SSHGateway serving this route.
	// +optional
	GatewayName string `json:"gatewayName,omitempty"`
	// Host / Port are the coordinates clients connect to.
	// +optional
	Host string `json:"host,omitempty"`
	// +optional
	Port int32 `json:"port,omitempty"`
	// +optional
	URL string `json:"url,omitempty"`
	// EffectiveClientAllowCIDRs reports the merged client-IP allowlist enforced at SSHGateway.
	// +optional
	EffectiveClientAllowCIDRs []string `json:"effectiveClientAllowCIDRs,omitempty"`
	// EffectiveClientDenyCIDRs reports the merged client-IP blocklist enforced at SSHGateway.
	// +optional
	EffectiveClientDenyCIDRs []string `json:"effectiveClientDenyCIDRs,omitempty"`
	// +listType=map
	// +listMapKey=type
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

// SSHGatewaySpec declares a shared or workspace-dedicated SSH and file-transfer gateway.
type SSHGatewaySpec struct {
	// TenancyMode selects Shared (cluster multi-tenant, default) or Dedicated (billable, bound to one Workspace).
	// +kubebuilder:validation:Enum=Shared;Dedicated
	// +kubebuilder:default=Shared
	// +optional
	TenancyMode string `json:"tenancyMode,omitempty"`
	// Workspace names the single owning workspace when TenancyMode is Dedicated (must be empty when Shared).
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// Tier names the gateway capacity/pricing tier reported to metering for Dedicated gateways (e.g. "dedicated-ssh").
	// +optional
	Tier string `json:"tier,omitempty"`
	// BillingMode records how a Dedicated gateway is billed (subscription | elastic | free; defaults to subscription).
	// +kubebuilder:validation:Enum=subscription;elastic;free
	// +kubebuilder:default=subscription
	// +optional
	BillingMode string `json:"billingMode,omitempty"`
	// Host is the externally advertised gateway host.
	Host string `json:"host"`
	// Namespace is where the SSH gateway Service, Pod, and ACL ConfigMap live
	// (defaults to the workspace namespace for Dedicated gateways, or kubeport-system for Shared).
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// PodSelector matches the SSH gateway data-plane pods for workspace NetworkPolicy allowlisting
	// (defaults to app.kubernetes.io/component=ssh-gateway plus tenancy/workspace labels).
	// +optional
	PodSelector map[string]string `json:"podSelector,omitempty"`
	// ServiceType selects the Kubernetes Service type for the SSH gateway entry point.
	// +kubebuilder:validation:Enum=LoadBalancer;NodePort;ClusterIP
	// +kubebuilder:default=LoadBalancer
	// +optional
	ServiceType string `json:"serviceType,omitempty"`
	// ExternalTrafficPolicy preserves client source IPs when set to Local (default).
	// +kubebuilder:validation:Enum=Local;Cluster
	// +kubebuilder:default=Local
	// +optional
	ExternalTrafficPolicy string `json:"externalTrafficPolicy,omitempty"`
	// LoadBalancerSourceRanges sets an optional L3/L4 outer guard on the LoadBalancer Service.
	// On Dedicated gateways, this is automatically intersected with the owning workspace's ingress allowlist.
	// +optional
	LoadBalancerSourceRanges []string `json:"loadBalancerSourceRanges,omitempty"`
	// ProxyProtocol enables PROXY protocol v2 client-IP parsing when behind an external L4 load balancer.
	// +optional
	ProxyProtocol bool `json:"proxyProtocol,omitempty"`
	// ListenPort is the gateway's SSH listen port.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=22
	// +optional
	ListenPort int32 `json:"listenPort,omitempty"`
	// PortRange bounds the ports allocated to SSH routes, e.g. "30000-40000".
	// +kubebuilder:validation:Pattern=`^\d+-\d+$`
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
	// ExternalLabels carries opaque upstream billing/order metadata echoed into UsageRecords.
	// +optional
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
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
	// RouteAnnotations are applied to the file-transfer Gateway API HTTPRoute.
	// +optional
	RouteAnnotations map[string]string `json:"routeAnnotations,omitempty"`
}

// SSHGatewayStatus reports gateway health.
type SSHGatewayStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	ActiveConnections int32 `json:"activeConnections,omitempty"`
	// +optional
	AllocatedPorts int32 `json:"allocatedPorts,omitempty"`
	// ServiceName names the materialized SSH entry Service (namespace/name).
	// +optional
	ServiceName string `json:"serviceName,omitempty"`
	// ACLConfigMap names the materialized per-workspace client-IP ACL ConfigMap.
	// +optional
	ACLConfigMap string `json:"aclConfigMap,omitempty"`
	// EffectiveSourceRanges reports the L3/L4 LoadBalancerSourceRanges enforced on the entry Service.
	// +optional
	EffectiveSourceRanges []string `json:"effectiveSourceRanges,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:scope=Cluster,shortName=sshgw,categories=kubeport
// +kubebuilder:printcolumn:name="Tenancy",type=string,JSONPath=`.spec.tenancyMode`
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspace`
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
// or blocklist rule compiled into CNI policies (CiliumNetworkPolicy when Cilium
// CRDs are installed, falling back to Kubernetes NetworkPolicy) and projected
// onto SSHGateway and Gateway API HTTPRoute/SecurityPolicy client-IP ACLs.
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
	// Scope controls where Ingress rules are enforced: All (pod CNI + SSH/HTTP gateways),
	// Pod (pod CNI only), or Gateway (SSH/HTTP gateway client-IP ACLs only). Defaults to All.
	// +kubebuilder:validation:Enum=All;Pod;Gateway
	// +kubebuilder:default=All
	// +optional
	Scope string `json:"scope,omitempty"`
	// CIDRs lists IP addresses or CIDR ranges enforced via CNI policy and gateway client-IP ACLs.
	// +optional
	CIDRs []string `json:"cidrs,omitempty"`
	// Domains lists DNS names or wildcard patterns (e.g. "*.huggingface.co").
	// Enforced natively via CiliumNetworkPolicy toFQDNs when Cilium CRDs are present.
	// +optional
	Domains []string `json:"domains,omitempty"`
	// Ports restricts rules to the listed destination/target port numbers.
	// Supported on Allowlist everywhere, and on Blocklist when Cilium is installed.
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

// NetworkAccessPolicyStatus reports validation and multi-target policy materialization.
type NetworkAccessPolicyStatus struct {
	// Phase is Running | Disabled | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Engine reports the active CNI enforcement backend: Cilium | NetworkPolicy.
	// +optional
	Engine string `json:"engine,omitempty"`
	// EffectiveCIDRCount is the number of validated CIDR rules enforced by the active engine.
	// +optional
	EffectiveCIDRCount int32 `json:"effectiveCIDRCount,omitempty"`
	// EffectiveDomainCount is the number of domain rules enforced natively by Cilium toFQDNs.
	// +optional
	EffectiveDomainCount int32 `json:"effectiveDomainCount,omitempty"`
	// UnenforcedDomainCount is the number of domain entries not enforced (when Cilium is absent).
	// +optional
	UnenforcedDomainCount int32 `json:"unenforcedDomainCount,omitempty"`
	// NetworkPolicies names the Kubernetes NetworkPolicy objects materialized in the workspace.
	// +optional
	NetworkPolicies []string `json:"networkPolicies,omitempty"`
	// CiliumPolicies names the CiliumNetworkPolicy objects materialized in the workspace.
	// +optional
	CiliumPolicies []string `json:"ciliumPolicies,omitempty"`
	// EnforcedTargets lists active enforcement planes (e.g. cilium, networkpolicy, http-gateway, ssh-gateway).
	// +optional
	EnforcedTargets []string `json:"enforcedTargets,omitempty"`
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
// +kubebuilder:printcolumn:name="Engine",type=string,JSONPath=`.status.engine`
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

// HTTPGatewaySpec declares a shared or workspace-dedicated L7 HTTP/HTTPS entry point
// backed exclusively by Kubernetes Gateway API (gateway.networking.k8s.io/v1 Gateway).
type HTTPGatewaySpec struct {
	// DisplayName is an optional human-readable label shown in the console.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// TenancyMode selects Shared (cluster multi-tenant, default) or Dedicated (billable, bound to one Workspace).
	// +kubebuilder:validation:Enum=Shared;Dedicated
	// +kubebuilder:default=Shared
	// +optional
	TenancyMode string `json:"tenancyMode,omitempty"`
	// Workspace names the single owning workspace when TenancyMode is Dedicated (must be empty when Shared).
	// +optional
	Workspace string `json:"workspace,omitempty"`
	// Tier names the gateway capacity/pricing tier reported to metering for Dedicated gateways (e.g. "dedicated-http").
	// +optional
	Tier string `json:"tier,omitempty"`
	// BillingMode records how a Dedicated gateway is billed (subscription | elastic | free; defaults to subscription).
	// +kubebuilder:validation:Enum=subscription;elastic;free
	// +kubebuilder:default=subscription
	// +optional
	BillingMode string `json:"billingMode,omitempty"`
	// GatewayClassName selects the GatewayClass for the materialized Gateway API Gateway.
	// +kubebuilder:validation:MinLength=1
	GatewayClassName string `json:"gatewayClassName"`
	// Namespace is the target namespace where the Gateway API Gateway is materialized
	// (defaults to the workspace namespace for Dedicated gateways, or kubeport-system for Shared).
	// +optional
	Namespace string `json:"namespace,omitempty"`
	// DataPlaneNamespace is the namespace where the Gateway data-plane proxy pods run
	// (defaults to Namespace). Used by workspace NetworkPolicy baselines so gateway traffic
	// is never blocked when ingress allowlists are enabled.
	// +optional
	DataPlaneNamespace string `json:"dataPlaneNamespace,omitempty"`
	// DataPlanePodSelector matches the Gateway data-plane proxy pods in DataPlaneNamespace
	// for least-privilege workspace NetworkPolicy ingress allowlisting.
	// +optional
	DataPlanePodSelector map[string]string `json:"dataPlanePodSelector,omitempty"`
	// PolicyDialect selects how client-IP ACLs and edge authentication are projected onto
	// the Gateway data plane: Auto (detect Envoy Gateway SecurityPolicy CRD if present),
	// EnvoyGateway, Cilium, or Annotations. Defaults to Auto.
	// +kubebuilder:validation:Enum=Auto;EnvoyGateway;Cilium;Annotations
	// +kubebuilder:default=Auto
	// +optional
	PolicyDialect string `json:"policyDialect,omitempty"`
	// TrustedProxyHops sets the number of trusted upstream proxies for X-Forwarded-For client-IP
	// extraction in Envoy Gateway ClientTrafficPolicy (0 uses direct remote address / PROXY protocol).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=10
	// +optional
	TrustedProxyHops int32 `json:"trustedProxyHops,omitempty"`
	// ProxyProtocol enables PROXY protocol parsing on Envoy Gateway ClientTrafficPolicy when fronted by an L4 LB.
	// +optional
	ProxyProtocol bool `json:"proxyProtocol,omitempty"`
	// ExternalAuthURL is the kp-apiserver /v1/auth/verify endpoint used for api-key edge auth
	// (defaults to http://kp-apiserver.kubeport-system.svc:80/v1/auth/verify).
	// +optional
	ExternalAuthURL string `json:"externalAuthURL,omitempty"`
	// JWKSURI is the kp-apiserver JWKS endpoint used for offline sts-jwt verification
	// (defaults to http://kp-apiserver.kubeport-system.svc:80/.well-known/jwks.json).
	// +optional
	JWKSURI string `json:"jwksURI,omitempty"`
	// BaseDomain is the default base domain used to derive hostnames when a
	// GatewayRoute omits spec.host.
	// +optional
	BaseDomain string `json:"baseDomain,omitempty"`
	// HTTPPort is the HTTP listener port (defaults to 80).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=80
	// +optional
	HTTPPort int32 `json:"httpPort,omitempty"`
	// HTTPSPort is the HTTPS listener port (defaults to 443).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=443
	// +optional
	HTTPSPort int32 `json:"httpsPort,omitempty"`
	// TLSSecretRef names the default TLS Secret used for HTTPS termination on the Gateway listener.
	// +optional
	TLSSecretRef string `json:"tlsSecretRef,omitempty"`
	// AllowedWorkspaces restricts which workspaces may attach GatewayRoutes
	// (empty allows all workspaces on Shared gateways; ignored/restricted to Workspace on Dedicated gateways).
	// +optional
	AllowedWorkspaces []string `json:"allowedWorkspaces,omitempty"`
	// DefaultAnnotations are merged into every Gateway API HTTPRoute attached to this gateway.
	// +optional
	DefaultAnnotations map[string]string `json:"defaultAnnotations,omitempty"`
	// ExternalLabels carries opaque upstream billing/order metadata echoed into UsageRecords.
	// +optional
	ExternalLabels map[string]string `json:"externalLabels,omitempty"`
}

// HTTPGatewayStatus reports L7 gateway readiness and attached route count.
type HTTPGatewayStatus struct {
	// Phase is Running | Pending | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// AttachedRoutes counts live GatewayRoutes referencing this gateway.
	// +optional
	AttachedRoutes int32 `json:"attachedRoutes,omitempty"`
	// MaterializedObject names the backing Kubernetes Gateway resource (e.g. Gateway/kubeport-system/default).
	// +optional
	MaterializedObject string `json:"materializedObject,omitempty"`
	// ClientTrafficPolicyObject names the backing Envoy Gateway ClientTrafficPolicy when materialized.
	// +optional
	ClientTrafficPolicyObject string `json:"clientTrafficPolicyObject,omitempty"`
	// EffectiveSourceRanges reports workspace ingress CIDR allowlists projected onto a Dedicated gateway.
	// +optional
	EffectiveSourceRanges []string `json:"effectiveSourceRanges,omitempty"`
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
// +kubebuilder:printcolumn:name="Tenancy",type=string,JSONPath=`.spec.tenancyMode`
// +kubebuilder:printcolumn:name="Workspace",type=string,JSONPath=`.spec.workspace`
// +kubebuilder:printcolumn:name="Class",type=string,JSONPath=`.spec.gatewayClassName`
// +kubebuilder:printcolumn:name="Domain",type=string,JSONPath=`.spec.baseDomain`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Routes",type=integer,JSONPath=`.status.attachedRoutes`

// HTTPGateway is a cluster-wide L7 Gateway API controller entry point.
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

// GatewayRouteSpec declares a workspace-scoped HTTP/HTTPS route compiled
// exclusively into a Kubernetes Gateway API HTTPRoute (gateway.networking.k8s.io/v1).
type GatewayRouteSpec struct {
	// Workspace is the owning tenant workspace.
	// +kubebuilder:validation:MinLength=1
	Workspace string `json:"workspace"`
	// DisplayName is an optional human-readable label shown in the console.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// GatewayRef names the cluster HTTPGateway to bind against (defaults to "default").
	// +optional
	GatewayRef string `json:"gatewayRef,omitempty"`
	// GatewayNamespace overrides the parent Gateway namespace for the materialized HTTPRoute.
	// +optional
	GatewayNamespace string `json:"gatewayNamespace,omitempty"`
	// SectionName optionally binds this HTTPRoute to a specific Gateway listener (e.g. "https" or "http").
	// +optional
	SectionName string `json:"sectionName,omitempty"`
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
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	TargetPort int32 `json:"targetPort,omitempty"`
	// TLSEnabled exposes this route over HTTPS via the parent Gateway's HTTPS listener.
	// +optional
	TLSEnabled bool `json:"tlsEnabled,omitempty"`
	// AuthMode declares the edge authentication mode (none | sts-jwt | api-key).
	// +kubebuilder:validation:Enum=none;sts-jwt;api-key
	// +kubebuilder:default=none
	// +optional
	AuthMode string `json:"authMode,omitempty"`
	// AllowedCIDRs restricts incoming client IPs for this route (intersected with workspace NetworkAccessPolicy).
	// +optional
	AllowedCIDRs []string `json:"allowedCIDRs,omitempty"`
	// DeniedCIDRs blocks incoming client IPs for this route (merged with workspace NetworkAccessPolicy, deny overrides allow).
	// +optional
	DeniedCIDRs []string `json:"deniedCIDRs,omitempty"`
	// Annotations carries additional annotations applied to the materialized HTTPRoute.
	// +optional
	Annotations map[string]string `json:"annotations,omitempty"`
	// Backends declares weighted and/or header-matched backend targets (e.g. A/B testing
	// or explicit multi-backend splits), overriding automatic single-target selection.
	// +optional
	Backends []GatewayRouteBackend `json:"backends,omitempty"`
	// Mirror configures shadow traffic mirroring via Gateway API RequestMirror filters.
	// +optional
	Mirror *GatewayRouteMirrorSpec `json:"mirror,omitempty"`
	// TrafficPolicy configures Envoy Gateway BackendTrafficPolicy / Gateway API timeouts
	// (rate limiting, circuit breaking, retry, load balancer algorithm, SSE streaming timeouts).
	// +optional
	TrafficPolicy *GatewayTrafficPolicySpec `json:"trafficPolicy,omitempty"`
	// AIGateway enables optional Envoy AI Gateway (aigateway.envoyproxy.io) model routing
	// and token rate-limiting when Envoy AI Gateway CRDs are installed, degrading gracefully
	// to standard HTTPRoute otherwise.
	// +optional
	AIGateway *GatewayAIRouteSpec `json:"aiGateway,omitempty"`
	// Disabled suspends routing without deleting this resource.
	// +optional
	Disabled bool `json:"disabled,omitempty"`
}

// GatewayAIRouteSpec configures optional Envoy AI Gateway (AIGatewayRoute / AIServiceBackend)
// projection for multi-model routing, weights/priority failover, and token-aware rate limits.
type GatewayAIRouteSpec struct {
	// Enabled activates AIGatewayRoute + AIServiceBackend reconciliation when CRDs exist.
	Enabled bool `json:"enabled"`
	// ModelName sets the default model identifier matched on x-ai-eg-model when Models is empty.
	// +optional
	ModelName string `json:"modelName,omitempty"`
	// Schema selects OpenAI | Anthropic upstream API dialect (defaults to OpenAI).
	// +kubebuilder:validation:Enum=OpenAI;Anthropic
	// +kubebuilder:default=OpenAI
	// +optional
	Schema string `json:"schema,omitempty"`
	// TokenRateLimit configures token-per-minute / request-per-minute limits on BackendTrafficPolicy.
	// +optional
	TokenRateLimit *GatewayTokenRateLimitSpec `json:"tokenRateLimit,omitempty"`
	// Models defines explicit per-model weighted/prioritized AI backend routing rules.
	// +optional
	Models []GatewayAIModelRule `json:"models,omitempty"`
}

// GatewayTokenRateLimitSpec configures token- and request-level rate limits for AI Gateway routes.
type GatewayTokenRateLimitSpec struct {
	// TokensPerMinute caps weighted LLM tokens per minute per client/key.
	// +kubebuilder:validation:Minimum=0
	// +optional
	TokensPerMinute int64 `json:"tokensPerMinute,omitempty"`
	// RequestsPerMinute caps LLM HTTP requests per minute per client/key.
	// +kubebuilder:validation:Minimum=0
	// +optional
	RequestsPerMinute int64 `json:"requestsPerMinute,omitempty"`
	// PromptTokenWeight scales input/prompt tokens in Envoy AI Gateway token cost calculation (defaults to 1).
	// +kubebuilder:validation:Minimum=0
	// +optional
	PromptTokenWeight int32 `json:"promptTokenWeight,omitempty"`
	// CompletionTokenWeight scales output/completion tokens in Envoy AI Gateway token cost calculation (defaults to 1).
	// +kubebuilder:validation:Minimum=0
	// +optional
	CompletionTokenWeight int32 `json:"completionTokenWeight,omitempty"`
}

// GatewayAIModelRule maps one logical model name onto prioritized/weighted backends.
type GatewayAIModelRule struct {
	// ModelName is the external OpenAI/Anthropic model name matched via x-ai-eg-model.
	// +kubebuilder:validation:MinLength=1
	ModelName string `json:"modelName"`
	// Backends lists weighted/prioritized backends serving this model.
	// +kubebuilder:validation:MinItems=1
	Backends []GatewayAIModelBackend `json:"backends"`
}

// GatewayAIModelBackend references one Service or InferencePool backing an AI model rule.
type GatewayAIModelBackend struct {
	// Name is the backend Service or InferencePool name in the workspace namespace.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Port is the backend Service port (defaults to route targetPort when Kind is Service).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port int32 `json:"port,omitempty"`
	// Weight assigns traffic share within the same priority tier.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Weight *int32 `json:"weight,omitempty"`
	// Kind selects Service | InferencePool (defaults to Service).
	// +kubebuilder:validation:Enum=Service;InferencePool
	// +kubebuilder:default=Service
	// +optional
	Kind string `json:"kind,omitempty"`
	// Priority sets failover tier order (0 is highest priority).
	// +kubebuilder:validation:Minimum=0
	// +optional
	Priority int32 `json:"priority,omitempty"`
}

// GatewayRouteBackend declares a single weighted or header-matched HTTPRoute backendRef.
type GatewayRouteBackend struct {
	// Name is the backend Service or InferencePool name in the workspace namespace.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Port is the backend Service port (required when kind is Service; defaults to route targetPort).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port int32 `json:"port,omitempty"`
	// Weight assigns traffic share for split routing.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=1000
	// +optional
	Weight *int32 `json:"weight,omitempty"`
	// Kind selects Service | InferencePool (defaults to Service).
	// +kubebuilder:validation:Enum=Service;InferencePool
	// +kubebuilder:default=Service
	// +optional
	Kind string `json:"kind,omitempty"`
	// Headers restricts requests routed to this backend via Gateway API header matches (A/B routing).
	// +optional
	Headers []GatewayHeaderMatch `json:"headers,omitempty"`
}

// GatewayHeaderMatch declares an HTTP header match predicate for A/B or canary routing.
type GatewayHeaderMatch struct {
	// Name is the HTTP header name.
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Value is the header value to match.
	Value string `json:"value"`
	// Type selects Exact | RegularExpression (defaults to Exact).
	// +kubebuilder:validation:Enum=Exact;RegularExpression
	// +kubebuilder:default=Exact
	// +optional
	Type string `json:"type,omitempty"`
}

// GatewayRouteMirrorSpec mirrors a percentage of requests to a shadow backend.
type GatewayRouteMirrorSpec struct {
	// TargetName is the shadow Service name in the workspace namespace.
	// +kubebuilder:validation:MinLength=1
	TargetName string `json:"targetName"`
	// TargetPort is the shadow Service port (defaults to route targetPort).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	TargetPort int32 `json:"targetPort,omitempty"`
	// FractionPercent configures percentage of requests mirrored (0-100, default 100 when omitted).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	FractionPercent int32 `json:"fractionPercent,omitempty"`
}

// GatewayTrafficPolicySpec configures edge L7 traffic governance on a GatewayRoute.
type GatewayTrafficPolicySpec struct {
	// RateLimit limits incoming requests on this route via Envoy BackendTrafficPolicy.
	// +optional
	RateLimit *GatewayRateLimitSpec `json:"rateLimit,omitempty"`
	// CircuitBreaker caps upstream connection/request concurrency via Envoy BackendTrafficPolicy.
	// +optional
	CircuitBreaker *GatewayCircuitBreakerSpec `json:"circuitBreaker,omitempty"`
	// Retry configures upstream retry behavior.
	// +optional
	Retry *GatewayRetrySpec `json:"retry,omitempty"`
	// LoadBalancer selects RoundRobin | LeastRequest | Random | ConsistentHash.
	// +kubebuilder:validation:Enum=RoundRobin;LeastRequest;Random;ConsistentHash
	// +optional
	LoadBalancer string `json:"loadBalancer,omitempty"`
	// TimeoutSeconds sets the HTTP request timeout on the HTTPRoute / BackendTrafficPolicy.
	// +kubebuilder:validation:Minimum=0
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
	// DisableTimeout sets HTTPRoute timeouts.request to "0s" for long-lived SSE/LLM streams.
	// +optional
	DisableTimeout bool `json:"disableTimeout,omitempty"`
	// IdleTimeoutSeconds configures upstream connection idle timeout in BackendTrafficPolicy.
	// +kubebuilder:validation:Minimum=0
	// +optional
	IdleTimeoutSeconds int32 `json:"idleTimeoutSeconds,omitempty"`
}

// GatewayRateLimitSpec declares local token-bucket rate limits.
type GatewayRateLimitSpec struct {
	// Requests is the request quota per Unit window.
	// +kubebuilder:validation:Minimum=1
	Requests int64 `json:"requests"`
	// Unit is Second | Minute | Hour (defaults to Minute).
	// +kubebuilder:validation:Enum=Second;Minute;Hour
	// +kubebuilder:default=Minute
	// +optional
	Unit string `json:"unit,omitempty"`
	// PerClientIP partitions the rate-limit bucket per client source IP.
	// +optional
	PerClientIP bool `json:"perClientIP,omitempty"`
}

// GatewayCircuitBreakerSpec bounds upstream connection and request fan-out.
type GatewayCircuitBreakerSpec struct {
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxConnections int32 `json:"maxConnections,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxPendingRequests int32 `json:"maxPendingRequests,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxParallelRequests int32 `json:"maxParallelRequests,omitempty"`
	// +kubebuilder:validation:Minimum=1
	// +optional
	MaxRetries int32 `json:"maxRetries,omitempty"`
}

// GatewayRetrySpec configures automated request retries.
type GatewayRetrySpec struct {
	// NumRetries is the retry count (defaults to 2 when retry block is specified).
	// +kubebuilder:validation:Minimum=0
	// +optional
	NumRetries int32 `json:"numRetries,omitempty"`
	// RetryOn lists triggers such as 5xx, reset, connect-failure, retriable-4xx.
	// +optional
	RetryOn []string `json:"retryOn,omitempty"`
	// PerRetryTimeoutSeconds bounds each retry attempt.
	// +kubebuilder:validation:Minimum=1
	// +optional
	PerRetryTimeoutSeconds int32 `json:"perRetryTimeoutSeconds,omitempty"`
}

// GatewayRouteStatus reports route compilation, reachability, and edge policy enforcement.
type GatewayRouteStatus struct {
	// Phase is Running | Pending | Disabled | Invalid.
	// +optional
	Phase string `json:"phase,omitempty"`
	// ResolvedHost is the effective hostname bound on the route.
	// +optional
	ResolvedHost string `json:"resolvedHost,omitempty"`
	// URL is the externally reachable HTTP/HTTPS endpoint.
	// +optional
	URL string `json:"url,omitempty"`
	// MaterializedObject names the backing Gateway API HTTPRoute object.
	// +optional
	MaterializedObject string `json:"materializedObject,omitempty"`
	// SecurityPolicyObject names the materialized edge SecurityPolicy when the gateway dialect supports it.
	// +optional
	SecurityPolicyObject string `json:"securityPolicyObject,omitempty"`
	// TrafficPolicyObject names the materialized BackendTrafficPolicy when configured and supported.
	// +optional
	TrafficPolicyObject string `json:"trafficPolicyObject,omitempty"`
	// AIGatewayRouteObject names the materialized Envoy AIGatewayRoute when enabled and supported.
	// +optional
	AIGatewayRouteObject string `json:"aiGatewayRouteObject,omitempty"`
	// AIGatewayMode reports envoy-ai-gateway | standard-fallback when spec.aiGateway.enabled is true.
	// +optional
	AIGatewayMode string `json:"aiGatewayMode,omitempty"`
	// ActiveBackends lists active backend target summaries rendered into HTTPRoute.
	// +optional
	ActiveBackends []string `json:"activeBackends,omitempty"`
	// EffectiveClientAllowCIDRs reports the effective client-IP allowlist enforced on this route.
	// +optional
	EffectiveClientAllowCIDRs []string `json:"effectiveClientAllowCIDRs,omitempty"`
	// EffectiveClientDenyCIDRs reports the effective client-IP blocklist enforced on this route.
	// +optional
	EffectiveClientDenyCIDRs []string `json:"effectiveClientDenyCIDRs,omitempty"`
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
// +kubebuilder:resource:shortName=gwrt,categories=kubeport
// +kubebuilder:printcolumn:name="Gateway",type=string,JSONPath=`.spec.gatewayRef`
// +kubebuilder:printcolumn:name="Host",type=string,JSONPath=`.status.resolvedHost`
// +kubebuilder:printcolumn:name="Target",type=string,JSONPath=`.spec.targetName`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`

// GatewayRoute exposes a workspace workload via Kubernetes Gateway API HTTPRoute.
type GatewayRoute struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   GatewayRouteSpec   `json:"spec,omitempty"`
	Status GatewayRouteStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// GatewayRouteList contains a list of GatewayRoute.
type GatewayRouteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []GatewayRoute `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&SSHGateway{}, &SSHGatewayList{},
		&SSHRoute{}, &SSHRouteList{},
		&NetworkAccessPolicy{}, &NetworkAccessPolicyList{},
		&HTTPGateway{}, &HTTPGatewayList{},
		&GatewayRoute{}, &GatewayRouteList{},
	)
}
