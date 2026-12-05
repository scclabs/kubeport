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

package apiserver

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/pkg/identity"
)

type loginResponse struct {
	AccessToken string `json:"accessToken"`
	ExpiresAt   string `json:"expiresAt"`
	User        struct {
		User        string `json:"user"`
		HasPassword bool   `json:"hasPassword"`
	} `json:"user"`
}

func TestPasswordLogin(t *testing.T) {
	srv, keys, cs := newUsersTestServer(t)

	// Create a workspace admin with a console password.
	const password = "s3cret-passphrase"
	st, body := usersCall(t, srv, http.MethodPost, "/admin/users", testSecret, map[string]any{
		"user":       "carol",
		"role":       "workspace-admin",
		"namespaces": []string{"team-a"},
		"password":   password,
	})
	if st != http.StatusOK {
		t.Fatalf("create user = %d (%s)", st, body)
	}
	if strings.Contains(string(body), password) || strings.Contains(string(body), "passwordHash") {
		t.Fatalf("create response leaked password material: %s", body)
	}
	cm, err := cs.CoreV1().ConfigMaps("kubeport-system").Get(t.Context(), "kp-users", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get registry: %v", err)
	}
	if raw := cm.Data[usersConfigMapKey]; !strings.Contains(raw, "passwordHash") || strings.Contains(raw, password) {
		t.Fatalf("registry must store only a password hash: %s", raw)
	}

	// Wrong password and unknown user are indistinguishable.
	for _, tc := range []struct{ user, pass string }{
		{"carol", "wrong-password"},
		{"nobody", "wrong-password"},
	} {
		st, _ := usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": tc.user, "password": tc.pass})
		if st != http.StatusUnauthorized {
			t.Fatalf("login(%s) = %d, want 401", tc.user, st)
		}
	}

	// A correct password mints a token the authenticator accepts as carol.
	st, body = usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "carol", "password": password})
	if st != http.StatusOK {
		t.Fatalf("login = %d (%s)", st, body)
	}
	var res loginResponse
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("decode login: %v (%s)", err, body)
	}
	if res.AccessToken == "" || res.ExpiresAt == "" || res.User.User != "carol" || !res.User.HasPassword {
		t.Fatalf("login response = %+v", res)
	}
	p, err := authenticateToken(keys, res.AccessToken)
	if err != nil {
		t.Fatalf("session token did not authenticate: %v", err)
	}
	if p.User != "carol" || !p.IsWorkspaceAdmin("team-a") || p.IsWorkspaceAdmin("team-b") {
		t.Fatalf("session principal = %+v", p)
	}

	// Reusing a data-plane-ish garbage token is rejected, not panicked.
	if _, err := authenticateToken(keys, "a.b.c"); err == nil {
		t.Fatal("bogus JWT authenticated")
	}

	// A password reset invalidates the outstanding session token.
	st, body = usersCall(t, srv, http.MethodPatch, "/admin/users/carol", testSecret, map[string]any{
		"password": "another-passphrase",
	})
	if st != http.StatusOK {
		t.Fatalf("reset password = %d (%s)", st, body)
	}
	if _, err := authenticateToken(keys, res.AccessToken); err == nil {
		t.Fatal("session survived a password reset")
	}
	if st, _ := usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "carol", "password": password}); st != http.StatusUnauthorized {
		t.Fatalf("old password login = %d, want 401", st)
	}
	st, body = usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "carol", "password": "another-passphrase"})
	if st != http.StatusOK {
		t.Fatalf("new password login = %d (%s)", st, body)
	}
	if err := json.Unmarshal(body, &res); err != nil {
		t.Fatalf("decode login: %v", err)
	}

	// Deleting the user revokes the session without waiting for expiry.
	if st, _ := usersCall(t, srv, http.MethodDelete, "/admin/users/carol", testSecret, nil); st != http.StatusOK {
		t.Fatalf("delete user = %d", st)
	}
	if _, err := authenticateToken(keys, res.AccessToken); err == nil {
		t.Fatal("session survived user deletion")
	}
}

func TestPasswordLoginThrottlesFailures(t *testing.T) {
	srv, _, _ := newUsersTestServer(t)
	if st, body := usersCall(t, srv, http.MethodPost, "/admin/users", testSecret, map[string]any{
		"user": "dave", "role": "workspace-member", "namespaces": []string{"team-a"}, "password": "s3cret-passphrase",
	}); st != http.StatusOK {
		t.Fatalf("create user = %d (%s)", st, body)
	}
	// The harness guard allows three attempts per window.
	for i := 0; i < 3; i++ {
		if st, _ := usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "dave", "password": "nope"}); st != http.StatusUnauthorized {
			t.Fatalf("attempt %d = %d, want 401", i, st)
		}
	}
	if st, _ := usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "dave", "password": "s3cret-passphrase"}); st != http.StatusTooManyRequests {
		t.Fatalf("throttled login = %d, want 429", st)
	}
}

func TestLoginWithoutPasswordIsRejected(t *testing.T) {
	srv, _, _ := newUsersTestServer(t)
	if st, body := usersCall(t, srv, http.MethodPost, "/admin/users", testSecret, map[string]any{
		"user": "erin", "role": "workspace-member", "namespaces": []string{"team-a"},
	}); st != http.StatusOK {
		t.Fatalf("create key-only user = %d (%s)", st, body)
	}
	if st, _ := usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "erin", "password": "s3cret-passphrase"}); st != http.StatusUnauthorized {
		t.Fatalf("key-only user login = %d, want 401", st)
	}
}

func TestPasswordLoginSyncsAcrossReplicas(t *testing.T) {
	srv, _, cs := newUsersTestServer(t)

	// Simulate Replica A writing a new user directly into the shared ConfigMap
	// while Replica B (srv) still has an empty in-memory managed key overlay.
	const password = "cross-replica-passphrase"
	hash, err := identity.HashPassword(password)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	encoded, err := identity.MarshalKeys([]identity.Key{{
		Principal: identity.Principal{
			User:       "frank",
			Role:       identity.RoleWorkspaceMember,
			Namespaces: []string{"team-a"},
		},
		Hash:         identity.HashToken("kp_sk_frank_dummy"),
		PasswordHash: hash,
	}})
	if err != nil {
		t.Fatalf("MarshalKeys: %v", err)
	}
	cm, err := cs.CoreV1().ConfigMaps("kubeport-system").Get(t.Context(), "kp-users", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get cm: %v", err)
	}
	cm.Data[usersConfigMapKey] = string(encoded)
	if _, err := cs.CoreV1().ConfigMaps("kubeport-system").Update(t.Context(), cm, metav1.UpdateOptions{}); err != nil {
		t.Fatalf("update cm: %v", err)
	}

	// Replica B must refresh from the ConfigMap on login instead of returning 401.
	st, body := usersCall(t, srv, http.MethodPost, "/auth/login", "", map[string]any{"user": "frank", "password": password})
	if st != http.StatusOK {
		t.Fatalf("cross-replica login = %d (%s), want 200", st, body)
	}
}
