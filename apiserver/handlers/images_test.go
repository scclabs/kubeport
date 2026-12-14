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

package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/harbor"
	"github.com/scclabs/kubeport/pkg/identity"
)

func newImageTestRouter(h *Handler) http.Handler {
	r := chi.NewRouter()
	r.Get("/v1/images/public", h.PublicImages)
	r.Get("/v1/namespaces/{namespace}/image-quota", h.ImageQuota)
	r.HandleFunc("/v1/namespaces/{namespace}/image-repositories", h.ImageRepositories)
	r.HandleFunc("/v1/namespaces/{namespace}/image-repositories/*", h.ImageRepositories)
	r.HandleFunc("/v1/namespaces/{namespace}/image-robots", h.ImageRobots)
	r.HandleFunc("/v1/namespaces/{namespace}/image-robots/{robotId}", h.ImageRobots)
	return r
}

func TestImagesCapabilityDisabledWhenHarborUnconfigured(t *testing.T) {
	h := New(&Deps{
		ClusterName: "local",
		Authenticate: func(*http.Request) (*identity.Principal, error) {
			return &identity.Principal{User: "alice", Role: identity.RoleWorkspaceMember, Namespaces: []string{"team-a"}}, nil
		},
	})
	router := newImageTestRouter(h)

	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/v1/images/public"},
		{http.MethodGet, "/v1/namespaces/team-a/image-quota"},
		{http.MethodGet, "/v1/namespaces/team-a/image-repositories"},
		{http.MethodGet, "/v1/namespaces/team-a/image-robots"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusServiceUnavailable {
			t.Errorf("%s %s status = %d, want 503", tc.method, tc.path, rec.Code)
		}
	}
}

