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

// TestWorkspaceFlagReachesEveryRequest pins that `--workspace` forwards
// X-Kubeport-Workspace on every request in one invocation.
func TestWorkspaceFlagReachesEveryRequest(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws := r.Header.Get("X-Kubeport-Workspace")
		if got := r.Header.Get("Authorization"); got != "Bearer kp_test" {
			http.Error(w, `{"code":"UNAUTHENTICATED"}`, http.StatusUnauthorized)
			return
		}
		seen = append(seen, ws)
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"items":[{"name":"%s-only","gpu":8}],"total":1}`, ws)
	}))
	defer srv.Close()

	// A config file of its own, so a developer's ~/.kubeport/config.yaml cannot
	// decide what this test is talking to.
	t.Setenv(ui.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))

	for _, ws := range []string{"team-a", "team-b"} {
		seen = nil
		out := runKPCTL(t, srv.URL,
			"workspace", "instancetypes", "--workspace", ws, "-o", "json")
		if len(seen) == 0 || seen[0] != ws {
			t.Fatalf("--workspace %s: server saw workspaces %v", ws, seen)
		}
		if !strings.Contains(out, ws+"-only") {
			t.Fatalf("--workspace %s: output %q does not come from that workspace", ws, out)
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
