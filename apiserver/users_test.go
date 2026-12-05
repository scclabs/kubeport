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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/go-chi/chi/v5"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

const usersCMRef = "kubeport-system/kp-users"

// newUsersTestServer wires the real user registry against a fake Kubernetes
// client and the real authenticator, so a created key must actually work.
func newUsersTestServer(t *testing.T) (*httptest.Server, *auth.Store, *fake.Clientset) {
	t.Helper()
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "root", Namespaces: []string{"*"}}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "member", Role: identity.RoleWorkspaceMember, Namespaces: []string{"team-a"}}, Hash: identity.HashToken(westSecret)},
	})
	sessionIssuer, err := sts.NewIssuer("test-issuer", nil)
	if err != nil {
		t.Fatalf("sts.NewIssuer: %v", err)
	}
	keys, err := auth.New(&auth.Options{KeysFile: keysPath, SessionIssuer: sessionIssuer})
	if err != nil {
		t.Fatalf("auth.New: %v", err)
	}
	cs := fake.NewSimpleClientset(&corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "kp-users", Namespace: "kubeport-system"},
		Data:       map[string]string{usersConfigMapKey: "keys: []\n"},
	})
	reg, err := newUserRegistry(cs, usersCMRef, keys, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatalf("newUserRegistry: %v", err)
	}
	s := &Server{
		cfg:        Config{ClusterName: "test", SessionTTL: time.Hour},
		log:        slog.New(slog.NewTextHandler(io.Discard, nil)),
		keys:       keys,
		usersReg:   reg,
		sts:        sessionIssuer,
		loginGuard: newLoginGuard(time.Minute, 3),
	}
	r := chi.NewRouter()
	r.Get("/admin/users", s.users)
	r.Post("/admin/users", s.users)
	r.Patch("/admin/users/{user}", s.users)
	r.Delete("/admin/users/{user}", s.users)
	r.Post("/admin/users/{user}/rotate", s.users)
	r.Post("/auth/login", s.login)
	srv := httptest.NewServer(r)
	t.Cleanup(srv.Close)
	return srv, keys, cs
}

func usersCall(t *testing.T, srv *httptest.Server, method, path, secret string, body any) (code int, out []byte) {
	t.Helper()
	var reader io.Reader = http.NoBody
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, srv.URL+path, reader)
	if err != nil {
		t.Fatal(err)
	}
	if secret != "" {
		req.Header.Set("Authorization", "Bearer "+secret)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	out, err = io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp.StatusCode, out
}

// authenticateToken resolves a bearer token through the real authenticator.
func authenticateToken(keys *auth.Store, token string) (*identity.Principal, error) {
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+token)
	return keys.Authenticate(req)
}

