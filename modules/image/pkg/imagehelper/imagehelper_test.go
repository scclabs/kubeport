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

package imagehelper

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseRef(t *testing.T) {
	cases := []struct {
		in   string
		want Ref
	}{
		{in: "harbor.example.com/acme/train:v3", want: Ref{Registry: "harbor.example.com", Repo: "acme/train", Tag: "v3"}},
		{in: "ghcr.io/scclabs/kubeport/kpctl:1.2.3", want: Ref{Registry: "ghcr.io", Repo: "scclabs/kubeport/kpctl", Tag: "1.2.3"}},
		// No registry: docker's own rule keeps it out of the name rather than
		// reading "ubuntu" as a host, which is what a user typing it means.
		{in: "acme/train:v3", want: Ref{Registry: "docker.io", Repo: "acme/train", Tag: "v3"}},
		{in: "ubuntu:22.04", want: Ref{Registry: "docker.io", Repo: "ubuntu", Tag: "22.04"}},
		{in: "localhost:5000/acme/x", want: Ref{Registry: "localhost:5000", Repo: "acme/x", Tag: "latest"}},
		{in: "harbor.example.com/acme/train", want: Ref{Registry: "harbor.example.com", Repo: "acme/train", Tag: "latest"}},
	}
	for _, c := range cases {
		got, err := ParseRef(c.in)
		if err != nil {
			t.Fatalf("ParseRef(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Fatalf("ParseRef(%q) = %+v, want %+v", c.in, got, c.want)
		}
	}
	if _, err := ParseRef(""); err == nil {
		t.Fatal("empty ref accepted")
	}
}

func TestRefRoundTrip(t *testing.T) {
	r, _ := ParseRef("harbor.example.com/acme/train:v3")
	if got, want := r.String(), "harbor.example.com/acme/train:v3"; got != want {
		t.Fatalf("String() = %q, want %q", got, want)
	}
}

// TestCredentialFromDockerConfig reads the two shapes `docker login` writes.
func TestCredentialFromDockerConfig(t *testing.T) {
	auth := base64.StdEncoding.EncodeToString([]byte("robot$acme:s3cr3t"))
	raw := []byte(`{"auths":{
		"harbor.example.com":{"auth":"` + auth + `"},
		"ghcr.io":{"username":"bot","password":"pat"}
	}}`)

	c, err := credentialFromDockerConfig(raw, "harbor.example.com")
	if err != nil {
		t.Fatalf("auth entry: %v", err)
	}
	if c.Username != "robot$acme" || c.Password != "s3cr3t" {
		t.Fatalf("auth decoded to %+v", c)
	}

	c, err = credentialFromDockerConfig(raw, "ghcr.io")
	if err != nil {
		t.Fatalf("explicit entry: %v", err)
	}
	if c.Username != "bot" || c.Password != "pat" {
		t.Fatalf("explicit decoded to %+v", c)
	}

	if _, err := credentialFromDockerConfig(raw, "quay.io"); err == nil {
		t.Fatal("credential invented for an absent registry")
	}
}

// TestDigestMatchesContent: the descriptor's digest must be of the bytes that
// were pushed, or the registry rejects the manifest that names it.
func TestDigestMatchesContent(t *testing.T) {
	d := Digest([]byte("hello"))
	if d.Digest != "sha256:2cf24dba5fb0a30e26e83b2ac5b9e29e1b161e5c1fa7425e73043362938b9824" {
		t.Fatalf("digest = %s", d.Digest)
	}
	if d.Size != 5 {
		t.Fatalf("size = %d", d.Size)
	}
}

// TestLayerFromDir is the snapshot/commit core: the tarball must be a valid
// gzip'd tar whose diff id is over the *uncompressed* bytes.
func TestLayerFromDir(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "home", "u"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "home", "u", "notes"), []byte("hello"), 0o640); err != nil {
		t.Fatal(err)
	}
	// A device-like path is excluded by default; a layer containing it would
	// not be runnable by an unprivileged container.
	if err := os.MkdirAll(filepath.Join(dir, "proc", "1"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "proc", "1", "cmdline"), []byte("x"), 0o640); err != nil {
		t.Fatal(err)
	}

	layer, diffID, err := LayerFromDir(context.Background(), dir, &Options{})
	if err != nil {
		t.Fatalf("LayerFromDir: %v", err)
	}
	if diffID == "" || len(layer) == 0 {
		t.Fatal("empty layer")
	}

	zr, err := gzip.NewReader(bytes.NewReader(layer))
	if err != nil {
		t.Fatalf("layer is not gzip: %v", err)
	}
	tr := tar.NewReader(zr)
	sawNotes, sawProc := false, false
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("read tar: %v", err)
		}
		switch h.Name {
		case "home/u/notes":
			sawNotes = true
		case "proc/1/cmdline":
			sawProc = true
		}
	}
	if !sawNotes {
		t.Fatal("the payload file is missing from the layer")
	}
	if sawProc {
		t.Fatal("/proc leaked into the layer")
	}
}

// TestDiffIDsFromConfig and DigestFromMetadata are the two shapes the helper
// reads back from a registry and from buildctl.
func TestDiffIDsFromConfig(t *testing.T) {
	raw := []byte(`{"rootfs":{"type":"layers","diff_ids":["sha256:aa","sha256:bb"]}}`)
	got := DiffIDsFromConfig(raw)
	if len(got) != 2 || got[0] != "sha256:aa" {
		t.Fatalf("got %v", got)
	}
	if DiffIDsFromConfig([]byte("not json")) != nil {
		t.Fatal("invalid config produced diff ids")
	}
}

