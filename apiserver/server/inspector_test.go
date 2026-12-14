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
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/scclabs/kubeport/apiserver/api"
)

func doGet(t *testing.T, handler http.Handler, path string) (code int, hdr http.Header, body string) {
	t.Helper()
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, path, http.NoBody)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec.Code, rec.Header(), rec.Body.String()
}

func baseTestRoutes() Routes {
	okHandler := func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}
	return Routes{
		Health:            okHandler,
		Ready:             okHandler,
		JWKS:              okHandler,
		STSToken:          okHandler,
		Version:           okHandler,
		Capabilities:      okHandler,
		OpenAPI:           http.HandlerFunc(okHandler),
		Whoami:            okHandler,
		AuthConfig:        okHandler,
		AuthVerify:        okHandler,
		Overview:          okHandler,
		NamespaceOverview: okHandler,
		InstanceTypes:     okHandler,
		StorageClasses:    okHandler,
		Volumes:           okHandler,
		PublicImages:      okHandler,
		ImageQuota:        okHandler,
		ImageRepositories: okHandler,
		ImageRobots:       okHandler,
		DevBoxes:          okHandler,
		ImageBuilds:       okHandler,
		TrainTasks:        okHandler,
		TrainTaskGroups:   okHandler,
		Benchmarks:        okHandler,
		InferenceServices: okHandler,
		Usage:             okHandler,
		K8sProxy:          okHandler,
		Aggregated:        okHandler,
	}
}

func TestInspectorEmbeddedMode(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(baseTestRoutes(), discard).Handler()

	for _, p := range []string{"/", "/docs", "/docs/"} {
		code, _, body := doGet(t, h, p)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, code)
		}
		if !strings.Contains(body, `data-dev-reload="0"`) {
			t.Fatalf("GET %s missing data-dev-reload=\"0\"", p)
		}
		if !strings.Contains(body, "Single-Cluster API") || !strings.Contains(body, "OpenAPI Explorer") {
			t.Fatalf("GET %s missing expected inspector titles", p)
		}
		if !strings.Contains(body, `id="ws-picker"`) || !strings.Contains(body, `id="ws-menu"`) {
			t.Fatalf("GET %s missing custom namespace picker markup", p)
		}
		if !strings.Contains(body, `id="cmd-palette"`) || !strings.Contains(body, `id="toast-host"`) {
			t.Fatalf("GET %s missing command palette or toast container", p)
		}
		if strings.Contains(body, `<datalist id="ws-datalist">`) {
			t.Fatalf("GET %s must not use native ws-datalist", p)
		}
		if strings.Contains(body, `<script src="https://`) || strings.Contains(body, `<link rel="stylesheet" href="https://`) {
			t.Fatalf("GET %s must remain self-contained without external CDNs", p)
		}
		if strings.Contains(body, "renderMeterWorkspaceChips") || strings.Contains(body, "data-toggle-sys-ns") {
			t.Fatalf("GET %s still references removed renderMeterWorkspaceChips or system-namespace toggle", p)
		}
		// The generic apply surface is gone; a leftover call makes loadOpenAPI
		// throw before renderEndpoints and leaves the endpoint tree blank until
		// the user clicks Expand/Collapse.
		for _, gone := range []string{
			"populateApplyTemplates", "openExampleInApply", "pickApplyTemplate",
			"genApplyIdem", "handleYamlTab", "applyManifest",
		} {
			if strings.Contains(body, gone) {
				t.Fatalf("GET %s still references removed apply helper %s", p, gone)
			}
		}
		// The endpoint tree is a single-level menu: tag groups only, no nested
		// platform/domain grouping headers.
		if strings.Contains(body, "data-toggle-group") || strings.Contains(body, "grp-head") {
			t.Fatalf("GET %s still renders a second tree level (group headers)", p)
		}
		// The endpoint tree must show the same paths as the detail pane, not an
		// abbreviated /v1/ns/... form.
		if strings.Contains(body, "/v1/ns/{ns}/") || strings.Contains(body, "/v1/ws/{ws}/") {
			t.Fatalf("GET %s abbreviates endpoint paths instead of showing /v1/namespaces/...", p)
		}
		// Namespace parameters must stay bound to the top-bar picker instead of
		// being a second, independent value.
		if !strings.Contains(body, "onNamespaceParamInput") || !strings.Contains(body, "syncNamespaceParamInputs") {
			t.Fatalf("GET %s missing top-bar namespace binding for OpenAPI parameters", p)
		}
		// The console resolves namespaces from the aggregated /v1/workspaces
		// CRD endpoint instead of any retired /v1/namespaces route.
		if !strings.Contains(body, "api('/v1/workspaces')") || strings.Contains(body, "/v1/namespaces?") {
			t.Fatalf("GET %s must resolve workspaces via /v1/workspaces", p)
		}
		// The resource browser is driven by OpenAPI tag extensions rather than a
		// hardcoded kind list.
		if !strings.Contains(body, "x-collectionPath") || !strings.Contains(body, "Domain Resource Browser") {
			t.Fatalf("GET %s missing OpenAPI-driven domain resource browser", p)
		}
		// Capability badges and draft restoration replaced the static inventory.
		if !strings.Contains(body, "renderCapabilities") || !strings.Contains(body, "apiDrafts") {
			t.Fatalf("GET %s missing capability badges or request draft persistence", p)
		}
		// Plan A category pills, installed-only toggle, OS theme/language auto-switching,
		// and Form/JSON dual-mode request body editor with Content-Type selection.
		for _, want := range []string{
			`id="cat-chips"`,
			`id="installed-only-toggle"`,
			"prefers-color-scheme",
			"languagechange",
			"detectSystemTheme",
			"detectSystemLang",
			"renderTryBodyForm",
			"renderNestedObjectNode",
			"renderArrayNode",
			"renderMapNode",
			"syncFormToBody",
			"loadCurrentResourceIntoBody",
			"onContentTypeChange",
		} {
			if !strings.Contains(body, want) {
				t.Fatalf("GET %s missing %s", p, want)
			}
		}
	}

	if code, _, _ := doGet(t, h, "/__dev/inspector-meta"); code != http.StatusNotFound {
		t.Fatalf("GET /__dev/inspector-meta in embedded mode = %d, want 404", code)
	}
}

