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

package compiler

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	// DevBoxSSHIdentitySecretName is the sshgw platform identity Secret. Its
	// public key must be accepted by every DevBox backend the gateway logs in to.
	DevBoxSSHIdentitySecretName = "sshgw-identity"
	// DevBoxSSHIdentityPublicKey is the key inside that Secret.
	DevBoxSSHIdentityPublicKey = "ssh-publickey"

	// AnnotationDevBoxSSHIdentityHash records the SHA-256 of the identity key
	// last merged into authorizedKeys, so a rotated key can be withdrawn without
	// touching the user's own keys. The canonical key lives in wellknown.
	AnnotationDevBoxSSHIdentityHash = wellknown.AnnotationSSHIdentityHash

	maxDevBoxSSHUsernameLen = 32
	maxDevBoxDNSLabelLen    = 63
)

// DevBoxAccessOptions carries the cluster-level gateway assembly configuration
// used when projecting companion routes and synthesizing read-side endpoints.
type DevBoxAccessOptions struct {
	SSHGatewayName      string
	SSHGatewayNamespace string
	HTTPEnabled         bool
	HTTPParentName      string
	HTTPParentNamespace string
	HTTPSectionName     string
	Domain              string
	PublicHTTPSPort     int
}

// DevBoxServiceName is the cluster-internal Service that fronts the DevBox
// access ports. New devbox releases publish it in status.serviceName; older
// ones used the DevBox name, which is kept as the fallback.
func DevBoxServiceName(box *unstructured.Unstructured) string {
	name, _, _ := unstructured.NestedString(box.Object, "status", "serviceName")
	if strings.TrimSpace(name) != "" {
		return name
	}
	return box.GetName()
}

// DevBoxSSHEnabled reports whether the DevBox runs its built-in sshd.
func DevBoxSSHEnabled(box *unstructured.Unstructured) bool {
	enabled, _, _ := unstructured.NestedBool(box.Object, "spec", "access", "ssh", "enabled")
	return enabled
}

// DevBoxSSHUsername is the stable login name a user claims on the SSH gateway.
// The namespace is part of it because a username is claimed across the whole
// gateway and two projects may both run a DevBox called "dev".
func DevBoxSSHUsername(box *unstructured.Unstructured) string {
	base := sanitizeSSHUsername(box.GetNamespace() + "-" + box.GetName())
	if len(base) <= maxDevBoxSSHUsernameLen {
		return base
	}
	sum := sha256.Sum256([]byte(box.GetNamespace() + "/" + box.GetName()))
	return base[:maxDevBoxSSHUsernameLen-len("-")-2*4] + "-" + hex.EncodeToString(sum[:4])
}

// DevBoxSSHBackendUsername is the account the gateway logs in to inside the
// DevBox. The route schema only accepts lowercase names, so anything else falls
// back to root, which is what the built-in server runs as regardless.
func DevBoxSSHBackendUsername(box *unstructured.Unstructured) string {
	raw, _, _ := unstructured.NestedString(box.Object, "spec", "access", "ssh", "username")
	if raw == "" {
		return "root"
	}
	if sanitizeSSHUsername(raw) != raw {
		return "root"
	}
	return raw
}

// DevBoxSSHRouteName is the companion SSHRoute name. It deliberately matches the
// DevBox (and its Service) so older client SSH configurations keep working.
func DevBoxSSHRouteName(devboxName string) string { return devboxName }

// CompileDevBoxSSHRoute builds the companion sshgw.scclabs.dev/v1alpha1
// SSHRoute that publishes the DevBox on the configured SSH gateway. userKeys
// are the client keys; the gateway's own identity key is intentionally not
// forwarded as a client credential.
func CompileDevBoxSSHRoute(
	box *unstructured.Unstructured,
	gatewayName, gatewayNS string,
	userKeys, sourceCIDRs []string,
) *unstructured.Unstructured {
	if box == nil || !DevBoxSSHEnabled(box) || len(userKeys) == 0 {
		return nil
	}
	serviceName := DevBoxServiceName(box)
	if serviceName == "" {
		return nil
	}

	rule := map[string]any{
		"matches":        []any{map[string]any{"username": DevBoxSSHUsername(box)}},
		"authorizedKeys": stringSliceToAny(userKeys),
		"backendRefs": []any{
			map[string]any{
				"name":     serviceName,
				"port":     int64(22),
				"username": DevBoxSSHBackendUsername(box),
			},
		},
	}
	if len(sourceCIDRs) > 0 {
		rule["allowedCIDRs"] = stringSliceToAny(sourceCIDRs)
	}

	route := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "sshgw.scclabs.dev/v1alpha1",
			"kind":       "SSHRoute",
			"metadata": map[string]any{
				"name":      DevBoxSSHRouteName(box.GetName()),
				"namespace": box.GetNamespace(),
				"labels": map[string]any{
					wellknown.LabelManagedBy:  wellknown.ManagedByValue,
					wellknown.LabelParentKind: "DevBox",
					wellknown.LabelParentName: box.GetName(),
					wellknown.LabelDevBoxName: box.GetName(),
				},
				"annotations": map[string]any{
					wellknown.AnnotationParentGen: fmt.Sprintf("%d", box.GetGeneration()),
				},
			},
			"spec": map[string]any{
				"parentRefs": []any{
					map[string]any{
						"name":      firstNonEmptyString(gatewayName, "default"),
						"namespace": firstNonEmptyString(gatewayNS, wellknown.DefaultSystemNS),
					},
				},
				"rules": []any{rule},
			},
		},
	}
	setDevBoxOwner(route, box)
	return route
}

