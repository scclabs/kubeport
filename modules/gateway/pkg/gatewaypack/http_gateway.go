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
	"slices"
	"strings"

	networkingv1 "k8s.io/api/networking/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

const (
	// DriverIngress projects IngressRoute onto networking.k8s.io/v1.Ingress.
	DriverIngress = "Ingress"
	// DriverGatewayAPI projects HTTPGateway/IngressRoute onto gateway.networking.k8s.io/v1.
	DriverGatewayAPI = "GatewayAPI"

	// AnnotationAuthMode records edge authentication intent on materialized Ingress/HTTPRoute objects.
	AnnotationAuthMode = "gateway.scclabs.dev/auth-mode"
	// LabelIngressRoute links a materialized Ingress or HTTPRoute back to its owning IngressRoute CR.
	LabelIngressRoute = "gateway.scclabs.dev/ingress-route"
	// DefaultHTTPGatewayName is used when IngressRoute omits spec.gatewayRef.
	DefaultHTTPGatewayName = "default"
)

var (
	// GatewayAPIGatewayGVK is the Kubernetes Gateway API Gateway resource.
	GatewayAPIGatewayGVK = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "Gateway"}
	// GatewayAPIHTTPRouteGVK is the Kubernetes Gateway API HTTPRoute resource.
	GatewayAPIHTTPRouteGVK = schema.GroupVersionKind{Group: "gateway.networking.k8s.io", Version: "v1", Kind: "HTTPRoute"}
)

// ResolvedIngressRoute holds validated and defaulted parameters for materializing
// either a Kubernetes Ingress or Gateway API HTTPRoute.
type ResolvedIngressRoute struct {
	Driver           string
	IngressClassName string
	GatewayName      string
	GatewayNamespace string
	Host             string
	Path             string
	PathType         string
	TargetKind       string
	TargetName       string
	TargetPort       int32
	TLSEnabled       bool
	TLSSecretName    string
	AuthMode         string
	Annotations      map[string]string
	URL              string
}

// HTTPGatewayNamespace returns the namespace where a GatewayAPI Gateway lives.
func HTTPGatewayNamespace(gw *gatewayv1alpha1.HTTPGateway) string {
	if gw != nil {
		if ns := strings.TrimSpace(gw.Spec.Namespace); ns != "" {
			return ns
		}
	}
	return wellknown.SystemNamespace
}

// IngressRouteObjectName returns the deterministic Ingress / HTTPRoute name.
func IngressRouteObjectName(route *gatewayv1alpha1.IngressRoute) string {
	return "kp-route-" + route.Name
}

