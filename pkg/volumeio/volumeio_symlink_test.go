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
	"testing"
)

func TestListRejectsSymlinkEscape(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("top-secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}
	if _, err := List(root, "escape/secret.txt"); err == nil {
		t.Fatal("List through escaping symlink should have failed")
	}
}

func TestWriteTarAsPreservesSymlinkAndRejectsEscape(t *testing.T) {
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("a.txt", filepath.Join(root, "link.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "escape")); err != nil {
		t.Fatal(err)
	}

	var buf bytes.Buffer
	if err := WriteTarAs(&buf, root, "link.txt", "link.txt"); err != nil {
		t.Fatalf("WriteTarAs(link.txt): %v", err)
	}
	tr := tar.NewReader(&buf)
	hdr, err := tr.Next()
	if err != nil {
		t.Fatalf("tar next: %v", err)
	}
	if hdr.Typeflag != tar.TypeSymlink || hdr.Linkname != "a.txt" {
		t.Fatalf("expected preserved symlink to a.txt, got type=%v linkname=%q", hdr.Typeflag, hdr.Linkname)
	}

	var escBuf bytes.Buffer
	if err := WriteTarAs(&escBuf, root, "escape/secret.txt", "secret.txt"); err == nil {
		t.Fatal("WriteTarAs through escaping symlink should have failed")
	}
}

func TestExtractTarRejectsEscapingSymlinkAndDirOverSymlink(t *testing.T) {
	outside := t.TempDir()
	root := t.TempDir()

	// 1. Archive containing an absolute symlink target.
	var absBuf bytes.Buffer
	tw := tar.NewWriter(&absBuf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "badlink",
		Typeflag: tar.TypeSymlink,
		Linkname: "/etc/passwd",
	}); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	if _, err := ExtractTar(&absBuf, root, "", true); err == nil {
		t.Fatal("ExtractTar(abs symlink) should have failed")
	}

	// 2. Archive containing a relative symlink escaping root.
	var relBuf bytes.Buffer
	tw = tar.NewWriter(&relBuf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "sub/badrel",
		Typeflag: tar.TypeSymlink,
		Linkname: "../../../etc/passwd",
	}); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	if _, err := ExtractTar(&relBuf, root, "", true); err == nil {
		t.Fatal("ExtractTar(rel escaping symlink) should have failed")
	}

	// 3. Archive attempting to extract a directory over an existing symlink.
	if err := os.Symlink(outside, filepath.Join(root, "dirlink")); err != nil {
		t.Fatal(err)
	}
	var dirBuf bytes.Buffer
	tw = tar.NewWriter(&dirBuf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "dirlink/",
		Typeflag: tar.TypeDir,
		Mode:     0o755,
	}); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	if _, err := ExtractTar(&dirBuf, root, "", true); err == nil {
		t.Fatal("ExtractTar(dir over symlink) should have failed")
	}

	// 4. Overwrite replaces an existing file symlink safely instead of following it.
	secretFile := filepath.Join(outside, "untouched.txt")
	if err := os.WriteFile(secretFile, []byte("original"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(secretFile, filepath.Join(root, "target.txt")); err != nil {
		t.Fatal(err)
	}
	var fileBuf bytes.Buffer
	tw = tar.NewWriter(&fileBuf)
	data := []byte("replacement")
	if err := tw.WriteHeader(&tar.Header{
		Name:     "target.txt",
		Typeflag: tar.TypeReg,
		Mode:     0o644,
		Size:     int64(len(data)),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	if _, err := ExtractTar(&fileBuf, root, "", true); err != nil {
		t.Fatalf("ExtractTar(overwrite file symlink): %v", err)
	}
	outsideBytes, err := os.ReadFile(secretFile)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(outsideBytes, []byte("original")) {
		t.Fatalf("outside file was modified through symlink: %q", string(outsideBytes))
	}

	// 5. Chained self-referential symlink: s1 -> ., then s1/s2/s3/s4/escape -> ../../../..
	// Collapsing s1 drops one path level, so '../../../../' reaches the parent of root.
	chainedRoot := t.TempDir()
	var chainBuf bytes.Buffer
	tw = tar.NewWriter(&chainBuf)
	for _, hdr := range []*tar.Header{
		{Name: "s1", Typeflag: tar.TypeSymlink, Linkname: "."},
		{Name: "s1/s2/s3/s4/escape", Typeflag: tar.TypeSymlink, Linkname: "../../../.."},
	} {
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
	}
	_ = tw.Close()
	if _, err := ExtractTar(&chainBuf, chainedRoot, "", true); err == nil {
		t.Fatal("ExtractTar(chained self-referential symlink escape) should have failed")
	}

	// 6. Negative size regular entry must be rejected.
	negRoot := t.TempDir()
	var negBuf bytes.Buffer
	tw = tar.NewWriter(&negBuf)
	if err := tw.WriteHeader(&tar.Header{Name: "neg.txt", Typeflag: tar.TypeReg, Mode: 0o644, Size: -1}); err == nil {
		_ = tw.Close()
		if _, err := ExtractTar(&negBuf, negRoot, "", true); err == nil {
			t.Fatal("ExtractTar(negative size) should have failed")
		}
	}
}