func TestDigestFromMetadata(t *testing.T) {
	raw := []byte(`{"containerimage.digest":"sha256:abc","containerimage.config.digest":"sha256:cfg"}`)
	// BuildKit writes one digest per layer as well, so the answer must be the
	// image's own digest every time, not whichever key the map yielded first.
	for i := 0; i < 50; i++ {
		if got := DigestFromMetadata(raw); got != "sha256:abc" {
			t.Fatalf("metadata digest = %q", got)
		}
	}
	if got := DigestFromMetadata([]byte(`{"containerimage.config.digest":"sha256:cfg"}`)); got != "sha256:cfg" {
		t.Fatalf("fallback digest = %q", got)
	}
	if got := DigestFromMetadata([]byte("not json")); got != "" {
		t.Fatalf("unparseable metadata = %q", got)
	}
}

// TestBuildConfigRecordsPlatform: a config that claims the wrong arch produces
// an image that pulls and then fails with an exec format error.
func TestBuildConfigRecordsPlatform(t *testing.T) {
	t.Setenv("KP_BUILD_PLATFORM", "linux/arm64")
	raw, err := BuildConfig(nil, []string{"sha256:aa"}, "snapshot", Ref{Registry: "h", Repo: "r", Tag: "t"})
	if err != nil {
		t.Fatal(err)
	}
	var cfg ConfigBlob
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	if cfg.Architecture != "arm64" || cfg.OS != "linux" {
		t.Fatalf("platform = %s/%s", cfg.Architecture, cfg.OS)
	}
	if len(cfg.RootFS.DiffIDs) != 1 || cfg.RootFS.Type != "layers" {
		t.Fatalf("rootfs = %+v", cfg.RootFS)
	}
}

// TestIsPlaintext pins the rule the helper uses to decide whether a missing
// credential is fatal: a registry the operator declared plaintext is local or
// in-cluster and serves anonymously, everything else must have one.
func TestIsPlaintext(t *testing.T) {
	t.Cleanup(func() { SetPlaintextRegistries(nil) })
	SetPlaintextRegistries([]string{"kp-registry.kubeport-system.svc:5000"})

	cases := map[string]bool{
		"localhost:5000":                            true,
		"127.0.0.1:5000":                            true,
		"kp-registry.kubeport-system.svc:5000":      true,
		"harbor.example.com":                        false,
		"ghcr.io":                                   false,
		"kp-registry.kubeport-system.svc:5000.evil": false,
	}
	for host, want := range cases {
		if got := IsPlaintext(host); got != want {
			t.Fatalf("IsPlaintext(%q) = %v, want %v", host, got, want)
		}
	}
	// The error message quotes this answer, so it must be what the process was
	// configured with — and a caller must not be able to rewrite it by keeping
	// a reference to the slice it passed in.
	got := PlaintextHosts()
	if len(got) != 1 || got[0] != "kp-registry.kubeport-system.svc:5000" {
		t.Fatalf("PlaintextHosts = %v", got)
	}
	got[0] = "tampered"
	if PlaintextHosts()[0] != "kp-registry.kubeport-system.svc:5000" {
		t.Fatal("PlaintextHosts hands out the live slice")
	}
	if s := Scheme("kp-registry.kubeport-system.svc:5000"); s != "http" {
		t.Fatalf("Scheme = %q, want http", s)
	}
	if s := Scheme("harbor.example.com"); s != "https" {
		t.Fatalf("Scheme = %q, want https", s)
	}
}

// TestPushBlobAnonymously is the path the e2e registry takes: a plaintext
// registry with no credential at all must still accept a push.
//
// The helper no longer refuses one up front — whether a registry wants a
// credential is a question only the registry can answer — so this pins that the
// attempt is made with no Authorization header and completes the upload.
func TestPushBlobAnonymously(t *testing.T) {
	t.Cleanup(func() { SetPlaintextRegistries(nil) })

	var (
		uploads int
		auth    []string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = append(auth, r.Header.Get("Authorization"))
		switch {
		case r.Method == http.MethodHead && strings.HasPrefix(r.URL.Path, "/v2/e2e/snapshot/blobs/"):
			w.WriteHeader(http.StatusNotFound) // nothing there yet
		case r.Method == http.MethodPost && r.URL.Path == "/v2/e2e/snapshot/blobs/uploads/":
			uploads++
			w.Header().Set("Location", "/v2/e2e/snapshot/blobs/uploads/u1")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPut && r.URL.Path == "/v2/e2e/snapshot/blobs/uploads/u1":
			if r.URL.Query().Get("digest") == "" {
				t.Error("upload committed without a digest")
			}
			w.WriteHeader(http.StatusCreated)
		default:
			t.Errorf("unexpected %s %s", r.Method, r.URL.String())
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	SetPlaintextRegistries([]string{host})
	ref := Ref{Registry: host, Repo: "e2e/snapshot", Tag: "1"}

	d, err := NewClient(ref, Credential{}).PushBlob(context.Background(), MediaTypeLayerGzip, []byte("layer"))
	if err != nil {
		t.Fatalf("anonymous push: %v", err)
	}
	if uploads != 1 {
		t.Fatalf("uploads = %d, want 1", uploads)
	}
	if want := Digest([]byte("layer")).Digest; d.Digest != want {
		t.Fatalf("digest = %s, want %s", d.Digest, want)
	}
	for _, a := range auth {
		if a != "" {
			t.Fatalf("a credential-less push sent Authorization: %q", a)
		}
	}
}
