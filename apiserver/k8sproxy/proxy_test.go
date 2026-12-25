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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

type capturedRequest struct {
	method      string
	path        string
	query       string
	contentType string
	body        []byte
}

func newProxyHandler(t *testing.T, p *identity.Principal, upstream http.HandlerFunc) (*Handler, *capturedRequest) {
	t.Helper()
	captured := &capturedRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.method = r.Method
		captured.path = r.URL.Path
		captured.query = r.URL.RawQuery
		captured.contentType = r.Header.Get("Content-Type")
		captured.body, _ = io.ReadAll(r.Body)
		upstream(w, r)
	}))
	t.Cleanup(srv.Close)
	h, err := New(&Options{
		BaseConfig:     &rest.Config{Host: srv.URL},
		Authenticate:   func(*http.Request) (*identity.Principal, error) { return p, nil },
		ClusterName:    "local",
		DefaultTimeout: 5 * time.Second,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	return h, captured
}

func TestProxyStampsAuditAnnotationAndPassesThrough(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	h, captured := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Upstream", "yes")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"kind":"DevBox"}`))
	})

	body := `{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box1"},"spec":{"image":"img"}}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes?fieldManager=kpssa", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/apply-patch+yaml")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("X-Upstream") != "yes" {
		t.Fatalf("upstream header was not copied: %v", rec.Header())
	}
	if captured.method != http.MethodPost || captured.path != "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes" {
		t.Fatalf("upstream saw %s %s", captured.method, captured.path)
	}
	if captured.query != "fieldManager=kpssa" {
		t.Fatalf("query = %q, want fieldManager preserved", captured.query)
	}
	if captured.contentType != "application/apply-patch+yaml" {
		t.Fatalf("content-type = %q", captured.contentType)
	}
	var obj map[string]any
	if err := json.Unmarshal(captured.body, &obj); err != nil {
		t.Fatalf("upstream body is not JSON: %v (%s)", err, captured.body)
	}
	meta, _ := obj["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	if ann[wellknown.AnnotationCreatedBy] != "platform@ops" {
		t.Fatalf("created-by annotation = %v, want caller", ann)
	}
	if meta["name"] != "box1" {
		t.Fatalf("metadata.name = %v", meta["name"])
	}
}

func TestProxyPreservesExistingCreatorOnUpdate(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	h, captured := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	body := `{"metadata":{"name":"box1","annotations":{"` + wellknown.AnnotationCreatedBy + `":"alice"}},"spec":{}}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/merge-patch+json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	var obj map[string]any
	_ = json.Unmarshal(captured.body, &obj)
	meta, _ := obj["metadata"].(map[string]any)
	ann, _ := meta["annotations"].(map[string]any)
	if ann[wellknown.AnnotationCreatedBy] != "alice" {
		t.Fatalf("created-by = %v, want original alice", ann[wellknown.AnnotationCreatedBy])
	}

	// Partial PATCH without created-by must NOT inject caller and overwrite the
	// existing resource's creator annotation.
	partial := `{"spec":{"desiredState":"Stopped"}}`
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1", strings.NewReader(partial))
	req.Header.Set("Content-Type", "application/merge-patch+json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("partial patch status = %d, body = %s", rec.Code, rec.Body.String())
	}
	obj = nil
	_ = json.Unmarshal(captured.body, &obj)
	if m, _ := obj["metadata"].(map[string]any); m != nil {
		if a, _ := m["annotations"].(map[string]any); a != nil && a[wellknown.AnnotationCreatedBy] != nil {
			t.Fatalf("partial PATCH must not stamp created-by, got %v", a)
		}
	}
}

func TestProxyRejectsUnlistedResourcesWithoutUpstreamCall(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	called := false
	h, _ := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	for _, path := range []string{
		"/v1/k8s/api/v1/namespaces/team-a/secrets/creds",
		"/v1/k8s/api/v1/namespaces/team-a/pods/p",
		"/v1/k8s/api/v1/nodes/n1",
		"/v1/k8s/apis/rbac.authorization.k8s.io/v1/clusterroles/admin",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1/exec",
	} {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("GET %s = %d, want 403", path, rec.Code)
		}
	}
	if called {
		t.Fatal("upstream was called for a rejected path")
	}
}

func TestProxyEnforcesNamespaceIsolationAndReadOnly(t *testing.T) {
	scoped := &identity.Principal{User: "team-a", Namespaces: []string{"team-a"}}
	h, captured := newProxyHandler(t, scoped, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-b/devboxes", http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-namespace read = %d, want 403", rec.Code)
	}
	if captured.path != "" {
		t.Fatal("upstream was called for a cross-namespace read")
	}

	body := `{"metadata":{"namespace":"team-a","name":"u1"},"spec":{}}`
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/k8s/apis/metering.scclabs.dev/v1alpha1/namespaces/team-a/resourceusages", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("ResourceUsage write = %d, want 403 (metering is read-only)", rec.Code)
	}
}