// DevBoxAuthorizedKeysPatch compiles the SSA patch that merges the gateway
// identity key into spec.access.ssh.authorizedKeys under the projection field
// manager. userKeys is the caller's own set with both the current and the
// previously merged identity key removed. A nil patch means nothing needs to be
// written; a non-nil patch is always applied so a rotated key can be withdrawn.
func DevBoxAuthorizedKeysPatch(box *unstructured.Unstructured, identityKey string) (patch *unstructured.Unstructured, userKeys []string) {
	if box == nil {
		return nil, nil
	}
	current, _, _ := unstructured.NestedStringSlice(box.Object, "spec", "access", "ssh", "authorizedKeys")
	oldHash := box.GetAnnotations()[AnnotationDevBoxSSHIdentityHash]
	identityKey = strings.TrimSpace(identityKey)

	for _, key := range current {
		trimmed := strings.TrimSpace(key)
		if trimmed == "" {
			continue
		}
		if identityKey != "" && trimmed == identityKey {
			continue
		}
		if oldHash != "" && sshKeyHash(trimmed) == oldHash {
			continue
		}
		userKeys = append(userKeys, key)
	}

	if identityKey == "" && oldHash == "" {
		return nil, userKeys
	}

	annotations := map[string]any{}
	if identityKey != "" {
		annotations[AnnotationDevBoxSSHIdentityHash] = sshKeyHash(identityKey)
	}
	merged := append([]string{}, userKeys...)
	if identityKey != "" {
		merged = append(merged, identityKey)
	}
	spec := map[string]any{"access": map[string]any{"ssh": map[string]any{
		"authorizedKeys": stringSliceToAny(merged),
	}}}
	patch = &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata": map[string]any{
			"name":        box.GetName(),
			"namespace":   box.GetNamespace(),
			"annotations": annotations,
		},
		"spec": spec,
	}}
	return patch, userKeys
}

// DevBoxHTTPPort is one public hostname the projection publishes.
type DevBoxHTTPPort struct {
	Name     string
	Port     int64
	Protocol string
}

// DevBoxHTTPHost is the public hostname for one port:
// <port>-<devbox>-<namespace>.<domain>. All three parts are needed because two
// projects may run "dev" and one project may expose "api" twice.
func DevBoxHTTPHost(box *unstructured.Unstructured, portName, domain string) string {
	label := dnsLabel(portName + "-" + box.GetName() + "-" + box.GetNamespace())
	return label + "." + strings.Trim(strings.TrimSpace(domain), ".")
}

// DevBoxHTTPURL renders a public URL, omitting the port when it is the scheme
// default.
func DevBoxHTTPURL(host string, publicPort int, scheme string) string {
	scheme = firstNonEmptyString(scheme, "https")
	if publicPort <= 0 || (publicPort == 443 && scheme == "https") || (publicPort == 80 && scheme == "http") {
		return scheme + "://" + host + "/"
	}
	return fmt.Sprintf("%s://%s:%d/", scheme, host, publicPort)
}

// DevBoxHTTPBundle holds the companion Gateway API objects.
type DevBoxHTTPBundle struct {
	HTTPRoutes []*unstructured.Unstructured
	GRPCRoutes []*unstructured.Unstructured
}

