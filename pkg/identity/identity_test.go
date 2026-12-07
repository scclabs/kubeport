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

package identity

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func store(t *testing.T, keys ...Key) *Store {
	t.Helper()
	for i := range keys {
		keys[i].Hash = HashToken("secret-" + keys[i].User)
	}
	s, err := NewStore(keys, false)
	if err != nil {
		t.Fatalf("NewStore: %v", err)
	}
	return s
}

func TestAuthenticateMatchesOnlyItsOwnKey(t *testing.T) {
	s := store(t, Key{Principal: Principal{User: "alice", KeyID: "corp", Namespaces: []string{"*"}}})
	p, err := s.Authenticate("secret-alice")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if p.User != "alice" || p.QualifiedUser() != "alice@corp" {
		t.Fatalf("unexpected principal = %+v", p)
	}
	if _, err := s.Authenticate("secret-bob"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("wrong key err = %v, want ErrUnauthenticated", err)
	}
	if _, err := s.Authenticate(""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty key err = %v, want ErrUnauthenticated", err)
	}
}

func TestNewStoreRejectsMalformedHash(t *testing.T) {
	if _, err := NewStore([]Key{{Principal: Principal{User: "a", Namespaces: []string{"*"}}, Hash: "deadbeef"}}, false); err == nil {
		t.Fatal("NewStore accepted a short hash")
	}
}

func TestAnonymousStoreAllowsEmptyToken(t *testing.T) {
	s, err := NewStore(nil, true)
	if err != nil {
		t.Fatalf("NewStore(anonymous): %v", err)
	}
	p, err := s.Authenticate("")
	if err != nil {
		t.Fatalf("Authenticate(anonymous): %v", err)
	}
	if p.QualifiedUser() != "anonymous" {
		t.Fatalf("anonymous QualifiedUser = %q, want anonymous", p.QualifiedUser())
	}
}

func TestLoadNamespacesFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keys.yaml")
	raw := "keys:\n" +
		"  - user: ops\n    keyID: acme\n    namespaces: [\"team-a\", \" team-b \", \"team-a\"]\n    hash: \"" + HashToken("tok-ops") + "\"\n" +
		"  - user: wildcard\n    namespaces: [\"*\"]\n    hash: \"" + HashToken("tok-wild") + "\"\n"
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	p, err := s.Authenticate("tok-ops")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if p.QualifiedUser() != "ops@acme" {
		t.Fatalf("QualifiedUser = %q, want ops@acme", p.QualifiedUser())
	}
	if len(p.Namespaces) != 2 || !p.AllowsNamespace("team-a") || !p.AllowsNamespace("team-b") || p.AllowsNamespace("team-c") {
		t.Fatalf("unexpected namespace scope for %+v", p)
	}
	if p.AllowsNamespace("") || p.IsClusterAdmin() {
		t.Fatal("scoped key must not allow the empty namespace or be a cluster admin")
	}
	wild, err := s.Authenticate("tok-wild")
	if err != nil {
		t.Fatal(err)
	}
	if !wild.AllowsNamespace("anything") || !wild.IsClusterAdmin() {
		t.Fatal(`namespaces ["*"] must be a cluster admin`)
	}
}

// TestLoadRejectsAmbiguousKeys covers the misconfigurations that used to widen
// or immortalize a key silently: a misspelled field, a missing or empty
// namespaces list, "*" mixed with names, duplicate hashes, and no user.
func TestLoadRejectsAmbiguousKeys(t *testing.T) {
	h := HashToken("tok")
	cases := map[string]string{
		"typo namespace":    "keys:\n- user: a\n  namespace: [team-a]\n  hash: " + h + "\n",
		"typo expiresAt":    "keys:\n- user: a\n  namespaces: [team-a]\n  expireAt: 2020-01-01T00:00:00Z\n  hash: " + h + "\n",
		"legacy workspaces": "keys:\n- user: a\n  workspaces: [team-a]\n  hash: " + h + "\n",
		"missing":           "keys:\n- user: a\n  hash: " + h + "\n",
		"empty list":        "keys:\n- user: a\n  namespaces: []\n  hash: " + h + "\n",
		"blank entry":       "keys:\n- user: a\n  namespaces: [\"\"]\n  hash: " + h + "\n",
		"star mixed":        "keys:\n- user: a\n  namespaces: [\"*\", team-a]\n  hash: " + h + "\n",
		"no user":           "keys:\n- namespaces: [team-a]\n  hash: " + h + "\n",
		"duplicate hash":    "keys:\n- user: a\n  namespaces: [x]\n  hash: " + h + "\n- user: b\n  namespaces: [y]\n  hash: " + h + "\n",
		"unknown top-level": "anonymus: true\nkeys: []\n",
	}
	for name, body := range cases {
		path := filepath.Join(t.TempDir(), "keys.yaml")
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil {
			t.Errorf("%s: Load accepted an ambiguous key file", name)
		}
	}
}

func TestQualifiedUser(t *testing.T) {
	if got := (&Principal{User: "alice", KeyID: "corp"}).QualifiedUser(); got != "alice@corp" {
		t.Fatalf("got %q, want alice@corp", got)
	}
	if got := (&Principal{User: "zhangsan@acme", KeyID: "acme"}).QualifiedUser(); got != "zhangsan@acme" {
		t.Fatalf("got %q, want zhangsan@acme", got)
	}
	if got := (&Principal{User: "alice"}).QualifiedUser(); got != "alice" {
		t.Fatalf("got %q, want alice", got)
	}
}