func TestInspectorLiveDiskHotReload(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "inspector.html")
	initial := `<!doctype html><html lang="en" data-dev-reload="0"><body>Single-Cluster API OpenAPI Explorer v1</body></html>`
	if err := os.WriteFile(file, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}
	t1 := time.Now().Add(-10 * time.Second).Truncate(time.Second)
	if err := os.Chtimes(file, t1, t1); err != nil {
		t.Fatal(err)
	}

	rt := baseTestRoutes()
	rt.InspectorFile = file
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(rt, discard).Handler()

	code, hdr, body := doGet(t, h, "/docs")
	if code != http.StatusOK {
		t.Fatalf("GET /docs = %d, want 200", code)
	}
	if got := hdr.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if !strings.Contains(body, `data-dev-reload="1"`) {
		t.Fatalf("GET /docs missing data-dev-reload=\"1\": %s", body)
	}
	if !strings.Contains(body, "v1") {
		t.Fatalf("GET /docs missing initial content")
	}

	code, hdr, metaBody := doGet(t, h, "/__dev/inspector-meta")
	if code != http.StatusOK {
		t.Fatalf("GET /__dev/inspector-meta = %d, want 200", code)
	}
	if got := hdr.Get("Cache-Control"); got != "no-store" {
		t.Fatalf("meta Cache-Control = %q, want no-store", got)
	}
	var meta1 struct {
		BootID string `json:"bootId"`
		MTime  int64  `json:"mtime"`
		File   string `json:"file"`
	}
	if err := json.Unmarshal([]byte(metaBody), &meta1); err != nil {
		t.Fatalf("decode meta: %v (%s)", err, metaBody)
	}
	if meta1.BootID == "" || meta1.MTime <= 0 || meta1.File != "inspector.html" {
		t.Fatalf("unexpected meta1: %+v", meta1)
	}

	// Modify file on disk and advance mtime without recreating Server.
	updated := `<!doctype html><html lang="en" data-dev-reload="0"><body>Single-Cluster API OpenAPI Explorer v2-edited</body></html>`
	if err := os.WriteFile(file, []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	t2 := t1.Add(5 * time.Second)
	if err := os.Chtimes(file, t2, t2); err != nil {
		t.Fatal(err)
	}

	for _, p := range []string{"/docs", "/"} {
		code, _, body = doGet(t, h, p)
		if code != http.StatusOK || !strings.Contains(body, "v2-edited") {
			t.Fatalf("GET %s after edit = %d %q, want updated content", p, code, body)
		}
	}

	_, _, metaBody2 := doGet(t, h, "/__dev/inspector-meta")
	var meta2 struct {
		BootID string `json:"bootId"`
		MTime  int64  `json:"mtime"`
	}
	if err := json.Unmarshal([]byte(metaBody2), &meta2); err != nil {
		t.Fatalf("decode meta2: %v", err)
	}
	if meta2.MTime == meta1.MTime {
		t.Fatalf("mtime did not advance: %d -> %d", meta1.MTime, meta2.MTime)
	}
	if meta2.BootID != meta1.BootID {
		t.Fatalf("bootId changed without restart: %s -> %s", meta1.BootID, meta2.BootID)
	}
}

