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
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestValidationHelpers(t *testing.T) {
	for _, validRepo := range []string{"pytorch", "alice/devbox", "team-a/train_v2/sft.1"} {
		if err := ValidateRepository(validRepo); err != nil {
			t.Errorf("ValidateRepository(%q) unexpected error: %v", validRepo, err)
		}
	}
	for _, badRepo := range []string{"", "../etc", "a/../b", "Upper/Case", "/leading", "trailing/", "a//b", "host:5000/repo"} {
		if err := ValidateRepository(badRepo); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ValidateRepository(%q) = %v, want ErrInvalidInput", badRepo, err)
		}
	}

	validDigest := "sha256:" + strings.Repeat("a", 64)
	for _, validRef := range []string{"v1.0.0", "latest", "2026.12_rc-1", validDigest} {
		if err := ValidateReference(validRef); err != nil {
			t.Errorf("ValidateReference(%q) unexpected error: %v", validRef, err)
		}
	}
	for _, badRef := range []string{"", "..", ".", "../v1", "a/b", "-bad", "sha256:short"} {
		if err := ValidateReference(badRef); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ValidateReference(%q) = %v, want ErrInvalidInput", badRef, err)
		}
	}

	for _, validName := range []string{"ci-deploy", "kp-ci-deploy", "alice.laptop_1"} {
		if err := ValidateRobotName(validName); err != nil {
			t.Errorf("ValidateRobotName(%q) unexpected error: %v", validName, err)
		}
	}
	for _, badName := range []string{"", "kp-", "Upper", "a/b", "../x", "-leading", strings.Repeat("a", 49)} {
		if err := ValidateRobotName(badName); !errors.Is(err, ErrInvalidInput) {
			t.Errorf("ValidateRobotName(%q) = %v, want ErrInvalidInput", badName, err)
		}
	}
}

