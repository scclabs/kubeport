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

package k8sproxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/pkg/identity"
)

func doProxy(t *testing.T, h *Handler, method, path, contentType, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequestWithContext(context.Background(), method, path, strings.NewReader(body))
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	rec := httptest.NewRecorder()
	if strings.HasPrefix(path, "/v1/k8s/") {
		h.ServeHTTP(rec, req)
	} else {
		h.ServeAggregated(rec, req)
	}
	return rec
}

// A namespace-scoped caller may read but not write governance resources in its
// own namespace, and cannot reach cluster-scoped resources or other namespaces.
func TestScopedTenantCannotWriteGovernanceResources(t *testing.T) {
	acme := &identity.Principal{User: "acme", Namespaces: []string{"ext-acme"}}
	h, _ := newProxyHandler(t, acme, func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	for _, path := range []string{
		"/v1/namespaces/ext-acme/fileservers",
		"/v1/namespaces/ext-acme/tokenratelimitpolicies",
	} {
		if rec := doProxy(t, h, http.MethodPost, path, "application/json", `{"metadata":{"name":"x"}}`); rec.Code != http.StatusForbidden {
			t.Errorf("POST %s = %d, want 403", path, rec.Code)
		}
		if rec := doProxy(t, h, http.MethodGet, path, "", ""); rec.Code != http.StatusOK {
			t.Errorf("GET %s = %d, want 200", path, rec.Code)
		}
	}
	for _, path := range []string{"/v1/workspaces", "/v1/workspaces/ext-acme", "/v1/traintasks", "/v1/namespaces/ext-other/traintasks"} {
		if rec := doProxy(t, h, http.MethodGet, path, "", ""); rec.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, rec.Code)
		}
	}
	if rec := doProxy(t, h, http.MethodPost, "/v1/namespaces/ext-acme/traintasks", "application/json", `{"metadata":{"name":"job"}}`); rec.Code != http.StatusOK {
		t.Errorf("tenant workload create = %d, want 200", rec.Code)
	}
}

// Buffered JSON responses over MaxResponseBytes fail closed instead of being
// truncated mid-object.
func TestOversizedBufferedResponseFailsClosed(t *testing.T) {
	admin := &identity.Principal{User: "root", Namespaces: []string{"*"}}
	h, _ := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[` + strings.Repeat(`{"metadata":{"name":"x","namespace":"team-a"}},`, 50) + `{}]}`))
	})
	h.opts.MaxResponseBytes = 256
	rec := doProxy(t, h, http.MethodGet, "/v1/traintasks", "", "")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "limit") {
		t.Fatalf("oversized list = %d %s", rec.Code, rec.Body.String())
	}
}
