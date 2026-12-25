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
	"slices"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/identity"
)

func TestForPrincipalImpersonation(t *testing.T) {
	base := &rest.Config{Host: "https://k8s.local:6443"}
	admin := &identity.Principal{User: "alice", KeyID: "ops", Namespaces: []string{"*"}}
	tenant := &identity.Principal{User: "bob", KeyID: "acme", Namespaces: []string{"team-a"}}
	wsAdmin := &identity.Principal{User: "carol", KeyID: "acme", Role: identity.RoleWorkspaceAdmin, Namespaces: []string{"team-a"}}
	wsViewer := &identity.Principal{User: "dave", KeyID: "acme", Role: identity.RoleWorkspaceViewer, Namespaces: []string{"team-a"}}

	cfgOff := ForPrincipal(base, tenant, "team-a", false)
	if cfgOff.Impersonate.UserName != "" || len(cfgOff.Impersonate.Groups) != 0 {
		t.Fatalf("expected no impersonation when disabled, got %+v", cfgOff.Impersonate)
	}

	cfgAdmin := ForPrincipal(base, admin, "team-a", true)
	if cfgAdmin.Impersonate.UserName != "" {
		t.Fatalf("expected no impersonation for cluster admin, got %+v", cfgAdmin.Impersonate)
	}

	cfgTenant := ForPrincipal(base, tenant, "team-a", true)
	if cfgTenant.Impersonate.UserName != "kubeport:bob@acme" {
		t.Fatalf("Impersonate.UserName = %q, want kubeport:bob@acme", cfgTenant.Impersonate.UserName)
	}
	wantTenant := []string{"kubeport:ns:team-a", ImpersonatedTenantsGroup}
	if !slices.Equal(cfgTenant.Impersonate.Groups, wantTenant) {
		t.Fatalf("Impersonate.Groups = %v, want %v", cfgTenant.Impersonate.Groups, wantTenant)
	}

	cfgViewer := ForPrincipal(base, wsViewer, "team-a", true)
	wantViewer := []string{"kubeport:ns-view:team-a", ImpersonatedTenantsGroup}
	if !slices.Equal(cfgViewer.Impersonate.Groups, wantViewer) {
		t.Fatalf("workspace-viewer Impersonate.Groups = %v, want %v", cfgViewer.Impersonate.Groups, wantViewer)
	}

	cfgAdminNs := ForPrincipal(base, wsAdmin, "team-a", true)
	wantAdmin := []string{"kubeport:ns:team-a", "kubeport:ns-admin:team-a", ImpersonatedTenantsGroup}
	if !slices.Equal(cfgAdminNs.Impersonate.Groups, wantAdmin) {
		t.Fatalf("workspace-admin Impersonate.Groups = %v, want %v", cfgAdminNs.Impersonate.Groups, wantAdmin)
	}
	for _, p := range []*identity.Principal{tenant, wsAdmin, wsViewer} {
		cfgOtherNs := ForPrincipal(base, p, "team-b", true)
		if cfgOtherNs.Impersonate.UserName == "" || strings.HasPrefix(cfgOtherNs.Impersonate.UserName, "system:") {
			t.Fatalf("outside grant must impersonate safe kubeport:* user, got %q", cfgOtherNs.Impersonate.UserName)
		}
		if len(cfgOtherNs.Impersonate.Groups) != 0 {
			t.Fatalf("principal %s outside grant Impersonate.Groups = %v, want empty (fail closed)", p.QualifiedUser(), cfgOtherNs.Impersonate.Groups)
		}
	}
}
