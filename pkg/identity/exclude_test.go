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
	"time"
)

func TestExcludeNamespacesWinsOverWildcard(t *testing.T) {
	p := &Principal{User: "platform", Namespaces: []string{"*"}, ExcludeNamespaces: []string{"ext-*", "kube-system"}}
	for ns, want := range map[string]bool{
		"team-a": true, "ext-acme": false, "ext-": false, "kube-system": false, "kube-public": true, "*": false, "": false,
	} {
		if got := p.AllowsNamespace(ns); got != want {
			t.Errorf("AllowsNamespace(%q) = %v, want %v", ns, got, want)
		}
	}
	if !p.IsClusterAdmin() || p.IsUnrestricted() || !p.HasExclusions() {
		t.Fatalf("platform key: admin=%v unrestricted=%v", p.IsClusterAdmin(), p.IsUnrestricted())
	}
	root := &Principal{User: "root", Namespaces: []string{"*"}}
	if !root.IsUnrestricted() || !root.AllowsNamespace("*") || !root.AllowsNamespace("ext-acme") {
		t.Fatal("root must stay unrestricted")
	}
	// nil Namespaces grants nothing: there is no implicit cluster admin.
	bare := &Principal{User: "bare"}
	if bare.AllowsNamespace("team") || bare.IsClusterAdmin() {
		t.Fatal("a principal without namespaces must have no access")
	}
	// Prefix patterns in the allow list.
	team := &Principal{User: "t", Namespaces: []string{"team-*"}}
	if !team.AllowsNamespace("team-x") || team.AllowsNamespace("other") || team.IsClusterAdmin() {
		t.Fatal("prefix allow pattern mismatch")
	}
}

func TestKeyExpiry(t *testing.T) {
	past := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	future := past.Add(48 * time.Hour)
	s, err := NewStore([]Key{
		{Principal: Principal{User: "old", Namespaces: []string{"*"}}, Hash: HashToken("old"), ExpiresAt: &past},
		{Principal: Principal{User: "new", Namespaces: []string{"*"}}, Hash: HashToken("new"), ExpiresAt: &future},
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	s.SetNow(func() time.Time { return past.Add(time.Hour) })
	if _, err := s.Authenticate("old"); !errors.Is(err, ErrKeyExpired) || !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("expired key err = %v", err)
	}
	if p, err := s.Authenticate("new"); err != nil || p.User != "new" {
		t.Fatalf("live key = %+v %v", p, err)
	}
}

func TestReloadSwapsKeysAndKeepsOldOnError(t *testing.T) {
	path := filepath.Join(t.TempDir(), "keys.yaml")
	write := func(body string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("keys:\n- user: a\n  namespaces: [\"*\"]\n  hash: " + HashToken("ka") + "\n")
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := s.Reload(); changed || err != nil {
		t.Fatalf("unchanged reload = %v %v", changed, err)
	}
	write("keys:\n- user: b\n  namespaces: [\"*\"]\n  hash: " + HashToken("kb") + "\n  excludeNamespaces: [ext-*]\n  rateLimit: {qps: 5, maxStreams: 2}\n")
	if changed, err := s.Reload(); !changed || err != nil {
		t.Fatalf("reload = %v %v", changed, err)
	}
	if _, err := s.Authenticate("ka"); err == nil {
		t.Fatal("revoked key still authenticates")
	}
	p, err := s.Authenticate("kb")
	if err != nil || p.RateLimit == nil || p.RateLimit.QPS != 5 || p.AllowsNamespace("ext-x") {
		t.Fatalf("new key = %+v %v", p, err)
	}
	write("keys:\n- user: c\n  hash: not-a-hash\n")
	if _, err := s.Reload(); err == nil {
		t.Fatal("malformed reload must error")
	}
	if _, err := s.Authenticate("kb"); err != nil {
		t.Fatalf("previous keys must stay in force after a bad reload: %v", err)
	}
}
