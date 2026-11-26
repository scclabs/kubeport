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

package gatewaypack

import (
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

const (
	// AnnotationAuthMode records edge authentication intent on materialized HTTPRoute objects.
	AnnotationAuthMode = "gateway.scclabs.dev/auth-mode"
	// AnnotationAllowCIDRs records compiled client-IP allowlist CIDRs on materialized HTTPRoute objects.
	AnnotationAllowCIDRs = "gateway.scclabs.dev/allow-cidrs"
	// AnnotationDenyCIDRs records compiled client-IP blocklist CIDRs on materialized HTTPRoute objects.
	AnnotationDenyCIDRs = "gateway.scclabs.dev/deny-cidrs"
	// LabelGatewayRoute links a materialized HTTPRoute or SecurityPolicy back to its owning GatewayRoute CR.
	LabelGatewayRoute = "gateway.scclabs.dev/gateway-route"
	// DefaultHTTPGatewayName is used when GatewayRoute omits spec.gatewayRef.
	DefaultHTTPGatewayName = "default"

	// Policy dialect constants for HTTPGateway.spec.policyDialect.
	DialectAuto         = "Auto"
	DialectEnvoyGateway = "EnvoyGateway"
	DialectCilium       = "Cilium"
	DialectAnnotations  = "Annotations"

	// DefaultExternalAuthURL is kp-apiserver's edge ext-auth verification endpoint.
	DefaultExternalAuthURL = "http://kp-apiserver." + wellknown.SystemNamespace + ".svc:80/v1/auth/verify"
	// DefaultJWKSURI is kp-apiserver's Ed25519 STS JWKS endpoint for offline JWT verification.
	DefaultJWKSURI = "http://kp-apiserver." + wellknown.SystemNamespace + ".svc:80/.well-known/jwks.json"
)

var (
	// GatewayAPIGatewayGVK is the Kubernetes Gateway API Gateway resource.
	GatewayAPIGatewayGVK = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway"}
	// GatewayAPIHTTPRouteGVK is the Kubernetes Gateway API HTTPRoute resource.
	GatewayAPIHTTPRouteGVK = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "HTTPRoute"}
	// EnvoySecurityPolicyGVK is the Envoy Gateway SecurityPolicy resource detected via RESTMapper.
	EnvoySecurityPolicyGVK = schema.GroupVersionKind{Group: "gateway.envoyproxy.io", Version: "v1alpha1", Kind: "SecurityPolicy"}
	// EnvoyClientTrafficPolicyGVK is the Envoy Gateway ClientTrafficPolicy resource detected via RESTMapper.
	EnvoyClientTrafficPolicyGVK = schema.GroupVersionKind{Group: "gateway.envoyproxy.io", Version: "v1alpha1", Kind: "ClientTrafficPolicy"}
	// EnvoyBackendTrafficPolicyGVK is the Envoy Gateway BackendTrafficPolicy resource detected via RESTMapper.
	EnvoyBackendTrafficPolicyGVK = schema.GroupVersionKind{Group: "gateway.envoyproxy.io", Version: "v1alpha1", Kind: "BackendTrafficPolicy"}
	// GAIEInferencePoolV1GVK is the Gateway API Inference Extension v1 InferencePool resource.
	GAIEInferencePoolV1GVK = schema.GroupVersionKind{Group: "inference.networking.k8s.io", Version: "v1", Kind: "InferencePool"}
	// GAIEInferencePoolV1Alpha2GVK is the Gateway API Inference Extension v1alpha2 InferencePool resource.
	GAIEInferencePoolV1Alpha2GVK = schema.GroupVersionKind{Group: "inference.networking.x-k8s.io", Version: "v1alpha2", Kind: "InferencePool"}
	// GatewayAPIReferenceGrantGVK is the Kubernetes Gateway API ReferenceGrant resource for cross-namespace backendRefs.
	GatewayAPIReferenceGrantGVK = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1beta1", Kind: "ReferenceGrant"}
)

// ResolveDefaultExternalAuthURL returns the configured kp-apiserver ext-auth URL,
// honoring KP_APISERVER_URL when set on the operator.
func ResolveDefaultExternalAuthURL() string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv("KP_APISERVER_URL")), "/"); base != "" {
		return base + "/v1/auth/verify"
	}
	return DefaultExternalAuthURL
}

// ResolveDefaultJWKSURI returns the configured kp-apiserver JWKS endpoint,
// honoring KP_APISERVER_URL when set on the operator.
func ResolveDefaultJWKSURI() string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv("KP_APISERVER_URL")), "/"); base != "" {
		return base + "/.well-known/jwks.json"
	}
	return DefaultJWKSURI
}

// InferRouteTarget supplies dynamic InferService canary split or GAIE
// InferencePool routing discovered by the GatewayRoute controller.
type InferRouteTarget struct {
	CanaryActive       bool
	StableService      string
	CanaryService      string
	CanaryWeight       int32
	InferencePoolName  string
	InferencePoolGroup string
}

// ResolvedGatewayRoute holds validated and defaulted parameters for materializing
// a Kubernetes Gateway API HTTPRoute, SecurityPolicy, and BackendTrafficPolicy.
type ResolvedGatewayRoute struct {
	GatewayName      string
	GatewayNamespace string
	SectionName      string
	Host             string
	Path             string
	PathType         string
	TargetKind       string
	TargetName       string
	TargetPort       int32
	TLSEnabled       bool
	AuthMode         string
	ClientIPPolicy   *ClientIPPolicy
	Annotations      map[string]string
	URL              string
	Backends         []gatewayv1alpha1.GatewayRouteBackend
	Mirror           *gatewayv1alpha1.GatewayRouteMirrorSpec
	TrafficPolicy    *gatewayv1alpha1.GatewayTrafficPolicySpec
	InferTarget      *InferRouteTarget
	ActiveBackends   []string
}

// IsDedicatedHTTPGateway reports whether gw is a billable single-workspace gateway.
func IsDedicatedHTTPGateway(gw *gatewayv1alpha1.HTTPGateway) bool {
	return gw != nil && gw.Spec.TenancyMode == gatewayv1alpha1.TenancyModeDedicated
}

// HTTPGatewayNamespace returns the namespace where the Gateway API Gateway lives.
// Dedicated gateways default to their owning workspace namespace; Shared gateways
// default to kubeport-system.
func HTTPGatewayNamespace(gw *gatewayv1alpha1.HTTPGateway) string {
	if gw != nil {
		if ns := strings.TrimSpace(gw.Spec.Namespace); ns != "" {
			return ns
		}
		if IsDedicatedHTTPGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) != "" {
			return wellknown.WorkspaceNamespace(strings.TrimSpace(gw.Spec.Workspace))
		}
	}
	return wellknown.SystemNamespace
}

