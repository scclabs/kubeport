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
	"archive/tar"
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

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestLoadManifestPreservesMetadataName(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "job.yaml")
	raw := `apiVersion: train.scclabs.dev/v1alpha1
kind: TrainJob
metadata:
  name: my-train-job
spec:
  workspace: acme
  nodes: 2
`
	if err := os.WriteFile(p, []byte(raw), 0o600); err != nil {
		t.Fatalf("write manifest: %v", err)
	}
	got, err := loadManifest(p)
	if err != nil {
		t.Fatalf("loadManifest: %v", err)
	}
	if got["name"] != "my-train-job" {
		t.Fatalf("name = %v, want my-train-job", got["name"])
	}
	if got["workspace"] != "acme" {
		t.Fatalf("workspace = %v, want acme", got["workspace"])
	}
}

func TestWriteLocalTarDirectory(t *testing.T) {
	root := filepath.Join(t.TempDir(), "weights")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o750); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "a.txt"), []byte("hello"), 0o600); err != nil {
		t.Fatalf("write a.txt: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "sub", "b.txt"), []byte("world"), 0o600); err != nil {
		t.Fatalf("write b.txt: %v", err)
	}

	var buf bytes.Buffer
	if err := writeLocalTar(&buf, root, "weights"); err != nil {
		t.Fatalf("writeLocalTar: %v", err)
	}

	tr := tar.NewReader(&buf)
	files := map[string]string{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar next: %v", err)
		}
		if hdr.Typeflag == tar.TypeReg {
			b, err := io.ReadAll(tr)
			if err != nil {
				t.Fatalf("read tar entry %s: %v", hdr.Name, err)
			}
			files[hdr.Name] = string(b)
		}
	}
	if files["weights/a.txt"] != "hello" || files["weights/sub/b.txt"] != "world" {
		t.Fatalf("unexpected tar contents: %+v", files)
	}
}

