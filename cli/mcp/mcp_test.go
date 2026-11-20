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
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// TestSandboxClaimAndGRPOSubmitOverStdio is the agent acceptance criterion: a
// host model talks JSON-RPC over stdio, claims a sandbox, runs the evaluation
// and submits a GRPO job — with nothing on the wire but the MCP tool names.
//
// The hub here is a recorder rather than a hub: what is under test is the
// translation an agent depends on, tool name and typed arguments to the hub API
// call. A recorder is what lets that be asserted exactly, including the field
// names, which are the part a typo changes silently — the hub would happily
// create a claim with an empty pool and only the pod would notice.
func TestSandboxClaimAndGRPOSubmitOverStdio(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.Path, Body: body})
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api/v1/rljobs" {
			fmt.Fprint(w, `{"name":"grpo-1","phase":"Pending"}`)
			return
		}
		fmt.Fprint(w, `{"name":"claim-1","endpoint":"https://hub/api/v1/sandboxclaims/claim-1:exec"}`)
	}))
	defer srv.Close()

	// The same lines an MCP host sends, in order: handshake, catalogue, then
	// the three calls a code-evaluation loop makes.
	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_sandbox_claim",` +
			`"arguments":{"pool":"kp-eval","ttlSeconds":600}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_sandbox_exec",` +
			`"arguments":{"claim":"claim-1","command":["python","-c","import grader; grader.run()"]}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kp_rl_submit",` +
			`"arguments":{"spec":{"algorithm":"grpo","env":{"claim":"claim-1"},"rollout":{"replicas":2}}}}}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{HubURL: srv.URL, APIKey: "kp_test"}
	// A real command carries the context the HTTP calls inherit; a bare
	// &cobra.Command{} would hand a nil one to every tool call.
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	// The catalogue has to name both tools, or a host model cannot choose them.
	responses := decodeResponses(t, out.String())
	catalogue := responses[1]
	if !strings.Contains(catalogue, `"kp_sandbox_claim"`) || !strings.Contains(catalogue, `"kp_rl_submit"`) {
		t.Fatalf("tools/list does not offer both tools: %s", catalogue)
	}

	// Notifications get no reply: five requests in, five replies out.
	if len(responses) != 5 {
		t.Fatalf("%d replies for 5 requests (notifications must be silent): %s", len(responses), out.String())
	}

	want := []struct{ method, path string }{
		{http.MethodPost, "/api/v1/sandboxclaims"},
		{http.MethodPost, "/api/v1/sandboxclaims/claim-1:exec"},
		{http.MethodPost, "/api/v1/rljobs"},
	}
	if len(seen) != len(want) {
		t.Fatalf("%d hub calls, want %d: %+v", len(seen), len(want), seen)
	}
	for i, w := range want {
		if seen[i].Method != w.method || seen[i].Path != w.path {
			t.Fatalf("call %d = %s %s, want %s %s", i, seen[i].Method, seen[i].Path, w.method, w.path)
		}
	}

	// The claim carries the caller's pool and TTL, not a default: a claim with
	// an empty pool is the failure a hub-side check would catch only later.
	assertBody(t, seen[0].Body, map[string]any{"pool": "kp-eval", "ttlSeconds": float64(600)})
	// The exec call carries the command as argv, so no shell quoting is needed
	// on the way to the sandbox.
	assertBody(t, seen[1].Body, map[string]any{
		"command": []any{"python", "-c", "import grader; grader.run()"},
	})
	// The RL submission is the spec itself, which is what the hub's kind route
	// expects: a nested {"spec": {...}} would be applied as an unknown field.
	assertBody(t, seen[2].Body, map[string]any{
		"algorithm": "grpo",
		"env":       map[string]any{"claim": "claim-1"},
		"rollout":   map[string]any{"replicas": float64(2)},
	})

	// The tool result is the hub's answer, so an agent learns the claim name
	// and exec endpoint without a second call.
	if !strings.Contains(responses[2], "claim-1") || !strings.Contains(responses[2], ":exec") {
		t.Fatalf("kp_sandbox_claim reply does not carry the claim: %s", responses[2])
	}
	if !strings.Contains(responses[4], "grpo-1") {
		t.Fatalf("kp_rl_submit reply does not carry the submitted job: %s", responses[4])
	}

	// The paths above are the hub's own plurals. Asserting them against the
	// kind table catches the drift a rename would otherwise hide: MCP would
	// keep posting to a plural the hub no longer serves.
	for kindName, path := range map[string]string{
		"sandboxclaim": "/api/v1/sandboxclaims",
		"rljob":        "/api/v1/rljobs",
	} {
		entry, err := kinds.LookupKind(kindName)
		if err != nil {
			t.Fatalf("kind %q is not in the hub's kind table: %v", kindName, err)
		}
		if got := "/api/v1/" + entry.Plural; got != path {
			t.Fatalf("kpctl mcp posts %s but the kind table serves %s", path, got)
		}
	}
}

// recorded is one hub API call the MCP server made.
type recorded struct {
	Method string
	Path   string
	Body   []byte
}

// decodeResponses returns each reply line, indexed by the request id it answers.
func decodeResponses(t *testing.T, out string) []string {
	t.Helper()
	byID := map[float64]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if line == "" {
			continue
		}
		var reply struct {
			ID json.RawMessage `json:"id"`
		}
		if err := json.Unmarshal([]byte(line), &reply); err != nil {
			t.Fatalf("reply %q: %v", line, err)
		}
		var id float64
		if err := json.Unmarshal(reply.ID, &id); err != nil {
			t.Fatalf("reply id %q: %v", reply.ID, err)
		}
		byID[id] = line
	}
	out2 := make([]string, 0, len(byID)+1)
	for id := 1; id <= len(byID); id++ {
		line, ok := byID[float64(id)]
		if !ok {
			t.Fatalf("no reply for request %d", id)
		}
		out2 = append(out2, line)
	}
	return out2
}

// assertBody decodes body and requires every given field to match, ignoring
// nothing else the server may add.
func assertBody(t *testing.T, body []byte, want map[string]any) {
	t.Helper()
	var got map[string]any
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatalf("body %q: %v", body, err)
	}
	for k, v := range want {
		if fmt.Sprint(got[k]) != fmt.Sprint(v) {
			t.Fatalf("body %s: field %q = %v, want %v", body, k, got[k], v)
		}
	}
}