// HTTPGatewayDataPlanePeer returns the namespace and pod selector of the
// Gateway data-plane pods for workspace ingress NetworkPolicy allowlisting.
func HTTPGatewayDataPlanePeer(gw *gatewayv1alpha1.HTTPGateway) GatewayPeer {
	ns := HTTPGatewayNamespace(gw)
	var sel map[string]string
	if gw != nil {
		if dpNS := strings.TrimSpace(gw.Spec.DataPlaneNamespace); dpNS != "" {
			ns = dpNS
		}
		sel = copyStringMap(gw.Spec.DataPlanePodSelector)
		if len(sel) == 0 && IsDedicatedHTTPGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) != "" {
			sel = map[string]string{
				wellknown.LabelGatewayTenancy:   wellknown.GatewayTenancyDedicated,
				wellknown.LabelGatewayWorkspace: strings.TrimSpace(gw.Spec.Workspace),
			}
		}
	}
	return GatewayPeer{
		Namespace:   ns,
		PodSelector: sel,
	}
}

// GatewayRouteObjectName returns the deterministic Gateway API HTTPRoute / SecurityPolicy name.
func GatewayRouteObjectName(route *gatewayv1alpha1.GatewayRoute) string {
	return "kp-route-" + route.Name
}

// ClientTrafficPolicyObjectName returns the Envoy Gateway ClientTrafficPolicy name for an HTTPGateway.
func ClientTrafficPolicyObjectName(gw *gatewayv1alpha1.HTTPGateway) string {
	return "kp-ctp-" + gw.Name
}

// ValidateHTTPGateway checks the cluster HTTPGateway configuration (Gateway API only).
func ValidateHTTPGateway(gw *gatewayv1alpha1.HTTPGateway) error {
	if gw == nil {
		return fmt.Errorf("httpgateway is nil")
	}
	mode := gw.Spec.TenancyMode
	if mode == "" {
		mode = gatewayv1alpha1.TenancyModeShared
	}
	switch mode {
	case gatewayv1alpha1.TenancyModeShared, gatewayv1alpha1.TenancyModeDedicated:
	default:
		return fmt.Errorf("spec.tenancyMode %q must be Shared or Dedicated", gw.Spec.TenancyMode)
	}
	ws := strings.TrimSpace(gw.Spec.Workspace)
	if mode == gatewayv1alpha1.TenancyModeDedicated {
		if ws == "" {
			return fmt.Errorf("spec.workspace is required when spec.tenancyMode is Dedicated")
		}
		for _, allowed := range gw.Spec.AllowedWorkspaces {
			if strings.TrimSpace(allowed) != "" && strings.TrimSpace(allowed) != ws {
				return fmt.Errorf("dedicated httpgateway for workspace %q cannot allow other workspace %q", ws, allowed)
			}
		}
	} else if ws != "" {
		return fmt.Errorf("spec.workspace must be empty when spec.tenancyMode is Shared")
	}
	switch gw.Spec.BillingMode {
	case "", wellknown.BillingSubscription, wellknown.BillingElastic, wellknown.BillingFree:
	default:
		return fmt.Errorf("spec.billingMode %q must be subscription, elastic, or free", gw.Spec.BillingMode)
	}
	if gw.Spec.TrustedProxyHops < 0 || gw.Spec.TrustedProxyHops > 10 {
		return fmt.Errorf("spec.trustedProxyHops %d out of valid range 0-10", gw.Spec.TrustedProxyHops)
	}
	if strings.TrimSpace(gw.Spec.GatewayClassName) == "" {
		return fmt.Errorf("spec.gatewayClassName is required (Kubernetes Gateway API)")
	}
	dialect := gw.Spec.PolicyDialect
	if dialect == "" {
		dialect = DialectAuto
	}
	switch dialect {
	case DialectAuto, DialectEnvoyGateway, DialectCilium, DialectAnnotations:
	default:
		return fmt.Errorf("spec.policyDialect %q must be Auto, EnvoyGateway, Cilium, or Annotations", gw.Spec.PolicyDialect)
	}
	httpPort := gw.Spec.HTTPPort
	if httpPort == 0 {
		httpPort = 80
	}
	if httpPort < 1 || httpPort > 65535 {
		return fmt.Errorf("spec.httpPort %d out of valid range 1-65535", httpPort)
	}
	httpsPort := gw.Spec.HTTPSPort
	if httpsPort == 0 {
		httpsPort = 443
	}
	if httpsPort < 1 || httpsPort > 65535 {
		return fmt.Errorf("spec.httpsPort %d out of valid range 1-65535", httpsPort)
	}
	if base := strings.TrimSpace(gw.Spec.BaseDomain); base != "" {
		norm, err := ValidateDomain(base)
		if err != nil {
			return fmt.Errorf("spec.baseDomain: %w", err)
		}
		if strings.HasPrefix(norm, "*.") {
			return fmt.Errorf("spec.baseDomain %q must not be a wildcard domain", base)
		}
	}
	return nil
}

// ResolveGatewayRoute validates a GatewayRoute against its optional parent HTTPGateway
// and workspace NetworkAccessPolicies, resolving hostname, ports, client-IP ACLs,
// annotations, and external URL.
func ResolveGatewayRoute(
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	wsPolicies []gatewayv1alpha1.NetworkAccessPolicy,
) (*ResolvedGatewayRoute, error) {
	return ResolveGatewayRouteForWorkspace(route, gw, nil, wsPolicies)
}

// ResolveGatewayRouteForWorkspace validates a GatewayRoute against its parent HTTPGateway,
// owning Workspace, and workspace NetworkAccessPolicies.
func ResolveGatewayRouteForWorkspace(
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	wsObj *workspacev1alpha1.Workspace,
	wsPolicies []gatewayv1alpha1.NetworkAccessPolicy,
) (*ResolvedGatewayRoute, error) {
	return ResolveGatewayRouteWithInfer(route, gw, wsObj, wsPolicies, nil)
}