func TestScopesRestriction(t *testing.T) {
	unrestricted := &Principal{User: "admin", Namespaces: []string{"*"}}
	if unrestricted.HasRestrictedScopes() || !unrestricted.IsClusterAdmin() || !unrestricted.AllowsScope("metrics:read") {
		t.Fatalf("unrestricted principal behaved unexpectedly: %+v", unrestricted)
	}

	scoped := &Principal{User: "acme-metrics", Namespaces: []string{"*"}, Scopes: []string{"metrics:read"}}
	if !scoped.HasRestrictedScopes() {
		t.Fatal("scoped principal must report HasRestrictedScopes=true")
	}
	if scoped.IsClusterAdmin() {
		t.Fatal("scope-restricted principal must never be treated as cluster admin")
	}
	if scoped.AllowsNamespace("*") {
		t.Fatal("scope-restricted principal must not pass AllowsNamespace(\"*\")")
	}
	if scoped.EffectiveRole() == RoleClusterAdmin {
		t.Fatalf("scope-restricted principal must not infer cluster-admin role, got %q", scoped.EffectiveRole())
	}
	if !scoped.AllowsScope("metrics:read") || scoped.AllowsScope("files:rw") || scoped.AllowsScope("") {
		t.Fatalf("scoped principal scope matching failed: %+v", scoped)
	}

	if _, err := NormalizeScopes([]string{"metrics:read", ""}); err == nil {
		t.Fatal("empty scope entry must fail validation")
	}
	if _, err := NormalizeScopes([]string{"metrics:read,files:rw"}); err == nil {
		t.Fatal("comma inside scope entry must fail validation")
	}
	got, err := NormalizeScopes([]string{" metrics:read ", "metrics:read", "logs:read"})
	if err != nil || len(got) != 2 || got[0] != "metrics:read" || got[1] != "logs:read" {
		t.Fatalf("NormalizeScopes = %v, %v", got, err)
	}
}

func TestRoleDerivationAndScope(t *testing.T) {
	admin := &Principal{User: "root", Namespaces: []string{"*"}}
	if got := admin.EffectiveRole(); got != RoleClusterAdmin {
		t.Fatalf("wildcard role = %q, want %q", got, RoleClusterAdmin)
	}
	if !admin.CanWriteNamespace("team-a") || !admin.CanWriteNamespace("") {
		t.Fatal("cluster admin must be able to write in every namespace")
	}

	member := &Principal{User: "bob", Namespaces: []string{"team-a"}}
	if got := member.EffectiveRole(); got != RoleWorkspaceMember {
		t.Fatalf("named role = %q, want %q", got, RoleWorkspaceMember)
	}
	if member.IsWorkspaceAdmin("team-a") {
		t.Fatal("member must not administer its namespace")
	}
	if !member.CanWriteNamespace("team-a") || member.CanWriteNamespace("team-b") {
		t.Fatal("member must write only in allowed namespaces")
	}

	viewer := &Principal{User: "eve", Role: RoleWorkspaceViewer, Namespaces: []string{"team-a"}}
	if !viewer.AllowsNamespace("team-a") || viewer.AllowsNamespace("team-b") {
		t.Fatal("viewer must read only allowed namespaces")
	}
	if viewer.CanWriteNamespace("team-a") || viewer.IsWorkspaceAdmin("team-a") {
		t.Fatal("viewer must never write or administer a namespace")
	}

	wsAdmin := &Principal{User: "alice", Role: RoleWorkspaceAdmin, Namespaces: []string{"team-a"}}
	if !wsAdmin.IsWorkspaceAdmin("team-a") || !wsAdmin.CanWriteNamespace("team-a") {
		t.Fatal("workspace admin should administer and write team-a")
	}
	if wsAdmin.IsWorkspaceAdmin("team-b") || wsAdmin.CanWriteNamespace("team-b") {
		t.Fatal("workspace admin must not administer or write team-b")
	}
	if !admin.IsWorkspaceAdmin("anything") {
		t.Fatal("cluster admin should administer every namespace")
	}
	if !admin.CanManageUsers() || wsAdmin.CanManageUsers() || viewer.CanManageUsers() {
		t.Fatal("only a cluster admin may manage users")
	}
}

func TestNormalizePrincipalRejectsInconsistentRoles(t *testing.T) {
	cases := []Principal{
		{User: "x", Role: RoleClusterAdmin, Namespaces: []string{"team-a"}},
		{User: "x", Role: RoleWorkspaceAdmin, Namespaces: []string{"*"}},
		{User: "x", Role: RoleWorkspaceMember, Namespaces: []string{"*"}},
		{User: "x", Role: RoleWorkspaceViewer, Namespaces: []string{"*"}},
		{User: "x", Role: "owner", Namespaces: []string{"team-a"}},
		{User: "", Namespaces: []string{"team-a"}},
		{User: "x", Namespaces: nil},
	}
	for i := range cases {
		if err := NormalizePrincipal(&cases[i]); err == nil {
			t.Fatalf("case %d (%+v): want error", i, cases[i])
		}
	}
	ok := Principal{User: " alice ", Role: RoleWorkspaceViewer, Namespaces: []string{" team-a "}}
	if err := NormalizePrincipal(&ok); err != nil {
		t.Fatalf("valid principal: %v", err)
	}
	if ok.User != "alice" || ok.Namespaces[0] != "team-a" || ok.Role != RoleWorkspaceViewer {
		t.Fatalf("principal not normalized: %+v", ok)
	}
}

func TestNewKeySecretPrefix(t *testing.T) {
	sec, err := NewKeySecret()
	if err != nil {
		t.Fatalf("NewKeySecret: %v", err)
	}
	if !strings.HasPrefix(sec, KeyPrefix) || len(sec) <= len(KeyPrefix) {
		t.Fatalf("NewKeySecret = %q, want prefix %q", sec, KeyPrefix)
	}
}