func TestClientCatalogQuotaAndArtifacts(t *testing.T) {
	var pubCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, ok := r.BasicAuth()
		if !ok || user != "robot$kubeport" || pass != "topsecret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/public/repositories":
			pubCalls.Add(1)
			w.Header().Set("X-Total-Count", "1")
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"name": "public/pytorch", "artifact_count": 1, "pull_count": 42},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/public/repositories/pytorch/artifacts":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{
					"digest": "sha256:" + strings.Repeat("1", 64),
					"size":   1024,
					"tags":   []map[string]string{{"name": "2.4-cuda12.4"}},
					"annotations": map[string]string{
						"image.scclabs.dev/category":  "training",
						"image.scclabs.dev/framework": "pytorch",
						"image.scclabs.dev/cuda":      "12.4",
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/team-a":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": 12, "name": "team-a"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/missing":
			// Simulate Harbor non-admin system robot receiving 403 on missing project.
			w.WriteHeader(http.StatusForbidden)
		case r.Method == http.MethodHead && r.URL.Path == "/api/v2.0/projects":
			if r.URL.Query().Get("project_name") == "missing" {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/quotas":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"hard": map[string]int64{"storage": 1000, "count": 50}, "used": map[string]int64{"storage": 250, "count": 3}},
			})
		case r.Method == http.MethodDelete && r.URL.EscapedPath() == "/api/v2.0/projects/team-a/repositories/alice%252Fdevbox/artifacts/v1":
			w.WriteHeader(http.StatusOK)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl, err := NewClient(&Config{
		URL:            srv.URL,
		Username:       "robot$kubeport",
		Password:       "topsecret",
		PublicCacheTTL: time.Minute,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	if got := cl.ProjectName("team-a"); got != "team-a" {
		t.Fatalf("ProjectName(team-a) = %q, want team-a", got)
	}

	imgs, err := cl.ListPublicImages(t.Context(), PublicImageFilter{Framework: "pytorch"})
	if err != nil || len(imgs) != 1 || imgs[0].CUDA != "12.4" {
		t.Fatalf("ListPublicImages = (%+v, %v)", imgs, err)
	}
	// Second call hits 1-minute cache.
	if _, err := cl.ListPublicImages(t.Context(), PublicImageFilter{}); err != nil {
		t.Fatalf("cached ListPublicImages: %v", err)
	}
	if pubCalls.Load() != 1 {
		t.Fatalf("expected 1 upstream call due to cache, got %d", pubCalls.Load())
	}

	quota, err := cl.GetProjectQuota(t.Context(), "team-a")
	if err != nil || quota.StorageHard != 1000 || quota.StorageUsed != 250 {
		t.Fatalf("GetProjectQuota = (%+v, %v)", quota, err)
	}
	if _, err := cl.GetProjectQuota(t.Context(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("GetProjectQuota(missing) = %v, want ErrNotFound", err)
	}
	if err := cl.DeleteArtifact(t.Context(), "team-a", "alice/devbox", "v1"); err != nil {
		t.Fatalf("DeleteArtifact: %v", err)
	}
}

func TestClientProjectRobotsAndIDORProtection(t *testing.T) {
	var deletedIDs []string
	robots := map[string]rawRobot{
		"10": {
			ID:           10,
			Name:         "robot$kp-team-a-ci",
			Description:  "[kubeport creator=alice] github actions",
			Level:        "system",
			Duration:     30,
			CreationTime: "2026-12-14T00:00:00Z",
			ExpiresAt:    1799900000,
			Permissions: []rawRobotPermission{{
				Kind:      "project",
				Namespace: "team-a",
				Access: []rawRobotAccess{
					{Resource: "repository", Action: "pull"},
					{Resource: "repository", Action: "push"},
				},
			}},
		},
		"11": {
			// Workspace-managed cluster pull robot: must be hidden and never deletable.
			ID:    11,
			Name:  "robot$team-a-bz1-dev1-pull-a",
			Level: "system",
			Permissions: []rawRobotPermission{{
				Kind:      "project",
				Namespace: "team-a",
				Access:    []rawRobotAccess{{Resource: "repository", Action: "pull"}},
			}},
		},
		"12": {
			// Another tenant's kubeport robot: IDOR target from team-a must fail.
			ID:    12,
			Name:  "robot$kp-team-b-other",
			Level: "system",
			Permissions: []rawRobotPermission{{
				Kind:      "project",
				Namespace: "team-b",
				Access:    []rawRobotAccess{{Resource: "repository", Action: "push"}},
			}},
		},
		"13": {
			// Broad wildcard system robot: must never be deletable through project endpoint.
			ID:    13,
			Name:  "robot$kp-team-a-wildcard",
			Level: "system",
			Permissions: []rawRobotPermission{{
				Kind:      "project",
				Namespace: "*",
				Access:    []rawRobotAccess{{Resource: "repository", Action: "push"}},
			}},
		},
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/team-a":
			_ = json.NewEncoder(w).Encode(map[string]any{"project_id": 7, "name": "team-a"})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/robots":
			_ = json.NewEncoder(w).Encode([]rawRobot{robots["10"], robots["11"]})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/robots":
			var req createRobotPayload
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if req.Name == "kp-6-team-a-dup" {
				w.WriteHeader(http.StatusConflict)
				return
			}
			if req.Level != "system" || len(req.Permissions) != 1 || req.Permissions[0].Namespace != "team-a" {
				http.Error(w, "invalid scope", http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(rawRobot{
				ID:           20,
				Name:         "robot$" + req.Name,
				Secret:       "s3cr3t-value",
				Description:  req.Description,
				Level:        "system",
				Duration:     int64(req.Duration),
				CreationTime: "2026-12-14T01:00:00Z",
				ExpiresAt:    1799990000,
				Permissions:  req.Permissions,
			})
		case strings.HasPrefix(r.URL.Path, "/api/v2.0/robots/"):
			id := strings.TrimPrefix(r.URL.Path, "/api/v2.0/robots/")
			rob, ok := robots[id]
			if !ok {
				http.NotFound(w, r)
				return
			}
			if r.Method == http.MethodGet {
				_ = json.NewEncoder(w).Encode(rob)
				return
			}
			if r.Method == http.MethodDelete {
				deletedIDs = append(deletedIDs, id)
				w.WriteHeader(http.StatusOK)
				return
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	cl, err := NewClient(&Config{
		URL:                      srv.URL,
		Username:                 "robot$kubeport",
		Password:                 "pw",
		RobotDefaultDurationDays: 30,
		RobotMaxDurationDays:     90,
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	// List hides workspace-managed robot 11 and returns only kp-* robot 10.
	listed, err := cl.ListProjectRobots(t.Context(), "team-a")
	if err != nil {
		t.Fatalf("ListProjectRobots: %v", err)
	}
	if len(listed) != 1 || listed[0].ID != 10 || listed[0].Creator != "alice" || listed[0].Description != "github actions" || listed[0].Access != RobotAccessWrite {
		t.Fatalf("unexpected listed robots: %+v", listed)
	}

	// Create enforces max duration and duplicate conflict.
	if _, err := cl.CreateProjectRobot(t.Context(), "team-a", CreateRobotOptions{Name: "too-long", DurationDays: 91}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for duration > max, got %v", err)
	}
	if _, err := cl.CreateProjectRobot(t.Context(), "team-a", CreateRobotOptions{Name: "dup"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict for duplicate robot, got %v", err)
	}

	created, err := cl.CreateProjectRobot(t.Context(), "team-a", CreateRobotOptions{
		Name:        "laptop",
		Description: "local dev",
		Creator:     "bob",
		Access:      RobotAccessWrite,
	})
	if err != nil {
		t.Fatalf("CreateProjectRobot: %v", err)
	}
	if created.ShortName != "kp-6-team-a-laptop" || created.Secret != "s3cr3t-value" || created.DurationDays != 30 {
		t.Fatalf("unexpected created robot: %+v", created)
	}
	if !strings.Contains(created.DockerLoginCommand, "docker login") || !strings.Contains(created.DockerLoginCommand, "robot$kp-6-team-a-laptop") {
		t.Fatalf("unexpected docker login command: %q", created.DockerLoginCommand)
	}

	// Length-prefixed naming eliminates cross-project collisions ("team"+"prod-ci" vs "team-prod"+"ci").
	if p1, p2 := managedProjectRobotPrefix("team")+"prod-ci", managedProjectRobotPrefix("team-prod")+"ci"; p1 == p2 {
		t.Fatalf("robot naming collision: %q == %q", p1, p2)
	}

	// Comma injection in Harbor q= filters must fail closed.
	if _, _, err := cl.ListRepositories(t.Context(), "team-a", 1, 20, "foo,bar=1"); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput for comma in query, got %v", err)
	}

	// IDOR & non-kubeport robot deletion must be rejected with ErrNotFound without calling DELETE.
	for _, blockedID := range []int64{11, 12, 13} {
		if err := cl.DeleteProjectRobot(t.Context(), "team-a", blockedID); !errors.Is(err, ErrNotFound) {
			t.Fatalf("DeleteProjectRobot(%d) = %v, want ErrNotFound", blockedID, err)
		}
	}
	if len(deletedIDs) != 0 {
		t.Fatalf("blocked robot IDs were unexpectedly deleted: %v", deletedIDs)
	}

	// Valid kubeport-managed project robot deletion succeeds.
	if err := cl.DeleteProjectRobot(t.Context(), "team-a", 10); err != nil {
		t.Fatalf("DeleteProjectRobot(10): %v", err)
	}
	if len(deletedIDs) != 1 || deletedIDs[0] != "10" {
		t.Fatalf("expected robot 10 deleted, got %v", deletedIDs)
	}
}

func TestClientRefusesRedirects(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://evil.example.com", http.StatusFound)
	}))
	defer srv.Close()

	cl, err := NewClient(&Config{URL: srv.URL, Username: "u", Password: "p"})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}
	_, err = cl.GetProjectQuota(t.Context(), "team-a")
	if !errors.Is(err, ErrRedirectDisallowed) {
		t.Fatalf("expected ErrRedirectDisallowed, got %v", err)
	}
}