func TestProxyRejectsBodyPathMismatch(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	h, _ := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	body := `{"metadata":{"namespace":"team-b","name":"box1"},"spec":{}}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("namespace mismatch = %d, want 400", rec.Code)
	}
}

func TestProxyServeAggregatedAndJSONPatch(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	h, captured := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"kind":"DevBox"}`))
	})

	// Concise aggregated POST resolves GVR and stamps created-by.
	createBody := `{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box1"},"spec":{"image":"img","instanceTypeRef":"a100"}}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/namespaces/team-a/devboxes", strings.NewReader(createBody))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("aggregated POST status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if captured.path != "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes" {
		t.Fatalf("upstream path = %q", captured.path)
	}

	// RFC 6902 JSON Patch passes through unmodified as a JSON array.
	patchBody := `[{"op":"replace","path":"/spec/desiredState","value":"Stopped"}]`
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/v1/namespaces/team-a/devboxes/box1", strings.NewReader(patchBody))
	req.Header.Set("Content-Type", "application/json-patch+json")
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("json-patch status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if captured.path != "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1" {
		t.Fatalf("upstream patch path = %q", captured.path)
	}
	if string(captured.body) != patchBody {
		t.Fatalf("json-patch body = %s, want %s", captured.body, patchBody)
	}

	// Cross-namespace admin list via concise /v1/devboxes.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/devboxes?labelSelector=app%3Ddemo", http.NoBody)
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin cross-namespace GET = %d, body = %s", rec.Code, rec.Body.String())
	}
	if captured.path != "/apis/devbox.scclabs.dev/v1alpha1/devboxes" || captured.query != "labelSelector=app%3Ddemo" {
		t.Fatalf("upstream saw %s?%s", captured.path, captured.query)
	}

	// JSON Patch on POST is rejected with 415.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/namespaces/team-a/devboxes", strings.NewReader(patchBody))
	req.Header.Set("Content-Type", "application/json-patch+json")
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("json-patch on POST = %d, want 415", rec.Code)
	}
}

func TestProxyAutoFillsGVKAndNormalizesUpstreamStatus(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	var upstreamStatus int
	var upstreamBody string
	h, captured := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(upstreamStatus)
		_, _ = w.Write([]byte(upstreamBody))
	})

	// 1. Omitted apiVersion/kind on concise aggregated POST is auto-filled.
	upstreamStatus = http.StatusCreated
	upstreamBody = `{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box2"}}`
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/namespaces/team-a/devboxes", strings.NewReader(`{"metadata":{"name":"box2"},"spec":{"image":"img"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("auto-fill POST status = %d (%s)", rec.Code, rec.Body.String())
	}
	var forwarded map[string]any
	_ = json.Unmarshal(captured.body, &forwarded)
	if forwarded["apiVersion"] != "devbox.scclabs.dev/v1alpha1" || forwarded["kind"] != "DevBox" {
		t.Fatalf("forwarded GVK = (%v, %v), want (devbox.scclabs.dev/v1alpha1, DevBox)", forwarded["apiVersion"], forwarded["kind"])
	}

	// 2. Mismatched kind is rejected with 400 before calling upstream.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/namespaces/team-a/devboxes", strings.NewReader(`{"kind":"TrainTask","metadata":{"name":"box2"},"spec":{}}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("mismatched kind status = %d, want 400", rec.Code)
	}

	// 3. Upstream K8s Status errors are normalized into kubeport's structured error envelope.
	for _, tc := range []struct {
		status   int
		reason   string
		wantCode string
	}{
		{http.StatusConflict, "AlreadyExists", "ALREADY_EXISTS"},
		{http.StatusUnprocessableEntity, "Invalid", "INVALID"},
		{http.StatusNotFound, "NotFound", "NOT_FOUND"},
	} {
		upstreamStatus = tc.status
		upstreamBody = `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"` + tc.reason + `","message":"upstream detail"}`
		req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/namespaces/team-a/devboxes/box2", http.NoBody)
		rec = httptest.NewRecorder()
		h.ServeAggregated(rec, req)
		if rec.Code != tc.status {
			t.Fatalf("reason %s: status = %d, want %d", tc.reason, rec.Code, tc.status)
		}
		var errEnv map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &errEnv); err != nil {
			t.Fatalf("reason %s: decode error envelope: %v", tc.reason, err)
		}
		if errEnv["code"] != tc.wantCode || errEnv["message"] != "upstream detail" {
			t.Fatalf("reason %s: envelope = %+v, want code=%s", tc.reason, errEnv, tc.wantCode)
		}
	}
}

