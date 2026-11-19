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
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

const testPassword = "correct-horse-battery"

// accountStore builds a Store with one live and one disabled account.
func accountStore(t *testing.T, ttl time.Duration) *Store {
	t.Helper()
	hash, err := HashPassword(testPassword)
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}
	path := filepath.Join(t.TempDir(), "accounts.yaml")
	doc := "accounts:\n" +
		"  - name: alice@acme\n" +
		"    passwordHash: \"" + hash + "\"\n" +
		"    workspaces: [team-a]\n" +
		"    clusters: [beijing]\n" +
		"  - name: bob@acme\n" +
		"    passwordHash: \"" + hash + "\"\n" +
		"    disabled: true\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write accounts: %v", err)
	}
	st, err := New(Options{AccountsFile: path, SessionTTL: ttl})
	if err != nil {
		t.Fatalf("build store: %v", err)
	}
	return st
}

func requestWithToken(token string) *http.Request {
	r := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/api/v1/kinds", http.NoBody)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	return r
}

func TestLoginIssuesAWorkingSession(t *testing.T) {
	st := accountStore(t, time.Hour)

	token, p, _, err := st.Login("alice@acme", testPassword)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !strings.HasPrefix(token, SessionPrefix) {
		t.Fatalf("token %q does not carry the session prefix", token)
	}
	// The login's principal is what the audit trail names, and what the
	// session must reproduce — a mismatch would attribute requests to a
	// different user than the one who typed the password.
	if got, want := p.QualifiedUser(), "alice@acme"; got != want {
		t.Fatalf("principal = %q, want %q", got, want)
	}

	got, err := st.Authenticate(requestWithToken(token))
	if err != nil {
		t.Fatalf("authenticate session: %v", err)
	}
	if got.QualifiedUser() != "alice@acme" {
		t.Fatalf("session user = %q", got.QualifiedUser())
	}
	if err := got.Authorize("beijing", "team-a"); err != nil {
		t.Fatalf("session lost the account's scope: %v", err)
	}
	if err := got.Authorize("shanghai", ""); !errors.Is(err, identity.ErrForbidden) {
		t.Fatalf("authorize outside the cluster list = %v, want ErrForbidden", err)
	}
}

func TestLoginIsCaseInsensitiveOnTheAccountName(t *testing.T) {
	st := accountStore(t, time.Hour)
	if _, _, _, err := st.Login("Alice@ACME ", testPassword); err != nil {
		t.Fatalf("login with different case: %v", err)
	}
}

func TestLoginRejectsBadCredentials(t *testing.T) {
	st := accountStore(t, time.Hour)
	for _, tc := range []struct{ name, user, password string }{
		{"wrong password", "alice@acme", "not-the-password"},
		{"unknown user", "mallory@acme", testPassword},
		{"empty user", "", testPassword},
	} {
		if _, _, _, err := st.Login(tc.user, tc.password); !errors.Is(err, ErrBadCredentials) {
			t.Errorf("%s: err = %v, want ErrBadCredentials", tc.name, err)
		}
	}
}

func TestDisabledAccountCannotLogIn(t *testing.T) {
	st := accountStore(t, time.Hour)
	if _, _, _, err := st.Login("bob@acme", testPassword); !errors.Is(err, ErrAccountDisabled) {
		t.Fatalf("err = %v, want ErrAccountDisabled", err)
	}
}

func TestLogoutEndsTheSession(t *testing.T) {
	st := accountStore(t, time.Hour)
	token, _, _, err := st.Login("alice@acme", testPassword)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if !st.Logout(token) {
		t.Fatal("logout did not report the session it ended")
	}
	if _, err := st.Authenticate(requestWithToken(token)); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("authenticate after logout = %v, want ErrUnauthenticated", err)
	}
	// A second logout is a no-op, not an error: the caller's intent is already
	// satisfied.
	if st.Logout(token) {
		t.Fatal("second logout reported a live session")
	}
}

func TestSessionExpires(t *testing.T) {
	st := accountStore(t, time.Millisecond)
	token, _, _, err := st.Login("alice@acme", testPassword)
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	time.Sleep(5 * time.Millisecond)
	if _, err := st.Authenticate(requestWithToken(token)); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("authenticate after expiry = %v, want ErrUnauthenticated", err)
	}
}

func TestAnAPISessionTokenIsNotAKey(t *testing.T) {
	// A hub with keys but no accounts must not accept a session-shaped token,
	// and a hub with accounts must not accept an arbitrary kp_sess_ string.
	st := accountStore(t, time.Hour)
	if _, err := st.Authenticate(requestWithToken(SessionPrefix + "forged")); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("forged session = %v, want ErrUnauthenticated", err)
	}
}

func TestLoadAccountsRejectsAPlaintextPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "accounts.yaml")
	doc := "accounts:\n  - name: alice@acme\n    passwordHash: hunter2\n"
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatalf("write accounts: %v", err)
	}
	if _, err := LoadAccounts(path); err == nil {
		t.Fatal("a plaintext password was accepted as a hash")
	}
}

func TestNewRequiresSomethingToAuthenticateWith(t *testing.T) {
	if _, err := New(Options{}); !errors.Is(err, ErrNoStore) {
		t.Fatalf("empty options = %v, want ErrNoStore", err)
	}
}

func TestHashPasswordEnforcesALength(t *testing.T) {
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("a 5-character password was accepted")
	}
}