// ResolveGatewayRouteWithInfer validates a GatewayRoute against its parent HTTPGateway,
// owning Workspace, workspace NetworkAccessPolicies, and optional InferService
// canary/GAIE routing metadata.
func ResolveGatewayRouteWithInfer(
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	wsObj *workspacev1alpha1.Workspace,
	wsPolicies []gatewayv1alpha1.NetworkAccessPolicy,
	inferTarget *InferRouteTarget,
) (*ResolvedGatewayRoute, error) {
	if route == nil {
		return nil, fmt.Errorf("gatewayroute is nil")
	}
	ws := strings.TrimSpace(route.Spec.Workspace)
	if ws == "" {
		return nil, fmt.Errorf("spec.workspace is required")
	}
	wsNS := wellknown.WorkspaceNamespace(ws)
	if route.Namespace != "" && route.Namespace != wsNS {
		return nil, fmt.Errorf("spec.workspace %q does not match namespace %q", route.Spec.Workspace, route.Namespace)
	}

	targetName := strings.TrimSpace(route.Spec.TargetName)
	if targetName == "" {
		return nil, fmt.Errorf("spec.targetName is required")
	}

	targetKind := route.Spec.TargetKind
	if targetKind == "" {
		targetKind = "infer"
	}
	switch targetKind {
	case "infer", "devbox", "service":
	default:
		return nil, fmt.Errorf("spec.targetKind %q must be infer, devbox, or service", route.Spec.TargetKind)
	}

	targetPort := route.Spec.TargetPort
	if targetPort == 0 {
		if targetKind == "infer" {
			targetPort = 8000
		} else {
			targetPort = 8080
		}
	}
	if targetPort < 1 || targetPort > 65535 {
		return nil, fmt.Errorf("spec.targetPort %d out of valid range 1-65535", targetPort)
	}

	path := strings.TrimSpace(route.Spec.Path)
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		return nil, fmt.Errorf("spec.path %q must start with '/'", route.Spec.Path)
	}

	pathType := route.Spec.PathType
	if pathType == "" {
		pathType = "Prefix"
	}
	switch pathType {
	case "Prefix", "Exact":
	default:
		return nil, fmt.Errorf("spec.pathType %q must be Prefix or Exact", route.Spec.PathType)
	}

	authMode := route.Spec.AuthMode
	if authMode == "" {
		authMode = "none"
	}
	switch authMode {
	case "none", "sts-jwt", "api-key":
	default:
		return nil, fmt.Errorf("spec.authMode %q must be none, sts-jwt, or api-key", route.Spec.AuthMode)
	}

	if gw != nil {
		if IsDedicatedHTTPGateway(gw) {
			if strings.TrimSpace(gw.Spec.Workspace) != ws {
				return nil, fmt.Errorf("dedicated HTTPGateway %q belongs to workspace %q, not %q", gw.Name, gw.Spec.Workspace, ws)
			}
		} else {
			if wsObj != nil && wsObj.Spec.Network != nil && wsObj.Spec.Network.GatewayAccessMode == gatewayv1alpha1.TenancyModeDedicated {
				return nil, fmt.Errorf("workspace %q requires a Dedicated HTTPGateway (gatewayAccessMode=Dedicated); shared gateway %q is forbidden", ws, gw.Name)
			}
			if len(gw.Spec.AllowedWorkspaces) > 0 && !slices.Contains(gw.Spec.AllowedWorkspaces, ws) {
				return nil, fmt.Errorf("workspace %q is not allowed on HTTPGateway %q", ws, gw.Name)
			}
		}
	} else if wsObj != nil && wsObj.Spec.Network != nil && wsObj.Spec.Network.GatewayAccessMode == gatewayv1alpha1.TenancyModeDedicated {
		return nil, fmt.Errorf("workspace %q requires a Dedicated HTTPGateway (gatewayAccessMode=Dedicated)", ws)
	}

	clientIP, err := CompileWorkspaceClientIPPolicy(wsObj, wsPolicies, route.Spec.AllowedCIDRs, route.Spec.DeniedCIDRs)
	if err != nil {
		return nil, err
	}

	var host string
	if rawHost := strings.TrimSpace(route.Spec.Host); rawHost != "" {
		host, err = ValidateDomain(rawHost)
		if err != nil {
			return nil, fmt.Errorf("spec.host: %w", err)
		}
	} else if gw != nil && strings.TrimSpace(gw.Spec.BaseDomain) != "" {
		base, err := ValidateDomain(gw.Spec.BaseDomain)
		if err != nil {
			return nil, fmt.Errorf("gateway baseDomain: %w", err)
		}
		if strings.HasPrefix(base, "*.") {
			return nil, fmt.Errorf("gateway baseDomain %q must not be a wildcard domain", gw.Spec.BaseDomain)
		}
		host = fmt.Sprintf("%s-%s.%s", wellknown.SanitizeName(route.Name), wellknown.SanitizeName(ws), base)
	} else {
		return nil, fmt.Errorf("spec.host is required when no HTTPGateway baseDomain is configured")
	}

	gatewayName := strings.TrimSpace(route.Spec.GatewayRef)
	if gatewayName == "" {
		if gw != nil && gw.Name != "" {
			gatewayName = gw.Name
		} else {
			gatewayName = DefaultHTTPGatewayName
		}
	}

	var gatewayNamespace string
	if gw != nil {
		// Always bind to the resolved HTTPGateway's authoritative namespace; ignore user-supplied overrides.
		gatewayNamespace = HTTPGatewayNamespace(gw)
	} else {
		gatewayNamespace = strings.TrimSpace(route.Spec.GatewayNamespace)
		if gatewayNamespace == "" {
			gatewayNamespace = HTTPGatewayNamespace(nil)
		}
	}

	tlsEnabled := route.Spec.TLSEnabled
	sectionName := strings.TrimSpace(route.Spec.SectionName)
	if sectionName == "" && tlsEnabled && gw != nil && strings.TrimSpace(gw.Spec.TLSSecretRef) != "" {
		sectionName = "https"
	}

	var annotations map[string]string
	setAnnotation := func(k, v string) {
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[k] = v
	}
	if gw != nil && len(gw.Spec.DefaultAnnotations) > 0 {
		annotations = maps.Clone(gw.Spec.DefaultAnnotations)
	}
	if len(route.Spec.Annotations) > 0 {
		if annotations == nil {
			annotations = make(map[string]string, len(route.Spec.Annotations))
		}
		maps.Copy(annotations, route.Spec.Annotations)
	}
	if authMode != "none" {
		setAnnotation(AnnotationAuthMode, authMode)
	}
	if clientIP != nil && len(clientIP.AllowCIDRs) > 0 {
		setAnnotation(AnnotationAllowCIDRs, strings.Join(clientIP.AllowCIDRs, ","))
	}
	if clientIP != nil && len(clientIP.DenyCIDRs) > 0 {
		setAnnotation(AnnotationDenyCIDRs, strings.Join(clientIP.DenyCIDRs, ","))
	}

	scheme := "http"
	if tlsEnabled {
		scheme = "https"
	}
	endpointURL := scheme + "://" + host
	if path != "/" {
		endpointURL += path
	}

	backends, activeBackends, err := validateRouteBackends(route.Spec.Backends, targetName, targetPort, inferTarget)
	if err != nil {
		return nil, err
	}
	mirror, err := validateRouteMirror(route.Spec.Mirror, targetPort)
	if err != nil {
		return nil, err
	}
	trafficPolicy, err := validateTrafficPolicy(route.Spec.TrafficPolicy)
	if err != nil {
		return nil, err
	}
	if err := ValidateAIGatewayRoute(route); err != nil {
		return nil, err
	}

	return &ResolvedGatewayRoute{
		GatewayName:      gatewayName,
		GatewayNamespace: gatewayNamespace,
		SectionName:      sectionName,
		Host:             host,
		Path:             path,
		PathType:         pathType,
		TargetKind:       targetKind,
		TargetName:       targetName,
		TargetPort:       targetPort,
		TLSEnabled:       tlsEnabled,
		AuthMode:         authMode,
		ClientIPPolicy:   clientIP,
		Annotations:      annotations,
		URL:              endpointURL,
		Backends:         backends,
		Mirror:           mirror,
		TrafficPolicy:    trafficPolicy,
		InferTarget:      inferTarget,
		ActiveBackends:   activeBackends,
	}, nil
}

