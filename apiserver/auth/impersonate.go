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

package auth

import (
	"strings"

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/identity"
)

// ImpersonatedTenantsGroup is attached to all authorized impersonated tenant
// requests so Kubernetes APF FlowSchemas can match impersonated gateway traffic.
const ImpersonatedTenantsGroup = "kubeport:tenants"

// sanitizeImpersonatedIdentifier strips ASCII control bytes so untrusted upstream
// subjects can never corrupt HTTP Impersonate-User headers or forge system:* identities.
func sanitizeImpersonatedIdentifier(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	for i := range len(raw) {
		ch := raw[i]
		if ch >= 0x20 && ch != 0x7f {
			b.WriteByte(ch)
		}
	}
	out := strings.TrimSpace(b.String())
	if out == "" {
		return "unknown"
	}
	return out
}

// ForPrincipal returns a copy of base configured with Kubernetes User
// Impersonation headers when enabled is true and p is a namespace-restricted
// principal. Cluster admins and empty-namespace calls use base directly.
//
// Security invariant: every emitted UserName and Group is strictly prefixed
// with "kubeport:" and can never produce "system:*" (such as system:masters).
func ForPrincipal(base *rest.Config, p *identity.Principal, ns string, enabled bool) *rest.Config {
	cfg := rest.CopyConfig(base)
	trimmedNS := strings.TrimSpace(ns)
	if !enabled || p == nil || p.IsClusterAdmin() || trimmedNS == "" {
		return cfg
	}
	userName := "kubeport:" + sanitizeImpersonatedIdentifier(p.QualifiedUser())
	if !identity.IsValidNamespaceName(trimmedNS) || !p.AllowsNamespace(trimmedNS) || p.HasRestrictedScopes() {
		cfg.Impersonate = rest.ImpersonationConfig{
			UserName: userName,
		}
		return cfg
	}
	if p.EffectiveRole() == identity.RoleWorkspaceViewer {
		cfg.Impersonate = rest.ImpersonationConfig{
			UserName: userName,
			Groups:   []string{"kubeport:ns-view:" + trimmedNS, ImpersonatedTenantsGroup},
		}
		return cfg
	}
	groups := []string{"kubeport:ns:" + trimmedNS}
	if p.IsWorkspaceAdmin(trimmedNS) {
		groups = append(groups, "kubeport:ns-admin:"+trimmedNS)
	}
	groups = append(groups, ImpersonatedTenantsGroup)
	cfg.Impersonate = rest.ImpersonationConfig{
		UserName: userName,
		Groups:   groups,
	}
	return cfg
}
