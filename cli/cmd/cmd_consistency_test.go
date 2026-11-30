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
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestUniversalGetDescribeDeleteUseDiscoveredKinds(t *testing.T) {
	var seen []string
	var headers []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		headers = append(headers, r.Header.Get("X-Kubeport-Namespace"))
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/kinds" {
			_, _ = io.WriteString(w, `{"items":[`+
				`{"kind":"Pod","group":"","version":"v1","plural":"pods","singular":"pod","namespaced":true},`+
				`{"kind":"DevBox","group":"devbox.scclabs.dev","version":"v1alpha1","plural":"devboxes","singular":"devbox","namespaced":true},`+
				`{"kind":"Workspace","group":"workspace.scclabs.dev","version":"v1alpha1","plural":"workspaces","singular":"workspace","namespaced":false}`+
				`]}`)
			return
		}
		_, _ = io.WriteString(w, `{"metadata":{"name":"box-1","namespace":"acme"}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "acme", Output: "json"}

	getNS := NewGetCommand(a)
	getNS.SetArgs([]string{"devbox", "box-1"})
	if err := getNS.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("get devbox: %v", err)
	}

	getAll := NewGetCommand(a)
	getAll.SetArgs([]string{"devbox", "--all-namespaces", "-l", "team=ml"})
	if err := getAll.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("get devbox -A: %v", err)
	}

	getCluster := NewGetCommand(a)
	getCluster.SetArgs([]string{"workspaces", "acme"})
	if err := getCluster.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("get workspaces: %v", err)
	}

	descCmd := NewDescribeCommand(a)
	descCmd.SetArgs([]string{"pod/worker-0"})
	if err := descCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("describe pod/worker-0: %v", err)
	}

	delCmd := NewDeleteCommand(a)
	delCmd.SetArgs([]string{"devbox", "box-1"})
	if err := delCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("delete devbox: %v", err)
	}

	want := []string{
		"GET /v1/kinds",
		"GET /v1/namespaces/acme/devboxes/box-1",
		"GET /v1/kinds",
		"GET /v1/devboxes?labelSelector=team%3Dml",
		"GET /v1/kinds",
		"GET /v1/workspaces/acme",
		"GET /v1/kinds",
		"GET /v1/namespaces/acme/pods/worker-0",
		"GET /v1/kinds",
		"DELETE /v1/namespaces/acme/devboxes/box-1",
	}
	if len(seen) != len(want) {
		t.Fatalf("seen = %+v, want %+v", seen, want)
	}
	for i := range want {
		if seen[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, seen[i], want[i])
		}
		if headers[i] != "acme" {
			t.Fatalf("header[%d] X-Kubeport-Namespace = %q, want acme", i, headers[i])
		}
	}
}

func TestLogsAndExecRoutingAndPayloads(t *testing.T) {
	var seen []string
	var execBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		if r.URL.Path == "/v1/kinds" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"items":[`+
				`{"kind":"Pod","group":"","version":"v1","plural":"pods","singular":"pod","namespaced":true},`+
				`{"kind":"TrainJob","group":"train.scclabs.dev","version":"v1alpha1","plural":"trainjobs","singular":"trainjob","namespaced":true}`+
				`]}`)
			return
		}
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
	logsCmd.SetArgs([]string{"trainjob/job-1", "--tail", "25", "--rank", "0", "-c", "trainer"})
	if err := logsCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("logs: %v", err)
	}
	if !strings.Contains(logBuf.String(), "epoch 1 loss=0.42") {
		t.Fatalf("unexpected log output: %q", logBuf.String())
	}

	execCmd := NewExecCommand(a)
	execCmd.SetArgs([]string{"trainjob", "job-1", "--rank", "2", "--", "nvidia-smi", "-q"})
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
		"GET /v1/kinds",
		"GET /v1/namespaces/team-a/trainjobs/job-1:logs?container=trainer&rank=0&tailLines=25",
		"GET /v1/kinds",
		"POST /v1/namespaces/team-a/trainjobs/job-1:exec",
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

