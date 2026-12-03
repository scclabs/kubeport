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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/harbor"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestHarborImageHandlers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/public/repositories":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "public/pytorch", "artifact_count": 1}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/public/repositories/pytorch/artifacts":
			_ = json.NewEncoder(w).Encode([]map[string]any{{
				"digest":      "sha256:pub1",
				"size":        2048,
				"tags":        []map[string]string{{"name": "2.5"}},
				"annotations": map[string]string{"image.scclabs.dev/framework": "pytorch"},
			}})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/ws-team-a/repositories":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{{"name": "ws-team-a/alice/devbox", "artifact_count": 1}})
		case r.Method == http.MethodGet && strings.Contains(r.URL.EscapedPath(), "alice%252Fdevbox/artifacts/v1"):
			_ = json.NewEncoder(w).Encode(map[string]any{"digest": "sha256:priv1", "size": 512, "tags": []map[string]string{{"name": "v1"}}})
		case r.Method == http.MethodDelete && strings.Contains(r.URL.EscapedPath(), "alice%252Fdevbox/artifacts/v1"):
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/ws-team-a":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": 7})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/quotas":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"hard": map[string]int64{"storage": 1000}, "used": map[string]int64{"storage": 250}}})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	hc, err := harbor.NewClient(&harbor.Config{URL: srv.URL, ProjectPrefix: "ws-", PublicProject: "public"})
	if err != nil {
		t.Fatalf("harbor.NewClient: %v", err)
	}

	principal := &identity.Principal{User: "alice", Namespaces: []string{"team-a"}}
	h := New(&Deps{
		Harbor:       hc,
		Authenticate: func(_ *http.Request) (*identity.Principal, error) { return principal, nil },
	})

	r := chi.NewRouter()
	r.HandleFunc("/v1/images/public", h.PublicImages)
	r.HandleFunc("/v1/namespaces/{namespace}/image-quota", h.ImageQuota)
	r.HandleFunc("/v1/namespaces/{namespace}/image-repositories", h.ImageRepositories)
	r.HandleFunc("/v1/namespaces/{namespace}/image-repositories/*", h.ImageRepositories)

	ctx := t.Context()

	// Public catalog.
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/images/public?framework=pytorch", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sha256:pub1") {
		t.Fatalf("public images: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Forbidden namespace is rejected.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/namespaces/team-b/image-repositories", http.NoBody))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for team-b, got %d", rec.Code)
	}

	// Allowed namespace lists repositories.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/namespaces/team-a/image-repositories", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "alice/devbox") {
		t.Fatalf("repos: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Nested repo artifact get & delete.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/namespaces/team-a/image-repositories/alice/devbox/artifacts/v1", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "sha256:priv1") {
		t.Fatalf("get artifact: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodDelete, "/v1/namespaces/team-a/image-repositories/alice/devbox/artifacts/v1", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"deleted":true`) {
		t.Fatalf("delete artifact: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Quota.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/namespaces/team-a/image-quota", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"storageUsed":250`) {
		t.Fatalf("quota: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Path traversal in repo or ref is rejected with 400 before contacting Harbor.
	for _, badPath := range []string{
		"/v1/namespaces/team-a/image-repositories/alice/devbox/artifacts/..",
		"/v1/namespaces/team-a/image-repositories/alice/devbox/artifacts/.",
		"/v1/namespaces/team-a/image-repositories/alice/devbox/artifacts/sha256:short",
		"/v1/namespaces/team-a/image-repositories/UpperCase/artifacts/v1",
		"/v1/namespaces/team-a/image-repositories/..%2Fother/artifacts/v1",
		"/v1/namespaces/team-a/image-repositories/alice/devbox/artifacts/%2E%2E",
		"/v1/namespaces/team-a/image-repositories/alice%2F..%2Fbob/artifacts/v1",
	} {
		rec = httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodDelete, badPath, http.NoBody))
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d body=%s", badPath, rec.Code, rec.Body.String())
		}
	}

	// Percent-encoded repository and reference (browser encodeURIComponent) are decoded once.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/namespaces/team-a/image-repositories/alice%2Fdevbox/artifacts/v1", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("encoded repo: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// pageSize > 100 is capped in both the Harbor call and the JSON response.
	rec = httptest.NewRecorder()
	r.ServeHTTP(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/namespaces/team-a/image-repositories?pageSize=500", http.NoBody))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"pageSize":100`) {
		t.Fatalf("expected capped pageSize=100, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Unconfigured Harbor returns 503.
	hNoHarbor := New(&Deps{
		Authenticate: func(_ *http.Request) (*identity.Principal, error) { return principal, nil },
	})
	rec = httptest.NewRecorder()
	hNoHarbor.PublicImages(rec, httptest.NewRequestWithContext(ctx, http.MethodGet, "/v1/images/public", http.NoBody))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when harbor unconfigured, got %d", rec.Code)
	}
}
