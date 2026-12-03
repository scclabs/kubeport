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

package harbor

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestHarborClientCatalogAndDoubleEncoding(t *testing.T) {
	var pubCalls atomic.Int32
	var lastDeleteRawPath string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/public/repositories":
			pubCalls.Add(1)
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "public/pytorch", "artifact_count": 1},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/public/repositories/pytorch/artifacts":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"digest":    "sha256:aaaa",
					"size":      1024,
					"push_time": "2026-12-01T00:00:00Z",
					"tags":      []map[string]string{{"name": "2.5-cuda12.4"}},
					"annotations": map[string]string{
						"image.scclabs.dev/category":  "training",
						"image.scclabs.dev/framework": "pytorch",
						"image.scclabs.dev/cuda":      "12.4",
					},
					"scan_overview": map[string]any{
						"application/vnd.security.vulnerability.report; version=1.1": map[string]any{
							"scan_status": "Success",
							"summary": map[string]any{
								"total":   3,
								"summary": map[string]int{"Critical": 0, "High": 2, "Medium": 1},
							},
						},
					},
				},
			})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/ws-team-a/repositories":
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "ws-team-a/alice/devbox", "artifact_count": 2},
			})

		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.EscapedPath(), "/api/v2.0/projects/ws-team-a/repositories/alice%252Fdevbox/artifacts/"):
			lastDeleteRawPath = r.URL.EscapedPath()
			w.WriteHeader(http.StatusOK)

		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/ws-team-a":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": 42})

		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/quotas":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"hard": map[string]int64{"storage": 500}, "used": map[string]int64{"storage": 120}},
			})

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := NewClient(&Config{URL: srv.URL, ProjectPrefix: "ws-", PublicProject: "public"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	ctx := context.Background()

	// Public catalog + filter + cache hit.
	imgs, err := c.ListPublicImages(ctx, PublicImageFilter{Framework: "pytorch", CUDA: "12.4"})
	if err != nil || len(imgs) != 1 {
		t.Fatalf("ListPublicImages: len=%d err=%v", len(imgs), err)
	}
	if imgs[0].Scan == nil || imgs[0].Scan.High != 2 {
		t.Fatalf("expected scan summary high=2, got %+v", imgs[0].Scan)
	}
	_, _ = c.ListPublicImages(ctx, PublicImageFilter{Category: "inference"})
	if pubCalls.Load() != 1 {
		t.Fatalf("expected cached public catalog (1 call), got %d", pubCalls.Load())
	}

	// Private repositories strip project prefix.
	repos, total, err := c.ListRepositories(ctx, c.ProjectName("team-a"), 1, 20, "")
	if err != nil || total != 1 || repos[0].Name != "alice/devbox" {
		t.Fatalf("ListRepositories: repos=%+v total=%d err=%v", repos, total, err)
	}

	// Double URL encoding on nested repo name.
	validDigest := "sha256:" + strings.Repeat("a", 64)
	if err := c.DeleteArtifact(ctx, "ws-team-a", "alice/devbox", validDigest); err != nil {
		t.Fatalf("DeleteArtifact: %v", err)
	}
	if !strings.Contains(lastDeleteRawPath, "alice%252Fdevbox") {
		t.Fatalf("expected double-encoded path, got %q", lastDeleteRawPath)
	}

	// Quota.
	q, err := c.GetProjectQuota(ctx, "ws-team-a")
	if err != nil || q.StorageHard != 500 || q.StorageUsed != 120 {
		t.Fatalf("GetProjectQuota: %+v err=%v", q, err)
	}
}

func TestValidateRepositoryAndReference(t *testing.T) {
	validRepos := []string{"app", "alice/devbox", "team-1/sub_2/img.v1"}
	for _, r := range validRepos {
		if err := ValidateRepository(r); err != nil {
			t.Fatalf("expected valid repository %q, got %v", r, err)
		}
	}
	invalidRepos := []string{"", ".", "..", "alice/../bob", "/leading", "trailing/", "UpperCase", "a//b", "repo:tag", "repo?q=1"}
	for _, r := range invalidRepos {
		if err := ValidateRepository(r); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for repository %q, got %v", r, err)
		}
	}

	validRefs := []string{"v1", "2.5-cuda12.4", "latest", "_dev", "sha256:" + strings.Repeat("0", 64)}
	for _, ref := range validRefs {
		if err := ValidateReference(ref); err != nil {
			t.Fatalf("expected valid reference %q, got %v", ref, err)
		}
	}
	invalidRefs := []string{"", ".", "..", "../other", ".hidden", "-dash", "sha256:short", "sha256:" + strings.Repeat("G", 64), "a/b"}
	for _, ref := range invalidRefs {
		if err := ValidateReference(ref); !errors.Is(err, ErrInvalidInput) {
			t.Fatalf("expected ErrInvalidInput for reference %q, got %v", ref, err)
		}
	}
}