func TestApplyMultiDocYAMLAndWaitPolling(t *testing.T) {
	var applyBody string
	var applyCT string
	var polls atomic.Int32
	var seen []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/acme/apply":
			applyCT = r.Header.Get("Content-Type")
			b, _ := io.ReadAll(r.Body)
			applyBody = string(b)
			_, _ = io.WriteString(w, `{"items":[{"kind":"Pod","metadata":{"name":"p1","namespace":"acme"},"status":{"phase":"Pending"}}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/kinds":
			_, _ = io.WriteString(w, `{"items":[{"kind":"Pod","group":"","version":"v1","plural":"pods","singular":"pod","namespaced":true}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/acme/pods/p1":
			if polls.Add(1) >= 1 {
				_, _ = io.WriteString(w, `{"kind":"Pod","metadata":{"name":"p1","namespace":"acme"},"status":{"phase":"Running"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"kind":"Pod","metadata":{"name":"p1","namespace":"acme"},"status":{"phase":"Pending"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	manifestPath := filepath.Join(dir, "pod.yaml")
	if err := os.WriteFile(manifestPath, []byte("apiVersion: v1\nkind: Pod\nmetadata:\n  name: p1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	a := &ui.Attributes{
		ServerURL: srv.URL,
		APIKey:    "kp_test",
		Namespace: "acme",
		Output:    "json",
		Wait:      true,
		Timeout:   ui.Duration{Duration: 5 * time.Second},
	}
	c := NewApplyCommand(a)
	c.SetArgs([]string{"-f", manifestPath})
	if err := c.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("apply --wait: %v", err)
	}
	if applyCT != "application/yaml" || !strings.Contains(applyBody, "name: p1") {
		t.Fatalf("unexpected apply request CT=%q body=%q", applyCT, applyBody)
	}
	if len(seen) < 3 || seen[0] != "POST /v1/namespaces/acme/apply" || seen[2] != "GET /v1/namespaces/acme/pods/p1" {
		t.Fatalf("unexpected apply/wait calls: %+v", seen)
	}
}

func TestClusterCommandsOmitCapacityAndAuthConfigRespectNamespace(t *testing.T) {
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

	// Verify config set-context -n persists Namespace cleanly.
	cfgCmd := NewConfigCommand(&ui.Attributes{Output: "json"})
	cfgCmd.SetArgs([]string{"set-context", "dev", "--server", srv.URL, "--api-key", "kp_test", "-n", "team-ns", "--use"})
	if err := cfgCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("config set-context: %v", err)
	}
	cfg, err := ui.LoadConfig()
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

func TestDomainSubcommandsAndVersionPath(t *testing.T) {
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
		case "/v1/namespaces/acme/volumes":
			_, _ = io.WriteString(w, `{"name":"vol-1","namespace":"acme","state":"Active"}`)
		case "/v1/namespaces/acme/devboxes":
			_, _ = io.WriteString(w, `{"name":"box-1","namespace":"acme","instanceType":"cpu-2c7g"}`)
		case "/v1/namespaces/acme/inferenceservices/qwen-svc":
			_, _ = io.WriteString(w, `{"name":"qwen-svc","namespace":"acme","desiredReplicas":1}`)
		case "/v1/namespaces/acme/devboxes/box-1:diagnose":
			_, _ = io.WriteString(w, `{"kind":"DevBox","name":"box-1","namespace":"acme","phase":"Running"}`)
		case "/v1/raw/namespaces/acme/devboxes":
			_, _ = io.WriteString(w, `{"items":[]}`)
		case "/v1/kinds":
			_, _ = io.WriteString(w, `{"items":[{"kind":"DevBox","group":"devbox.scclabs.dev","version":"v1alpha1","plural":"devboxes","singular":"devbox","namespaced":true}]}`)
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
		{func() error {
			c := NewCapabilitiesCommand(a)
			c.SetArgs(nil)
			return c.ExecuteContext(t.Context())
		}, "capabilities"},
		{func() error { c := NewTypesCommand(a); c.SetArgs(nil); return c.ExecuteContext(t.Context()) }, "types"},
		{func() error {
			c := NewVolumeCommand(a)
			c.SetArgs([]string{"create", "vol-1", "--size", "10Gi"})
			return c.ExecuteContext(t.Context())
		}, "volume create"},
		{func() error {
			c := NewDevBoxCommand(a)
			c.SetArgs([]string{"create", "box-1", "--image", "ubuntu:24.04", "--instance-type", "cpu-2c7g"})
			return c.ExecuteContext(t.Context())
		}, "devbox create"},
		{func() error {
			c := NewInferCommand(a)
			c.SetArgs([]string{"get", "qwen-svc"})
			return c.ExecuteContext(t.Context())
		}, "infer get"},
		{func() error {
			c := NewDiagnoseCommand(a)
			c.SetArgs([]string{"devbox/box-1"})
			return c.ExecuteContext(t.Context())
		}, "diagnose"},
		{func() error {
			c := NewRawCommand(a)
			c.SetArgs([]string{"get", "devbox"})
			return c.ExecuteContext(t.Context())
		}, "raw get"},
	} {
		if err := run.cmd(); err != nil {
			t.Fatalf("%s: %v", run.desc, err)
		}
	}

	if seen[0] != "GET /v1/version" {
		t.Fatalf("expected GET /v1/version, got %s", seen[0])
	}
	wantSuffix := "GET /v1/raw/namespaces/acme/devboxes"
	if seen[len(seen)-1] != wantSuffix {
		t.Fatalf("last call = %s, want %s", seen[len(seen)-1], wantSuffix)
	}
}
