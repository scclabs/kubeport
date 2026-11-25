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
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPullManifestSendsAcceptHeaderAndPushPreservesMediaType(t *testing.T) {
	var gotPullAccept, gotPullContentType, gotPushContentType string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			gotPullAccept = r.Header.Get("Accept")
			gotPullContentType = r.Header.Get("Content-Type")
			w.Header().Set("Content-Type", MediaTypeDockerManifest)
			_, _ = w.Write([]byte(`{"schemaVersion":2,"mediaType":"` + MediaTypeDockerManifest + `","config":{"mediaType":"` + MediaTypeDockerConfig + `","digest":"sha256:1111","size":2},"layers":[]}`))
		case http.MethodPut:
			gotPushContentType = r.Header.Get("Content-Type")
			w.Header().Set("Docker-Content-Digest", "sha256:2222")
			w.WriteHeader(http.StatusCreated)
		default:
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	SetPlaintextRegistries([]string{host})
	t.Cleanup(func() { SetPlaintextRegistries(nil) })

	ref := Ref{Registry: host, Repo: "acme/app", Tag: "v1"}
	cli := NewClient(ref, Credential{})

	m, _, err := cli.PullManifest(context.Background(), "v1")
	if err != nil {
		t.Fatalf("PullManifest: %v", err)
	}
	if !strings.Contains(gotPullAccept, MediaTypeManifest) || !strings.Contains(gotPullAccept, MediaTypeDockerManifest) {
		t.Fatalf("PullManifest Accept = %q, want OCI and Docker manifest media types", gotPullAccept)
	}
	if gotPullContentType != "" {
		t.Fatalf("PullManifest should not send Content-Type on GET, got %q", gotPullContentType)
	}
	if m.MediaType != MediaTypeDockerManifest {
		t.Fatalf("manifest mediaType = %q", m.MediaType)
	}

	if _, err := cli.PushManifest(context.Background(), &m); err != nil {
		t.Fatalf("PushManifest: %v", err)
	}
	if gotPushContentType != MediaTypeDockerManifest {
		t.Fatalf("PushManifest Content-Type = %q, want preserved %q", gotPushContentType, MediaTypeDockerManifest)
	}
}

func TestBuildConfigFromBasePreservesBaseRuntimeConfig(t *testing.T) {
	base := map[string]any{
		"architecture": "arm64",
		"os":           "linux",
		"config": map[string]any{
			"Env":        []string{"PATH=/usr/local/bin:/usr/bin", "PYTORCH=1"},
			"Entrypoint": []string{"/sbin/tini", "--"},
			"Cmd":        []string{"python3"},
			"WorkingDir": "/workspace",
			"User":       "1000:1000",
		},
		"history": []map[string]any{{"created_by": "base-layer"}},
	}
	baseRaw, err := json.Marshal(base)
	if err != nil {
		t.Fatal(err)
	}

	outRaw, err := BuildConfigFromBase(baseRaw, nil, []string{"sha256:aaa", "sha256:bbb"}, "snapshot", Ref{Registry: "r", Repo: "acme/app", Tag: "v2"})
	if err != nil {
		t.Fatalf("BuildConfigFromBase: %v", err)
	}
	var got struct {
		Architecture string `json:"architecture"`
		OS           string `json:"os"`
		Config       struct {
			Env        []string `json:"Env"`
			Entrypoint []string `json:"Entrypoint"`
			Cmd        []string `json:"Cmd"`
			WorkingDir string   `json:"WorkingDir"`
			User       string   `json:"User"`
		} `json:"config"`
		RootFS struct {
			DiffIDs []string `json:"diff_ids"`
		} `json:"rootfs"`
		History []struct {
			Comment string `json:"comment"`
		} `json:"history"`
	}
	if err := json.Unmarshal(outRaw, &got); err != nil {
		t.Fatalf("unmarshal config: %v", err)
	}
	if got.Architecture != "arm64" || got.OS != "linux" {
		t.Fatalf("arch/os = %s/%s, want arm64/linux", got.Architecture, got.OS)
	}
	if got.Config.WorkingDir != "/workspace" || got.Config.User != "1000:1000" {
		t.Fatalf("workdir/user = %q/%q", got.Config.WorkingDir, got.Config.User)
	}
	if len(got.Config.Entrypoint) != 2 || got.Config.Entrypoint[0] != "/sbin/tini" {
		t.Fatalf("entrypoint lost: %v", got.Config.Entrypoint)
	}
	if len(got.Config.Cmd) != 1 || got.Config.Cmd[0] != "python3" {
		t.Fatalf("cmd lost: %v", got.Config.Cmd)
	}
	if len(got.Config.Env) != 2 {
		t.Fatalf("env lost: %v", got.Config.Env)
	}
	if len(got.RootFS.DiffIDs) != 2 || got.RootFS.DiffIDs[1] != "sha256:bbb" {
		t.Fatalf("diff_ids = %v", got.RootFS.DiffIDs)
	}
	if len(got.History) != 2 {
		t.Fatalf("history len = %d, want 2 (base + appended)", len(got.History))
	}
}