func TestImageCommandsUseClusterImagesAndWaitReadsStatusPhase(t *testing.T) {
	var paths []string
	var postBody map[string]any
	var polls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/imagebuilds":
			_ = json.NewDecoder(r.Body).Decode(&postBody)
			_, _ = io.WriteString(w, `{"metadata":{"name":"b1"},"status":{"phase":"Pending"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/imagebuilds/b1":
			if polls.Add(1) >= 1 {
				_, _ = io.WriteString(w, `{"metadata":{"name":"b1"},"status":{"phase":"Succeeded"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"metadata":{"name":"b1"},"status":{"phase":"Running"}}`)
		default:
			_, _ = io.WriteString(w, `{"items":[]}`)
		}
	}))
	defer srv.Close()

	a := &ui.Attributes{
		ServerURL:      srv.URL,
		APIKey:         "kp_test",
		Workspace:      "acme",
		Output:         "json",
		IdempotencyKey: "idem-1",
		Wait:           true,
		Timeout:        ui.Duration{Duration: 5 * time.Second},
	}

	listCmd := NewImageCommand(a)
	listCmd.SetArgs([]string{"list", "--scope", "devbox"})
	if err := listCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("image list: %v", err)
	}

	inspectCmd := NewImageCommand(a)
	inspectCmd.SetArgs([]string{"inspect", "pytorch-2.4"})
	if err := inspectCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("image inspect: %v", err)
	}

	buildCmd := NewImageCommand(a)
	buildCmd.SetArgs([]string{"build", "reg/img:v1", "--name", "b1", "--context", "https://git.example/r.git"})
	if err := buildCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("image build --wait: %v", err)
	}

	if paths[0] != "GET /v1/clusterimages?scope=devbox" {
		t.Fatalf("image list path = %q, want GET /v1/clusterimages?scope=devbox", paths[0])
	}
	if paths[1] != "GET /v1/clusterimages/pytorch-2.4" {
		t.Fatalf("image inspect path = %q, want GET /v1/clusterimages/pytorch-2.4", paths[1])
	}
	if _, leaked := postBody["idempotencyKey"]; leaked {
		t.Fatalf("idempotencyKey must not be injected into request body: %+v", postBody)
	}
	if postBody["name"] != "b1" || postBody["workspace"] != "acme" {
		t.Fatalf("image build body missing name/workspace: %+v", postBody)
	}
}

func TestWorkspaceQuotaQueuesAndUse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"spec":{"quota":{"gpu":8}},"status":{"used":2}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Output: "json"}

	useCmd := NewWorkspaceCommand(a)
	useCmd.SetArgs([]string{"use", "acme"})
	if err := useCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("workspace use: %v", err)
	}
	cfg, err := ui.LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}
	if cfg.Workspace != "acme" {
		t.Fatalf("saved workspace = %q, want acme", cfg.Workspace)
	}

	quotaCmd := NewWorkspaceCommand(a)
	quotaCmd.SetArgs([]string{"quota", "acme"})
	if err := quotaCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("workspace quota: %v", err)
	}

	queuesCmd := NewWorkspaceCommand(a)
	queuesCmd.SetArgs([]string{"queues"})
	if err := queuesCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("workspace queues: %v", err)
	}

	if len(paths) != 2 || paths[0] != "GET /v1/workspaces/acme" || paths[1] != "GET /v1/workspaces/acme" {
		t.Fatalf("unexpected workspace paths: %+v", paths)
	}
}

func TestDevBoxDeleteLogsAndTrainGet(t *testing.T) {
	var paths []string
	var execBody map[string]any
	var stackBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.Method+" "+r.URL.RequestURI())
		if strings.HasSuffix(r.URL.Path, ":exec") {
			_ = json.NewDecoder(r.Body).Decode(&execBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"stdout":"","stderr":"","exitCode":0}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, ":dumpStacks") {
			_ = json.NewDecoder(r.Body).Decode(&stackBody)
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"job":"job-1","collected":1,"failed":0,`+
				`"groups":[{"stack":"Thread 1 (idle)","ranks":[0,1]}]}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/logs") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok log line\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"metadata":{"name":"box-1"}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Output: "json"}

	delCmd := NewDevboxCommand(a)
	delCmd.SetArgs([]string{"delete", "box-1"})
	if err := delCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("devbox delete: %v", err)
	}

	logsCmd := NewDevboxCommand(a)
	logsCmd.SetArgs([]string{"logs", "box-1", "--tail", "25"})
	if err := logsCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("devbox logs: %v", err)
	}

	trainCmd := NewTrainCommand(a)
	if sub, _, err := trainCmd.Find([]string{"exec"}); err != nil || sub == nil {
		t.Fatalf("train exec should be registered: %v", err)
	}
	trainCmd.SetArgs([]string{"get", "job-1"})
	if err := trainCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("train get: %v", err)
	}

	execCmd := NewTrainCommand(a)
	execCmd.SetArgs([]string{"exec", "job-1", "--rank", "2", "--", "nvidia-smi", "-q"})
	if err := execCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("train exec: %v", err)
	}
	if got, want := execBody["rank"], float64(2); got != want {
		t.Fatalf("exec body rank = %v, want %v", got, want)
	}
	if cmds, _ := execBody["command"].([]any); len(cmds) != 2 || cmds[0] != "nvidia-smi" || cmds[1] != "-q" {
		t.Fatalf("exec body command = %v, want [nvidia-smi -q]", execBody["command"])
	}

	// dumpstacks is the whole-job half of the same story: exec asks one rank,
	// this asks every rank and lets the server fold the answers together.
	stackCmd := NewTrainCommand(a)
	stackCmd.SetArgs([]string{"dumpstacks", "job-1", "--ranks", "0, 7", "--timeout", "20s",
		"--", "py-spy", "dump", "--pid", "1"})
	if err := stackCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("train dumpstacks: %v", err)
	}
	if ranks, _ := stackBody["ranks"].([]any); len(ranks) != 2 || ranks[0] != float64(0) || ranks[1] != float64(7) {
		t.Fatalf("dumpstacks body ranks = %v, want [0 7]", stackBody["ranks"])
	}
	// The sampler travels as a command, not as a flag the server has to know
	// about: an image without py-spy is reached with its own tool instead.
	if cmds, _ := stackBody["command"].([]any); len(cmds) != 4 || cmds[0] != "py-spy" {
		t.Fatalf("dumpstacks body command = %v, want the sampler", stackBody["command"])
	}
	// --timeout is a duration on the client and whole seconds on the wire.
	if got, want := stackBody["timeoutSeconds"], float64(20); got != want {
		t.Fatalf("dumpstacks body timeoutSeconds = %v, want %v", got, want)
	}

	want := []string{
		"DELETE /v1/devboxes/box-1",
		"GET /v1/devboxes/box-1/logs?tailLines=25",
		"GET /v1/trainjobs/job-1",
		"POST /v1/trainjobs/job-1:exec",
		"POST /v1/trainjobs/job-1:dumpStacks",
	}
	if len(paths) != len(want) {
		t.Fatalf("paths = %+v, want %+v", paths, want)
	}
	for i := range want {
		if paths[i] != want[i] {
			t.Fatalf("path[%d] = %q, want %q", i, paths[i], want[i])
		}
	}
}

func TestSSHKeyAddAndClusterStatusSingleCluster(t *testing.T) {
	var sshBody map[string]any
	var clusterPaths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/sshkeys":
			_ = json.NewDecoder(r.Body).Decode(&sshBody)
			_, _ = io.WriteString(w, `{"metadata":{"name":"alice-1234"}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/overview":
			clusterPaths = append(clusterPaths, r.URL.Path)
			_, _ = io.WriteString(w, `{"cluster":{"name":"local","ready":true}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}
	sshCmd := NewSSHKeyCommand(a)
	sshCmd.SetArgs([]string{"add", "--owner", "alice@acme", "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAITest alice@host"})
	if err := sshCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("sshkey add: %v", err)
	}
	if sshBody["workspace"] != "acme" || sshBody["owner"] != "alice@acme" {
		t.Fatalf("unexpected sshkey body: %+v", sshBody)
	}
	if n, _ := sshBody["name"].(string); !strings.HasPrefix(n, "alice-acme-") {
		t.Fatalf("unexpected derived sshkey name: %q", n)
	}

	clCmd := NewClusterCommand(a)
	clCmd.SetArgs([]string{"status"})
	if err := clCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("cluster status single-cluster fallback: %v", err)
	}
	if len(clusterPaths) != 1 || clusterPaths[0] != "/v1/overview" {
		t.Fatalf("unexpected cluster status paths: %+v", clusterPaths)
	}
}

func TestAuthTokenValidatesUnknownContext(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	a := &ui.Attributes{Context: "missing-ctx", Output: "json"}
	cmd := NewAuthCommand(a)
	cmd.SetArgs([]string{"token"})
	err := cmd.ExecuteContext(t.Context())
	if err == nil {
		t.Fatalf("expected error for unknown context")
	}
	var uiErr *ui.Error
	if !ui.AsError(err, &uiErr) || uiErr.Code != "UNKNOWN_CONTEXT" {
		t.Fatalf("expected UNKNOWN_CONTEXT ui.Error, got %v", err)
	}
}

func TestDevBoxCreateVolumeAndSuspendFlags(t *testing.T) {
	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"metadata":{"name":"box-1"}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}

	c1 := NewDevboxCommand(a)
	c1.SetArgs([]string{"create", "box-default", "--pool", "cpu-aux", "--instance-type", "cpu-2c4g", "--image", "ubuntu:24.04"})
	if err := c1.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("devbox create default: %v", err)
	}

	c2 := NewDevboxCommand(a)
	c2.SetArgs([]string{"create", "box-vols", "--pool", "cpu-aux", "--instance-type", "cpu-2c4g", "--image", "ubuntu:24.04", "--pvc", "data-pvc:/data:ro", "--suspended"})
	if err := c2.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("devbox create --pvc: %v", err)
	}

	if len(bodies) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(bodies))
	}
	if _, set := bodies[0]["suspend"]; set {
		t.Fatalf("default create should omit suspend, got %+v", bodies[0])
	}
	if bodies[1]["suspend"] != true {
		t.Fatalf("expected suspend=true, got %+v", bodies[1])
	}
	vols, _ := bodies[1]["volumes"].([]any)
	if len(vols) != 1 {
		t.Fatalf("expected 1 volume, got %+v", bodies[1]["volumes"])
	}
}

func TestIdempotencyKeyDeterministicNamingAndCommitRoute(t *testing.T) {
	var seen []struct {
		method string
		path   string
		body   map[string]any
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		seen = append(seen, struct {
			method string
			path   string
			body   map[string]any
		}{r.Method, r.URL.RequestURI(), body})
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"metadata":{"name":"ok"},"status":{"phase":"Succeeded"}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json", IdempotencyKey: "fixed-retry-key"}
	c1 := NewSandboxCommand(a)
	c1.SetArgs([]string{"claim", "--pool", "p1"})
	if err := c1.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("sandbox claim 1: %v", err)
	}
	c2 := NewSandboxCommand(a)
	c2.SetArgs([]string{"claim", "--pool", "p1"})
	if err := c2.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("sandbox claim 2: %v", err)
	}
	if seen[0].body["name"] != seen[1].body["name"] || seen[0].body["name"] == "" {
		t.Fatalf("expected deterministic idempotent claim name, got %v vs %v", seen[0].body["name"], seen[1].body["name"])
	}

	commitCmd := NewImageCommand(a)
	commitCmd.SetArgs([]string{"commit", "box-1", "--target", "reg/app:v1"})
	if err := commitCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("image commit: %v", err)
	}
	if seen[2].method != http.MethodPost || seen[2].path != "/v1/devboxes/box-1:commitImage" {
		t.Fatalf("image commit = %s %s, want POST /v1/devboxes/box-1:commitImage", seen[2].method, seen[2].path)
	}

	// Missing --target must fail client-side with BAD_ARGS.
	badCommit := NewImageCommand(a)
	badCommit.SetArgs([]string{"commit", "box-1"})
	if err := badCommit.ExecuteContext(t.Context()); err == nil {
		t.Fatalf("expected image commit without --target to fail")
	}
}

func TestInferRolloutStrategyAndNewPlatformCommands(t *testing.T) {
	a := &ui.Attributes{Output: "json"}
	infer := NewInferCommand(a)
	var helpBuf strings.Builder
	infer.SetOut(&helpBuf)
	infer.SetErr(&helpBuf)
	infer.SetArgs([]string{"rollout", "--help"})
	_ = infer.ExecuteContext(t.Context())
	if !strings.Contains(helpBuf.String(), "ManualBatch") {
		t.Fatalf("rollout help missing ManualBatch: %s", helpBuf.String())
	}

	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if strings.HasSuffix(r.URL.Path, "/logs") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "l1\nl2\n")
			return
		}
		_, _ = io.WriteString(w, `{"items":[]}`)
	}))
	defer srv.Close()

	runAttr := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}
	gw := NewGatewayCommand(runAttr)
	gw.SetArgs([]string{"policy", "enable", "p1"})
	if err := gw.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("gateway policy enable: %v", err)
	}
	mt := NewMeteringCommand(runAttr)
	mt.SetArgs([]string{"summary"})
	if err := mt.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("metering summary: %v", err)
	}

	agentAttr := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Agent: true, Output: "jsonl"}
	db := NewDevboxCommand(agentAttr)
	var logBuf strings.Builder
	db.SetOut(&logBuf)
	db.SetArgs([]string{"logs", "box-1", "-f"})
	if err := db.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("devbox logs -f in agent mode: %v", err)
	}
	if !strings.Contains(logBuf.String(), `{"line":"l1","name":"box-1"}`) {
		t.Fatalf("expected JSONL log lines in agent follow mode, got: %q", logBuf.String())
	}

	want := []string{
		"POST /v1/networkaccesspolicies/p1:enable",
		"GET /v1/workspaces/acme/metering",
		"GET /v1/devboxes/box-1/logs?follow=true&tailLines=200",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestInferExtendedLifecycleCLICommands(t *testing.T) {
	var calls []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/logs") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok\n")
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	runAttr := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}
	for _, argv := range [][]string{
		{"instances", "qwen"},
		{"promote", "qwen", "--revision", "rev-2"},
		{"rollback", "qwen", "--revision", "rev-1"},
		{"exec", "qwen", "--replica", "1", "--", "nvidia-smi"},
		{"recreate", "qwen", "--pod", "qwen-0"},
		{"isolate", "qwen", "--pod", "qwen-0"},
		{"unisolate", "qwen", "--pod", "qwen-0"},
		{"logs", "qwen", "--canary", "--tail", "50"},
	} {
		cmd := NewInferCommand(runAttr)
		cmd.SetArgs(argv)
		if err := cmd.ExecuteContext(t.Context()); err != nil {
			t.Fatalf("infer %v: %v", argv, err)
		}
	}

	// Verify sandbox logs addresses sandboxclaims and apply --dry-run sends ?dryRun=true.
	sbCmd := NewSandboxCommand(runAttr)
	sbCmd.SetArgs([]string{"logs", "claim-1", "--tail", "10"})
	if err := sbCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("sandbox logs: %v", err)
	}
	tmpManifest := filepath.Join(t.TempDir(), "m.yaml")
	if err := os.WriteFile(tmpManifest, []byte("kind: DevBox\nmetadata:\n  name: b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	apCmd := NewApplyCommand(runAttr)
	apCmd.SetArgs([]string{"-f", tmpManifest, "--dry-run"})
	if err := apCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("apply --dry-run: %v", err)
	}

	want := []string{
		"GET /v1/inferservices/qwen/instances",
		"POST /v1/inferservices/qwen:promote",
		"POST /v1/inferservices/qwen:rollback",
		"POST /v1/inferservices/qwen:exec",
		"POST /v1/inferservices/qwen:recreateInstance",
		"POST /v1/inferservices/qwen:isolateInstance",
		"POST /v1/inferservices/qwen:unisolateInstance",
		"GET /v1/inferservices/qwen/logs?canary=true&tailLines=50",
		"GET /v1/sandboxclaims/claim-1/logs?tailLines=10",
		"POST /v1/apply?dryRun=true",
	}
	if len(calls) != len(want) {
		t.Fatalf("calls = %+v, want %+v", calls, want)
	}
	for i := range want {
		if calls[i] != want[i] {
			t.Fatalf("call[%d] = %q, want %q", i, calls[i], want[i])
		}
	}
}

func TestClusterCapacityPoolFlag(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"cluster":"local","synced":true,"availability":[{"pool":"h100","flavor":"gpu-h100-8x","gpus":8,"gpuType":"H100","freeGPU":8,"startable":1},{"pool":"cpu-aux","flavor":"cpu-4c8g","freeGPU":0,"startable":2}]}`)
	}))
	defer srv.Close()

	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prevStdout := os.Stdout
	os.Stdout = w
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Output: "json"}
	cmd := NewClusterCommand(a)
	cmd.SetArgs([]string{"capacity", "--pool", "h100"})
	execErr := cmd.ExecuteContext(t.Context())
	os.Stdout = prevStdout
	_ = w.Close()
	outBytes, readErr := io.ReadAll(r)
	_ = r.Close()
	if readErr != nil {
		t.Fatal(readErr)
	}
	if execErr != nil {
		t.Fatalf("cluster capacity --pool h100: %v", execErr)
	}
	outStr := string(outBytes)
	if len(seen) != 1 || seen[0] != "GET /v1/inventory?resourcePool=h100" {
		t.Fatalf("calls = %+v, want [GET /v1/inventory?resourcePool=h100]", seen)
	}
	if !strings.Contains(outStr, `"pool": "h100"`) && !strings.Contains(outStr, `"pool":"h100"`) {
		t.Fatalf("expected h100 in output, got %s", outStr)
	}
	if strings.Contains(outStr, "cpu-aux") {
		t.Fatalf("unexpected cpu-aux in filtered output: %s", outStr)
	}
}

