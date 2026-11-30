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

package server

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/apiserver/deprecation"
)

// The router must annotate deprecated writes and expose what it counted.
func TestDeprecatedWritePolicyIsMounted(t *testing.T) {
	routes := baseTestRoutes()
	routes.Deprecation = deprecation.New(deprecation.Options{
		Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	h := New(routes, slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch,
		"/v1/namespaces/team-a/devboxes/box-1", http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Deprecation"); got != "true" {
		t.Fatalf("Deprecation header = %q, want the policy applied", got)
	}

	// A read on the same collection stays unannotated.
	code, hdr, _ := doGet(t, h, "/v1/namespaces/team-a/devboxes")
	if code != http.StatusOK || hdr.Get("Deprecation") != "" {
		t.Fatalf("GET devboxes = %d deprecation=%q", code, hdr.Get("Deprecation"))
	}

	code, _, body := doGet(t, h, "/metrics")
	if code != http.StatusOK {
		t.Fatalf("GET /metrics = %d", code)
	}
	if !strings.Contains(body, `kubeport_deprecated_write_requests_total{family="devboxes",method="PATCH"} 1`) {
		t.Fatalf("/metrics missing the counted write:\n%s", body)
	}

	code, _, body = doGet(t, h, "/v1/deprecations")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/deprecations = %d", code)
	}
	if !strings.Contains(body, `"family": "devboxes"`) || !strings.Contains(body, `"total": 1`) {
		t.Fatalf("/v1/deprecations body = %s", body)
	}
}

// Without a registry the gateway keeps its original surface.
func TestNoRegistryMeansNoDeprecationSurface(t *testing.T) {
	h := New(baseTestRoutes(), slog.New(slog.NewTextHandler(io.Discard, nil))).Handler()

	req := httptest.NewRequestWithContext(t.Context(), http.MethodPatch,
		"/v1/namespaces/team-a/devboxes/box-1", http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if got := rec.Header().Get("Deprecation"); got != "" {
		t.Fatalf("Deprecation header = %q, want none when the policy is off", got)
	}

	_, _, body := doGet(t, h, "/metrics")
	if strings.Contains(body, "kubeport_deprecated_write") {
		t.Fatalf("/metrics must not expose the policy when it is off:\n%s", body)
	}
	if code, _, _ := doGet(t, h, "/v1/deprecations"); code != http.StatusNotFound {
		t.Fatalf("GET /v1/deprecations = %d, want the structured 404 when the policy is off", code)
	}
}
