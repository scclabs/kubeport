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

// internalPlatform is the canonical "everything except external tenants" key.
var internalPlatform = &identity.Principal{User: "internal-platform", Namespaces: []string{"*"}, ExcludeNamespaces: []string{"ext-*"}}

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

func TestExcludedNamespacesAndClusterObjectsAreForbidden(t *testing.T) {
	calls := 0
	h, _ := newProxyHandler(t, internalPlatform, func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{}`))
	})
	cases := []struct {
		name, method, path, ct, body string
	}{
		{"namespaced read", http.MethodGet, "/v1/namespaces/ext-acme/traintasks", "", ""},
		{"namespaced write", http.MethodPost, "/v1/namespaces/ext-acme/devboxes", "application/json", `{"metadata":{"name":"b"}}`},
		{"raw namespaced", http.MethodGet, "/v1/k8s/api/v1/namespaces/ext-acme/persistentvolumeclaims", "", ""},
		{"workspace get", http.MethodGet, "/v1/workspaces/ext-acme", "", ""},
		{"workspace status", http.MethodGet, "/v1/workspaces/ext-acme/status", "", ""},
		{"workspace patch", http.MethodPatch, "/v1/workspaces/ext-acme", "application/merge-patch+json", `{"spec":{}}`},
		{"workspace delete", http.MethodDelete, "/v1/workspaces/ext-acme", "", ""},
		{"workspace create by name", http.MethodPost, "/v1/workspaces", "application/json", `{"metadata":{"name":"ext-acme"}}`},
		{"workspace create by spec.namespace", http.MethodPost, "/v1/workspaces", "application/json", `{"metadata":{"name":"sneaky"},"spec":{"namespace":"ext-acme"}}`},
		{"workspace retarget merge", http.MethodPatch, "/v1/workspaces/team-a", "application/merge-patch+json", `{"spec":{"namespace":"ext-acme"}}`},
		{"workspace retarget json-patch", http.MethodPatch, "/v1/workspaces/team-a", "application/json-patch+json", `[{"op":"replace","path":"/spec/namespace","value":"ext-acme"}]`},
		{"external pool", http.MethodPatch, "/v1/resourcepools/ext-acme-gpu", "application/merge-patch+json", `{"spec":{}}`},
	}
	for _, tc := range cases {
		rec := doProxy(t, h, tc.method, tc.path, tc.ct, tc.body)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s: status = %d, want 403 (%s)", tc.name, rec.Code, rec.Body.String())
		}
	}
	if calls != 0 {
		t.Fatalf("excluded requests reached upstream %d times", calls)
	}

	// Non-excluded internal namespaces and workspaces stay fully writable.
	for _, ok := range []struct{ method, path, ct, body string }{
		{http.MethodGet, "/v1/namespaces/team-a/traintasks", "", ""},
		{http.MethodPost, "/v1/workspaces", "application/json", `{"metadata":{"name":"team-b"},"spec":{"namespace":"team-b"}}`},
		{http.MethodPatch, "/v1/workspaces/team-a", "application/merge-patch+json", `{"spec":{"quota":{"maxStorageGiB":10}}}`},
		{http.MethodPost, "/v1/namespaces/team-a/fileservers", "application/json", `{"metadata":{"name":"default"}}`},
	} {
		if rec := doProxy(t, h, ok.method, ok.path, ok.ct, ok.body); rec.Code != http.StatusOK {
			t.Errorf("%s %s: status = %d, want 200 (%s)", ok.method, ok.path, rec.Code, rec.Body.String())
		}
	}
}

func TestExcludedObjectsAreFilteredFromListsAndWatches(t *testing.T) {
	var gotAccept string
	h, _ := newProxyHandler(t, internalPlatform, func(w http.ResponseWriter, r *http.Request) {
		gotAccept = r.Header.Get("Accept")
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Query().Get("watch") == "true":
			_, _ = w.Write([]byte(
				`{"type":"ADDED","object":{"metadata":{"name":"t1","namespace":"team-a"}}}` + "\n" +
					`{"type":"ADDED","object":{"metadata":{"name":"t2","namespace":"ext-acme"}}}` + "\n" +
					`{"type":"BOOKMARK","object":{"metadata":{"resourceVersion":"9"}}}` + "\n"))
		case strings.Contains(r.URL.Path, "workspaces"):
			_, _ = w.Write([]byte(`{"kind":"WorkspaceList","items":[` +
				`{"metadata":{"name":"team-a"},"spec":{"namespace":"team-a"}},` +
				`{"metadata":{"name":"ext-acme"}},` +
				`{"metadata":{"name":"renamed"},"status":{"namespace":"ext-beta"}}]}`))
		default:
			_, _ = w.Write([]byte(`{"kind":"TrainTaskList","items":[` +
				`{"metadata":{"name":"t1","namespace":"team-a"}},` +
				`{"metadata":{"name":"t2","namespace":"ext-acme"}}]}`))
		}
	})

	rec := doProxy(t, h, http.MethodGet, "/v1/workspaces", "", "")
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "ext-") || !strings.Contains(rec.Body.String(), "team-a") {
		t.Fatalf("workspace list = %d %s", rec.Code, rec.Body.String())
	}
	if gotAccept != "application/json" {
		t.Fatalf("filtered list must force JSON upstream, got Accept %q", gotAccept)
	}

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/traintasks?includeManagedFields=true", http.NoBody)
	req.Header.Set("Accept", "application/json;as=Table;g=meta.k8s.io;v=v1")
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), "ext-acme") || !strings.Contains(rec.Body.String(), "team-a") {
		t.Fatalf("cross-namespace list (raw opt-out) = %d %s", rec.Code, rec.Body.String())
	}

	rec = doProxy(t, h, http.MethodGet, "/v1/traintasks?watch=true", "", "")
	body := rec.Body.String()
	if strings.Contains(body, "ext-acme") || !strings.Contains(body, `"t1"`) || !strings.Contains(body, "BOOKMARK") {
		t.Fatalf("cross-namespace watch leaked or dropped events: %s", body)
	}
}

func TestUnrestrictedAdminSeesEverything(t *testing.T) {
	admin := &identity.Principal{User: "root", Namespaces: []string{"*"}}
	h, _ := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"ext-acme"}}]}`))
	})
	if rec := doProxy(t, h, http.MethodGet, "/v1/workspaces", "", ""); !strings.Contains(rec.Body.String(), "ext-acme") {
		t.Fatalf("super admin must see external workspaces: %s", rec.Body.String())
	}
	if rec := doProxy(t, h, http.MethodPatch, "/v1/workspaces/ext-acme", "application/merge-patch+json", `{"spec":{}}`); rec.Code != http.StatusOK {
		t.Fatalf("super admin patch ext workspace = %d", rec.Code)
	}
}

func TestExternalTenantCannotWriteGovernanceResources(t *testing.T) {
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

func TestOversizedBufferedResponseFailsClosed(t *testing.T) {
	h, _ := newProxyHandler(t, internalPlatform, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"items":[` + strings.Repeat(`{"metadata":{"name":"x","namespace":"team-a"}},`, 50) + `{}]}`))
	})
	h.opts.MaxResponseBytes = 256
	rec := doProxy(t, h, http.MethodGet, "/v1/traintasks", "", "")
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "limit") {
		t.Fatalf("oversized list = %d %s", rec.Code, rec.Body.String())
	}
}
