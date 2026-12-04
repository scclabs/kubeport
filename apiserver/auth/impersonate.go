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

// ForPrincipal returns a copy of base configured with Kubernetes User
// Impersonation headers when enabled is true and p is a namespace-restricted
// principal. Cluster admins and empty-namespace calls use base directly.
func ForPrincipal(base *rest.Config, p *identity.Principal, ns string, enabled bool) *rest.Config {
	cfg := rest.CopyConfig(base)
	if !enabled || p == nil || p.IsClusterAdmin() || strings.TrimSpace(ns) == "" {
		return cfg
	}
	cfg.Impersonate = rest.ImpersonationConfig{
		UserName: "kubeport:" + p.QualifiedUser(),
		Groups:   []string{"kubeport:ns:" + strings.TrimSpace(ns)},
	}
	// A workspace admin also joins the admin group of the same namespace, so
	// kubeport:namespace-admin (tenant-rbac-admin.yaml) grants the write verbs
	// on admin-writable namespaced kinds that kubeport:namespace-member omits.
	if p.IsWorkspaceAdmin(strings.TrimSpace(ns)) {
		cfg.Impersonate.Groups = append(cfg.Impersonate.Groups, "kubeport:ns-admin:"+strings.TrimSpace(ns))
	}
	return cfg
}