// CompileDevBoxHTTPAccess builds Gateway API HTTPRoute/GRPCRoute objects for
// the DevBox's custom HTTP and gRPC ports. DevBox no longer runs a managed
// JupyterLab, so spec.access.ports is the only HTTP surface.
func CompileDevBoxHTTPAccess(box *unstructured.Unstructured, opts *DevBoxAccessOptions) *DevBoxHTTPBundle {
	out := &DevBoxHTTPBundle{}
	if box == nil || opts == nil || !opts.HTTPEnabled || strings.TrimSpace(opts.Domain) == "" {
		return out
	}
	service := DevBoxServiceName(box)
	if service == "" {
		return out
	}
	for _, port := range devBoxExtraPorts(box) {
		if strings.EqualFold(port.Protocol, "GRPC") {
			out.GRPCRoutes = append(out.GRPCRoutes, grpcRouteObj(box, opts, port, service))
			continue
		}
		out.HTTPRoutes = append(out.HTTPRoutes, httpRouteObj(box, opts, port, service))
	}
	return out
}

// DevBoxEndpointSSH returns the SSH target a view should publish. It prefers
// the gateway address once the route is accepted and the backend resolved, and
// otherwise falls back to the cluster-internal Service.
func DevBoxEndpointSSH(box, route, gateway *unstructured.Unstructured) string {
	if box == nil || !DevBoxSSHEnabled(box) {
		return ""
	}
	if route != nil && gateway != nil && SSHRouteReady(route) {
		if addrs, _, _ := unstructured.NestedStringSlice(gateway.Object, "status", "addresses"); len(addrs) > 0 {
			return DevBoxSSHUsername(box) + "@" + addrs[0]
		}
	}
	service := DevBoxServiceName(box)
	if service == "" {
		return ""
	}
	return fmt.Sprintf("%s@%s.%s.svc:22", DevBoxSSHBackendUsername(box), service, box.GetNamespace())
}

// SSHRouteReady reports whether the gateway accepted the route and resolved its
// backend.
func SSHRouteReady(route *unstructured.Unstructured) bool {
	if route == nil {
		return false
	}
	parents, _, _ := unstructured.NestedSlice(route.Object, "status", "parents")
	if len(parents) == 0 {
		return false
	}
	parent, ok := parents[0].(map[string]any)
	if !ok {
		return false
	}
	conditions, _, _ := unstructured.NestedSlice(parent, "conditions")
	return conditionTrue(conditions, "Accepted") && conditionTrue(conditions, "ResolvedRefs")
}

// SSHTargetCommand renders a valid ssh command for target, which may carry a
// host:port pair as gateway addresses do.
func SSHTargetCommand(target string) string {
	user, hostPort, ok := strings.Cut(target, "@")
	if !ok || user == "" || hostPort == "" {
		return ""
	}
	host, port, hasPort := splitHostPort(hostPort)
	if !hasPort || port == 22 {
		return "ssh " + user + "@" + host
	}
	return fmt.Sprintf("ssh %s@%s -p %d", user, host, port)
}

func conditionTrue(conditions []any, conditionType string) bool {
	for _, raw := range conditions {
		condition, ok := raw.(map[string]any)
		if !ok || condition["type"] != conditionType {
			continue
		}
		return condition["status"] == "True"
	}
	return false
}

func httpRouteObj(box *unstructured.Unstructured, opts *DevBoxAccessOptions, port DevBoxHTTPPort, service string) *unstructured.Unstructured {
	name := DevBoxHTTPRouteName(box, port.Name, false)
	host := DevBoxHTTPHost(box, port.Name, opts.Domain)
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1",
		"kind":       "HTTPRoute",
		"metadata": map[string]any{
			"name":      name,
			"namespace": box.GetNamespace(),
			"labels":    routeLabels(box),
		},
		"spec": map[string]any{
			"parentRefs": []any{gwParentRef(opts)},
			"hostnames":  []any{host},
			"rules": []any{map[string]any{
				"matches": []any{map[string]any{
					"path": map[string]any{"type": "PathPrefix", "value": "/"},
				}},
				"backendRefs": []any{map[string]any{
					"name": service,
					"port": port.Port,
				}},
			}},
		},
	}}
	setDevBoxOwner(obj, box)
	return obj
}

func grpcRouteObj(box *unstructured.Unstructured, opts *DevBoxAccessOptions, port DevBoxHTTPPort, service string) *unstructured.Unstructured {
	name := DevBoxHTTPRouteName(box, port.Name, true)
	host := DevBoxHTTPHost(box, port.Name, opts.Domain)
	obj := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "gateway.networking.k8s.io/v1",
		"kind":       "GRPCRoute",
		"metadata": map[string]any{
			"name":      name,
			"namespace": box.GetNamespace(),
			"labels":    routeLabels(box),
		},
		"spec": map[string]any{
			"parentRefs": []any{gwParentRef(opts)},
			"hostnames":  []any{host},
			"rules": []any{map[string]any{
				"backendRefs": []any{map[string]any{
					"name": service,
					"port": port.Port,
				}},
			}},
		},
	}}
	setDevBoxOwner(obj, box)
	return obj
}

