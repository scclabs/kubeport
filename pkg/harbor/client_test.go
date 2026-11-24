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
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNewSchemelessHost(t *testing.T) {
	c, err := New(Config{Host: "harbor.example.com:8443/"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if got := c.base.String(); got != "https://harbor.example.com:8443" {
		t.Fatalf("base URL = %q, want https://harbor.example.com:8443", got)
	}
}

func TestEnsureProjectAndSetQuota(t *testing.T) {
	var created bool
	var quotaUpdated int64

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/acme":
			if !created {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(Project{ProjectID: 42, Name: "acme"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/projects":
			created = true
			// Harbor returns 201 with an empty body.
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodPut && r.URL.Path == "/api/v2.0/projects/acme":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/quotas":
			if r.URL.Query().Get("reference") != "project" || r.URL.Query().Get("reference_id") != "42" {
				http.Error(w, "bad query", http.StatusBadRequest)
				return
			}
			_ = json.NewEncoder(w).Encode([]harborQuota{{ID: 7}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v2.0/quotas/7":
			var body struct {
				Hard map[string]int64 `json:"hard"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			quotaUpdated = body.Hard["storage"]
			w.WriteHeader(http.StatusOK)
		default:
			http.Error(w, "unexpected "+r.Method+" "+r.URL.String(), http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Host: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	id, err := c.EnsureProject(context.Background(), Project{Name: "acme"})
	if err != nil {
		t.Fatalf("EnsureProject: %v", err)
	}
	if id != 42 {
		t.Fatalf("project id = %d, want 42", id)
	}

	const wantLimit int64 = 10 << 30
	if err := c.SetQuota(context.Background(), "acme", wantLimit); err != nil {
		t.Fatalf("SetQuota: %v", err)
	}
	if quotaUpdated != wantLimit {
		t.Fatalf("quota updated = %d, want %d", quotaUpdated, wantLimit)
	}
}

func TestEnsureProjectMissingAfterCreateReturnsError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			http.NotFound(w, r)
		case http.MethodPost:
			w.WriteHeader(http.StatusCreated)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Host: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, err := c.EnsureProject(context.Background(), Project{Name: "ghost"}); err == nil {
		t.Fatal("expected error when project cannot be found after creation")
	}
}

func TestRobotSecretAndPrefix(t *testing.T) {
	var createdName string
	var createdDuration any
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/acme":
			_ = json.NewEncoder(w).Encode(Project{ProjectID: 5, Name: "acme"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/robots":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdName, _ = body["name"].(string)
			createdDuration = body["duration"]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     9,
				"name":   "robot$acme+" + createdName,
				"secret": "harbor-v2-secret",
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v2.0/robots"):
			gotQuery = r.URL.Query().Get("q")
			_ = json.NewEncoder(w).Encode([]RobotAccount{
				{ID: 9, Name: "robot$acme+puller"},
			})
		default:
			http.Error(w, "unexpected", http.StatusNotFound)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Host: srv.URL})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	robot, err := c.CreateRobotAccount(context.Background(), "acme", "robot$puller")
	if err != nil {
		t.Fatalf("CreateRobotAccount: %v", err)
	}
	if createdName != "puller" {
		t.Fatalf("created short name = %q, want puller", createdName)
	}
	if createdDuration != float64(-1) {
		t.Fatalf("created duration = %v, want -1", createdDuration)
	}
	if robot.Token != "harbor-v2-secret" {
		t.Fatalf("robot.Token = %q, want harbor-v2-secret", robot.Token)
	}

	found, err := c.FindRobot(context.Background(), "acme", "puller")
	if err != nil {
		t.Fatalf("FindRobot: %v", err)
	}
	if found == nil || found.ID != 9 {
		t.Fatalf("FindRobot = %+v, want ID 9", found)
	}
	if gotQuery != "Level=project,ProjectID=5" {
		t.Fatalf("FindRobot q = %q, want Level=project,ProjectID=5", gotQuery)
	}
}

func TestSetQuotaPreservesPublicFlagAndCurrentUserProbe(t *testing.T) {
	var projectUpdated bool
	var postCalled bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/pub":
			_ = json.NewEncoder(w).Encode(Project{ProjectID: 11, Name: "pub", Metadata: map[string]string{"public": "true"}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v2.0/projects/pub":
			projectUpdated = true
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/quotas":
			_ = json.NewEncoder(w).Encode([]harborQuota{{ID: 3}})
		case r.Method == http.MethodPut && r.URL.Path == "/api/v2.0/quotas/3":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/projects/errproj":
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/projects":
			postCalled = true
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && r.URL.Path == "/api/v2.0/users/current":
			user, pass, ok := r.BasicAuth()
			if !ok || user != "admin" || pass != "secret" {
				http.Error(w, "unauthorized", http.StatusUnauthorized)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"username": "admin"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	c, err := New(Config{Host: srv.URL, Username: "admin", Password: "secret"})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if err := c.SetQuota(context.Background(), "pub", 1<<30); err != nil {
		t.Fatalf("SetQuota: %v", err)
	}
	if projectUpdated {
		t.Fatal("SetQuota overwrote existing public=true project visibility metadata")
	}
	if _, err := c.EnsureProject(context.Background(), Project{Name: "errproj"}); err == nil {
		t.Fatal("EnsureProject should propagate 401 instead of POSTing")
	}
	if postCalled {
		t.Fatal("EnsureProject must not POST when GET returns non-404 error")
	}
	if err := c.CurrentUser(context.Background()); err != nil {
		t.Fatalf("CurrentUser valid creds: %v", err)
	}
	bad, _ := New(Config{Host: srv.URL, Username: "admin", Password: "wrong"})
	if err := bad.CurrentUser(context.Background()); err == nil {
		t.Fatal("expected CurrentUser with wrong password to fail")
	}
}