// ValidateHTTPGateway checks the cluster HTTPGateway configuration.
func ValidateHTTPGateway(gw *gatewayv1alpha1.HTTPGateway) error {
	if gw == nil {
		return fmt.Errorf("httpgateway is nil")
	}
	switch gw.Spec.Driver {
	case DriverIngress, DriverGatewayAPI:
	default:
		return fmt.Errorf("spec.driver %q must be Ingress or GatewayAPI", gw.Spec.Driver)
	}
	if gw.Spec.Driver == DriverGatewayAPI && strings.TrimSpace(gw.Spec.GatewayClassName) == "" {
		return fmt.Errorf("spec.gatewayClassName is required when driver is GatewayAPI")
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

// ResolveIngressRoute validates an IngressRoute against its optional parent HTTPGateway
// and resolves driver, hostname, ports, annotations, and external URL.
func ResolveIngressRoute(route *gatewayv1alpha1.IngressRoute, gw *gatewayv1alpha1.HTTPGateway) (*ResolvedIngressRoute, error) {
	if route == nil {
		return nil, fmt.Errorf("ingressroute is nil")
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

	if gw != nil && len(gw.Spec.AllowedWorkspaces) > 0 && !slices.Contains(gw.Spec.AllowedWorkspaces, ws) {
		return nil, fmt.Errorf("workspace %q is not allowed on HTTPGateway %q", ws, gw.Name)
	}

	driver := route.Spec.Driver
	if driver == "" || driver == "Auto" {
		if gw != nil && gw.Spec.Driver != "" {
			driver = gw.Spec.Driver
		} else {
			driver = DriverIngress
		}
	}
	switch driver {
	case DriverIngress, DriverGatewayAPI:
	default:
		return nil, fmt.Errorf("spec.driver %q must be Auto, Ingress, or GatewayAPI", route.Spec.Driver)
	}

	var host string
	if rawHost := strings.TrimSpace(route.Spec.Host); rawHost != "" {
		var err error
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

	ingressClassName := strings.TrimSpace(route.Spec.IngressClassName)
	if ingressClassName == "" && gw != nil {
		ingressClassName = strings.TrimSpace(gw.Spec.IngressClassName)
	}

	gatewayName := strings.TrimSpace(route.Spec.GatewayRef)
	if gatewayName == "" {
		if gw != nil && gw.Name != "" {
			gatewayName = gw.Name
		} else {
			gatewayName = DefaultHTTPGatewayName
		}
	}

	gatewayNamespace := strings.TrimSpace(route.Spec.GatewayNamespace)
	if gatewayNamespace == "" {
		gatewayNamespace = HTTPGatewayNamespace(gw)
	}

	tlsSecretName := strings.TrimSpace(route.Spec.TLSSecretName)
	if tlsSecretName == "" && gw != nil {
		tlsSecretName = strings.TrimSpace(gw.Spec.TLSSecretRef)
	}
	tlsEnabled := route.Spec.TLSEnabled || route.Spec.TLSSecretName != ""

	var annotations map[string]string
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
		if annotations == nil {
			annotations = map[string]string{}
		}
		annotations[AnnotationAuthMode] = authMode
	}

	scheme := "http"
	if tlsEnabled {
		scheme = "https"
	}
	url := scheme + "://" + host
	if path != "/" {
		url += path
	}

	return &ResolvedIngressRoute{
		Driver:           driver,
		IngressClassName: ingressClassName,
		GatewayName:      gatewayName,
		GatewayNamespace: gatewayNamespace,
		Host:             host,
		Path:             path,
		PathType:         pathType,
		TargetKind:       targetKind,
		TargetName:       targetName,
		TargetPort:       targetPort,
		TLSEnabled:       tlsEnabled,
		TLSSecretName:    tlsSecretName,
		AuthMode:         authMode,
		Annotations:      annotations,
		URL:              url,
	}, nil
}

// BuildGatewayObject renders a gateway.networking.k8s.io/v1 Gateway object from HTTPGateway.
func BuildGatewayObject(gw *gatewayv1alpha1.HTTPGateway) *unstructured.Unstructured {
	httpPort := gw.Spec.HTTPPort
	if httpPort <= 0 {
		httpPort = 80
	}
	httpsPort := gw.Spec.HTTPSPort
	if httpsPort <= 0 {
		httpsPort = 443
	}

	allNamespaces := map[string]any{
		"namespaces": map[string]any{"from": "All"},
	}
	listeners := []any{
		map[string]any{
			"name":          "http",
			"protocol":      "HTTP",
			"port":          int64(httpPort),
			"allowedRoutes": allNamespaces,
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
			"allowedRoutes": map[string]any{
				"namespaces": map[string]any{"from": "All"},
			},
		})
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      gw.Name,
				"namespace": HTTPGatewayNamespace(gw),
				"labels": map[string]any{
					"app.kubernetes.io/managed-by": "kubeport",
					"app.kubernetes.io/part-of":    "kubeport",
				},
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

// BuildKubernetesIngress renders a networking.k8s.io/v1 Ingress object for an IngressRoute.
func BuildKubernetesIngress(route *gatewayv1alpha1.IngressRoute, res *ResolvedIngressRoute) *networkingv1.Ingress {
	pt := networkingv1.PathTypePrefix
	if res.PathType == "Exact" {
		pt = networkingv1.PathTypeExact
	}
	var ingressClass *string
	if res.IngressClassName != "" {
		c := res.IngressClassName
		ingressClass = &c
	}

	ing := &networkingv1.Ingress{
		ObjectMeta: metav1.ObjectMeta{
			Name:        IngressRouteObjectName(route),
			Namespace:   route.Namespace,
			Annotations: maps.Clone(res.Annotations),
			Labels: map[string]string{
				wellknown.LabelWorkspace:       route.Spec.Workspace,
				"app.kubernetes.io/managed-by": "kubeport",
				"app.kubernetes.io/part-of":    "kubeport",
				LabelIngressRoute:              route.Name,
			},
		},
		Spec: networkingv1.IngressSpec{
			IngressClassName: ingressClass,
			Rules: []networkingv1.IngressRule{{
				Host: res.Host,
				IngressRuleValue: networkingv1.IngressRuleValue{
					HTTP: &networkingv1.HTTPIngressRuleValue{
						Paths: []networkingv1.HTTPIngressPath{{
							Path:     res.Path,
							PathType: &pt,
							Backend: networkingv1.IngressBackend{
								Service: &networkingv1.IngressServiceBackend{
									Name: res.TargetName,
									Port: networkingv1.ServiceBackendPort{Number: res.TargetPort},
								},
							},
						}},
					},
				},
			}},
		},
	}

	if res.TLSEnabled {
		tls := networkingv1.IngressTLS{Hosts: []string{res.Host}}
		if res.TLSSecretName != "" {
			tls.SecretName = res.TLSSecretName
		}
		ing.Spec.TLS = []networkingv1.IngressTLS{tls}
	}
	return ing
}

// BuildGatewayHTTPRoute renders a gateway.networking.k8s.io/v1 HTTPRoute for an IngressRoute.
func BuildGatewayHTTPRoute(route *gatewayv1alpha1.IngressRoute, res *ResolvedIngressRoute) *unstructured.Unstructured {
	gwPathType := "PathPrefix"
	if res.PathType == "Exact" {
		gwPathType = "Exact"
	}

	meta := map[string]any{
		"name":      IngressRouteObjectName(route),
		"namespace": route.Namespace,
		"labels": map[string]any{
			wellknown.LabelWorkspace:       route.Spec.Workspace,
			"app.kubernetes.io/managed-by": "kubeport",
			"app.kubernetes.io/part-of":    "kubeport",
			LabelIngressRoute:              route.Name,
		},
	}
	if len(res.Annotations) > 0 {
		ann := make(map[string]any, len(res.Annotations))
		for k, v := range res.Annotations {
			ann[k] = v
		}
		meta["annotations"] = ann
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": meta,
			"spec": map[string]any{
				"parentRefs": []any{
					map[string]any{
						"name":      res.GatewayName,
						"namespace": res.GatewayNamespace,
					},
				},
				"hostnames": []any{res.Host},
				"rules": []any{
					map[string]any{
						"matches": []any{
							map[string]any{
								"path": map[string]any{
									"type":  gwPathType,
									"value": res.Path,
								},
							},
						},
						"backendRefs": []any{
							map[string]any{
								"name": res.TargetName,
								"port": int64(res.TargetPort),
							},
						},
					},
				},
			},
		},
	}
	obj.SetGroupVersionKind(GatewayAPIHTTPRouteGVK)
	return obj
}