func TestInspectorDevMetaIsNotAccessLogged(t *testing.T) {
	file := filepath.Join(t.TempDir(), "inspector.html")
	page := `<!doctype html><html lang="en" data-dev-reload="1"><body>Single-Cluster API OpenAPI Explorer</body></html>`
	if err := os.WriteFile(file, []byte(page), 0o600); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	rt := baseTestRoutes()
	rt.InspectorFile = file
	h := New(rt, log).Handler()

	if code, _, _ := doGet(t, h, "/__dev/inspector-meta"); code != http.StatusOK {
		t.Fatalf("GET /__dev/inspector-meta = %d, want 200", code)
	}
	if strings.Contains(buf.String(), "__dev") {
		t.Fatalf("dev poller requests must not be access-logged, got: %s", buf.String())
	}

	buf.Reset()
	if code, _, _ := doGet(t, h, "/v1/version"); code != http.StatusOK {
		t.Fatalf("GET /v1/version = %d, want 200", code)
	}
	if !strings.Contains(buf.String(), "/v1/version") {
		t.Fatalf("regular requests must still be access-logged, got: %s", buf.String())
	}
}

func TestInspectorMissingFileAndDisableConsole(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))

	rtMissing := baseTestRoutes()
	rtMissing.InspectorFile = filepath.Join(t.TempDir(), "does-not-exist.html")
	hMissing := New(rtMissing, discard).Handler()
	if code, _, body := doGet(t, hMissing, "/docs"); code != http.StatusInternalServerError || !strings.Contains(body, "--inspector-file") {
		t.Fatalf("missing inspector file: code=%d body=%q, want 500 with hint", code, body)
	}

	rtOff := baseTestRoutes()
	rtOff.InspectorFile = filepath.Join(t.TempDir(), "inspector.html")
	rtOff.DisableConsole = true
	hOff := New(rtOff, discard).Handler()
	for _, p := range []string{"/", "/docs", "/__dev/inspector-meta"} {
		if code, _, _ := doGet(t, hOff, p); code != http.StatusNotFound {
			t.Fatalf("DisableConsole GET %s = %d, want 404", p, code)
		}
	}

	// Legacy /api/v1 routes must return structured JSON 404 across methods,
	// even when DisableConsole is true.
	for _, tc := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/version"},
		{http.MethodPost, "/api/v1/apply"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody)
		rec := httptest.NewRecorder()
		hOff.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s = %d, want 404", tc.method, tc.path, rec.Code)
		}
		var errBody map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil {
			t.Fatalf("%s %s decode error JSON: %v (%s)", tc.method, tc.path, err, rec.Body.String())
		}
		if errBody["code"] != "NOT_FOUND" {
			t.Fatalf("%s %s code = %v, want NOT_FOUND", tc.method, tc.path, errBody["code"])
		}
	}
}