func validateRouteBackends(
	raw []gatewayv1alpha1.GatewayRouteBackend,
	targetName string,
	defaultPort int32,
	inferTarget *InferRouteTarget,
) ([]gatewayv1alpha1.GatewayRouteBackend, []string, error) {
	if len(raw) == 0 {
		switch {
		case inferTarget != nil && inferTarget.CanaryActive && inferTarget.StableService != "" && inferTarget.CanaryService != "":
			wCanary := inferTarget.CanaryWeight
			if wCanary < 0 {
				wCanary = 0
			} else if wCanary > 100 {
				wCanary = 100
			}
			wStable := 100 - wCanary
			return nil, []string{
				fmt.Sprintf("Service/%s:%d(%d%%)", inferTarget.StableService, defaultPort, wStable),
				fmt.Sprintf("Service/%s:%d(%d%%)", inferTarget.CanaryService, defaultPort, wCanary),
			}, nil
		case inferTarget != nil && inferTarget.InferencePoolName != "":
			return nil, []string{"InferencePool/" + inferTarget.InferencePoolName}, nil
		default:
			return nil, []string{fmt.Sprintf("Service/%s:%d", targetName, defaultPort)}, nil
		}
	}

	out := make([]gatewayv1alpha1.GatewayRouteBackend, 0, len(raw))
	active := make([]string, 0, len(raw))
	for i, b := range raw {
		name := strings.TrimSpace(b.Name)
		if name == "" {
			return nil, nil, fmt.Errorf("spec.backends[%d].name is required", i)
		}
		kind := b.Kind
		if kind == "" {
			kind = "Service"
		}
		switch kind {
		case "Service", "InferencePool":
		default:
			return nil, nil, fmt.Errorf("spec.backends[%d].kind %q must be Service or InferencePool", i, b.Kind)
		}
		port := b.Port
		if kind == "Service" {
			if port == 0 {
				port = defaultPort
			}
			if port < 1 || port > 65535 {
				return nil, nil, fmt.Errorf("spec.backends[%d].port %d out of range 1-65535", i, port)
			}
		}
		if b.Weight != nil && (*b.Weight < 0 || *b.Weight > 1000) {
			return nil, nil, fmt.Errorf("spec.backends[%d].weight %d out of range 0-1000", i, *b.Weight)
		}
		headers := make([]gatewayv1alpha1.GatewayHeaderMatch, 0, len(b.Headers))
		for j, h := range b.Headers {
			hName := strings.TrimSpace(h.Name)
			if hName == "" {
				return nil, nil, fmt.Errorf("spec.backends[%d].headers[%d].name is required", i, j)
			}
			hType := h.Type
			if hType == "" {
				hType = "Exact"
			}
			switch hType {
			case "Exact", "RegularExpression":
			default:
				return nil, nil, fmt.Errorf("spec.backends[%d].headers[%d].type %q must be Exact or RegularExpression", i, j, h.Type)
			}
			headers = append(headers, gatewayv1alpha1.GatewayHeaderMatch{Name: hName, Value: h.Value, Type: hType})
		}
		nb := gatewayv1alpha1.GatewayRouteBackend{
			Name:    name,
			Port:    port,
			Weight:  b.Weight,
			Kind:    kind,
			Headers: headers,
		}
		out = append(out, nb)
		desc := kind + "/" + name
		if kind == "Service" {
			desc += ":" + strconv.Itoa(int(port))
		}
		if b.Weight != nil {
			desc += fmt.Sprintf("(w=%d)", *b.Weight)
		}
		active = append(active, desc)
	}
	return out, active, nil
}

func validateRouteMirror(m *gatewayv1alpha1.GatewayRouteMirrorSpec, defaultPort int32) (*gatewayv1alpha1.GatewayRouteMirrorSpec, error) {
	if m == nil {
		return nil, nil
	}
	target := strings.TrimSpace(m.TargetName)
	if target == "" {
		return nil, fmt.Errorf("spec.mirror.targetName is required")
	}
	port := m.TargetPort
	if port == 0 {
		port = defaultPort
	}
	if port < 1 || port > 65535 {
		return nil, fmt.Errorf("spec.mirror.targetPort %d out of range 1-65535", port)
	}
	if m.FractionPercent < 0 || m.FractionPercent > 100 {
		return nil, fmt.Errorf("spec.mirror.fractionPercent %d out of range 0-100", m.FractionPercent)
	}
	return &gatewayv1alpha1.GatewayRouteMirrorSpec{
		TargetName:      target,
		TargetPort:      port,
		FractionPercent: m.FractionPercent,
	}, nil
}

func validateTrafficPolicy(tp *gatewayv1alpha1.GatewayTrafficPolicySpec) (*gatewayv1alpha1.GatewayTrafficPolicySpec, error) {
	if tp == nil {
		return nil, nil
	}
	out := tp.DeepCopy()
	if out.RateLimit != nil {
		if out.RateLimit.Requests < 1 {
			return nil, fmt.Errorf("spec.trafficPolicy.rateLimit.requests must be >= 1")
		}
		if out.RateLimit.Unit == "" {
			out.RateLimit.Unit = "Minute"
		}
		switch out.RateLimit.Unit {
		case "Second", "Minute", "Hour":
		default:
			return nil, fmt.Errorf("spec.trafficPolicy.rateLimit.unit %q must be Second, Minute, or Hour", out.RateLimit.Unit)
		}
	}
	if out.CircuitBreaker != nil {
		cb := out.CircuitBreaker
		if cb.MaxConnections < 0 || cb.MaxPendingRequests < 0 || cb.MaxParallelRequests < 0 || cb.MaxRetries < 0 {
			return nil, fmt.Errorf("spec.trafficPolicy.circuitBreaker counts must be non-negative")
		}
	}
	if out.Retry != nil {
		if out.Retry.NumRetries < 0 || out.Retry.PerRetryTimeoutSeconds < 0 {
			return nil, fmt.Errorf("spec.trafficPolicy.retry fields must be non-negative")
		}
	}
	if out.LoadBalancer != "" {
		switch out.LoadBalancer {
		case "RoundRobin", "LeastRequest", "Random", "ConsistentHash":
		default:
			return nil, fmt.Errorf("spec.trafficPolicy.loadBalancer %q must be RoundRobin, LeastRequest, Random, or ConsistentHash", out.LoadBalancer)
		}
	}
	if out.TimeoutSeconds < 0 || out.IdleTimeoutSeconds < 0 {
		return nil, fmt.Errorf("spec.trafficPolicy timeouts must be non-negative")
	}
	return out, nil
}

