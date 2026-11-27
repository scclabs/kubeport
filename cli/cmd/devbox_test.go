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
	"strings"
	"sync/atomic"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestParseDevboxVolumes(t *testing.T) {
	vols, err := parseDevboxVolumes(
		[]string{"auto-vol:/mnt/auto"},
		[]string{"team-pvc:/mnt/pvc:ro", "scratch"},
		[]string{"team-fs:/mnt/shared:rw"},
		[]string{"fast-disk:/mnt/disk"},
	)
	if err != nil {
		t.Fatalf("parseDevboxVolumes: %v", err)
	}
	if len(vols) != 5 {
		t.Fatalf("got %d volumes, want 5", len(vols))
	}

	if vols[0]["name"] != "auto-vol" || vols[0]["mountPath"] != "/mnt/auto" {
		t.Fatalf("vols[0] = %#v", vols[0])
	}
	if _, hasKind := vols[0]["kind"]; hasKind {
		t.Fatalf("vols[0] should omit kind for auto-detection, got %#v", vols[0])
	}
	if vols[1]["kind"] != "pvc" || vols[1]["name"] != "team-pvc" || vols[1]["mountPath"] != "/mnt/pvc" || vols[1]["readOnly"] != true {
		t.Fatalf("vols[1] = %#v", vols[1])
	}
	if vols[2]["kind"] != "pvc" || vols[2]["name"] != "scratch" {
		t.Fatalf("vols[2] = %#v", vols[2])
	}
	if _, hasMount := vols[2]["mountPath"]; hasMount {
		t.Fatalf("vols[2] should omit mountPath when not given, got %#v", vols[2])
	}
	if vols[3]["kind"] != "sharedVolume" || vols[3]["name"] != "team-fs" || vols[3]["mountPath"] != "/mnt/shared" {
		t.Fatalf("vols[3] = %#v", vols[3])
	}
	if _, hasRO := vols[3]["readOnly"]; hasRO {
		t.Fatalf("vols[3] should omit readOnly when rw, got %#v", vols[3])
	}
	if vols[4]["kind"] != "cloudDisk" || vols[4]["name"] != "fast-disk" || vols[4]["mountPath"] != "/mnt/disk" {
		t.Fatalf("vols[4] = %#v", vols[4])
	}
}

func TestParseDevboxVolumesErrors(t *testing.T) {
	badMounts := []string{"", "a:b:invalid", "a:b:c:d"}
	for _, s := range badMounts {
		if _, err := parseVolumeFlag("--pvc", "pvc", s); err == nil {
			t.Fatalf("parseVolumeFlag(%q) expected error", s)
		}
	}
}

func TestDevboxZeroConfigCreateAndVolumeShorthand(t *testing.T) {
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
	for _, omitted := range []string{"image", "instanceType", "resourcePool", "queue", "systemDiskGiB", "idleShutdownMinutes"} {
		if _, set := body[omitted]; set {
			t.Fatalf("zero-config create should omit %s, got %#v", omitted, body)
		}
	}
	vols, _ := body["volumes"].([]any)
	if len(vols) != 1 {
		t.Fatalf("expected 1 volume, got %#v", body["volumes"])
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