func TestProxyStripsManagementFieldsByDefaultWithOptOut(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	payload := `{"apiVersion":"devbox.scclabs.dev/v1alpha1","kind":"DevBox","metadata":{"name":"box1","namespace":"team-a","resourceVersion":"7","managedFields":[{"manager":"kubectl"}],"finalizers":["devbox/finalizer"],"ownerReferences":[{"kind":"Workspace","name":"team-a"}],"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{}","kubeport.scclabs.dev/created-by":"alice"}},"spec":{"image":"img"}}`
	h, captured := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(payload))
	})

	// Default: Kubernetes management machinery fields are stripped.
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/namespaces/team-a/devboxes/box1", http.NoBody)
	rec := httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET status = %d", rec.Code)
	}
	body := rec.Body.String()
	for _, hidden := range []string{"managedFields", "finalizers", "ownerReferences", "last-applied-configuration"} {
		if strings.Contains(body, hidden) {
			t.Errorf("default response leaked %q: %s", hidden, body)
		}
	}
	if !strings.Contains(body, `"kubeport.scclabs.dev/created-by":"alice"`) || !strings.Contains(body, `"resourceVersion":"7"`) {
		t.Fatalf("default response dropped expected metadata: %s", body)
	}

	// Opt-out (?includeManagedFields=true): returns raw upstream fields verbatim and does not forward the flag upstream.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/namespaces/team-a/devboxes/box1?includeManagedFields=true", http.NoBody)
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("opt-out GET status = %d", rec.Code)
	}
	if strings.Contains(captured.query, "includeManagedFields") {
		t.Fatalf("includeManagedFields leaked to upstream query: %q", captured.query)
	}
	if !strings.Contains(rec.Body.String(), `"managedFields"`) || !strings.Contains(rec.Body.String(), `"finalizers"`) {
		t.Fatalf("opt-out response should retain managedFields/finalizers: %s", rec.Body.String())
	}
}

func TestProxyRejectsEncodedPathAndQuerySmuggling(t *testing.T) {
	admin := &identity.Principal{User: "platform@ops", Namespaces: []string{"*"}}
	called := false
	h, _ := newProxyHandler(t, admin, func(w http.ResponseWriter, _ *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
	})

	smuggledRaw := []string{
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%2fexec",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%2F..%2F..%2Fsecrets",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%5csecrets",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%5Csecrets",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%3fwatch=true",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%3Fwatch=true",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%23frag",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/box1%00",
		"/v1/k8s/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes/%2e%2e",
	}
	for _, target := range smuggledRaw {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("ServeHTTP(%q) = %d, want 400 (%s)", target, rec.Code, rec.Body.String())
		}
	}

	smuggledAgg := []string{
		"/v1/namespaces/team-a/devboxes/box1%2fexec",
		"/v1/namespaces/team-a/devboxes/box1%2Fstatus",
		"/v1/namespaces/team-a/devboxes/box1%5cfoo",
		"/v1/namespaces/team-a/devboxes/box1%3fwatch=1",
		"/v1/namespaces/team-a/devboxes/box1%23frag",
		"/v1/namespaces/team-a/devboxes/box1%00",
		"/v1/namespaces/team-a/devboxes/%2e%2e",
	}
	for _, target := range smuggledAgg {
		req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, target, http.NoBody)
		rec := httptest.NewRecorder()
		h.ServeAggregated(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("ServeAggregated(%q) = %d, want 400 (%s)", target, rec.Code, rec.Body.String())
		}
	}
	if called {
		t.Fatal("upstream must never be called for smuggled path")
	}
}