// BuildGatewayObject renders a gateway.networking.k8s.io/v1 Gateway object from HTTPGateway.
// Dedicated gateways restrict listener allowedRoutes strictly to their owning workspace namespace
// and stamp tenancy/workspace labels for least-privilege network isolation.
func BuildGatewayObject(gw *gatewayv1alpha1.HTTPGateway) *unstructured.Unstructured {
	httpPort := gw.Spec.HTTPPort
	if httpPort <= 0 {
		httpPort = 80
	}
	httpsPort := gw.Spec.HTTPSPort
	if httpsPort <= 0 {
		httpsPort = 443
	}

	gwNS := HTTPGatewayNamespace(gw)
	allowedRoutesFn := func() map[string]any {
		if IsDedicatedHTTPGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) != "" {
			wsNS := wellknown.WorkspaceNamespace(strings.TrimSpace(gw.Spec.Workspace))
			if gwNS == wsNS {
				return map[string]any{
					"namespaces": map[string]any{"from": "Same"},
				}
			}
			return map[string]any{
				"namespaces": map[string]any{
					"from": "Selector",
					"selector": map[string]any{
						"matchLabels": map[string]any{
							"kubernetes.io/metadata.name": wsNS,
						},
					},
				},
			}
		}
		if len(gw.Spec.AllowedWorkspaces) > 0 {
			allowedNS := make([]string, 0, len(gw.Spec.AllowedWorkspaces))
			for _, w := range gw.Spec.AllowedWorkspaces {
				if trimmed := strings.TrimSpace(w); trimmed != "" {
					allowedNS = append(allowedNS, wellknown.WorkspaceNamespace(trimmed))
				}
			}
			if len(allowedNS) > 0 {
				slices.Sort(allowedNS)
				allowedNS = slices.Compact(allowedNS)
				vals := make([]any, 0, len(allowedNS))
				for _, ns := range allowedNS {
					vals = append(vals, ns)
				}
				return map[string]any{
					"namespaces": map[string]any{
						"from": "Selector",
						"selector": map[string]any{
							"matchExpressions": []any{
								map[string]any{
									"key":      "kubernetes.io/metadata.name",
									"operator": "In",
									"values":   vals,
								},
							},
						},
					},
				}
			}
		}
		return map[string]any{
			"namespaces": map[string]any{"from": "All"},
		}
	}

	listeners := []any{
		map[string]any{
			"name":          "http",
			"protocol":      "HTTP",
			"port":          int64(httpPort),
			"allowedRoutes": allowedRoutesFn(),
		},
	}
	if tlsSecret := strings.TrimSpace(gw.Spec.TLSSecretRef); tlsSecret != "" {
		listeners = append(listeners, map[string]any{
			"name":     "https",
			"protocol": "HTTPS",
			"port":     int64(httpsPort),
			"tls": map[string]any{
				"mode": "Terminate",
				"certificateRefs": []any{
					map[string]any{
						"kind": "Secret",
						"name": tlsSecret,
					},
				},
			},
			"allowedRoutes": allowedRoutesFn(),
		})
	}

	labels := map[string]any{
		"app.kubernetes.io/managed-by": "kubeport",
		"app.kubernetes.io/part-of":    "kubeport",
		wellknown.LabelGatewayTenancy:  wellknown.GatewayTenancyShared,
	}
	if IsDedicatedHTTPGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) != "" {
		ws := strings.TrimSpace(gw.Spec.Workspace)
		labels[wellknown.LabelGatewayTenancy] = wellknown.GatewayTenancyDedicated
		labels[wellknown.LabelGatewayWorkspace] = ws
		labels[wellknown.LabelWorkspace] = ws
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      gw.Name,
				"namespace": gwNS,
				"labels":    labels,
			},
			"spec": map[string]any{
				"gatewayClassName": strings.TrimSpace(gw.Spec.GatewayClassName),
				"listeners":        listeners,
			},
		},
	}
	obj.SetGroupVersionKind(GatewayAPIGatewayGVK)
	return obj
}

// BuildEnvoyClientTrafficPolicy renders a gateway.envoyproxy.io/v1alpha1 ClientTrafficPolicy
// configuring trusted X-Forwarded-For proxy hops and/or PROXY protocol client-IP preservation
// on the backing Gateway. Returns nil when neither setting is enabled.
func BuildEnvoyClientTrafficPolicy(gw *gatewayv1alpha1.HTTPGateway) *unstructured.Unstructured {
	if gw == nil || (gw.Spec.TrustedProxyHops <= 0 && !gw.Spec.ProxyProtocol) {
		return nil
	}
	spec := map[string]any{
		"targetRefs": []any{
			map[string]any{
				"group": "gateway.networking.k8s.io",
				"kind":  "Gateway",
				"name":  gw.Name,
			},
		},
	}
	if gw.Spec.TrustedProxyHops > 0 {
		spec["clientIPDetection"] = map[string]any{
			"xForwardedFor": map[string]any{
				"numTrustedHops": int64(gw.Spec.TrustedProxyHops),
			},
		}
	}
	if gw.Spec.ProxyProtocol {
		spec["enableProxyProtocol"] = true
	}

	labels := map[string]any{
		"app.kubernetes.io/managed-by": "kubeport",
		"app.kubernetes.io/part-of":    "kubeport",
		wellknown.LabelGatewayTenancy:  wellknown.GatewayTenancyShared,
	}
	if IsDedicatedHTTPGateway(gw) && strings.TrimSpace(gw.Spec.Workspace) != "" {
		ws := strings.TrimSpace(gw.Spec.Workspace)
		labels[wellknown.LabelGatewayTenancy] = wellknown.GatewayTenancyDedicated
		labels[wellknown.LabelGatewayWorkspace] = ws
		labels[wellknown.LabelWorkspace] = ws
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      ClientTrafficPolicyObjectName(gw),
				"namespace": HTTPGatewayNamespace(gw),
				"labels":    labels,
			},
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(EnvoyClientTrafficPolicyGVK)
	return obj
}