func TestInspectorConsoleCSP(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(baseTestRoutes(), discard).Handler()

	for _, p := range []string{"/", "/docs", "/docs/"} {
		_, hdr, _ := doGet(t, h, p)
		if got := hdr.Get("Content-Security-Policy"); got != consoleCSP {
			t.Fatalf("GET %s CSP = %q, want the console policy", p, got)
		}
	}
	for _, p := range []string{"/v1/version", "/v1/openapi.json", "/healthz"} {
		_, hdr, _ := doGet(t, h, p)
		if got := hdr.Get("Content-Security-Policy"); got != "" {
			t.Fatalf("GET %s must not carry the console CSP, got %q", p, got)
		}
	}
}

// TestInspectorAPICallsExistInOpenAPI is a contract-drift guard: every literal
// /v1 path the console calls must be described by the static OpenAPI document,
// so a removed or renamed route fails here instead of silently 404ing in the UI.
func TestInspectorAPICallsExistInOpenAPI(t *testing.T) {
	doc := api.Build()
	paths, _ := doc["paths"].(map[string]any)

	callRe := regexp.MustCompile(`api\('(/v1/[^']*)'\)`)
	matches := callRe.FindAllStringSubmatch(string(embeddedInspectorHTML), -1)
	if len(matches) == 0 {
		t.Fatal("inspector.html no longer issues any literal /v1 api() call; update this guard")
	}
	for _, m := range matches {
		p := m[1]
		if i := strings.IndexByte(p, '?'); i >= 0 {
			p = p[:i]
		}
		if strings.HasPrefix(p, "/v1/k8s/") {
			if _, ok := paths["/v1/k8s/{path}"]; !ok {
				t.Errorf("inspector.html calls %s, which requires /v1/k8s/{path} in OpenAPI", p)
			}
			continue
		}
		if _, ok := paths[p]; !ok {
			t.Errorf("inspector.html calls %s, which is absent from the static OpenAPI document", p)
		}
	}
}

// TestOpenAPIPathsResolveToRoutes guards the reverse direction: every path in
// the published OpenAPI document must be mounted on the router, so SDK clients
// generated from it never receive a structured 404.
func TestOpenAPIPathsResolveToRoutes(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(baseTestRoutes(), discard).Handler()

	paths, _ := api.Build()["paths"].(map[string]any)
	if len(paths) == 0 {
		t.Fatal("OpenAPI document has no paths")
	}
	paramRe := regexp.MustCompile(`\{[^}]+\}`)
	for p, item := range paths {
		ops, _ := item.(map[string]any)
		target := paramRe.ReplaceAllString(p, "test")
		for method := range ops {
			switch method {
			case "get", "post", "put", "patch", "delete":
			default:
				continue
			}
			req := httptest.NewRequestWithContext(t.Context(), strings.ToUpper(method), target, http.NoBody)
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			if rec.Code == http.StatusNotFound || rec.Code == http.StatusMethodNotAllowed {
				t.Errorf("%s %s (OpenAPI %s) = %d, want a mounted route", strings.ToUpper(method), target, p, rec.Code)
			}
		}
	}
}

func TestInspectorMissingFileDoesNotLeakOSPathError(t *testing.T) {
	rt := baseTestRoutes()
	secretPath := "/etc/kubeport-internal/nonexistent-secret-inspector.html"
	rt.InspectorFile = secretPath
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(rt, discard).Handler()

	code, _, body := doGet(t, h, "/docs")
	if code != http.StatusInternalServerError {
		t.Fatalf("GET /docs missing file = %d, want 500", code)
	}
	if strings.Contains(body, secretPath) || strings.Contains(body, "no such file") {
		t.Fatalf("GET /docs leaked internal path/error: %q", body)
	}
	codeMeta, _, bodyMeta := doGet(t, h, "/__dev/inspector-meta")
	if codeMeta != http.StatusOK {
		t.Fatalf("GET /__dev/inspector-meta = %d", codeMeta)
	}
	if strings.Contains(bodyMeta, secretPath) || strings.Contains(bodyMeta, "no such file") {
		t.Fatalf("GET /__dev/inspector-meta leaked internal path/error: %q", bodyMeta)
	}
}