func TestUsersRegistryLifecycle(t *testing.T) {
	srv, keys, cs := newUsersTestServer(t)

	// Workspace members cannot touch the registry.
	if st, _ := usersCall(t, srv, http.MethodGet, "/admin/users", westSecret, nil); st != http.StatusForbidden {
		t.Fatalf("member list users = %d, want 403", st)
	}

	st, body := usersCall(t, srv, http.MethodGet, "/admin/users", testSecret, nil)
	if st != http.StatusOK {
		t.Fatalf("list users = %d (%s)", st, body)
	}

	st, body = usersCall(t, srv, http.MethodPost, "/admin/users", testSecret, map[string]any{
		"user":       "alice",
		"role":       identity.RoleWorkspaceAdmin,
		"namespaces": []string{"team-a"},
	})
	if st != http.StatusOK {
		t.Fatalf("create user = %d (%s)", st, body)
	}
	var created struct {
		APIKey string `json:"apiKey"`
		User   struct {
			User string        `json:"user"`
			Role identity.Role `json:"role"`
		} `json:"user"`
	}
	if err := json.Unmarshal(body, &created); err != nil {
		t.Fatalf("decode create: %v (%s)", err, body)
	}
	if !strings.HasPrefix(created.APIKey, identity.KeyPrefix) || created.User.Role != identity.RoleWorkspaceAdmin {
		t.Fatalf("create response = %+v", created)
	}
	// The minted key is live immediately.
	if p, err := authenticateToken(keys, created.APIKey); err != nil || !p.IsWorkspaceAdmin("team-a") {
		t.Fatalf("new key: p=%+v err=%v", p, err)
	}
	// Only the hash is persisted.
	cm, err := cs.CoreV1().ConfigMaps("kubeport-system").Get(t.Context(), "kp-users", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("get users ConfigMap: %v", err)
	}
	if strings.Contains(cm.Data[usersConfigMapKey], created.APIKey) {
		t.Fatal("ConfigMap contains the plaintext API key")
	}
	if !strings.Contains(cm.Data[usersConfigMapKey], identity.HashToken(created.APIKey)) {
		t.Fatal("ConfigMap is missing the key hash")
	}

	// Duplicate users are rejected instead of silently minting a second key.
	if st, _ := usersCall(t, srv, http.MethodPost, "/admin/users", testSecret, map[string]any{
		"user": "alice", "role": identity.RoleWorkspaceMember, "namespaces": []string{"team-a"},
	}); st != http.StatusBadRequest {
		t.Fatalf("duplicate create = %d, want 400", st)
	}

	// Invalid role/namespace combinations are rejected.
	if st, _ := usersCall(t, srv, http.MethodPost, "/admin/users", testSecret, map[string]any{
		"user": "eve", "role": identity.RoleWorkspaceMember, "namespaces": []string{"*"},
	}); st != http.StatusBadRequest {
		t.Fatalf("member with wildcard = %d, want 400", st)
	}

	// Demote Alice and watch enforcement follow.
	st, body = usersCall(t, srv, http.MethodPatch, "/admin/users/alice", testSecret, map[string]any{
		"role": identity.RoleWorkspaceMember, "namespaces": []string{"team-a"},
	})
	if st != http.StatusOK {
		t.Fatalf("patch user = %d (%s)", st, body)
	}
	if p, _ := authenticateToken(keys, created.APIKey); p.IsWorkspaceAdmin("team-a") {
		t.Fatal("demoted user still administers team-a")
	}

	// Rotation invalidates the old secret and returns a working one.
	oldKey := created.APIKey
	st, body = usersCall(t, srv, http.MethodPost, "/admin/users/alice/rotate", testSecret, nil)
	if st != http.StatusOK {
		t.Fatalf("rotate = %d (%s)", st, body)
	}
	var rotated struct {
		APIKey string `json:"apiKey"`
	}
	if err := json.Unmarshal(body, &rotated); err != nil {
		t.Fatalf("decode rotate: %v", err)
	}
	if rotated.APIKey == oldKey {
		t.Fatal("rotate returned the same secret")
	}
	if _, err := authenticateToken(keys, oldKey); err == nil {
		t.Fatal("rotated key still authenticates")
	}
	if _, err := authenticateToken(keys, rotated.APIKey); err != nil {
		t.Fatalf("rotated key rejected: %v", err)
	}

	// Deleting the caller's own credential is refused; deleting another works.
	if st, _ := usersCall(t, srv, http.MethodDelete, "/admin/users/root", testSecret, nil); st != http.StatusBadRequest {
		t.Fatalf("delete self = %d, want 400", st)
	}
	if st, body := usersCall(t, srv, http.MethodDelete, "/admin/users/alice", testSecret, nil); st != http.StatusOK {
		t.Fatalf("delete alice = %d (%s)", st, body)
	}
	if _, err := authenticateToken(keys, rotated.APIKey); err == nil {
		t.Fatal("deleted user's key still authenticates")
	}
	if st, _ := usersCall(t, srv, http.MethodDelete, "/admin/users/alice", testSecret, nil); st != http.StatusNotFound {
		t.Fatalf("delete missing user = %d, want 404", st)
	}
}
