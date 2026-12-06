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

package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestMCPToolsCatalog(t *testing.T) {
	tools := MCPTools()
	got := make([]string, 0, len(tools))
	for _, tool := range tools {
		got = append(got, tool.Name)
	}
	want := []string{
		"kp_capabilities",
		"kp_instancetypes_list",
		"kp_storageclasses_list",
		"kp_usage_query",
		"kp_workload_diagnose",
		"kp_workload_logs_exec",
		"kp_volume_transfer",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("MCPTools() = %v, want %v", got, want)
	}
}

func TestCapabilityAdaptiveFilteringAndOpsCalls(t *testing.T) {
	var seen []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/capabilities":
			_, _ = io.WriteString(w, `{"cluster":"local","features":{"instanceTypes":true,"storageClasses":true,"usage":true,"fileSession":false,"diagnose":true}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/acme/usage":
			_, _ = io.WriteString(w, `{"namespace":"acme","groupBy":"workload","recordCount":1}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/acme/devboxes/box-1:diagnose":
			_, _ = io.WriteString(w, `{"kind":"DevBox","name":"box-1","namespace":"acme","phase":"Running"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "acme", Agent: true}

	// Disabled features (fileSession) are omitted from the resolved tool list.
	tools := ResolveMCPTools(t.Context(), a)
	var names []string
	for _, tl := range tools {
		names = append(names, tl.Name)
	}
	if slices.Contains(names, "kp_volume_transfer") {
		t.Fatalf("tools should omit kp_volume_transfer when fileSession=false, got %v", names)
	}
	for _, want := range []string{"kp_capabilities", "kp_instancetypes_list", "kp_storageclasses_list", "kp_usage_query", "kp_workload_diagnose"} {
		if !slices.Contains(names, want) {
			t.Fatalf("expected enabled tool %s, got %v", want, names)
		}
	}

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_usage_query","arguments":{"groupBy":"workload"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_workload_diagnose","arguments":{"kind":"DevBox","name":"box-1"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := Serve(&cobra.Command{Use: "serve"}, a, strings.NewReader(requests), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("got %d responses, want 4:\n%s", len(lines), out.String())
	}
	var listResp struct {
		Result struct {
			Tools []Tool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatal(err)
	}
	for _, tl := range listResp.Result.Tools {
		if tl.Name == "kp_raw_admin" || tl.Name == "kp_devbox_manage" {
			t.Fatalf("retired tool %s must not be exposed", tl.Name)
		}
	}
	if !slices.Contains(seen, "GET /v1/namespaces/acme/usage?groupBy=workload") {
		t.Fatalf("missing usage call in %v", seen)
	}
	if !strings.Contains(lines[2], `\"recordCount\":1`) || !strings.Contains(lines[3], `\"phase\":\"Running\"`) {
		t.Fatalf("unexpected tool responses: %v", lines[2:])
	}
}

func TestDiagnosePluralCoversEveryAdvertisedKind(t *testing.T) {
	for _, kind := range []string{
		"DevBox", "TrainTask", "TrainTaskGroup", "BenchmarkSuite",
		"InferenceService", "ImageBuild", "Volume", "devbox", "traintaskgroup", "benchmark", "pvc",
	} {
		if _, ok := diagnosePlural(kind); !ok {
			t.Errorf("diagnosePlural(%q) is not routed; the tool schema advertises it", kind)
		}
	}
	if _, ok := diagnosePlural("Widget"); ok {
		t.Error("unknown kinds must not resolve")
	}
}

func TestMCPInputValidationRejectsUnsafeArgs(t *testing.T) {
	a := &ui.Attributes{ServerURL: "http://127.0.0.1:1", APIKey: "kp_test", Namespace: "acme", Agent: true}
	ctx := t.Context()

	cases := []struct {
		tool string
		args map[string]any
	}{
		{"kp_workload_diagnose", map[string]any{"kind": "DevBox", "name": ""}},
		{"kp_workload_diagnose", map[string]any{"kind": "DevBox", "name": "../secrets"}},
		{"kp_workload_diagnose", map[string]any{"kind": "DevBox", "name": "a/b"}},
		{"kp_workload_logs_exec", map[string]any{"action": "exec", "kind": "DevBox", "name": "box-1", "command": []any{}}},
		{"kp_workload_logs_exec", map[string]any{"action": "logs", "kind": "DevBox", "name": "box-1", "tailLines": float64(-5)}},
		{"kp_workload_logs_exec", map[string]any{"action": "logs", "kind": "DevBox", "name": "box-1", "pod": "../bad"}},
		{"kp_volume_transfer", map[string]any{"action": "session", "scope": "*"}},
		{"kp_volume_transfer", map[string]any{"action": "ls", "path": "/../../etc/passwd"}},
		{"kp_usage_query", map[string]any{"groupBy": "invalid"}},
		{"kp_instancetypes_list", map[string]any{"namespace": "../secrets"}},
		{"kp_instancetypes_list", map[string]any{"namespace": "team-a/pods"}},
		{"kp_storageclasses_list", map[string]any{"namespace": "../secrets"}},
		{"kp_storageclasses_list", map[string]any{"namespace": "team-a?foo=1"}},
	}
	for _, tc := range cases {
		res, isErr := callTool(ctx, a, tc.tool, tc.args)
		if !isErr {
			t.Errorf("callTool(%s, %v) succeeded (%v), want error", tc.tool, tc.args, res)
		}
	}
}