func TestClusterCapacityWithWorkspaceAndWorkspaceCapacity(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/inventory":
			_, _ = io.WriteString(w, `{"cluster":"local","synced":true,"availability":[],"instanceTypes":[{"cluster":"local","flavor":"gpu-h800-8x","hardwareFamily":"h800","gpus":8,"gpuType":"NVIDIA-H800","freeGPU":8,"physicalStartable":1,"quotaRemainingGPUs":8,"startable":1,"state":"available"},{"cluster":"local","flavor":"gpu-h800-1x","hardwareFamily":"h800","gpus":1,"gpuType":"NVIDIA-H800","freeGPU":0,"physicalStartable":0,"quotaRemainingGPUs":8,"startable":0,"state":"queue_required","reason":"cluster busy, can queue"}]}`)
		case "/v1/workspaces/acme/capacity":
			_, _ = io.WriteString(w, `{"cluster":"local","workspace":"acme","cohort":"default","synced":true,"flavors":[{"flavor":"h800","gpuModel":"h800","guaranteedGPUs":8,"allocatedGPUs":0,"remainingGPUs":8,"cohortElasticGPUs":8,"tidalSchedulableGPUs":0,"iaasSpotCapGPUs":8,"sellableGuaranteeGPUs":8}],"instanceTypes":[{"cluster":"local","flavor":"gpu-h800-8x","hardwareFamily":"h800","gpus":8,"gpuType":"NVIDIA-H800","freeGPU":8,"physicalStartable":1,"quotaRemainingGPUs":8,"startable":1,"state":"available"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	runCmd := func(build func(a *ui.Attributes) *cobra.Command, args ...string) string {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		prevStdout := os.Stdout
		os.Stdout = w
		a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}
		cmd := build(a)
		cmd.SetArgs(args)
		execErr := cmd.ExecuteContext(t.Context())
		os.Stdout = prevStdout
		_ = w.Close()
		outBytes, readErr := io.ReadAll(r)
		_ = r.Close()
		if readErr != nil {
			t.Fatal(readErr)
		}
		if execErr != nil {
			t.Fatalf("%v: %v", args, execErr)
		}
		return string(outBytes)
	}

	clOut := runCmd(NewClusterCommand, "capacity", "-w", "acme")
	wsOut := runCmd(NewWorkspaceCommand, "capacity")
	if len(seen) != 2 || seen[0] != "GET /v1/inventory?workspace=acme" || seen[1] != "GET /v1/workspaces/acme/capacity" {
		t.Fatalf("calls = %+v", seen)
	}
	if !strings.Contains(clOut, `"queue_required"`) || !strings.Contains(clOut, `"workspace": "acme"`) && !strings.Contains(clOut, `"workspace":"acme"`) {
		t.Fatalf("expected workspace instanceType availability in cluster capacity -w output: %s", clOut)
	}
	if !strings.Contains(wsOut, `"guaranteedGPUs"`) || !strings.Contains(wsOut, `"instanceTypes"`) {
		t.Fatalf("expected workspace capacity payload, got %s", wsOut)
	}
}