// BuildGatewayHTTPRoute renders a gateway.networking.k8s.io/v1 HTTPRoute for a GatewayRoute.
func BuildGatewayHTTPRoute(route *gatewayv1alpha1.GatewayRoute, res *ResolvedGatewayRoute) *unstructured.Unstructured {
	gwPathType := "PathPrefix"
	if res.PathType == "Exact" {
		gwPathType = "Exact"
	}

	meta := map[string]any{
		"name":      GatewayRouteObjectName(route),
		"namespace": route.Namespace,
		"labels": map[string]any{
			wellknown.LabelWorkspace:       route.Spec.Workspace,
			"app.kubernetes.io/managed-by": "kubeport",
			"app.kubernetes.io/part-of":    "kubeport",
			LabelGatewayRoute:              route.Name,
		},
	}
	if len(res.Annotations) > 0 {
		ann := make(map[string]any, len(res.Annotations))
		for k, v := range res.Annotations {
			ann[k] = v
		}
		meta["annotations"] = ann
	}

	parentRef := map[string]any{
		"name":      res.GatewayName,
		"namespace": res.GatewayNamespace,
	}
	if res.SectionName != "" {
		parentRef["sectionName"] = res.SectionName
	}

	rules := buildHTTPRouteRules(gwPathType, res)

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": meta,
			"spec": map[string]any{
				"parentRefs": []any{parentRef},
				"hostnames":  []any{res.Host},
				"rules":      rules,
			},
		},
	}
	obj.SetGroupVersionKind(GatewayAPIHTTPRouteGVK)
	return obj
}

func buildHTTPRouteRules(gwPathType string, res *ResolvedGatewayRoute) []any {
	basePathMatch := map[string]any{
		"path": map[string]any{
			"type":  gwPathType,
			"value": res.Path,
		},
	}
	var mirrorFilters []any
	if res.Mirror != nil {
		reqMirror := map[string]any{
			"backendRef": map[string]any{
				"name": res.Mirror.TargetName,
				"port": int64(res.Mirror.TargetPort),
			},
		}
		if res.Mirror.FractionPercent > 0 && res.Mirror.FractionPercent < 100 {
			reqMirror["fraction"] = map[string]any{
				"numerator":   int64(res.Mirror.FractionPercent),
				"denominator": int64(100),
			}
		}
		mirrorFilters = []any{
			map[string]any{
				"type":          "RequestMirror",
				"requestMirror": reqMirror,
			},
		}
	}
	var timeouts map[string]any
	if res.TrafficPolicy != nil {
		if res.TrafficPolicy.DisableTimeout {
			timeouts = map[string]any{"request": "0s"}
		} else if res.TrafficPolicy.TimeoutSeconds > 0 {
			timeouts = map[string]any{"request": fmt.Sprintf("%ds", res.TrafficPolicy.TimeoutSeconds)}
		}
	}

	makeRule := func(matches []any, backendRefs []any) map[string]any {
		rule := map[string]any{
			"matches":     matches,
			"backendRefs": backendRefs,
		}
		if len(mirrorFilters) > 0 {
			rule["filters"] = mirrorFilters
		}
		if len(timeouts) > 0 {
			rule["timeouts"] = timeouts
		}
		return rule
	}

	if len(res.Backends) > 0 {
		var rules []any
		var defaultRefs []any
		for _, b := range res.Backends {
			ref := renderBackendRef(b)
			if len(b.Headers) > 0 {
				hm := make([]any, 0, len(b.Headers))
				for _, h := range b.Headers {
					hm = append(hm, map[string]any{
						"name":  h.Name,
						"type":  h.Type,
						"value": h.Value,
					})
				}
				match := map[string]any{
					"path": map[string]any{
						"type":  gwPathType,
						"value": res.Path,
					},
					"headers": hm,
				}
				rules = append(rules, makeRule([]any{match}, []any{ref}))
			} else {
				defaultRefs = append(defaultRefs, ref)
			}
		}
		if len(defaultRefs) > 0 {
			rules = append(rules, makeRule([]any{basePathMatch}, defaultRefs))
		}
		return rules
	}

	var defaultRefs []any
	switch {
	case res.InferTarget != nil && res.InferTarget.CanaryActive &&
		res.InferTarget.StableService != "" && res.InferTarget.CanaryService != "":
		wCanary := res.InferTarget.CanaryWeight
		if wCanary < 0 {
			wCanary = 0
		} else if wCanary > 100 {
			wCanary = 100
		}
		wStable := 100 - wCanary
		defaultRefs = []any{
			map[string]any{
				"name":   res.InferTarget.StableService,
				"port":   int64(res.TargetPort),
				"weight": int64(wStable),
			},
			map[string]any{
				"name":   res.InferTarget.CanaryService,
				"port":   int64(res.TargetPort),
				"weight": int64(wCanary),
			},
		}
	case res.InferTarget != nil && res.InferTarget.InferencePoolName != "":
		grp := res.InferTarget.InferencePoolGroup
		if grp == "" {
			grp = GAIEInferencePoolV1GVK.Group
		}
		defaultRefs = []any{
			map[string]any{
				"group": grp,
				"kind":  "InferencePool",
				"name":  res.InferTarget.InferencePoolName,
			},
		}
	default:
		defaultRefs = []any{
			map[string]any{
				"name": res.TargetName,
				"port": int64(res.TargetPort),
			},
		}
	}
	return []any{makeRule([]any{basePathMatch}, defaultRefs)}
}

func renderBackendRef(b gatewayv1alpha1.GatewayRouteBackend) map[string]any {
	ref := map[string]any{
		"name": b.Name,
	}
	if b.Kind == "InferencePool" {
		ref["group"] = GAIEInferencePoolV1GVK.Group
		ref["kind"] = "InferencePool"
	} else {
		ref["port"] = int64(b.Port)
	}
	if b.Weight != nil {
		ref["weight"] = int64(*b.Weight)
	}
	return ref
}

