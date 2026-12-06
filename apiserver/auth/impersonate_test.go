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

	// Disabled keeps base untouched.
	cfgOff := ForPrincipal(base, tenant, "team-a", false)
	if cfgOff.Impersonate.UserName != "" || len(cfgOff.Impersonate.Groups) != 0 {
		t.Fatalf("expected no impersonation when disabled, got %+v", cfgOff.Impersonate)
	}

	// Cluster admin keeps base untouched even when enabled.
	cfgAdmin := ForPrincipal(base, admin, "team-a", true)
	if cfgAdmin.Impersonate.UserName != "" {
		t.Fatalf("expected no impersonation for cluster admin, got %+v", cfgAdmin.Impersonate)
	}

	// Restricted principal sets user + namespace group when enabled.
	cfgTenant := ForPrincipal(base, tenant, "team-a", true)
	if cfgTenant.Impersonate.UserName != "kubeport:bob@acme" {
		t.Fatalf("Impersonate.UserName = %q, want kubeport:bob@acme", cfgTenant.Impersonate.UserName)
	}
	if len(cfgTenant.Impersonate.Groups) != 1 || cfgTenant.Impersonate.Groups[0] != "kubeport:ns:team-a" {
		t.Fatalf("Impersonate.Groups = %v, want [kubeport:ns:team-a]", cfgTenant.Impersonate.Groups)
	}

	// Viewer joins only the read-only viewer group, never the member write group.
	cfgViewer := ForPrincipal(base, wsViewer, "team-a", true)
	if len(cfgViewer.Impersonate.Groups) != 1 || cfgViewer.Impersonate.Groups[0] != "kubeport:ns-view:team-a" {
		t.Fatalf("workspace-viewer Impersonate.Groups = %v, want [kubeport:ns-view:team-a]", cfgViewer.Impersonate.Groups)
	}

	// A workspace admin joins the namespace-admin group only in namespaces it
	// administers; in another allowed namespace (if granted as member) or outside
	// its grant it never receives kubeport:ns-admin or unauthorized ns groups.
	cfgAdminNs := ForPrincipal(base, wsAdmin, "team-a", true)
	want := []string{"kubeport:ns:team-a", "kubeport:ns-admin:team-a"}
	if len(cfgAdminNs.Impersonate.Groups) != len(want) ||
		cfgAdminNs.Impersonate.Groups[0] != want[0] ||
		cfgAdminNs.Impersonate.Groups[1] != want[1] {
		t.Fatalf("workspace-admin Impersonate.Groups = %v, want %v", cfgAdminNs.Impersonate.Groups, want)
	}
	for _, p := range []*identity.Principal{tenant, wsAdmin, wsViewer} {
		cfgOtherNs := ForPrincipal(base, p, "team-b", true)
		if cfgOtherNs.Impersonate.UserName == "" {
			t.Fatalf("outside grant must still impersonate user (not fall back to gateway SA)")
		}
		if len(cfgOtherNs.Impersonate.Groups) != 0 {
			t.Fatalf("principal %s outside grant Impersonate.Groups = %v, want empty (fail closed)", p.QualifiedUser(), cfgOtherNs.Impersonate.Groups)
		}
	}
}
