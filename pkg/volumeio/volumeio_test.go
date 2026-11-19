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

package volumeio

import (
	"archive/tar"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestResolveStaysInsideTheVolume is the security rule: the agent runs in the
// tenant's namespace, so a path that climbs out reads whatever that pod can
// read — which includes its service-account token.
func TestResolveStaysInsideTheVolume(t *testing.T) {
	root := t.TempDir()
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	// Traversal in the *address* is clamped to the volume root rather than
	// rejected: "/../.." names the same place as "/", and a listing that fails
	// on a path a shell produced is a support ticket. What must never happen is
	// a resolved path outside the root, so that is what is asserted.
	for _, name := range []string{
		"../../etc/passwd",
		"..",
		"/../../etc/passwd",
		"a/../../../etc/shadow",
		`..\..\windows\win.ini`,
	} {
		got, err := Resolve(root, name)
		if err != nil {
			continue // rejected outright is also correct
		}
		rel, err := filepath.Rel(root, got)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			t.Fatalf("Resolve(%q) = %q, outside the volume %q", name, got, root)
		}
	}

	// Absolute paths are volume-relative by design: /datasets/x is a path in
	// the shared filesystem, which is how a user names one.
	got, err := Resolve(root, "/datasets/x")
	if err != nil {
		t.Fatalf("absolute volume path rejected: %v", err)
	}
	if !strings.HasPrefix(got, root+string(filepath.Separator)) {
		t.Fatalf("resolved %q outside %q", got, root)
	}
}

func TestResolveRoot(t *testing.T) {
	root := t.TempDir()
	for _, name := range []string{"", "/", ".", "/./"} {
		got, err := Resolve(root, name)
		if err != nil {
			t.Fatalf("Resolve(%q): %v", name, err)
		}
		if filepath.Clean(got) != filepath.Clean(root) {
			t.Fatalf("Resolve(%q) = %q, want the root", name, got)
		}
	}
}

// TestResolveRejectsNUL stops a truncated C string from reaching the syscall.
func TestResolveRejectsNUL(t *testing.T) {
	if _, err := Resolve(t.TempDir(), "a\x00b"); err == nil {
		t.Fatal("NUL byte accepted")
	}
}

// TestListReportsSymlinksWithoutFollowingThem keeps a link into another volume
// from turning a listing into a read of that volume.
func TestListReportsSymlinksWithoutFollowingThem(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "data")
	if err := os.MkdirAll(dir, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "real.bin"), []byte("hi"), 0o640); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/elsewhere/secret", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}

	ents, err := List(root, "/data")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ents) != 2 {
		t.Fatalf("got %d entries, want 2: %+v", len(ents), ents)
	}
	// Directories sort first; both are files here, so order is by name.
	var link *Entry
	for i := range ents {
		if ents[i].Name == "link" {
			link = &ents[i]
		}
	}
	if link == nil {
		t.Fatal("symlink missing from the listing")
	}
	if link.Dir {
		t.Fatal("symlink reported as a directory: it was followed")
	}
	if link.Link != "/elsewhere/secret" {
		t.Fatalf("link target = %q", link.Link)
	}
	if link.Size != int64(len("/elsewhere/secret")) {
		t.Fatalf("size = %d, want the length of the link target", link.Size)
	}
}

// TestListOnAFileNamesIt: `ls volume:/big/x.safetensors` answers about x, not
// an empty list.
func TestListOnAFileNamesIt(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "x.bin"), []byte("abc"), 0o640); err != nil {
		t.Fatal(err)
	}
	ents, err := List(root, "/x.bin")
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(ents) != 1 || ents[0].Path != "/x.bin" || ents[0].Size != 3 {
		t.Fatalf("got %+v", ents)
	}
}

// TestTarRoundTrip is the cp path end to end: what the agent writes is what the
// agent can read back.
func TestTarRoundTrip(t *testing.T) {
	src := t.TempDir()
	if err := os.MkdirAll(filepath.Join(src, "ckpt"), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "ckpt", "w.pt"), []byte("weights"), 0o640); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := WriteTar(&buf, src, "/ckpt"); err != nil {
		t.Fatalf("WriteTar: %v", err)
	}

	dst := t.TempDir()
	n, err := ExtractTar(bytes.NewReader(buf.Bytes()), dst, "/", true)
	if err != nil {
		t.Fatalf("ExtractTar: %v", err)
	}
	if n == 0 {
		t.Fatal("no entries extracted")
	}
	got, err := os.ReadFile(filepath.Join(dst, "ckpt", "w.pt"))
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(got) != "weights" {
		t.Fatalf("content = %q", got)
	}
}

// TestExtractRefusesTraversal is the upload half of the same security rule: a
// crafted header must not write outside the volume.
func TestExtractRefusesTraversal(t *testing.T) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	body := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{
		Name: "../../escape.txt", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	_, _ = ExtractTar(bytes.NewReader(buf.Bytes()), root, "/incoming", true)
	// Wherever the header pointed, nothing may appear above the volume.
	if _, err := os.Stat(filepath.Join(filepath.Dir(root), "escape.txt")); err == nil {
		t.Fatal("file written outside the volume")
	}
	if _, err := os.Stat(filepath.Join(root, "incoming", "escape.txt")); err != nil {
		t.Fatalf("entry was neither clamped nor refused: %v", err)
	}
}

// TestExtractRefusesSymlinkEscape is the case a path check alone misses: a
// first entry plants a link out of the volume, a second writes through it.
func TestExtractRefusesSymlinkEscape(t *testing.T) {
	outside := t.TempDir() // stands in for /etc

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name: "hop", Typeflag: tar.TypeSymlink, Linkname: outside, Mode: 0o777,
	}); err != nil {
		t.Fatal(err)
	}
	body := []byte("pwned")
	if err := tw.WriteHeader(&tar.Header{
		Name: "hop/pwned.txt", Typeflag: tar.TypeReg, Size: int64(len(body)), Mode: 0o644,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(body); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	if _, err := ExtractTar(bytes.NewReader(buf.Bytes()), root, "/", true); err == nil {
		t.Fatal("write through a symlink was accepted")
	}
	if _, err := os.Stat(filepath.Join(outside, "pwned.txt")); err == nil {
		t.Fatal("file written outside the volume through a symlink")
	}
}

// TestExtractHonoursOverwrite: without --force an existing file is an error,
// not a silent replace.
func TestExtractHonoursOverwrite(t *testing.T) {
	mk := func() *bytes.Reader {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		body := []byte("new")
		_ = tw.WriteHeader(&tar.Header{Name: "a.txt", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write(body)
		_ = tw.Close()
		return bytes.NewReader(buf.Bytes())
	}

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("old"), 0o640); err != nil {
		t.Fatal(err)
	}
	if _, err := ExtractTar(mk(), root, "/", false); err == nil {
		t.Fatal("overwrote without --force")
	}
	if _, err := ExtractTar(mk(), root, "/", true); err != nil {
		t.Fatalf("--force: %v", err)
	}
	got, _ := os.ReadFile(filepath.Join(root, "a.txt"))
	if string(got) != "new" {
		t.Fatalf("content = %q", got)
	}
}
