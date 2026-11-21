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
	"testing"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
)

func TestParsePortRange(t *testing.T) {
	low, high, err := ParsePortRange("31000-32000")
	if err != nil || low != 31000 || high != 32000 {
		t.Fatalf("range = %d-%d, %v", low, high, err)
	}
	low, high, err = ParsePortRange("")
	if err != nil || low != DefaultPortLow || high != DefaultPortHigh {
		t.Fatalf("default range = %d-%d, %v", low, high, err)
	}
	if _, _, err := ParsePortRange("abc"); err == nil {
		t.Fatal("a malformed range must be rejected")
	}
	if _, _, err := ParsePortRange("100-50"); err == nil {
		t.Fatal("an inverted range must be rejected")
	}
}

func TestAllocatePortSkipsTaken(t *testing.T) {
	port, err := AllocatePort(map[int32]bool{30000: true, 30001: true}, 30000, 30010, 0)
	if err != nil || port != 30002 {
		t.Fatalf("port = %d, %v", port, err)
	}
	port, err = AllocatePort(map[int32]bool{}, 30000, 30010, 30005)
	if err != nil || port != 30005 {
		t.Fatalf("requested port = %d, %v", port, err)
	}
	if _, err := AllocatePort(map[int32]bool{30005: true}, 30000, 30010, 30005); err == nil {
		t.Fatal("a taken requested port must fail")
	}
	if _, err := AllocatePort(map[int32]bool{30000: true}, 30000, 30000, 0); err == nil {
		t.Fatal("an exhausted range must fail")
	}
}

func TestValidateRoute(t *testing.T) {
	base := gatewayv1alpha1.SSHRoute{Spec: gatewayv1alpha1.SSHRouteSpec{
		Workspace: "acme", TargetKind: "devbox", TargetName: "box-1",
	}}
	if err := ValidateRoute(&base); err != nil {
		t.Fatalf("ValidateRoute: %v", err)
	}
	http := base
	http.Spec.Protocol = "http"
	if err := ValidateRoute(&http); err == nil {
		t.Fatal("an HTTP route without a hostname must be rejected")
	}
	bad := base
	bad.Spec.TargetKind = "database"
	if err := ValidateRoute(&bad); err == nil {
		t.Fatal("an unknown target kind must be rejected")
	}
}

func TestURLSchemeFollowsProtocol(t *testing.T) {
	if got := URL("gw.example.com", 30010, "tcp"); got != "ssh://gw.example.com:30010" {
		t.Fatalf("tcp URL = %q", got)
	}
	if got := URL("gw.example.com", 443, "https"); got != "https://gw.example.com:443" {
		t.Fatalf("https URL = %q", got)
	}
}

func TestTargetDefaults(t *testing.T) {
	r := &gatewayv1alpha1.SSHRoute{Spec: gatewayv1alpha1.SSHRouteSpec{Workspace: "acme", TargetName: "box"}}
	if TargetPort(r) != DefaultTargetPort {
		t.Fatalf("target port = %d", TargetPort(r))
	}
	if TargetNamespace(r) != "acme" {
		t.Fatalf("namespace = %q", TargetNamespace(r))
	}
	r.Spec.TargetNamespace = "acme-build"
	if TargetNamespace(r) != "acme-build" {
		t.Fatalf("explicit namespace = %q", TargetNamespace(r))
	}
}

func TestValidateRouteTenantIsolation(t *testing.T) {
	crossWS := &gatewayv1alpha1.SSHRoute{
		Spec: gatewayv1alpha1.SSHRouteSpec{
			Workspace: "other-ws", TargetKind: "devbox", TargetName: "box-1",
		},
	}
	crossWS.Namespace = "acme"
	if err := ValidateRoute(crossWS); err == nil {
		t.Fatal("cross-workspace route must be rejected")
	}

	crossTargetNS := &gatewayv1alpha1.SSHRoute{
		Spec: gatewayv1alpha1.SSHRouteSpec{
			Workspace: "acme", TargetNamespace: "kube-system", TargetKind: "devbox", TargetName: "box-1",
		},
	}
	crossTargetNS.Namespace = "acme"
	if err := ValidateRoute(crossTargetNS); err == nil {
		t.Fatal("cross-namespace targetNamespace must be rejected")
	}

	buildNS := &gatewayv1alpha1.SSHRoute{
		Spec: gatewayv1alpha1.SSHRouteSpec{
			Workspace: "acme", TargetNamespace: "acme-build", TargetKind: "pod", TargetName: "builder",
		},
	}
	buildNS.Namespace = "acme"
	if err := ValidateRoute(buildNS); err != nil {
		t.Fatalf("build namespace target should be allowed: %v", err)
	}
}

func TestBuildSSHPiperUpstreamSanitizesKeys(t *testing.T) {
	r := &gatewayv1alpha1.SSHRoute{
		Spec: gatewayv1alpha1.SSHRouteSpec{
			Workspace: "acme", TargetKind: "devbox", TargetName: "box-1",
		},
	}
	keys := []string{
		"ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest user@host",
		`command="/bin/sh" ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIBad`,
		"ssh-ed25519 AAAAC3Nza\nssh-ed25519 AAAAC3Inject",
	}
	up := BuildSSHPiperUpstream(r, "alice", keys, "ssh-ed25519 AAAAC3HostKey\ninjected")
	if len(up.AuthorizedKeys) != 1 || up.AuthorizedKeys[0] != "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest" {
		t.Fatalf("AuthorizedKeys = %v, want only sanitized valid key", up.AuthorizedKeys)
	}
	if up.KnownHostsData != "" {
		t.Fatalf("injected host key must be rejected, got %q", up.KnownHostsData)
	}

	valid := BuildSSHPiperUpstream(r, "alice", keys[:1], "ssh-ed25519 AAAAC3HostKey comment")
	if valid.KnownHostsData != "box-1.acme.svc ssh-ed25519 AAAAC3HostKey\n" || valid.IgnoreHostKey {
		t.Fatalf("valid upstream = %+v", valid)
	}
}
