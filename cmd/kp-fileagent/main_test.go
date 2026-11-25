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

package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsSafeRelativeMount(t *testing.T) {
	cases := []struct {
		mount string
		want  bool
	}{
		{"data", true},
		{"team/data", true},
		{"", false},
		{".", false},
		{"..", false},
		{"../etc", false},
		{"a/../../etc", false},
		{"/etc/passwd", false},
	}
	for _, tc := range cases {
		if got := isSafeRelativeMount(tc.mount); got != tc.want {
			t.Errorf("isSafeRelativeMount(%q) = %v, want %v", tc.mount, got, tc.want)
		}
	}
}

func TestReplaceDiscoveredPreservesStaticAndRemovesDeleted(t *testing.T) {
	a := &agent{
		staticVolumes: map[string]string{"static": "/mnt/static"},
		volumes:       map[string]string{"static": "/mnt/static", "old": "/mnt/old"},
	}
	a.replaceDiscovered(map[string]string{"fresh": "/mnt/fresh"})

	if _, ok := a.volumes["old"]; ok {
		t.Fatal("deleted discovered volume was not removed")
	}
	if a.volumes["fresh"] != "/mnt/fresh" {
		t.Fatalf("discovered volume missing: %v", a.volumes)
	}
	if a.volumes["static"] != "/mnt/static" {
		t.Fatalf("static volume was lost: %v", a.volumes)
	}
}

func TestHandleCatValidatesBeforeHTTP200AndSanitizesFilename(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	volRoot := filepath.Join(root, "v")
	if err := os.MkdirAll(volRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(volRoot, "ok.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(volRoot, "escape")); err != nil {
		t.Fatal(err)
	}

	a := &agent{root: root, volumes: map[string]string{"v": "v"}}

	// Escaping symlink must return 403 Forbidden (not HTTP 200 with truncated tar).
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/volumes/v/cat?path=escape/secret.txt", http.NoBody)
	req.SetPathValue("volume", "v")
	rr := httptest.NewRecorder()
	a.handleCat(rr, req)
	if rr.Code != http.StatusForbidden {
		t.Fatalf("handleCat(escape) status = %d, want 403", rr.Code)
	}

	// Missing file must return 404 before writing headers.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/volumes/v/cat?path=nope.txt", http.NoBody)
	req.SetPathValue("volume", "v")
	rr = httptest.NewRecorder()
	a.handleCat(rr, req)
	if rr.Code != http.StatusNotFound {
		t.Fatalf("handleCat(missing) status = %d, want 404", rr.Code)
	}

	// Valid file returns 200 with safe Content-Disposition header.
	req = httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/volumes/v/cat?path=ok.txt", http.NoBody)
	req.SetPathValue("volume", "v")
	rr = httptest.NewRecorder()
	a.handleCat(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("handleCat(ok.txt) status = %d, want 200", rr.Code)
	}
	cd := rr.Header().Get("Content-Disposition")
	if !strings.Contains(cd, "ok.txt.tar") {
		t.Fatalf("Content-Disposition = %q", cd)
	}
}

func TestTarNameSanitizesUnsafeChars(t *testing.T) {
	got := tarName(`foo"bar;baz`)
	if strings.ContainsAny(got, `";/\`+"\r\n") {
		t.Fatalf("tarName produced unsafe filename: %q", got)
	}
	if !strings.HasSuffix(got, ".tar") {
		t.Fatalf("tarName missing .tar suffix: %q", got)
	}
}

func TestHandlePutAcceptsPUTAndPOST(t *testing.T) {
	root := t.TempDir()
	volRoot := filepath.Join(root, "v")
	if err := os.MkdirAll(volRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	a := &agent{root: root, volumes: map[string]string{"v": "v"}}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /volumes/{volume}/put", a.handlePut)
	mux.HandleFunc("PUT /volumes/{volume}/put", a.handlePut)

	for _, method := range []string{http.MethodPut, http.MethodPost} {
		req := httptest.NewRequestWithContext(t.Context(), method, "/volumes/v/put?path=/", strings.NewReader(""))
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		if rr.Code == http.StatusMethodNotAllowed {
			t.Fatalf("%s /volumes/v/put returned 405 Method Not Allowed", method)
		}
	}
}
