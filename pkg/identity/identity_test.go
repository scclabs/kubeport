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
	s := store(t, Key{Principal: Principal{User: "alice", KeyID: "corp"}})
	p, err := s.Authenticate("secret-alice")
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}
	if p.User != "alice" {
		t.Fatalf("user = %q", p.User)
	}
	if _, err := s.Authenticate("secret-bob"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("wrong key err = %v, want ErrUnauthenticated", err)
	}
	if _, err := s.Authenticate(""); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty key err = %v", err)
	}
}

func TestNewStoreRejectsMalformedHash(t *testing.T) {
	if _, err := NewStore([]Key{{Principal: Principal{User: "a"}, Hash: "deadbeef"}}, false); err == nil {
		t.Fatal("NewStore accepted a short hash")
	}
}

// The impersonated user must be the workspace member's own login, because
// that is the name the tenant RoleBinding binds.
func TestForNamesTheWorkspaceMember(t *testing.T) {
	p := Principal{User: "alice", KeyID: "corp"}
	im, err := p.For("team-a")
	if err != nil {
		t.Fatalf("For: %v", err)
	}
	if im.User != "alice@corp" {
		t.Fatalf("user = %q, want alice@corp", im.User)
	}
	want := []string{GroupRelay, "kp:workspace:team-a"}
	if len(im.Groups) != len(want) || im.Groups[1] != want[1] {
		t.Fatalf("groups = %v, want %v", im.Groups, want)
	}
}

// TestForDropsReservedGroups is the escalation guard: system:masters carries
// cluster-admin through a binding the operator never wrote, so a group named in
// a key file or an OIDC claim must not be able to hand it to the caller.
func TestForDropsReservedGroups(t *testing.T) {
	p := Principal{
		User:   "alice",
		KeyID:  "corp",
		Groups: []string{"system:masters", "data-team", "system:authenticated"},
	}
	im, err := p.For("team-a")
	if err != nil {
		t.Fatalf("For: %v", err)
	}
	want := []string{GroupRelay, "data-team", "kp:workspace:team-a"}
	if len(im.Groups) != len(want) {
		t.Fatalf("groups = %v, want %v", im.Groups, want)
	}
	for i := range want {
		if im.Groups[i] != want[i] {
			t.Fatalf("groups = %v, want %v", im.Groups, want)
		}
	}
	for _, g := range im.Groups {
		if strings.HasPrefix(g, "system:") {
			t.Fatalf("reserved group %q was relayed: %v", g, im.Groups)
		}
	}
}

func TestQualifiedUserMatchesTheImpersonatedName(t *testing.T) {
	for _, p := range []Principal{
		{User: "alice", KeyID: "corp"},
		{User: "zhangsan@acme", KeyID: "acme"},
		{User: "alice"},
	} {
		im, err := p.For("")
		if err != nil {
			t.Fatalf("For: %v", err)
		}
		if got := p.QualifiedUser(); got != im.User {
			t.Fatalf("QualifiedUser() = %q, impersonated %q; they must not disagree", got, im.User)
		}
	}
}

func TestForLeavesAnAlreadyQualifiedLoginAlone(t *testing.T) {
	p := Principal{User: "zhangsan@acme", KeyID: "acme"}
	im, err := p.For("acme")
	if err != nil {
		t.Fatalf("For: %v", err)
	}
	if im.User != "zhangsan@acme" {
		t.Fatalf("user = %q, want zhangsan@acme", im.User)
	}
}

func TestAuthorize(t *testing.T) {
	p := Principal{Workspaces: []string{"team-a"}}
	cases := []struct {
		workspace string
		ok        bool
	}{
		{"team-a", true},
		{"team-b", false},
		{"", true},
	}
	for _, c := range cases {
		err := p.Authorize(c.workspace)
		if c.ok && err != nil {
			t.Errorf("Authorize(%q) = %v, want nil", c.workspace, err)
		}
		if !c.ok && !errors.Is(err, ErrForbidden) {
			t.Errorf("Authorize(%q) = %v, want ErrForbidden", c.workspace, err)
		}
	}
}

func TestHeadersUseTheAPIServerEscaping(t *testing.T) {
	im := Impersonation{User: "alice@corp", Groups: []string{"kubeport:relay", "kp:workspace:team a"}}
	h := im.Headers()
	if got := h.Get(ImpersonateUserHeader); got != "alice@corp" {
		t.Fatalf("user header = %q", got)
	}
	if got := h.Values(ImpersonateGroupHeader); len(got) != 2 || got[1] != "kp:workspace:team%20a" {
		t.Fatalf("group headers = %v", got)
	}
}

func TestPlatformAdminHelpers(t *testing.T) {
	// Legacy unrestricted key remains Platform Admin.
	legacyAdmin := Principal{User: "root", KeyID: "k-root"}
	if !legacyAdmin.IsPlatformAdmin() {
		t.Fatal("legacy unrestricted key must be PlatformAdmin")
	}

	// Explicit kp:platform-admin group is Platform Admin even if Workspaces is set.
	explicitAdmin := Principal{User: "ops", Workspaces: []string{"acme-ml"}, Groups: []string{GroupPlatformAdmin}}
	if !explicitAdmin.IsPlatformAdmin() {
		t.Fatal("explicit kp:platform-admin must be PlatformAdmin")
	}

	// Workspace-scoped user is not Platform Admin.
	wsUser := Principal{User: "dev", Workspaces: []string{"acme-ml"}}
	if wsUser.IsPlatformAdmin() {
		t.Fatalf("workspace-scoped user must not be PlatformAdmin")
	}

	// Anonymous user from AllowAnonymous store must carry GroupUser and never be PlatformAdmin.
	anonStore, err := NewStore(nil, true)
	if err != nil {
		t.Fatalf("NewStore(anonymous): %v", err)
	}
	anon, err := anonStore.Authenticate("")
	if err != nil {
		t.Fatalf("Authenticate(anonymous): %v", err)
	}
	if anon.IsPlatformAdmin() {
		t.Fatal("anonymous principal must never be PlatformAdmin")
	}

	// External kp:workspace:* claims must be dropped by relayableGroups.
	spoofed := Principal{
		User:       "mallory",
		KeyID:      "corp",
		Workspaces: []string{"team-a"},
		Groups:     []string{"kp:workspace:team-b", "system:masters", "custom-group"},
	}
	im, err := spoofed.For("team-a")
	if err != nil {
		t.Fatalf("spoofed.For: %v", err)
	}
	for _, g := range im.Groups {
		if g == "kp:workspace:team-b" || g == "system:masters" {
			t.Fatalf("spoofed group %q was relayed: %v", g, im.Groups)
		}
	}
}