func TestImagesArtifactsAndRobotsRBACAndPercentDecoding(t *testing.T) {
	digest := "sha256:" + strings.Repeat("b", 64)
	harborSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/custom-team-a":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": 5, "name": "custom-team-a"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/custom-team-a/repositories":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "custom-team-a/alice/devbox", "artifact_count": 1, "pull_count": 2},
			})
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/api/v2.0/projects/custom-team-a/repositories/alice%252Fdevbox/artifacts/"+digest:
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/robots":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"id":          42,
					"name":        "robot$kp-custom-team-a-ci",
					"description": "[kubeport creator=alice] ci",
					"level":       "system",
					"duration":    30,
					"permissions": []map[string]any{{
						"kind":      "project",
						"namespace": "custom-team-a",
						"access":    []map[string]string{{"resource": "repository", "action": "pull"}, {"resource": "repository", "action": "push"}},
					}},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/robots":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":          43,
				"name":        "robot$kp-custom-team-a-local",
				"secret":      "one-time-secret",
				"description": "[kubeport creator=alice] local push",
				"level":       "system",
				"duration":    7,
				"permissions": []map[string]any{{
					"kind":      "project",
					"namespace": "custom-team-a",
					"access":    []map[string]string{{"resource": "repository", "action": "pull"}, {"resource": "repository", "action": "push"}},
				}},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/robots/42":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    42,
				"name":  "robot$kp-custom-team-a-ci",
				"level": "system",
				"permissions": []map[string]any{{
					"kind":      "project",
					"namespace": "custom-team-a",
					"access":    []map[string]string{{"resource": "repository", "action": "push"}},
				}},
			})
		case r.Method == http.MethodDelete && r.URL.Path == "/api/v2.0/robots/42":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/robots/99":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":    99,
				"name":  "robot$kp-team-b-foreign",
				"level": "system",
				"permissions": []map[string]any{{
					"kind":      "project",
					"namespace": "team-b",
					"access":    []map[string]string{{"resource": "repository", "action": "push"}},
				}},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer harborSrv.Close()

	hc, err := harbor.NewClient(&harbor.Config{URL: harborSrv.URL, Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	activePrincipal := &identity.Principal{User: "viewer", Role: identity.RoleWorkspaceViewer, Namespaces: []string{"team-a"}}
	h := New(&Deps{
		ClusterName: "local",
		Harbor:      hc,
		Authenticate: func(*http.Request) (*identity.Principal, error) {
			return activePrincipal, nil
		},
		ResolveHarborProject: func(_ context.Context, ns string) string {
			if ns == "team-a" {
				return "custom-team-a"
			}
			return ""
		},
	})
	router := newImageTestRouter(h)

	// Viewer may read repositories and robot metadata.
	for _, path := range []string{
		"/v1/namespaces/team-a/image-repositories",
		"/v1/namespaces/team-a/image-robots",
	} {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("viewer GET %s status = %d, want 200 (body=%s)", path, rec.Code, rec.Body.String())
		}
	}

	// Viewer is forbidden from deleting artifacts or minting/revoking robots.
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodDelete, "/v1/namespaces/team-a/image-repositories/alice%2Fdevbox/artifacts/sha256%3A" + strings.Repeat("b", 64), ""},
		{http.MethodPost, "/v1/namespaces/team-a/image-robots", `{"name":"local","access":"write","durationDays":7}`},
		{http.MethodDelete, "/v1/namespaces/team-a/image-robots/42", ""},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, bytes.NewBufferString(tc.body))
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("viewer %s %s status = %d, want 403", tc.method, tc.path, rec.Code)
		}
	}

	// Switch to workspace-member for write operations.
	activePrincipal = &identity.Principal{User: "alice", Role: identity.RoleWorkspaceMember, Namespaces: []string{"team-a"}}

	// Cross-namespace access is rejected.
	reqCross := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/namespaces/team-b/image-robots", http.NoBody)
	recCross := httptest.NewRecorder()
	router.ServeHTTP(recCross, reqCross)
	if recCross.Code != http.StatusForbidden {
		t.Fatalf("cross-namespace status = %d, want 403", recCross.Code)
	}

	// Percent-encoded nested repo + digest artifact delete succeeds.
	delArtPath := "/v1/namespaces/team-a/image-repositories/alice%2Fdevbox/artifacts/sha256%3A" + strings.Repeat("b", 64)
	reqDelArt := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, delArtPath, http.NoBody)
	recDelArt := httptest.NewRecorder()
	router.ServeHTTP(recDelArt, reqDelArt)
	if recDelArt.Code != http.StatusOK {
		t.Fatalf("DELETE artifact status = %d, want 200 (body=%s)", recDelArt.Code, recDelArt.Body.String())
	}

	// Minting a project robot returns 201 with one-time secret and dockerLoginCommand.
	reqMint := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/namespaces/team-a/image-robots",
		bytes.NewBufferString(`{"name":"local","description":"local push","access":"write","durationDays":7}`))
	recMint := httptest.NewRecorder()
	router.ServeHTTP(recMint, reqMint)
	if recMint.Code != http.StatusCreated {
		t.Fatalf("POST image-robots status = %d, want 201 (body=%s)", recMint.Code, recMint.Body.String())
	}
	var minted map[string]any
	if err := json.Unmarshal(recMint.Body.Bytes(), &minted); err != nil {
		t.Fatalf("unmarshal minted response: %v", err)
	}
	if minted["secret"] != "one-time-secret" || !strings.Contains(minted["dockerLoginCommand"].(string), "docker login") {
		t.Fatalf("unexpected minted payload: %+v", minted)
	}

	// IDOR delete of another project's robot returns 404.
	reqIDOR := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/v1/namespaces/team-a/image-robots/99", http.NoBody)
	recIDOR := httptest.NewRecorder()
	router.ServeHTTP(recIDOR, reqIDOR)
	if recIDOR.Code != http.StatusNotFound {
		t.Fatalf("IDOR DELETE robot 99 status = %d, want 404", recIDOR.Code)
	}

	// Revoking own managed robot succeeds.
	reqRevoke := httptest.NewRequestWithContext(t.Context(), http.MethodDelete, "/v1/namespaces/team-a/image-robots/42", http.NoBody)
	recRevoke := httptest.NewRecorder()
	router.ServeHTTP(recRevoke, reqRevoke)
	if recRevoke.Code != http.StatusOK {
		t.Fatalf("DELETE robot 42 status = %d, want 200 (body=%s)", recRevoke.Code, recRevoke.Body.String())
	}
}
