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
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestParseDevboxVolumes(t *testing.T) {
	vols, err := parseDevboxVolumes(
		[]string{"kp-sharedvolume-team-fs:/mnt/shared:rw", "kp-clouddisk-fast-disk:/mnt/disk"},
		[]string{"team-pvc:/mnt/pvc:ro", "scratch"},
	)
	if err != nil {
		t.Fatalf("parseDevboxVolumes: %v", err)
	}
	if len(vols) != 4 {
		t.Fatalf("got %d volumes, want 4", len(vols))
	}

	if vols[0]["claimName"] != "kp-sharedvolume-team-fs" || vols[0]["mountPath"] != "/mnt/shared" {
		t.Fatalf("vols[0] = %#v", vols[0])
	}
	if _, hasRO := vols[0]["readOnly"]; hasRO {
		t.Fatalf("vols[0] should omit readOnly when rw, got %#v", vols[0])
	}
	if _, hasKind := vols[0]["kind"]; hasKind {
		t.Fatalf("vols[0] must not emit kind, got %#v", vols[0])
	}
	if vols[1]["claimName"] != "kp-clouddisk-fast-disk" || vols[1]["mountPath"] != "/mnt/disk" {
		t.Fatalf("vols[1] = %#v", vols[1])
	}
	if vols[2]["claimName"] != "team-pvc" || vols[2]["mountPath"] != "/mnt/pvc" || vols[2]["readOnly"] != true {
		t.Fatalf("vols[2] = %#v", vols[2])
	}
	if vols[3]["claimName"] != "scratch" {
		t.Fatalf("vols[3] = %#v", vols[3])
	}
	if _, hasMount := vols[3]["mountPath"]; hasMount {
		t.Fatalf("vols[3] should omit mountPath when not given, got %#v", vols[3])
	}
}

func TestParseDevboxVolumesErrors(t *testing.T) {
	badMounts := []string{"", "a:b:invalid", "a:b:c:d"}
	for _, s := range badMounts {
		if _, err := parseVolumeFlag("--pvc", s); err == nil {
			t.Fatalf("parseVolumeFlag(%q) expected error", s)
		}
	}
}

func TestDevboxZeroConfigCreateAndVolumeShorthand(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"metadata":{"name":"quick-box"}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}
	c := NewDevboxCommand(a)
	c.SetArgs([]string{"create", "quick-box", "-v", "dataset-1:/data:ro"})
	if err := c.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("zero-config devbox create: %v", err)
	}
	if body["name"] != "quick-box" || body["workspace"] != "acme" {
		t.Fatalf("unexpected create body: %#v", body)
	}
	for _, omitted := range []string{"image", "instanceType", "resourcePool", "queue", "systemDisk", "access", "lifecycle", "systemDiskGiB", "idleShutdownMinutes", "sshPublicKeys", "sshEnabled"} {
		if _, set := body[omitted]; set {
			t.Fatalf("zero-config create should omit %s, got %#v", omitted, body)
		}
	}
	vols, _ := body["volumes"].([]any)
	if len(vols) != 1 {
		t.Fatalf("expected 1 volume, got %#v", body["volumes"])
	}
	vol0, _ := vols[0].(map[string]any)
	if vol0["claimName"] != "dataset-1" || vol0["mountPath"] != "/data" || vol0["readOnly"] != true {
		t.Fatalf("unexpected volume[0]: %#v", vol0)
	}
}

