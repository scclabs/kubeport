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
	"strings"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestParseComputeQuotaSpec(t *testing.T) {
	got, err := parseComputeQuotaSpec("h800:rdma=8,borrow=16,lend=2")
	if err != nil {
		t.Fatalf("parseComputeQuotaSpec: %v", err)
	}
	if got["gpuModel"] != "h800" || got["rdma"] != true ||
		got["guaranteedGPUs"] != int32(8) || got["borrowLimitGPUs"] != int32(16) || got["lendingLimitGPUs"] != int32(2) {
		t.Fatalf("unexpected parsed quota: %#v", got)
	}

	cpuOnly, err := parseComputeQuotaSpec("cpu=0")
	if err != nil {
		t.Fatalf("parseComputeQuotaSpec cpu: %v", err)
	}
	if cpuOnly["gpuModel"] != "cpu" || cpuOnly["guaranteedGPUs"] != int32(0) {
		t.Fatalf("unexpected cpu quota: %#v", cpuOnly)
	}
	if _, hasRDMA := cpuOnly["rdma"]; hasRDMA {
		t.Fatalf("expected rdma omitted when not set, got %#v", cpuOnly)
	}

	for _, bad := range []string{"", "h800", "h800:foo=4", "=4", "h800=-1", "h800=4,foo=1", "h800=4,borrow=-2"} {
		if _, err := parseComputeQuotaSpec(bad); err == nil {
			t.Fatalf("parseComputeQuotaSpec(%q) expected error", bad)
		}
	}
}

func TestWorkspaceLifecycleAndQuotaCommands(t *testing.T) {
	type reqLog struct {
		method string
		uri    string
		body   map[string]any
	}
	var calls []reqLog

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		raw, _ := io.ReadAll(r.Body)
		if len(raw) > 0 {
			_ = json.Unmarshal(raw, &body)
		}
		calls = append(calls, reqLog{method: r.Method, uri: r.URL.RequestURI(), body: body})
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces" {
			_, _ = io.WriteString(w, `{"items":[{"name":"acme","status":{"queues":[{"name":"ondemand","queueClass":"OnDemand","state":"Open"}]}}]}`)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces/acme" {
			_, _ = io.WriteString(w, `{
				"metadata":{"name":"acme"},
				"spec":{"quota":{"maxPods":32},"computeQuotas":[{"gpuModel":"h800","rdma":true,"guaranteedGPUs":8}],"subQueues":[{"name":"eval","queueClass":"OnDemand"}]},
				"status":{"phase":"Running","queues":[{"name":"ondemand","queueClass":"OnDemand","state":"Open"}]}
			}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme", Output: "json"}

	run := func(args ...string) string {
		t.Helper()
		rPipe, wPipe, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		prev := os.Stdout
		os.Stdout = wPipe
		c := NewWorkspaceCommand(a)
		c.SetArgs(args)
		execErr := c.ExecuteContext(t.Context())
		os.Stdout = prev
		_ = wPipe.Close()
		out, _ := io.ReadAll(rPipe)
		_ = rPipe.Close()
		if execErr != nil {
			t.Fatalf("workspace %v failed: %v", args, execErr)
		}
		return string(out)
	}

	// 1. create with compute-quota and max-pods
	run("create", "team-new", "--display-name", "Team New",
		"--max-pods", "32", "--max-storage-gib", "500",
		"--max-dedicated-gateways", "-1", "--compute-quota", "h800:rdma=8,borrow=16")

	// 2. set-quota without flags must error client-side.
	badCmd := NewWorkspaceCommand(a)
	badCmd.SetArgs([]string{"set-quota", "team-new"})
	if err := badCmd.ExecuteContext(t.Context()); err == nil {
		t.Fatal("set-quota with no flags expected error")
	}

	// 3. set-quota with --max-pods & --compute-quota issues PATCH.
	run("set-quota", "team-new", "--max-pods", "64", "--compute-quota", "h800:rdma=16")

	// 4. suspend with reason, resume, capacity, quota, queues, delete & delete --force
	run("suspend", "team-new", "--reason", "maintenance")
	run("resume", "team-new")
	run("capacity", "team-new")
	quotaOut := run("quota", "acme")
	queuesOut := run("queues", "acme")
	run("delete", "team-new")
	run("delete", "team-new", "--force")

	if len(calls) != 9 {
		t.Fatalf("recorded %d calls, want 9: %+v", len(calls), calls)
	}
	if calls[0].method != http.MethodPost || calls[0].uri != "/v1/workspaces" {
		t.Fatalf("call[0] create = %+v", calls[0])
	}
	qMap := calls[0].body["quota"].(map[string]any)
	if qMap["maxPods"] != float64(32) || qMap["maxStorageGiB"] != float64(500) || qMap["maxDedicatedGateways"] != float64(-1) {
		t.Fatalf("call[0] quota = %+v", qMap)
	}
	if calls[1].method != http.MethodPatch || calls[1].uri != "/v1/workspaces/team-new" {
		t.Fatalf("call[1] set-quota = %+v", calls[1])
	}
	specPatch := calls[1].body["spec"].(map[string]any)
	if specPatch["quota"].(map[string]any)["maxPods"] != float64(64) {
		t.Fatalf("call[1] spec.quota = %+v", specPatch["quota"])
	}
	if calls[2].method != http.MethodPost || calls[2].uri != "/v1/workspaces/team-new:suspend" || calls[2].body["reason"] != "maintenance" {
		t.Fatalf("call[2] suspend = %+v", calls[2])
	}
	if calls[3].method != http.MethodPost || calls[3].uri != "/v1/workspaces/team-new:resume" {
		t.Fatalf("call[3] resume = %+v", calls[3])
	}
	if calls[4].method != http.MethodGet || calls[4].uri != "/v1/workspaces/team-new/capacity" {
		t.Fatalf("call[4] capacity = %+v", calls[4])
	}
	if !strings.Contains(quotaOut, `"queues"`) || !strings.Contains(quotaOut, `"subQueues"`) || !strings.Contains(quotaOut, `"computeQuotas"`) {
		t.Fatalf("quota output missing queues/subQueues/computeQuotas fields: %s", quotaOut)
	}
	if calls[6].method != http.MethodGet || calls[6].uri != "/v1/workspaces/acme" || !strings.Contains(queuesOut, `"ondemand"`) {
		t.Fatalf("call[6] queues = %+v, out=%s", calls[6], queuesOut)
	}
	if calls[7].method != http.MethodDelete || calls[7].uri != "/v1/workspaces/team-new" {
		t.Fatalf("call[7] delete = %+v", calls[7])
	}
	if calls[8].method != http.MethodDelete || calls[8].uri != "/v1/workspaces/team-new?force=true" {
		t.Fatalf("call[8] forced delete = %+v", calls[8])
	}

	// Verify `kpctl workspace queues` with no workspace falls back to summary view's `name`.
	aNoWS := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Output: "json"}
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	prev := os.Stdout
	os.Stdout = wPipe
	qCmd := NewWorkspaceCommand(aNoWS)
	qCmd.SetArgs([]string{"queues"})
	execErr := qCmd.ExecuteContext(t.Context())
	os.Stdout = prev
	_ = wPipe.Close()
	qAllBytes, _ := io.ReadAll(rPipe)
	_ = rPipe.Close()
	if execErr != nil {
		t.Fatalf("workspace queues (no ws) failed: %v", execErr)
	}
	if s := string(qAllBytes); !strings.Contains(s, `"workspace": "acme"`) && !strings.Contains(s, `"workspace":"acme"`) {
		t.Fatalf("workspace queues list (summary view) missing workspace name: %s", s)
	}
}
