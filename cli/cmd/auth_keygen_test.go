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

package cmd

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestParseExpiry(t *testing.T) {
	now := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	if got, err := parseExpiry("24h", now); err != nil || !got.Equal(now.Add(24*time.Hour)) {
		t.Fatalf("duration = %v %v", got, err)
	}
	if got, err := parseExpiry("2027-01-01T00:00:00+08:00", now); err != nil || got.Hour() != 16 {
		t.Fatalf("rfc3339 = %v %v", got, err)
	}
	if _, err := parseExpiry("tomorrow", now); err == nil {
		t.Fatal("garbage expiry accepted")
	}
}

// TestKeygenSnippetLoadsIntoStore proves the printed entry is a valid keys.yaml
// item that authenticates the printed key with the requested scope.
func TestKeygenSnippetLoadsIntoStore(t *testing.T) {
	r, w, _ := os.Pipe()
	stdout := os.Stdout
	os.Stdout = w
	root := newAuthKeygen(&ui.Attributes{Output: "json"})
	root.SetArgs([]string{"--user", "acme", "--namespaces", "ext-acme", "--qps", "10", "--expires-at", "720h"})
	err := root.Execute()
	_ = w.Close()
	os.Stdout = stdout
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 1<<16)
	n, _ := r.Read(raw)
	out := string(raw[:n])

	key := between(out, `"apiKey": "`, `"`)
	snippet := strings.ReplaceAll(between(out, `"yaml": "`, `"`+"\n"), `\n`, "\n")
	snippet = strings.ReplaceAll(snippet, `\"`, `"`)
	if !strings.HasPrefix(key, "kp_sk_") || snippet == "" {
		t.Fatalf("unexpected keygen output: %s", out)
	}
	path := filepath.Join(t.TempDir(), "keys.yaml")
	doc := "keys:\n" + indent(snippet)
	if err := os.WriteFile(path, []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := identity.Load(path)
	if err != nil {
		t.Fatalf("load %s: %v\n%s", path, err, doc)
	}
	p, err := st.Authenticate(key)
	if err != nil || !p.AllowsNamespace("ext-acme") || p.AllowsNamespace("team-a") || p.RateLimit.QPS != 10 {
		t.Fatalf("principal = %+v %v", p, err)
	}
}

func TestKeygenWithScopesLoadsIntoStore(t *testing.T) {
	r, w, _ := os.Pipe()
	stdout := os.Stdout
	os.Stdout = w
	root := newAuthKeygen(&ui.Attributes{Output: "json"})
	root.SetArgs([]string{"--user", "acme-metrics", "--namespaces", "ext-acme", "--scopes", "metrics:read"})
	err := root.Execute()
	_ = w.Close()
	os.Stdout = stdout
	if err != nil {
		t.Fatal(err)
	}
	raw := make([]byte, 1<<16)
	n, _ := r.Read(raw)
	out := string(raw[:n])

	key := between(out, `"apiKey": "`, `"`)
	snippet := strings.ReplaceAll(between(out, `"yaml": "`, `"`+"\n"), `\n`, "\n")
	snippet = strings.ReplaceAll(snippet, `\"`, `"`)
	path := filepath.Join(t.TempDir(), "keys.yaml")
	if err := os.WriteFile(path, []byte("keys:\n"+indent(snippet)), 0o600); err != nil {
		t.Fatal(err)
	}
	st, err := identity.Load(path)
	if err != nil {
		t.Fatalf("load scoped key: %v", err)
	}
	p, err := st.Authenticate(key)
	if err != nil || !p.HasRestrictedScopes() || !p.AllowsScope("metrics:read") || p.AllowsScope("files:rw") {
		t.Fatalf("scoped principal = %+v %v", p, err)
	}
}

func between(s, start, end string) string {
	i := strings.Index(s, start)
	if i < 0 {
		return ""
	}
	s = s[i+len(start):]
	if j := strings.Index(s, end); j >= 0 {
		return s[:j]
	}
	return s
}

func indent(s string) string {
	lines := strings.Split(strings.TrimRight(s, "\n"), "\n")
	for i := range lines {
		lines[i] = "  " + lines[i]
	}
	return strings.Join(lines, "\n") + "\n"
}
