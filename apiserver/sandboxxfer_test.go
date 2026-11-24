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

package apiserver

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSafeEntryName(t *testing.T) {
	for _, ok := range []string{"a", "a/b", "./a", "work/x/y.bin"} {
		if _, got := safeEntryName(ok); !got {
			t.Fatalf("safeEntryName(%q) refused a safe name", ok)
		}
	}
	for _, bad := range []string{"", "/abs", "..", "../x", "a/../../b"} {
		if _, got := safeEntryName(bad); got {
			t.Fatalf("safeEntryName(%q) accepted an escaping name", bad)
		}
	}
	// "./a" is accepted but rewritten, because tar's own reader would otherwise
	// hand the sandbox a path that is not what it appears to be.
	if got, _ := safeEntryName("./a"); got != "a" {
		t.Fatalf("safeEntryName(\"./a\") = %q, want \"a\"", got)
	}
}

// TestRelayTarForwardsThePayload: a well-formed upload arrives at the sandbox
// with its entries intact and its counters right.
func TestRelayTarForwardsThePayload(t *testing.T) {
	var body bytes.Buffer
	tw := tar.NewWriter(&body)
	if err := tw.WriteHeader(&tar.Header{Name: "data.bin", Mode: 0o644, Size: 5}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("hello")); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}

	var out bytes.Buffer
	res := relayTar(bytes.NewReader(body.Bytes()), &out)
	if res.err != nil {
		t.Fatalf("relayTar: %v", res.err)
	}
	if res.bytes != 5 || res.files != 1 {
		t.Fatalf("relayed %d bytes in %d files", res.bytes, res.files)
	}
	tr := tar.NewReader(&out)
	h, err := tr.Next()
	if err != nil {
		t.Fatalf("re-read: %v", err)
	}
	if h.Name != "data.bin" {
		t.Fatalf("entry name = %q", h.Name)
	}
}

// TestRelayTarRefusesAnEscape: the whole reason the API server re-emits the tar
// instead of piping it is to see the name before the data follows it.
func TestRelayTarRefusesAnEscape(t *testing.T) {
	var body bytes.Buffer
	tw := tar.NewWriter(&body)
	h := &tar.Header{Name: "../../etc/passwd", Mode: 0o644, Size: 3}
	if err := tw.WriteHeader(h); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write([]byte("x\n\n")); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()

	res := relayTar(bytes.NewReader(body.Bytes()), io.Discard)
	if res.err == nil {
		t.Fatal("an escaping entry was relayed")
	}
	if !strings.Contains(res.err.Error(), "escapes") {
		t.Fatalf("error = %v", res.err)
	}
}

func TestTransferPath(t *testing.T) {
	ok := httptest.NewRequestWithContext(context.Background(), "GET", "/x?path=/work/data.bin", http.NoBody)
	if got, err := transferPath(ok); err != nil || got != "/work/data.bin" {
		t.Fatalf("transferPath = %q, %v", got, err)
	}
	for _, bad := range []string{"", "work/x", "/work/../etc", "/work/./x", "/../x"} {
		r := httptest.NewRequestWithContext(context.Background(), "GET", "/x?path="+bad, http.NoBody)
		if _, err := transferPath(r); err == nil {
			t.Fatalf("transferPath accepted %q", bad)
		}
	}
}

func TestRelayTarSymlinkAndTypeValidation(t *testing.T) {
	makeTar := func(hdr *tar.Header) []byte {
		var buf bytes.Buffer
		tw := tar.NewWriter(&buf)
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if err := tw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}

	// Escaping symlinks and disallowed entry types must be rejected.
	for _, tc := range []struct {
		name string
		hdr  *tar.Header
	}{
		{"abs-symlink", &tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd"}},
		{"rel-escape-symlink", &tar.Header{Name: "sub/link", Typeflag: tar.TypeSymlink, Linkname: "../../etc/passwd"}},
		{"hardlink", &tar.Header{Name: "hard", Typeflag: tar.TypeLink, Linkname: "/etc/passwd"}},
		{"char-device", &tar.Header{Name: "dev", Typeflag: tar.TypeChar, Mode: 0o600}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			res := relayTar(bytes.NewReader(makeTar(tc.hdr)), io.Discard)
			if res.err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}

	// Safe relative symlink inside root is allowed.
	res := relayTar(bytes.NewReader(makeTar(&tar.Header{
		Name: "sub/link", Typeflag: tar.TypeSymlink, Linkname: "../target.txt",
	})), io.Discard)
	if res.err != nil {
		t.Fatalf("safe relative symlink rejected: %v", res.err)
	}

	// Chained symlink traversal across two entries must be rejected.
	var chained bytes.Buffer
	tw := tar.NewWriter(&chained)
	_ = tw.WriteHeader(&tar.Header{Name: "s1", Typeflag: tar.TypeSymlink, Linkname: "."})
	_ = tw.WriteHeader(&tar.Header{Name: "s1/escape", Typeflag: tar.TypeSymlink, Linkname: "../.."})
	_ = tw.Close()
	if res := relayTar(bytes.NewReader(chained.Bytes()), io.Discard); res.err == nil {
		t.Fatal("chained symlink traversal in relayTar was not rejected")
	}
}
