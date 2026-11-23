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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

func runCLIJSON(t *testing.T, args ...string) (map[string]any, error) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	type res struct {
		raw []byte
		err error
	}
	done := make(chan res, 1)
	go func() {
		raw, err := io.ReadAll(read)
		done <- res{raw: raw, err: err}
	}()

	saved := os.Stdout
	os.Stdout = write
	root := NewRoot(&ui.Attributes{})
	root.SetArgs(append([]string{"-o", "json"}, args...))
	execErr := root.Execute()
	os.Stdout = saved
	_ = write.Close()
	got := <-done
	_ = read.Close()
	if got.err != nil {
		t.Fatal(got.err)
	}
	var out map[string]any
	if len(got.raw) > 0 {
		if err := json.Unmarshal(got.raw, &out); err != nil {
			t.Fatalf("unmarshal %s: %v", string(got.raw), err)
		}
	}
	return out, execErr
}

func TestConfigContextCommands(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv(ui.EnvConfig, cfgPath)
	t.Setenv(ui.EnvServer, "")
	t.Setenv("KP_API_URL", "")
	t.Setenv(ui.EnvHubURL, "")
	t.Setenv(ui.EnvAPIKey, "")
	t.Setenv(ui.EnvCluster, "")
	t.Setenv(ui.EnvWorkspace, "")
	t.Setenv(ui.EnvContext, "")

	// First set-context becomes currentContext automatically.
	out, err := runCLIJSON(t, "config", "set-context", "bj-gpu", "--server", "https://bj.example", "--api-key", "kp_sk_bj", "--workspace", "team-a")
	if err != nil {
		t.Fatalf("set-context bj-gpu: %v", err)
	}
	if out["name"] != "bj-gpu" || out["current"] != true || out["hasAPIKey"] != true || out["serverURL"] != "https://bj.example" {
		t.Fatalf("set-context bj-gpu out = %+v", out)
	}

	// Second set-context with legacy hidden --hub alias and --use still works and saves serverURL.
	out, err = runCLIJSON(t, "config", "set-context", "sh-gpu", "--hub", "https://sh.example", "--api-key", "kp_sk_sh", "--use")
	if err != nil {
		t.Fatalf("set-context sh-gpu: %v", err)
	}
	if out["current"] != true || out["serverURL"] != "https://sh.example" {
		t.Fatalf("expected sh-gpu to be current: %+v", out)
	}

	// get-contexts returns both sorted.
	out, err = runCLIJSON(t, "config", "get-contexts")
	if err != nil {
		t.Fatalf("get-contexts: %v", err)
	}
	if out["currentContext"] != "sh-gpu" || out["total"] != float64(2) {
		t.Fatalf("get-contexts = %+v", out)
	}

	// use-context switches back to bj-gpu.
	out, err = runCLIJSON(t, "config", "use-context", "bj-gpu")
	if err != nil {
		t.Fatalf("use-context bj-gpu: %v", err)
	}
	if out["currentContext"] != "bj-gpu" {
		t.Fatalf("use-context out = %+v", out)
	}

	// current-context respects --context override without mutating file.
	out, err = runCLIJSON(t, "--context", "sh-gpu", "config", "current-context")
	if err != nil {
		t.Fatalf("current-context override: %v", err)
	}
	if out["currentContext"] != "sh-gpu" {
		t.Fatalf("override current-context = %+v", out)
	}

	// delete-context removes active context and clears currentContext.
	out, err = runCLIJSON(t, "config", "delete-context", "bj-gpu")
	if err != nil {
		t.Fatalf("delete-context: %v", err)
	}
	if out["deleted"] != true || out["currentContext"] != "" {
		t.Fatalf("delete-context = %+v", out)
	}

	// use-context on unknown name fails.
	if _, err := runCLIJSON(t, "config", "use-context", "missing"); err == nil {
		t.Fatal("expected error for missing context")
	}
}

func TestMultiContextRouting(t *testing.T) {
	newStandaloneStub := func(clusterName, expectedKey string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+expectedKey {
				http.Error(w, `{"code":"UNAUTHORIZED","message":"bad key"}`, http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/api/v1/clusters":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"items": []map[string]any{
						{"name": clusterName, "connectMode": "Local", "connected": true},
					},
				})
			default:
				http.NotFound(w, r)
			}
		}))
	}

	bjSrv := newStandaloneStub("gpu-bj-1", "kp_sk_bj")
	defer bjSrv.Close()
	shSrv := newStandaloneStub("gpu-sh-1", "kp_sk_sh")
	defer shSrv.Close()

	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv(ui.EnvConfig, cfgPath)
	t.Setenv(ui.EnvServer, "")
	t.Setenv("KP_API_URL", "")
	t.Setenv(ui.EnvHubURL, "")
	t.Setenv(ui.EnvAPIKey, "")
	t.Setenv(ui.EnvCluster, "")
	t.Setenv(ui.EnvWorkspace, "")
	t.Setenv(ui.EnvContext, "")

	if _, err := runCLIJSON(t, "config", "set-context", "bj", "--server", bjSrv.URL, "--api-key", "kp_sk_bj"); err != nil {
		t.Fatalf("set-context bj: %v", err)
	}
	if _, err := runCLIJSON(t, "config", "set-context", "sh", "--server", shSrv.URL, "--api-key", "kp_sk_sh"); err != nil {
		t.Fatalf("set-context sh: %v", err)
	}

	// Default context is bj.
	out, err := runCLIJSON(t, "cluster", "list")
	if err != nil {
		t.Fatalf("cluster list (bj default): %v", err)
	}
	items, _ := out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "gpu-bj-1" {
		t.Fatalf("default context clusters = %+v", out)
	}

	// Per-command --context sh hits shSrv with sh API key.
	out, err = runCLIJSON(t, "--context", "sh", "cluster", "list")
	if err != nil {
		t.Fatalf("cluster list (--context sh): %v", err)
	}
	items, _ = out["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["name"] != "gpu-sh-1" {
		t.Fatalf("--context sh clusters = %+v", out)
	}

	// Unknown --context fails fast before hitting any server.
	if _, err := runCLIJSON(t, "--context", "unknown", "cluster", "list"); err == nil {
		t.Fatal("expected error for unknown --context")
	}
}
