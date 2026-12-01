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
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestLogsAndExecRoutingAndPayloads(t *testing.T) {
	var seen []string
	var execBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		if strings.HasSuffix(r.URL.Path, ":logs") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "epoch 1 loss=0.42\n")
			return
		}
		if strings.HasSuffix(r.URL.Path, ":exec") {
			_ = json.NewDecoder(r.Body).Decode(&execBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"stdout":"ok\n","stderr":"","exitCode":0}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "team-a", Output: "json"}

	var logBuf bytes.Buffer
	logsCmd := NewLogsCommand(a)
	logsCmd.SetOut(&logBuf)
	logsCmd.SetArgs([]string{"traintask", "job-1", "--tail", "25", "--rank", "0", "-c", "trainer"})
	if err := logsCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("logs: %v", err)
	}
	if !strings.Contains(logBuf.String(), "epoch 1 loss=0.42") {
		t.Fatalf("unexpected log output: %q", logBuf.String())
	}

	execCmd := NewExecCommand(a)
	execCmd.SetArgs([]string{"traintask", "job-1", "--rank", "2", "--", "nvidia-smi", "-q"})
	if err := execCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("exec: %v", err)
	}
	if execBody["rank"] != float64(2) {
		t.Fatalf("execBody rank = %v, want 2", execBody["rank"])
	}
	if cmds, _ := execBody["command"].([]any); len(cmds) != 2 || cmds[0] != "nvidia-smi" || cmds[1] != "-q" {
		t.Fatalf("execBody command = %v", execBody["command"])
	}

	want := []string{
		"GET /v1/namespaces/team-a/traintasks/job-1:logs?container=trainer&rank=0&tailLines=25",
		"POST /v1/namespaces/team-a/traintasks/job-1:exec",
	}
	if len(seen) != len(want) {
		t.Fatalf("seen = %+v, want %+v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, seen[i], want[i])
		}
	}
}

func TestClusterCommandsAndAuthLoginPersistNamespace(t *testing.T) {
	t.Setenv(ui.EnvConfig, filepath.Join(t.TempDir(), "config.yaml"))

	var paths []string
	var stsBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/sts/token" {
			_ = json.NewDecoder(r.Body).Decode(&stsBody)
			_, _ = io.WriteString(w, `{"access_token":"jwt_tok"}`)
			return
		}
		_, _ = io.WriteString(w, `{"cluster":{"name":"local","ready":true}}`)
	}))
	defer srv.Close()

	clRoot := NewClusterCommand(&ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "acme", Output: "json"})
	if sub, _, err := clRoot.Find([]string{"capacity"}); err == nil && sub != nil && sub.Name() == "capacity" {
		t.Fatalf("cluster capacity should have been removed")
	}
	clRoot.SetArgs([]string{"status"})
	if err := clRoot.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("cluster status: %v", err)
	}
	if len(paths) != 1 || paths[0] != "GET /v1/namespaces/acme/overview" {
		t.Fatalf("cluster status paths = %+v, want [GET /v1/namespaces/acme/overview]", paths)
	}

	// Verify auth login -n persists Namespace cleanly.
	loginCmd := NewAuthCommand(&ui.Attributes{Namespace: "login-ns", Output: "json"})
	loginCmd.SetArgs([]string{"login", "--server", srv.URL, "--api-key", "kp_test"})
	if err := loginCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("auth login: %v", err)
	}
	cfg, err := ui.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Namespace != "login-ns" {
		t.Fatalf("saved config Namespace = %q, want login-ns", cfg.Namespace)
	}

	// Verify config set-context -n persists Namespace cleanly.
	cfgCmd := NewConfigCommand(&ui.Attributes{Output: "json"})
	cfgCmd.SetArgs([]string{"set-context", "dev", "--server", srv.URL, "--api-key", "kp_test", "-n", "team-ns", "--use"})
	if err := cfgCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("config set-context: %v", err)
	}
	cfg, err = ui.LoadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Contexts["dev"] == nil || cfg.Contexts["dev"].Namespace != "team-ns" {
		t.Fatalf("saved context = %+v, want Namespace=team-ns", cfg.Contexts["dev"])
	}

	// Verify auth sts sends both namespace and workspace.
	stsCmd := NewAuthCommand(&ui.Attributes{Output: "json"})
	stsCmd.SetArgs([]string{"sts", "--audience", "ssh-gateway"})
	if err := stsCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("auth sts: %v", err)
	}
	if stsBody["namespace"] != "team-ns" || stsBody["workspace"] != "team-ns" {
		t.Fatalf("sts body = %+v, want namespace/workspace=team-ns", stsBody)
	}
}

func TestManagementSubcommandsAndVersionPath(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/version":
			_, _ = io.WriteString(w, `{"version":"dev","brand":"kubeport"}`)
		case "/v1/capabilities":
			_, _ = io.WriteString(w, `{"cluster":"local","modules":{},"features":{},"defaults":{}}`)
		case "/v1/namespaces/acme/instancetypes":
			_, _ = io.WriteString(w, `{"items":[],"total":0}`)
		case "/v1/namespaces/acme/storageclasses":
			_, _ = io.WriteString(w, `{"items":[],"total":0}`)
		case "/v1/namespaces/acme/volumes:file-session":
			_, _ = io.WriteString(w, `{"namespace":"acme","accessToken":"tok","tokenType":"Bearer"}`)
		case "/v1/namespaces/acme/volumes/data:diagnose":
			_, _ = io.WriteString(w, `{"kind":"Volume","name":"data","namespace":"acme","phase":"Bound"}`)
		case "/v1/namespaces/acme/devboxes/box-1:diagnose":
			_, _ = io.WriteString(w, `{"kind":"DevBox","name":"box-1","namespace":"acme","phase":"Running"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "acme", Output: "json"}

	for _, run := range []struct {
		cmd  func() error
		desc string
	}{
		{func() error { c := NewVersionCommand(a); c.SetArgs(nil); return c.ExecuteContext(t.Context()) }, "version"},
		{func() error { c := NewCapabilitiesCommand(a); c.SetArgs(nil); return c.ExecuteContext(t.Context()) }, "capabilities"},
		{func() error { c := NewTypesCommand(a); c.SetArgs(nil); return c.ExecuteContext(t.Context()) }, "types"},
		{func() error { c := NewStorageClassCommand(a); c.SetArgs(nil); return c.ExecuteContext(t.Context()) }, "storageclass"},
		{func() error {
			c := NewVolumeCommand(a)
			c.SetArgs([]string{"session"})
			return c.ExecuteContext(t.Context())
		}, "volume session"},
		{func() error {
			c := NewVolumeCommand(a)
			c.SetArgs([]string{"diagnose", "data"})
			return c.ExecuteContext(t.Context())
		}, "volume diagnose"},
		{func() error {
			c := NewDiagnoseCommand(a)
			c.SetArgs([]string{"devbox/box-1"})
			return c.ExecuteContext(t.Context())
		}, "diagnose"},
	} {
		if err := run.cmd(); err != nil {
			t.Fatalf("%s: %v", run.desc, err)
		}
	}

	if seen[0] != "GET /v1/version" {
		t.Fatalf("expected GET /v1/version, got %s", seen[0])
	}
	wantSuffix := "GET /v1/namespaces/acme/devboxes/box-1:diagnose"
	if seen[len(seen)-1] != wantSuffix {
		t.Fatalf("last call = %s, want %s", seen[len(seen)-1], wantSuffix)
	}
}