func TestDevboxCreateSystemDiskAndSSHKeyResolution(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sshDir := filepath.Join(home, ".ssh")
	if err := os.MkdirAll(sshDir, 0o700); err != nil {
		t.Fatal(err)
	}
	defaultKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIDefaultKey alice@default"
	if err := os.WriteFile(filepath.Join(sshDir, "id_ed25519.pub"), []byte(defaultKey+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extraKeyFile := filepath.Join(t.TempDir(), "extra.pub")
	fileKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIFileKey alice@file"
	if err := os.WriteFile(extraKeyFile, []byte("# comment\n"+fileKey+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var bodies []map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		bodies = append(bodies, body)
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"metadata":{"name":"box"}}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}

	// 1. Default SSH key auto-detected + systemDisk, access, lifecycle flags emitted as nested objects.
	c1 := NewDevboxCommand(a)
	c1.SetArgs([]string{
		"create", "box-1",
		"--system-disk-gib", "200",
		"--system-disk-storage-class", "fast-nvme",
		"--no-persist-workspace",
		"--retention-days", "7",
		"--port", "web:8080/HTTP",
		"--port", "rpc:9090/GRPC",
		"--idle-shutdown", "45",
		"--max-runtime-hours", "12",
	})
	if err := c1.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("create box-1: %v", err)
	}
	sd, _ := bodies[0]["systemDisk"].(map[string]any)
	if sd["sizeGiB"] != float64(200) || sd["storageClassName"] != "fast-nvme" || sd["persistWorkspace"] != false || sd["retentionDaysAfterStop"] != float64(7) {
		t.Fatalf("unexpected systemDisk: %#v", bodies[0]["systemDisk"])
	}
	access0, _ := bodies[0]["access"].(map[string]any)
	ssh0, _ := access0["ssh"].(map[string]any)
	keys0, _ := ssh0["publicKeys"].([]any)
	if len(keys0) != 1 || keys0[0] != defaultKey {
		t.Fatalf("expected auto-detected default SSH key in access.ssh.publicKeys, got %#v", bodies[0]["access"])
	}
	ports0, _ := access0["ports"].([]any)
	if len(ports0) != 2 {
		t.Fatalf("expected 2 access.ports, got %#v", access0["ports"])
	}
	lc0, _ := bodies[0]["lifecycle"].(map[string]any)
	if lc0["idleShutdownMinutes"] != float64(45) || lc0["maxRuntimeHours"] != float64(12) {
		t.Fatalf("unexpected lifecycle: %#v", bodies[0]["lifecycle"])
	}

	// 2. --no-default-ssh-key suppresses ~/.ssh auto-detection.
	c2 := NewDevboxCommand(a)
	c2.SetArgs([]string{"create", "box-2", "--no-default-ssh-key"})
	if err := c2.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("create box-2: %v", err)
	}
	if _, hasAccess := bodies[1]["access"]; hasAccess {
		t.Fatalf("expected --no-default-ssh-key to omit access, got %#v", bodies[1]["access"])
	}

	// 3. Explicit --ssh-key + --ssh-key-file deduplicate and override ~/.ssh fallback.
	inlineKey := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIInlineKey alice@inline"
	c3 := NewDevboxCommand(a)
	c3.SetArgs([]string{"create", "box-3", "--ssh-key", inlineKey, "--ssh-key-file", extraKeyFile, "--ssh-key", inlineKey})
	if err := c3.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("create box-3: %v", err)
	}
	access2, _ := bodies[2]["access"].(map[string]any)
	ssh2, _ := access2["ssh"].(map[string]any)
	keys2, _ := ssh2["publicKeys"].([]any)
	if len(keys2) != 2 || keys2[0] != inlineKey || keys2[1] != fileKey {
		t.Fatalf("expected [inlineKey, fileKey] in access.ssh.publicKeys, got %#v", bodies[2]["access"])
	}
}

func TestDevboxSSHAutoWake(t *testing.T) {
	var resumed atomic.Bool
	var gets atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":resume"):
			resumed.Store(true)
			_, _ = io.WriteString(w, `{"status":{"phase":"Pending"}}`)
		case r.Method == http.MethodGet:
			n := gets.Add(1)
			if !resumed.Load() {
				_, _ = io.WriteString(w, `{"spec":{"suspend":true},"status":{"phase":"Paused"}}`)
				return
			}
			if n < 3 {
				_, _ = io.WriteString(w, `{"status":{"phase":"Pending"}}`)
				return
			}
			_, _ = io.WriteString(w, `{"status":{"phase":"Running","sshHost":"ssh.example.com","sshPort":2202}}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}

	// With --no-wake, a Paused devbox must fail without calling :resume.
	noWakeCmd := NewDevboxCommand(a)
	noWakeCmd.SetArgs([]string{"ssh", "my-box", "--no-wake"})
	if err := noWakeCmd.ExecuteContext(t.Context()); err == nil {
		t.Fatal("expected error with --no-wake on suspended devbox")
	}
	if resumed.Load() {
		t.Fatal("--no-wake should not call :resume")
	}

	// Default ssh auto-resumes and polls until Running + SSH endpoint appear.
	wakeCmd := NewDevboxCommand(a)
	wakeCmd.SetArgs([]string{"ssh", "my-box"})
	if err := wakeCmd.ExecuteContext(t.Context()); err != nil {
		t.Fatalf("devbox ssh auto-wake: %v", err)
	}
	if !resumed.Load() {
		t.Fatal("expected devbox ssh to call :resume")
	}
}

func TestExtractDevboxSSHEndpointFallback(t *testing.T) {
	var info devboxSSHInfo
	info.Status.Phase = "Running"
	info.Status.Endpoints = &struct {
		SSH string `json:"ssh"`
	}{SSH: "ssh://gw.example.com:2222"}

	phase, host, port := extractDevboxSSH(&info)
	if phase != "Running" || host != "gw.example.com" || port != 2222 {
		t.Fatalf("extractDevboxSSH = (%q, %q, %d), want (Running, gw.example.com, 2222)", phase, host, port)
	}
}