func TestAuthenticateBlocksUntrustedRealmAndDowngrade(t *testing.T) {
	var evilCalled bool
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilCalled = true
		_, _ = w.Write([]byte(`{"token":"stolen"}`))
	}))
	defer evil.Close()

	reg := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+evil.URL+`/token",service="reg"`)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer reg.Close()

	host := strings.TrimPrefix(reg.URL, "http://")
	SetPlaintextRegistries([]string{host})
	t.Cleanup(func() { SetPlaintextRegistries(nil) })

	cli := NewClient(Ref{Registry: host, Repo: "acme/app", Tag: "v1"}, Credential{Username: "u", Password: "secret"})
	if err := cli.authenticate(context.Background(), "repository:acme/app:pull"); err == nil {
		t.Fatal("expected authenticate to reject cross-host untrusted realm")
	}
	if evilCalled {
		t.Fatal("credentials were forwarded to untrusted realm host")
	}

	// Downgraded http:// realm on HTTPS registry must be refused.
	httpsHost := "registry.example.com"
	cliHTTPS := NewClient(Ref{Registry: httpsHost, Repo: "acme/app", Tag: "v1"}, Credential{Username: "u", Password: "secret"})
	downgraded, _ := url.Parse("http://registry.example.com/token")
	if err := cliHTTPS.validateTokenRealm(downgraded); err == nil {
		t.Fatal("expected validateTokenRealm to reject http:// realm for https registry")
	}
}

func TestLayerFromDirFileAndStreamingBlobTransfer(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "weights.bin"), []byte("hello-stream-layer"), 0o600); err != nil {
		t.Fatal(err)
	}
	tmpPath, diffID, blobDigest, size, err := LayerFromDirFile(context.Background(), dir, &Options{})
	if err != nil {
		t.Fatalf("LayerFromDirFile: %v", err)
	}
	defer func() { _ = os.Remove(tmpPath) }()
	if !strings.HasPrefix(diffID, "sha256:") || !strings.HasPrefix(blobDigest, "sha256:") || size <= 0 {
		t.Fatalf("unexpected layer metadata: diffID=%q blobDigest=%q size=%d", diffID, blobDigest, size)
	}

	var stored []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodHead:
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/blobs/uploads/"):
			w.Header().Set("Location", "/v2/acme/stream/blobs/uploads/u1")
			w.WriteHeader(http.StatusAccepted)
		case r.Method == http.MethodPut:
			stored, _ = io.ReadAll(r.Body)
			w.WriteHeader(http.StatusCreated)
		case r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/blobs/"):
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(stored)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	host := strings.TrimPrefix(srv.URL, "http://")
	SetPlaintextRegistries([]string{host})
	t.Cleanup(func() { SetPlaintextRegistries(nil) })

	cli := NewClient(Ref{Registry: host, Repo: "acme/stream", Tag: "v1"}, Credential{})
	desc, err := cli.PushBlobReader(context.Background(), MediaTypeLayerGzip, blobDigest, size, func() (io.ReadCloser, error) {
		return os.Open(tmpPath)
	})
	if err != nil {
		t.Fatalf("PushBlobReader: %v", err)
	}
	if desc.Size != size || desc.Digest != blobDigest {
		t.Fatalf("desc = %+v, want digest=%s size=%d", desc, blobDigest, size)
	}
	rc, _, err := cli.OpenBlob(context.Background(), blobDigest)
	if err != nil {
		t.Fatalf("OpenBlob: %v", err)
	}
	defer func() { _ = rc.Close() }()
	gotBytes, err := io.ReadAll(rc)
	if err != nil {
		t.Fatal(err)
	}
	wantBytes, _ := os.ReadFile(tmpPath)
	if !bytes.Equal(gotBytes, wantBytes) {
		t.Fatalf("streamed blob mismatch: got %d bytes, want %d bytes", len(gotBytes), len(wantBytes))
	}
}
