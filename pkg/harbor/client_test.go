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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v2.0/robots":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			createdName, _ = body["name"].(string)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"id":     9,
				"name":   "robot$acme+" + createdName,
				"secret": "harbor-v2-secret",
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v2.0/robots"):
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
}