// BuildEnvoyBackendTrafficPolicy renders a gateway.envoyproxy.io/v1alpha1 BackendTrafficPolicy
// enforcing rate limits, circuit breaking, retries, load balancing, and streaming timeouts on HTTPRoute.
func BuildEnvoyBackendTrafficPolicy(
	route *gatewayv1alpha1.GatewayRoute,
	_ *gatewayv1alpha1.HTTPGateway,
	res *ResolvedGatewayRoute,
) *unstructured.Unstructured {
	if route == nil || res == nil {
		return nil
	}
	var aiTRL *gatewayv1alpha1.GatewayTokenRateLimitSpec
	if AIGatewayEnabled(route) {
		aiTRL = route.Spec.AIGateway.TokenRateLimit
	}
	hasAITRL := aiTRL != nil && (aiTRL.TokensPerMinute > 0 || aiTRL.RequestsPerMinute > 0)
	tp := res.TrafficPolicy
	if tp == nil && !hasAITRL {
		return nil
	}
	spec := map[string]any{
		"targetRefs": []any{
			map[string]any{
				"group": "gateway.networking.k8s.io",
				"kind":  "HTTPRoute",
				"name":  GatewayRouteObjectName(route),
			},
		},
	}

	hasPolicy := false
	if tp != nil && tp.RateLimit != nil {
		hasPolicy = true
		rule := map[string]any{
			"limit": map[string]any{
				"requests": tp.RateLimit.Requests,
				"unit":     tp.RateLimit.Unit,
			},
		}
		if tp.RateLimit.PerClientIP {
			rule["clientSelectors"] = []any{
				map[string]any{
					"sourceCIDR": map[string]any{
						"type":  "Distinct",
						"value": "0.0.0.0/0",
					},
				},
			}
		}
		spec["rateLimit"] = map[string]any{
			"type": "Local",
			"local": map[string]any{
				"rules": []any{rule},
			},
		}
	} else if hasAITRL {
		var rules []any
		if aiTRL.RequestsPerMinute > 0 {
			rules = append(rules, map[string]any{
				"limit": map[string]any{
					"requests": aiTRL.RequestsPerMinute,
					"unit":     "Minute",
				},
			})
		}
		if aiTRL.TokensPerMinute > 0 {
			rules = append(rules, map[string]any{
				"clientSelectors": []any{
					map[string]any{
						"headers": []any{
							map[string]any{
								"name": "x-ai-eg-model",
								"type": "Present",
							},
						},
					},
				},
				"limit": map[string]any{
					"requests": aiTRL.TokensPerMinute,
					"unit":     "Minute",
				},
				"cost": map[string]any{
					"request": map[string]any{
						"from":   "Number",
						"number": int64(0),
					},
					"response": map[string]any{
						"from": "Metadata",
						"metadata": map[string]any{
							"namespace": "io.envoy.ai_gateway",
							"key":       "llm_weighted_token",
						},
					},
				},
			})
		}
		if len(rules) > 0 {
			hasPolicy = true
			spec["rateLimit"] = map[string]any{
				"type": "Local",
				"local": map[string]any{
					"rules": rules,
				},
			}
		}
		// Keep SSE LLM streams open when token rate limiting is active unless caller overrode timeouts.
		if tp == nil || (!tp.DisableTimeout && tp.TimeoutSeconds == 0) {
			hasPolicy = true
			spec["timeout"] = map[string]any{
				"http": map[string]any{
					"requestTimeout": "0s",
				},
			}
		}
	}
	if tp != nil {
		if cb := tp.CircuitBreaker; cb != nil {
			cbSpec := map[string]any{}
			if cb.MaxConnections > 0 {
				cbSpec["maxConnections"] = int64(cb.MaxConnections)
			}
			if cb.MaxPendingRequests > 0 {
				cbSpec["maxPendingRequests"] = int64(cb.MaxPendingRequests)
			}
			if cb.MaxParallelRequests > 0 {
				cbSpec["maxParallelRequests"] = int64(cb.MaxParallelRequests)
			}
			if cb.MaxRetries > 0 {
				cbSpec["maxRetries"] = int64(cb.MaxRetries)
			}
			if len(cbSpec) > 0 {
				hasPolicy = true
				spec["circuitBreaker"] = cbSpec
			}
		}
		if rt := tp.Retry; rt != nil {
			hasPolicy = true
			retrySpec := map[string]any{}
			if rt.NumRetries > 0 {
				retrySpec["numRetries"] = int64(rt.NumRetries)
			}
			if len(rt.RetryOn) > 0 {
				retryOn := make([]any, 0, len(rt.RetryOn))
				for _, v := range rt.RetryOn {
					retryOn = append(retryOn, v)
				}
				retrySpec["retryOn"] = map[string]any{"triggers": retryOn}
			}
			if rt.PerRetryTimeoutSeconds > 0 {
				retrySpec["perRetry"] = map[string]any{
					"timeout": fmt.Sprintf("%ds", rt.PerRetryTimeoutSeconds),
				}
			}
			spec["retry"] = retrySpec
		}
		if tp.LoadBalancer != "" {
			hasPolicy = true
			spec["loadBalancer"] = map[string]any{
				"type": tp.LoadBalancer,
			}
		}
		if tp.DisableTimeout || tp.TimeoutSeconds > 0 || tp.IdleTimeoutSeconds > 0 {
			hasPolicy = true
			httpTimeout := map[string]any{}
			if tp.DisableTimeout {
				httpTimeout["requestTimeout"] = "0s"
			} else if tp.TimeoutSeconds > 0 {
				httpTimeout["requestTimeout"] = fmt.Sprintf("%ds", tp.TimeoutSeconds)
			}
			if tp.IdleTimeoutSeconds > 0 {
				httpTimeout["connectionIdleTimeout"] = fmt.Sprintf("%ds", tp.IdleTimeoutSeconds)
			}
			spec["timeout"] = map[string]any{"http": httpTimeout}
		}
	}
	if !hasPolicy {
		return nil
	}

	annotations := map[string]any{}
	if hasAITRL && aiTRL.TokensPerMinute > 0 {
		annotations["gateway.scclabs.dev/ai-tokens-per-minute"] = strconv.FormatInt(aiTRL.TokensPerMinute, 10)
	}
	meta := map[string]any{
		"name":      GatewayRouteObjectName(route),
		"namespace": route.Namespace,
		"labels": map[string]any{
			wellknown.LabelWorkspace:       route.Spec.Workspace,
			"app.kubernetes.io/managed-by": "kubeport",
			"app.kubernetes.io/part-of":    "kubeport",
			LabelGatewayRoute:              route.Name,
		},
	}
	if len(annotations) > 0 {
		meta["annotations"] = annotations
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": meta,
			"spec":     spec,
		},
	}
	obj.SetGroupVersionKind(EnvoyBackendTrafficPolicyGVK)
	return obj
}

