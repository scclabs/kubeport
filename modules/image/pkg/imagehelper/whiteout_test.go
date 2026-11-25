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
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func tarNames(t *testing.T, compressed []byte) map[string]*tar.Header {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatalf("gzip reader: %v", err)
	}
	defer func() { _ = zr.Close() }()
	tr := tar.NewReader(zr)
	out := map[string]*tar.Header{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		out[hdr.Name] = hdr
	}
}

func TestLayerFromDirOpaqueAndDevBoxExcludes(t *testing.T) {
	upper := t.TempDir()
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(upper, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}

	mustWrite("opt/conda/bin/python", "#!/bin/sh\n")
	mustWrite("usr/local/bin/app", "ok")
	mustWrite("tmp/ephemeral.txt", "drop")
	mustWrite("etc/hosts", "127.0.0.1 localhost")
	mustWrite("etc/ssh/ssh_host_ed25519_key", "secret")
	mustWrite("root/.cache/pip/wheel.whl", "cache")
	mustWrite("var/cache/apt/archives/pkg.deb", "deb")

	compressed, _, err := LayerFromDir(context.Background(), upper, &Options{
		OpaqueDirs:        []string{"opt/conda"},
		UseDevBoxDefaults: true,
		CleanPackageCache: true,
	})
	if err != nil {
		t.Fatalf("LayerFromDir: %v", err)
	}

	entries := tarNames(t, compressed)
	if _, ok := entries["usr/local/bin/app"]; !ok {
		t.Fatalf("expected usr/local/bin/app in layer, got %v", entries)
	}
	if _, ok := entries["opt/conda/.wh..wh..opq"]; !ok {
		t.Fatalf("expected opaque marker opt/conda/.wh..wh..opq in layer, got %v", entries)
	}
	for _, excluded := range []string{
		"tmp/ephemeral.txt",
		"etc/hosts",
		"etc/ssh/ssh_host_ed25519_key",
		"root/.cache/pip/wheel.whl",
		"var/cache/apt/archives/pkg.deb",
	} {
		if _, ok := entries[excluded]; ok {
			t.Errorf("expected %q to be excluded from DevBox snapshot layer", excluded)
		}
	}
}

func TestLayerFromDirRejectsEscapingOpaqueDir(t *testing.T) {
	dir := t.TempDir()
	if _, _, err := LayerFromDir(context.Background(), dir, &Options{OpaqueDirs: []string{"../escape"}}); err == nil {
		t.Fatal("expected error for escaping opaque dir")
	}
	if _, _, err := LayerFromDir(context.Background(), dir, &Options{OpaqueDirs: []string{"/abs/path"}}); err == nil {
		t.Fatal("expected error for absolute opaque dir")
	}
}

func TestWriteWhiteoutHeaderAndReadOpaqueDirsFile(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	info := fakeFileInfo{name: "removed", mode: fs.ModeCharDevice, modTime: time.Unix(100, 0)}
	if err := writeWhiteoutHeader(tw, "etc/removed", info); err != nil {
		t.Fatalf("writeWhiteoutHeader: %v", err)
	}
	_ = tw.Close()
	tr := tar.NewReader(&buf)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatalf("tar next: %v", err)
	}
	if hdr.Name != "etc/.wh.removed" || hdr.Size != 0 || hdr.Typeflag != tar.TypeReg {
		t.Fatalf("unexpected whiteout header: %+v", hdr)
	}

	missing, err := ReadOpaqueDirsFile(filepath.Join(t.TempDir(), "opaque-dirs.json"))
	if err != nil || len(missing) != 0 {
		t.Fatalf("ReadOpaqueDirsFile missing = (%v, %v), want (nil, nil)", missing, err)
	}
	idxPath := filepath.Join(t.TempDir(), "opaque-dirs.json")
	if err := os.WriteFile(idxPath, []byte(`["opt/conda","var/lib/apt/lists"]`), 0o644); err != nil {
		t.Fatal(err)
	}
	got, err := ReadOpaqueDirsFile(idxPath)
	if err != nil || len(got) != 2 || got[0] != "opt/conda" || got[1] != "var/lib/apt/lists" {
		t.Fatalf("ReadOpaqueDirsFile = (%v, %v)", got, err)
	}
}

type fakeFileInfo struct {
	name    string
	mode    fs.FileMode
	modTime time.Time
}

func (f fakeFileInfo) Name() string       { return f.name }
func (f fakeFileInfo) Size() int64        { return 0 }
func (f fakeFileInfo) Mode() fs.FileMode  { return f.mode }
func (f fakeFileInfo) ModTime() time.Time { return f.modTime }
func (f fakeFileInfo) IsDir() bool        { return false }
func (f fakeFileInfo) Sys() any           { return nil }