// DevBoxHTTPRouteName names a companion route: <devbox>-<port>, with -grpc
// appended for GRPCRoute objects.
func DevBoxHTTPRouteName(box *unstructured.Unstructured, portName string, grpc bool) string {
	if box == nil {
		return ""
	}
	parts := []string{box.GetName()}
	if portName != "" {
		parts = append(parts, portName)
	}
	if grpc {
		parts = append(parts, "grpc")
	}
	return dnsLabel(strings.Join(parts, "-"))
}

func devBoxExtraPorts(box *unstructured.Unstructured) []DevBoxHTTPPort {
	raw, _, _ := unstructured.NestedSlice(box.Object, "spec", "access", "ports")
	out := make([]DevBoxHTTPPort, 0, len(raw))
	for _, item := range raw {
		portMap, ok := item.(map[string]any)
		if !ok {
			continue
		}
		name, _ := portMap["name"].(string)
		port, _, _ := unstructured.NestedInt64(portMap, "port")
		protocol, _ := portMap["protocol"].(string)
		if name == "" || port <= 0 {
			continue
		}
		out = append(out, DevBoxHTTPPort{Name: name, Port: port, Protocol: protocol})
	}
	return out
}

func routeLabels(box *unstructured.Unstructured) map[string]any {
	return map[string]any{
		wellknown.LabelManagedBy:  wellknown.ManagedByValue,
		wellknown.LabelParentKind: "DevBox",
		wellknown.LabelParentName: box.GetName(),
		wellknown.LabelDevBoxName: box.GetName(),
	}
}

func gwParentRef(opts *DevBoxAccessOptions) map[string]any {
	ref := map[string]any{
		"name":      firstNonEmptyString(opts.HTTPParentName, "default"),
		"namespace": firstNonEmptyString(opts.HTTPParentNamespace, wellknown.DefaultSystemNS),
	}
	if section := strings.TrimSpace(opts.HTTPSectionName); section != "" {
		ref["sectionName"] = section
	}
	return ref
}

func setDevBoxOwner(obj, box *unstructured.Unstructured) {
	if obj == nil || box == nil || box.GetUID() == "" {
		return
	}
	controller := false
	obj.SetOwnerReferences([]metav1.OwnerReference{{
		APIVersion:         "devbox.scclabs.dev/v1alpha1",
		Kind:               "DevBox",
		Name:               box.GetName(),
		UID:                box.GetUID(),
		Controller:         &controller,
		BlockOwnerDeletion: &controller,
	}})
}

func sshKeyHash(key string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(key)))
	return hex.EncodeToString(sum[:])
}

func sanitizeSSHUsername(raw string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(raw) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('-')
		}
	}
	out := strings.Trim(b.String(), "-_")
	if out == "" {
		return "devbox"
	}
	if first := out[0]; (first < 'a' || first > 'z') && first != '_' {
		out = "devbox-" + out
	}
	return out
}

func dnsLabel(raw string) string {
	label := wellknown.SanitizeName(raw)
	if label == "" {
		return "devbox"
	}
	if len(label) <= maxDevBoxDNSLabelLen {
		return label
	}
	sum := sha256.Sum256([]byte(raw))
	suffix := "-" + hex.EncodeToString(sum[:4])
	keep := maxDevBoxDNSLabelLen - len(suffix)
	return strings.Trim(label[:keep], "-") + suffix
}

func splitHostPort(hostPort string) (host string, port int, ok bool) {
	hostPort = strings.TrimSpace(hostPort)
	if hostPort == "" {
		return "", 0, false
	}
	if strings.HasPrefix(hostPort, "[") {
		end := strings.Index(hostPort, "]")
		if end < 0 {
			return hostPort, 0, false
		}
		host = hostPort[1:end]
		rest := strings.TrimPrefix(hostPort[end+1:], ":")
		if rest == "" {
			return host, 0, false
		}
		parsed, err := strconv.Atoi(rest)
		if err != nil {
			return host, 0, false
		}
		return host, parsed, true
	}
	if idx := strings.LastIndex(hostPort, ":"); idx > 0 && strings.Count(hostPort, ":") == 1 {
		parsed, err := strconv.Atoi(hostPort[idx+1:])
		if err != nil {
			return hostPort, 0, false
		}
		return hostPort[:idx], parsed, true
	}
	return hostPort, 0, false
}

func firstNonEmptyString(vals ...string) string {
	for _, value := range vals {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
