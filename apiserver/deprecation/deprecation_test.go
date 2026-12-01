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

package deprecation

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func testRegistry(t *testing.T, sunset time.Time) (*Registry, *strings.Builder) {
	t.Helper()
	var logs strings.Builder
	reg := New(Options{
		Sunset: sunset,
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
	})
	return reg, &logs
}

func serve(t *testing.T, reg *Registry, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	handler := reg.Middleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	req := httptest.NewRequestWithContext(t.Context(), method, path, http.NoBody)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestClassifyDeprecatedWrites(t *testing.T) {
	reg, _ := testRegistry(t, time.Time{})
	cases := []struct {
		method, path string
		wantFamily   string
		want         bool
	}{
		{http.MethodPost, "/v1/namespaces/team-a/devboxes", "devboxes", true},
		{http.MethodPatch, "/v1/namespaces/team-a/devboxes/box-1", "devboxes", true},
		{http.MethodDelete, "/v1/namespaces/team-a/devboxes/box-1", "devboxes", true},
		{http.MethodPost, "/v1/workspaces/team-a/traintasks", "traintasks", true},
		{http.MethodPut, "/v1/namespaces/team-a/inferenceservices/svc:rollout", "inferenceservices", true},
		{http.MethodPost, "/v1/namespaces/team-a/models/qwen:cache", "models", true},

		// Reads, permanent actions and read-only families are not writes to retire.
		{http.MethodGet, "/v1/namespaces/team-a/devboxes", "", false},
		{http.MethodHead, "/v1/namespaces/team-a/devboxes", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/devboxes/box-1:exec", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/volumes:file-session", "", false},

		// D5: Workspace and volume writes are permanent Domain API paths.
		{http.MethodPost, "/v1/workspaces", "", false},
		{http.MethodDelete, "/v1/workspaces/team-a", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/volumes", "", false},
		{http.MethodDelete, "/v1/namespaces/team-a/volumes/scratch", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/volumes/scratch:expand", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/instancetypes", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/storageclasses", "", false},
		{http.MethodPost, "/v1/namespaces/team-a/usage", "", false},
		{http.MethodPost, "/v1/k8s/apis/example.io/v1/things", "", false},
		{http.MethodPost, "/v1/version", "", false},
	}
	for _, tc := range cases {
		family, got := reg.Classify(tc.method, tc.path)
		if got != tc.want {
			t.Errorf("Classify(%s %s) deprecated = %v, want %v", tc.method, tc.path, got, tc.want)
			continue
		}
		if family.Name != tc.wantFamily {
			t.Errorf("Classify(%s %s) family = %q, want %q", tc.method, tc.path, family.Name, tc.wantFamily)
		}
	}
}

func TestMiddlewareAnnotatesAndCounts(t *testing.T) {
	reg, logs := testRegistry(t, time.Time{})
	rec := serve(t, reg, http.MethodPatch, "/v1/namespaces/team-a/devboxes/box-1")

	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want the wrapped handler's 204", rec.Code)
	}
	if got := rec.Header().Get("Deprecation"); got != "true" {
		t.Fatalf("Deprecation header = %q", got)
	}
	if got := rec.Header().Get("Sunset"); got != "" {
		t.Fatalf("Sunset header = %q, want none until a date is set", got)
	}
	if got := rec.Header().Get("Warning"); !strings.Contains(got, "DevBox (devbox.scclabs.dev/v1alpha1)") {
		t.Fatalf("Warning header = %q, want the replacement named", got)
	}
	if !strings.Contains(logs.String(), "event=deprecated_write") ||
		!strings.Contains(logs.String(), "family=devboxes") {
		t.Fatalf("missing structured audit log line:\n%s", logs.String())
	}

	snap := reg.Snapshot()["devboxes"]
	if snap.Writes[http.MethodPatch] != 1 || snap.FirstSeen.IsZero() || snap.LastSeen.IsZero() {
		t.Fatalf("stat = %+v", snap)
	}
}

func TestMiddlewareLeavesAllowedTrafficAlone(t *testing.T) {
	reg, logs := testRegistry(t, time.Time{})
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/v1/namespaces/team-a/devboxes"},
		{http.MethodPost, "/v1/namespaces/team-a/devboxes/box-1:exec"},
	} {
		rec := serve(t, reg, tc.method, tc.path)
		if got := rec.Header().Get("Deprecation"); got != "" {
			t.Fatalf("%s %s got Deprecation %q", tc.method, tc.path, got)
		}
	}
	if logs.Len() != 0 {
		t.Fatalf("audit log written for allowed traffic:\n%s", logs.String())
	}
	if total := reg.Snapshot()["devboxes"].Total(); total != 0 {
		t.Fatalf("devbox writes = %d, want 0", total)
	}
}

func TestSunsetHeaderWhenConfigured(t *testing.T) {
	sunset := time.Date(2027, 1, 15, 0, 0, 0, 0, time.UTC)
	reg, _ := testRegistry(t, sunset)
	rec := serve(t, reg, http.MethodDelete, "/v1/namespaces/team-a/devboxes/box-1")
	if got := rec.Header().Get("Sunset"); got != "Fri, 15 Jan 2027 00:00:00 GMT" {
		t.Fatalf("Sunset header = %q", got)
	}
}

func TestMetricsExposeEveryFamilyAtZero(t *testing.T) {
	reg, _ := testRegistry(t, time.Time{})
	serve(t, reg, http.MethodPost, "/v1/namespaces/team-a/devboxes")

	rec := httptest.NewRecorder()
	reg.ServeMetrics(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/metrics", http.NoBody))
	body := rec.Body.String()

	if !strings.Contains(body, `kubeport_deprecated_write_requests_total{family="devboxes",method="POST"} 1`) {
		t.Fatalf("devbox counter missing:\n%s", body)
	}
	if !strings.Contains(body, `kubeport_deprecated_write_requests_total{family="models",method="none"} 0`) {
		t.Fatalf("zero families must still be exported:\n%s", body)
	}
	if !strings.Contains(body, "kubeport_deprecated_write_last_seen_timestamp_seconds{family=\"devboxes\"}") ||
		!strings.Contains(body, "kubeport_deprecation_window_start_timestamp_seconds") {
		t.Fatalf("metrics missing gauges:\n%s", body)
	}
}

func TestReportSummarizesFamilies(t *testing.T) {
	reg, _ := testRegistry(t, time.Time{})
	serve(t, reg, http.MethodPost, "/v1/namespaces/team-a/devboxes")
	serve(t, reg, http.MethodDelete, "/v1/namespaces/team-a/devboxes/box-1")

	rec := httptest.NewRecorder()
	reg.ServeReport(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/deprecations", http.NoBody))

	var rep Report
	if err := json.NewDecoder(io.Reader(rec.Body)).Decode(&rep); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	var devboxes *FamilyReport
	for i := range rep.Families {
		if rep.Families[i].Family == "devboxes" {
			devboxes = &rep.Families[i]
		}
	}
	if devboxes == nil {
		t.Fatalf("devboxes missing from report: %+v", rep.Families)
	}
	if devboxes.Total != 2 || devboxes.Writes["POST"] != 1 || devboxes.Writes["DELETE"] != 1 {
		t.Fatalf("devboxes row = %+v", devboxes)
	}
	if devboxes.Collection != "/v1/namespaces/{namespace}/devboxes" {
		t.Fatalf("collection = %q", devboxes.Collection)
	}
	if !strings.HasPrefix(devboxes.Replacement, "DevBox") {
		t.Fatalf("replacement = %q", devboxes.Replacement)
	}
	for _, row := range rep.Families {
		if row.Family != "devboxes" && !row.ZeroThisRun {
			t.Fatalf("%s should be zero: %+v", row.Family, row)
		}
	}
}

func TestParseSunsetDate(t *testing.T) {
	got, err := ParseSunsetDate("2027-01-15")
	if err != nil {
		t.Fatalf("ParseSunsetDate: %v", err)
	}
	if !got.Equal(time.Date(2027, 1, 15, 23, 59, 59, 0, time.UTC)) {
		t.Fatalf("bare date = %s, want the end of the day in UTC", got)
	}
	exact, err := ParseSunsetDate("2027-01-15T08:30:00+08:00")
	if err != nil {
		t.Fatalf("ParseSunsetDate RFC3339: %v", err)
	}
	if !exact.Equal(time.Date(2027, 1, 15, 0, 30, 0, 0, time.UTC)) {
		t.Fatalf("RFC3339 = %s", exact)
	}
	if empty, err := ParseSunsetDate("  "); err != nil || !empty.IsZero() {
		t.Fatalf("empty = %s / %v", empty, err)
	}
	if _, err := ParseSunsetDate("not-a-date"); err == nil {
		t.Fatal("invalid date accepted")
	}
}