// BuildEnvoySecurityPolicy renders a gateway.envoyproxy.io/v1alpha1 SecurityPolicy
// enforcing client-IP authorization and/or edge JWT/extAuth on the materialized HTTPRoute.
// Returns nil when neither client-IP ACLs nor edge authentication apply.
func BuildEnvoySecurityPolicy(
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	res *ResolvedGatewayRoute,
) *unstructured.Unstructured {
	if route == nil || res == nil {
		return nil
	}
	hasACL := res.ClientIPPolicy.HasRestriction()
	hasAuth := res.AuthMode != "" && res.AuthMode != "none"
	if !hasACL && !hasAuth {
		return nil
	}
	wsName := strings.TrimSpace(route.Spec.Workspace)
	requireSTSWorkspace := res.AuthMode == "sts-jwt" && wsName != ""

	spec := map[string]any{
		"targetRefs": []any{
			map[string]any{
				"group": "gateway.networking.k8s.io",
				"kind":  "HTTPRoute",
				"name":  GatewayRouteObjectName(route),
			},
		},
	}

	if hasACL || requireSTSWorkspace {
		defaultAction := "Allow"
		if requireSTSWorkspace || (res.ClientIPPolicy != nil && (res.ClientIPPolicy.DenyAll || len(res.ClientIPPolicy.AllowCIDRs) > 0)) {
			defaultAction = "Deny"
		}
		var rules []any
		// Deny rules come first so deny always overrides allow.
		if res.ClientIPPolicy != nil && len(res.ClientIPPolicy.DenyCIDRs) > 0 {
			denyList := make([]any, 0, len(res.ClientIPPolicy.DenyCIDRs))
			for _, c := range res.ClientIPPolicy.DenyCIDRs {
				denyList = append(denyList, c)
			}
			rules = append(rules, map[string]any{
				"name":   "deny-client-cidrs",
				"action": "Deny",
				"principal": map[string]any{
					"clientCIDRs": denyList,
				},
			})
		}
		denyAll := res.ClientIPPolicy != nil && res.ClientIPPolicy.DenyAll
		if !denyAll {
			var allowCIDRs []string
			if res.ClientIPPolicy != nil {
				allowCIDRs = res.ClientIPPolicy.AllowCIDRs
			}
			if len(allowCIDRs) > 0 || requireSTSWorkspace {
				principal := map[string]any{}
				ruleName := "allow-client-cidrs"
				if len(allowCIDRs) > 0 {
					allowList := make([]any, 0, len(allowCIDRs))
					for _, c := range allowCIDRs {
						allowList = append(allowList, c)
					}
					principal["clientCIDRs"] = allowList
				} else {
					ruleName = "allow-workspace-jwt"
				}
				if requireSTSWorkspace {
					principal["jwt"] = map[string]any{
						"provider": "kubeport-sts",
						"claims": []any{
							map[string]any{
								"name":   "workspace",
								"values": []any{wsName},
							},
						},
					}
				}
				rules = append(rules, map[string]any{
					"name":      ruleName,
					"action":    "Allow",
					"principal": principal,
				})
			}
		}
		authz := map[string]any{
			"defaultAction": defaultAction,
		}
		if len(rules) > 0 {
			authz["rules"] = rules
		}
		spec["authorization"] = authz
	}

	switch res.AuthMode {
	case "sts-jwt":
		jwksURI := ResolveDefaultJWKSURI()
		if gw != nil && strings.TrimSpace(gw.Spec.JWKSURI) != "" {
			jwksURI = strings.TrimSpace(gw.Spec.JWKSURI)
		}
		spec["jwt"] = map[string]any{
			"providers": []any{
				map[string]any{
					"name": "kubeport-sts",
					"remoteJWKS": map[string]any{
						"uri": jwksURI,
					},
					"claimToHeaders": []any{
						map[string]any{"claim": "sub", "header": "X-Kubeport-User"},
						map[string]any{"claim": "workspace", "header": "X-Kubeport-Workspace"},
					},
				},
			},
		}
	case "api-key":
		authURL := ResolveDefaultExternalAuthURL()
		if gw != nil && strings.TrimSpace(gw.Spec.ExternalAuthURL) != "" {
			authURL = strings.TrimSpace(gw.Spec.ExternalAuthURL)
		}
		svcName, svcNS, svcPort, authPath := parseServiceURL(authURL)
		spec["extAuth"] = map[string]any{
			"http": map[string]any{
				"backendRefs": []any{
					map[string]any{
						"name":      svcName,
						"namespace": svcNS,
						"port":      int64(svcPort),
					},
				},
				"path": authPath + "?workspace=" + url.QueryEscape(route.Spec.Workspace),
				"headersToBackend": []any{
					"X-Kubeport-User",
					"X-Kubeport-Workspace",
					"X-Kubeport-Role",
				},
			},
			"headersToExtAuth": []any{
				"Authorization",
				"X-Api-Key",
				"X-Kubeport-Workspace",
			},
		}
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      GatewayRouteObjectName(route),
				"namespace": route.Namespace,
				"labels": map[string]any{
					wellknown.LabelWorkspace:       route.Spec.Workspace,
					"app.kubernetes.io/managed-by": "kubeport",
					"app.kubernetes.io/part-of":    "kubeport",
					LabelGatewayRoute:              route.Name,
				},
			},
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(EnvoySecurityPolicyGVK)
	return obj
}

// BuildEnvoyExtAuthReferenceGrant renders a Gateway API ReferenceGrant in the
// target ext-auth Service namespace so cross-namespace SecurityPolicy objects
// can reference kp-apiserver. Returns nil if the target Service is in the same namespace.
func BuildEnvoyExtAuthReferenceGrant(
	route *gatewayv1alpha1.GatewayRoute,
	gw *gatewayv1alpha1.HTTPGateway,
	res *ResolvedGatewayRoute,
) *unstructured.Unstructured {
	if route == nil || res == nil || res.AuthMode != "api-key" {
		return nil
	}
	authURL := ResolveDefaultExternalAuthURL()
	if gw != nil && strings.TrimSpace(gw.Spec.ExternalAuthURL) != "" {
		authURL = strings.TrimSpace(gw.Spec.ExternalAuthURL)
	}
	svcName, svcNS, _, _ := parseServiceURL(authURL)
	if svcNS == "" || svcNS == route.Namespace {
		return nil
	}
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      "kp-extauth-" + wellknown.SanitizeName(route.Namespace),
				"namespace": svcNS,
				"labels": map[string]any{
					wellknown.LabelWorkspace:       route.Spec.Workspace,
					"app.kubernetes.io/managed-by": "kubeport",
					"app.kubernetes.io/part-of":    "kubeport",
				},
			},
			"spec": map[string]any{
				"from": []any{
					map[string]any{
						"group":     "gateway.envoyproxy.io",
						"kind":      "SecurityPolicy",
						"namespace": route.Namespace,
					},
				},
				"to": []any{
					map[string]any{
						"group": "",
						"kind":  "Service",
						"name":  svcName,
					},
				},
			},
		},
	}
	obj.SetGroupVersionKind(GatewayAPIReferenceGrantGVK)
	return obj
}

func parseServiceURL(raw string) (svcName, svcNS string, port int32, path string) {
	svcName = "kp-apiserver"
	svcNS = wellknown.SystemNamespace
	port = 80
	path = "/v1/auth/verify"

	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" {
		return svcName, svcNS, port, path
	}
	if u.Path != "" {
		path = u.Path
	}
	host := u.Hostname()
	if parts := strings.Split(host, "."); len(parts) >= 2 {
		svcName = parts[0]
		svcNS = parts[1]
	} else if host != "" {
		svcName = host
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil && n > 0 && n <= 65535 {
			port = int32(n)
		}
	} else if u.Scheme == "https" {
		port = 443
	}
	return svcName, svcNS, port, path
}
