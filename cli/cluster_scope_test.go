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

package cli

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

// TestWorkspaceFlagReachesEveryRequest pins that `--workspace` and `-n/--namespace`
// forward X-Kubeport-Workspace and X-Kubeport-Namespace headers and target `/v1/namespaces/<ns>/...`.
func TestWorkspaceFlagReachesEveryRequest(t *testing.T) {
	var seen []string
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws := r.Header.Get("X-Kubeport-Workspace")
		ns := r.Header.Get("X-Kubeport-Namespace")
		if got := r.Header.Get("Authorization"); got != "Bearer kp_test" {
			http.Error(w, `{"code":"UNAUTHENTICATED"}`, http.StatusUnauthorized)
			return
		}
		if ws != ns {
			http.Error(w, fmt.Sprintf(`{"code":"HEADER_MISMATCH","message":"workspace=%q namespace=%q"}`, ws, ns), http.StatusBadRequest)
			return
		}
		seen = append(seen, ws)
		paths = append(paths, r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/kinds" {
			_, _ = io.WriteString(w, `{"items":[{"kind":"Pod","group":"","version":"v1","plural":"pods","singular":"pod","namespaced":true}]}`)
			return
		}
		fmt.Fprintf(w, `{"items":[{"name":"%s-pod","namespace":%q}],"total":1}`, ws, ns)
	}))
	defer srv.Close()

	// A config file of its own, so a developer's ~/.kubeport/config.yaml cannot
	// decide what this test is talking to.
	t.Setenv(ui.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))

	for _, tc := range []struct {
		flag string
		ns   string
	}{
		{flag: "--workspace", ns: "team-a"},
		{flag: "-n", ns: "team-b"},
	} {
		seen = nil
		paths = nil
		out := runKPCTL(t, srv.URL,
			"get", "pods", tc.flag, tc.ns, "-o", "json")
		if len(seen) < 2 || seen[0] != tc.ns || seen[1] != tc.ns {
			t.Fatalf("%s %s: server saw namespaces %v", tc.flag, tc.ns, seen)
		}
		wantPath := "/v1/namespaces/" + tc.ns + "/pods"
		if paths[len(paths)-1] != wantPath {
			t.Fatalf("%s %s: path = %q, want %q", tc.flag, tc.ns, paths[len(paths)-1], wantPath)
		}
		if !strings.Contains(out, tc.ns+"-pod") {
			t.Fatalf("%s %s: output %q does not come from that namespace", tc.flag, tc.ns, out)
		}
	}
}

// runKPCTL executes one kpctl invocation against the API server and returns what it
// printed on stdout.
func runKPCTL(t *testing.T, serverURL string, args ...string) string {
	t.Helper()
	attrs := &ui.Attributes{}
	root := NewRoot(attrs)
	root.SetArgs(append(args, "--server", serverURL, "--api-key", "kp_test"))

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	execErr := root.Execute()
	os.Stdout = stdout
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	_ = r.Close()
	if execErr != nil {
		t.Fatalf("kpctl %v: %v (stdout %s)", args, execErr, out)
	}
	return string(out)
}
