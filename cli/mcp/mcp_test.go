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
		"kp_kinds",
		"kp_schema",
		"kp_list",
		"kp_get",
		"kp_apply",
		"kp_delete",
		"kp_action",
		"kp_logs",
		"kp_exec",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("MCPTools() = %v, want %v", got, want)
	}
}

func TestMCPServeProtocolAndToolsCall(t *testing.T) {
	var seen []string
	var applyBody string
	var actionBody map[string]any
	var execBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/kinds":
			_, _ = io.WriteString(w, `{"items":[`+
				`{"kind":"Pod","group":"","version":"v1","plural":"pods","singular":"pod","namespaced":true},`+
				`{"kind":"DevBox","group":"devbox.scclabs.dev","version":"v1alpha1","plural":"devboxes","singular":"devbox","namespaced":true},`+
				`{"kind":"Workspace","group":"workspace.scclabs.dev","version":"v1alpha1","plural":"workspaces","singular":"workspace","namespaced":false}`+
				`]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/openapi.json":
			_, _ = io.WriteString(w, `{"openapi":"3.1.0","components":{"schemas":{"DevBox":{"type":"object","properties":{"spec":{"type":"object"}}}}}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/team-x/devboxes":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"box-1","namespace":"team-x"}}]}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/acme/devboxes/box-1":
			_, _ = io.WriteString(w, `{"metadata":{"name":"box-1","namespace":"acme"}}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/acme/apply":
			b, _ := io.ReadAll(r.Body)
			applyBody = string(b)
			_, _ = io.WriteString(w, `{"items":[{"kind":"DevBox","name":"box-1","namespace":"acme"}]}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/acme/devboxes/box-1:suspend":
			_ = json.NewDecoder(r.Body).Decode(&actionBody)
			_, _ = io.WriteString(w, `{"suspended":true}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/acme/devboxes/box-1:logs":
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ready line\n")
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/acme/pods/p1:exec":
			_ = json.NewDecoder(r.Body).Decode(&execBody)
			_, _ = io.WriteString(w, `{"stdout":"hi\n","stderr":"","exitCode":0}`)
		case r.Method == http.MethodDelete && r.URL.Path == "/v1/workspaces/acme":
			_, _ = io.WriteString(w, `{"deleted":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_kinds","arguments":{"namespaced":true}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_schema","arguments":{"kind":"DevBox"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kp_list","arguments":{"kind":"DevBox","namespace":"team-x","labelSelector":"env=dev"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"kp_get","arguments":{"kind":"devbox","name":"box-1"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"kp_apply","arguments":{"manifest":"apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-1\n","idempotencyKey":"idem-mcp"}}}`,
		`{"jsonrpc":"2.0","id":8,"method":"tools/call","params":{"name":"kp_action","arguments":{"kind":"DevBox","name":"box-1","action":"suspend","reason":"idle"}}}`,
		`{"jsonrpc":"2.0","id":9,"method":"tools/call","params":{"name":"kp_logs","arguments":{"kind":"DevBox","name":"box-1","tailLines":50}}}`,
		`{"jsonrpc":"2.0","id":10,"method":"tools/call","params":{"name":"kp_exec","arguments":{"name":"p1","command":["echo","hi"],"timeoutSeconds":10}}}`,
		`{"jsonrpc":"2.0","id":11,"method":"tools/call","params":{"name":"kp_delete","arguments":{"kind":"Workspace","name":"acme"}}}`,
		`{"jsonrpc":"2.0","id":12,"method":"tools/call","params":{"name":"kp_action","arguments":{"kind":"DevBox","name":"box-1","action":"bogus"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "acme", Output: "json"}
	dummyCmd := &cobra.Command{Use: "mcp"}
	dummyCmd.SetContext(t.Context())
	if err := Serve(dummyCmd, a, strings.NewReader(requests), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 12 {
		t.Fatalf("expected 12 responses (notification omitted), got %d:\n%s", len(lines), out.String())
	}

	var resps []rpcResponse
	for _, line := range lines {
		var r rpcResponse
		if err := json.Unmarshal([]byte(line), &r); err != nil {
			t.Fatalf("decode response %q: %v", line, err)
		}
		resps = append(resps, r)
	}

	// id=3: kp_kinds namespaced=true should filter out Workspace (2 remaining).
	if !strings.Contains(extractToolText(t, resps[2]), `"total":2`) {
		t.Fatalf("kp_kinds result unexpected: %s", extractToolText(t, resps[2]))
	}
	// id=4: kp_schema DevBox
	if !strings.Contains(extractToolText(t, resps[3]), `DevBox`) {
		t.Fatalf("kp_schema result unexpected: %s", extractToolText(t, resps[3]))
	}
	// id=7: kp_apply body
	if !strings.Contains(applyBody, "name: box-1") {
		t.Fatalf("applyBody = %q", applyBody)
	}
	// id=8: kp_action reason
	if actionBody["reason"] != "idle" {
		t.Fatalf("actionBody = %+v", actionBody)
	}
	// id=10: kp_exec payload
	if execBody["timeoutSeconds"] != float64(10) {
		t.Fatalf("execBody = %+v", execBody)
	}
	// id=12: invalid action -> JSON-RPC invalid params (-32602)
	if resps[11].Error == nil || resps[11].Error.Code != rpcInvalidParams {
		t.Fatalf("expected invalidParams for bogus action, got %+v", resps[11])
	}

	wantPaths := []string{
		"GET /v1/kinds",
		"GET /v1/namespaces/team-x/devboxes?labelSelector=env%3Ddev",
		"GET /v1/namespaces/acme/devboxes/box-1",
		"POST /v1/namespaces/acme/apply",
		"POST /v1/namespaces/acme/devboxes/box-1:suspend",
		"GET /v1/namespaces/acme/devboxes/box-1:logs?tailLines=50",
		"POST /v1/namespaces/acme/pods/p1:exec",
		"DELETE /v1/workspaces/acme",
	}
	for _, want := range wantPaths {
		if !slices.Contains(seen, want) {
			t.Fatalf("missing request %q in %+v", want, seen)
		}
	}
}

func extractToolText(t *testing.T, r rpcResponse) string {
	t.Helper()
	b, _ := json.Marshal(r.Result)
	var res struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	_ = json.Unmarshal(b, &res)
	if len(res.Content) == 0 {
		return ""
	}
	return res.Content[0].Text
}