func TestProxyCreatedByWriteOnceImmutability(t *testing.T) {
	tenant := &identity.Principal{User: "bob", Namespaces: []string{"team-a"}}
	captured := &capturedRequest{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		captured.method = r.Method
		captured.path = r.URL.Path
		captured.body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"kind":"DevBox"}`))
	}))
	t.Cleanup(srv.Close)

	existingCreator := "alice"
	existingFound := true
	h, err := New(&Options{
		BaseConfig:   &rest.Config{Host: srv.URL},
		Authenticate: func(*http.Request) (*identity.Principal, error) { return tenant, nil },
		LookupExisting: func(_ context.Context, _ *PathInfo) (ExistingObjectInfo, bool) {
			return ExistingObjectInfo{Exists: existingFound, CreatedBy: existingCreator}, true
		},
		ClusterName: "local",
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// 1a. PUT omitting created-by restores original creator "alice".
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v1/namespaces/team-a/devboxes/box1",
		strings.NewReader(`{"metadata":{"name":"box1"},"spec":{"image":"img"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT status = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(string(captured.body), `"`+wellknown.AnnotationCreatedBy+`":"alice"`) {
		t.Fatalf("PUT did not preserve original creator alice: %s", captured.body)
	}

	// 1b. PUT attempting to spoof created-by="mallory" is rejected with 400.
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPut, "/v1/namespaces/team-a/devboxes/box1",
		strings.NewReader(`{"metadata":{"name":"box1","annotations":{"`+wellknown.AnnotationCreatedBy+`":"mallory"}},"spec":{"image":"img"}}`))
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT spoofing created-by = %d, want 400", rec.Code)
	}

	// 2. Merge-patch attempting to delete (null) or overwrite created-by is rejected with 400.
	for _, badPatch := range []string{
		`{"metadata":{"annotations":{"` + wellknown.AnnotationCreatedBy + `":null}}}`,
		`{"metadata":{"annotations":{"` + wellknown.AnnotationCreatedBy + `":"mallory"}}}`,
		`{"metadata":{"annotations":null}}`,
	} {
		req = httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/v1/namespaces/team-a/devboxes/box1", strings.NewReader(badPatch))
		req.Header.Set("Content-Type", "application/merge-patch+json")
		rec = httptest.NewRecorder()
		h.ServeAggregated(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("merge-patch %s = %d, want 400", badPatch, rec.Code)
		}
	}

	// 3. JSON-Patch attempting to mutate created-by via RFC 6901 ~1 escaping is rejected with 400.
	for _, badJP := range []string{
		`[{"op":"replace","path":"/metadata/annotations/kubeport.scclabs.dev~1created-by","value":"mallory"}]`,
		`[{"op":"remove","path":"/metadata/annotations/kubeport.scclabs.dev~1created-by"}]`,
		`[{"op":"remove","path":"/metadata/annotations"}]`,
		`[{"op":"move","from":"/metadata/annotations/other","path":"/metadata/annotations/kubeport.scclabs.dev~1created-by"}]`,
	} {
		req = httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/v1/namespaces/team-a/devboxes/box1", strings.NewReader(badJP))
		req.Header.Set("Content-Type", "application/json-patch+json")
		rec = httptest.NewRecorder()
		h.ServeAggregated(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("json-patch %s = %d, want 400", badJP, rec.Code)
		}
	}

	// 4. Server-Side Apply create (when object does not yet exist) stamps caller principal.
	existingFound = false
	existingCreator = ""
	ssaCreate := "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: newbox\nspec:\n  image: ubuntu\n"
	req = httptest.NewRequestWithContext(context.Background(), http.MethodPatch, "/v1/namespaces/team-a/devboxes/newbox?fieldManager=kubectl", strings.NewReader(ssaCreate))
	req.Header.Set("Content-Type", "application/apply-patch+yaml")
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("SSA create status = %d (%s)", rec.Code, rec.Body.String())
	}
	if !strings.Contains(string(captured.body), `"`+wellknown.AnnotationCreatedBy+`":"bob"`) {
		t.Fatalf("SSA create did not stamp created-by=bob: %s", captured.body)
	}
}

func TestProxyQueryValidationAndResponseBounds(t *testing.T) {
	tenant := &identity.Principal{User: "bob", Namespaces: []string{"team-a"}}
	var respPayload string
	var respContentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if respContentType != "" {
			w.Header().Set("Content-Type", respContentType)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, respPayload)
	}))
	t.Cleanup(srv.Close)

	h, err := New(&Options{
		BaseConfig:       &rest.Config{Host: srv.URL},
		Authenticate:     func(*http.Request) (*identity.Principal, error) { return tenant, nil },
		MaxResponseBytes: 512,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// ?watch=True on POST must be rejected (watch is GET-only).
	req := httptest.NewRequestWithContext(context.Background(), http.MethodPost, "/v1/namespaces/team-a/devboxes?watch=True",
		strings.NewReader(`{"metadata":{"name":"b1"},"spec":{}}`))
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST with ?watch=True = %d, want 400", rec.Code)
	}

	// ?propagationPolicy=Orphan must be rejected for non-admin tenants (S-13).
	req = httptest.NewRequestWithContext(context.Background(), http.MethodDelete, "/v1/namespaces/team-a/devboxes/b1?propagationPolicy=Orphan", http.NoBody)
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("tenant DELETE with propagationPolicy=Orphan = %d, want 403", rec.Code)
	}

	// Non-JSON response exceeding MaxResponseBytes is rejected cleanly (S-20).
	respContentType = "text/plain"
	respPayload = strings.Repeat("x", 1024)
	req = httptest.NewRequestWithContext(context.Background(), http.MethodGet, "/v1/namespaces/team-a/devboxes/b1", http.NoBody)
	rec = httptest.NewRecorder()
	h.ServeAggregated(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("oversized non-JSON response = %d, want 502", rec.Code)
	}
}
