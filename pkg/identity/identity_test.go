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
	s := store(t, Key{Principal: Principal{User: "alice", KeyID: "corp"}})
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
	if _, err := NewStore([]Key{{Principal: Principal{User: "a"}, Hash: "deadbeef"}}, false); err == nil {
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

func TestLoadMergesNamespacesAndWorkspacesFailClosed(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "keys.yaml")
	raw := "keys:\n" +
		"  - user: ops\n    keyID: acme\n    groups: [\"kp:platform-admin\"]\n    workspaces: [\"team-a\"]\n    namespaces: [\"team-b\"]\n    hash: \"" + HashToken("tok-ops") + "\"\n" +
		"  - user: denied\n    namespaces: []\n    hash: \"" + HashToken("tok-denied") + "\"\n" +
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
	if !p.AllowsNamespace("team-a") || !p.AllowsNamespace("team-b") || p.AllowsNamespace("team-c") {
		t.Fatalf("unexpected AllowsNamespace results for %+v", p)
	}

	denied, err := s.Authenticate("tok-denied")
	if err != nil {
		t.Fatal(err)
	}
	if denied.AllowsNamespace("team-a") {
		t.Fatal("explicit empty namespaces list must deny all namespaces")
	}

	wild, err := s.Authenticate("tok-wild")
	if err != nil {
		t.Fatal(err)
	}
	if !wild.AllowsNamespace("anything") {
		t.Fatal("wildcard namespace must allow any namespace")
	}

	unrestricted := &Principal{User: "root"}
	if !unrestricted.AllowsNamespace("team-x") {
		t.Fatal("nil Namespaces and nil Workspaces should allow any namespace")
	}
	if !unrestricted.IsClusterAdmin() || !wild.IsClusterAdmin() {
		t.Fatal("unrestricted and wildcard principals must be cluster admins")
	}
	if p.IsClusterAdmin() || denied.IsClusterAdmin() {
		t.Fatal("namespace-restricted principals must not be cluster admins")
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
