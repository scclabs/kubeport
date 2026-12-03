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
	"strings"
	"testing"
	"testing/fstest"
)

func consoleTestRoutes() Routes {
	rt := baseTestRoutes()
	rt.Console = fstest.MapFS{
		"index.html":    {Data: []byte(`<html><body><div id="app"></div></body></html>`)},
		"assets/app.js": {Data: []byte(`console.log("kubeport")`)},
		"favicon.svg":   {Data: []byte(`<svg xmlns="http://www.w3.org/2000/svg"/>`)},
	}
	return rt
}

func TestConsoleSPAServing(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(consoleTestRoutes(), discard).Handler()

	for _, p := range []string{"/", "/auth/callback", "/index.html", "/settings"} {
		code, hdr, body := doGet(t, h, p)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d, want 200", p, code)
		}
		if !strings.Contains(body, `id="app"`) {
			t.Fatalf("GET %s did not serve the SPA index: %q", p, body)
		}
		if got := hdr.Get("Content-Type"); !strings.HasPrefix(got, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", p, got)
		}
		if got := hdr.Get("Cache-Control"); got != "no-cache" {
			t.Fatalf("GET %s Cache-Control = %q, want no-cache", p, got)
		}
	}

	code, hdr, body := doGet(t, h, "/assets/app.js")
	if code != http.StatusOK || !strings.Contains(body, "kubeport") {
		t.Fatalf("GET asset = %d body=%q, want 200 with bundle content", code, body)
	}
	if got := hdr.Get("Cache-Control"); !strings.Contains(got, "immutable") {
		t.Fatalf("asset Cache-Control = %q, want immutable", got)
	}
	if got := hdr.Get("Content-Type"); !strings.HasPrefix(got, "text/javascript") {
		t.Fatalf("asset Content-Type = %q, want text/javascript", got)
	}

	if code, _, _ := doGet(t, h, "/assets/missing.js"); code != http.StatusNotFound {
		t.Fatalf("missing asset = %d, want 404", code)
	}
	if code, _, body := doGet(t, h, "/favicon.svg"); code != http.StatusOK || !strings.Contains(body, "<svg") {
		t.Fatalf("GET /favicon.svg = %d body=%q, want 200 svg", code, body)
	}
}

func TestConsoleDoesNotSwallowAPIRoutes(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h := New(consoleTestRoutes(), discard).Handler()

	for _, p := range []string{"/v1/does-not-exist", "/api/v1/version", "/__dev/inspector-meta"} {
		code, hdr, body := doGet(t, h, p)
		if code != http.StatusNotFound {
			t.Fatalf("GET %s = %d, want 404", p, code)
		}
		if strings.Contains(body, `id="app"`) {
			t.Fatalf("GET %s must not fall back to the SPA", p)
		}
		if p != "/__dev/inspector-meta" && !strings.HasPrefix(hdr.Get("Content-Type"), "application/json") {
			t.Fatalf("GET %s Content-Type = %q, want JSON error envelope", p, hdr.Get("Content-Type"))
		}
	}
}

func TestConsoleDisabledAndEmptyBundle(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))

	off := consoleTestRoutes()
	off.DisableConsole = true
	hOff := New(off, discard).Handler()
	for _, p := range []string{"/", "/assets/app.js", "/docs"} {
		if code, _, _ := doGet(t, hOff, p); code != http.StatusNotFound {
			t.Fatalf("DisableConsole GET %s = %d, want 404", p, code)
		}
	}

	// A placeholder-only bundle keeps / on the Inspector instead of failing.
	empty := baseTestRoutes()
	empty.Console = fstest.MapFS{".gitkeep": {Data: []byte{}}}
	hEmpty := New(empty, discard).Handler()
	code, _, body := doGet(t, hEmpty, "/")
	if code != http.StatusOK || !strings.Contains(body, "OpenAPI Explorer") {
		t.Fatalf("placeholder bundle / = %d body=%q, want Inspector fallback", code, body)
	}
}

func TestConsoleCSPAllowsConfiguredOIDCIssuer(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	rt := consoleTestRoutes()
	rt.OIDCIssuer = "https://idp.example.com/realms/kubeport"
	h := New(rt, discard).Handler()

	_, hdr, _ := doGet(t, h, "/")
	if got := hdr.Get("Content-Security-Policy"); !strings.Contains(got, "connect-src 'self' https://idp.example.com;") {
		t.Fatalf("CSP = %q, want IdP origin in connect-src", got)
	}
	if got := hdr.Get("Content-Security-Policy"); strings.Contains(got, "/realms/") {
		t.Fatalf("CSP must carry only the IdP origin, got %q", got)
	}
}
