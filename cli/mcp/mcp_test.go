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
// The endpoint here is a recorder rather than kp-apiserver: what is under test is the
// translation an agent depends on, tool name and typed arguments to the API
// call. A recorder is what lets that be asserted exactly, including the field
// names, which are the part a typo changes silently — the API server would happily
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
		if r.URL.Path == "/v1/rljobs" {
			fmt.Fprint(w, `{"name":"grpo-1","phase":"Pending"}`)
			return
		}
		fmt.Fprint(w, `{"name":"claim-1","endpoint":"https://api.example/v1/sandboxclaims/claim-1:exec"}`)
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
			`"arguments":{"spec":{"framework":"torch","algorithm":"grpo",` +
			`"rollout":{"image":"vllm","resourcePool":"h800","instanceType":"8x","replicas":2},` +
			`"trainer":{"image":"trainer","resourcePool":"h800","instanceType":"8x","nodes":1},` +
			`"environment":{"sandboxPool":"kp-eval","claim":"claim-1"}}}}}`,
		`{"jsonrpc":"2.0","method":"notifications/cancelled"}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme"}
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
		{http.MethodPost, "/v1/sandboxclaims"},
		{http.MethodPost, "/v1/sandboxclaims/claim-1:exec"},
		{http.MethodPost, "/v1/rljobs"},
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
	assertBody(t, seen[0].Body, map[string]any{
		"pool": "kp-eval", "ttlSeconds": float64(600), "workspace": "acme",
	})
	// The exec call carries the command as argv, so no shell quoting is needed
	// on the way to the sandbox.
	assertBody(t, seen[1].Body, map[string]any{
		"command": []any{"python", "-c", "import grader; grader.run()"},
	})
	// The RL submission is the spec itself, which is what the hub's kind route
	// expects: a nested {{"spec": {{...}}}} would be applied as an unknown field.
	assertBody(t, seen[2].Body, map[string]any{
		"algorithm": "grpo",
		"framework": "torch",
	})
	// Workspace and name are the two fields the hub's create route refuses a
	// manifest without, and the two an agent should not have to supply. They
	// are asserted on all three bodies because all three tools submit them.
	// Index 1 is the exec call, which addresses a claim that already exists and
	// so carries neither field.
	for _, i := range []int{0, 2} {
		r := seen[i]
		var body map[string]any
		if err := json.Unmarshal(r.Body, &body); err != nil {
			t.Fatalf("body %d: %v", i, err)
		}
		if body["workspace"] != "acme" {
			t.Fatalf("call %d does not carry the session workspace: %s", i, r.Body)
		}
		if n, _ := body["name"].(string); n == "" {
			t.Fatalf("call %d has no name; the hub rejects a nameless manifest: %s", i, r.Body)
		}
	}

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
		"sandboxclaim": "/v1/sandboxclaims",
		"rljob":        "/v1/rljobs",
	} {
		entry, err := kinds.LookupKind(kindName)
		if err != nil {
			t.Fatalf("kind %q is not in the hub's kind table: %v", kindName, err)
		}
		if got := "/v1/" + entry.Plural; got != path {
			t.Fatalf("kpctl mcp posts %s but the kind table serves %s", path, got)
		}
	}
}

// The train exec tool is the agent's half of the diagnostic story kp_logs tells:
// a hung job's ranks all print the same quiet log, so "which rank is stuck where"
// is answered by running a command in one of them. What this pins is the
// addressing — a job and a rank, never a pod name — and the default, because a
// tool that required a rank would be unusable from a model that has only read the
// job list.
func TestTrainExecAddressesAJobAndRankOverStdio(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.Path, Body: body})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"stdout":"","stderr":"","exitCode":0,"truncated":false}`)
	}))
	defer srv.Close()

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_train_exec",` +
			`"arguments":{"job":"llama3-70b-pretrain","rank":7,` +
			`"command":["py-spy","dump","--pid","1"]}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_train_exec",` +
			`"arguments":{"job":"llama3-70b-pretrain","command":["nvidia-smi"]}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	responses := decodeResponses(t, out.String())
	if !strings.Contains(responses[1], `"kp_train_exec"`) {
		t.Fatalf("tools/list does not offer kp_train_exec: %s", responses[1])
	}

	if len(seen) != 2 {
		t.Fatalf("%d hub calls, want 2: %+v", len(seen), seen)
	}
	// The path names the job, not a pod: the server owns the label lookup, so a
	// rank that moved to a new pod never has to reach the caller.
	for i, r := range seen {
		if r.Method != http.MethodPost || r.Path != "/v1/trainjobs/llama3-70b-pretrain:exec" {
			t.Fatalf("call %d = %s %s, want POST to the trainjobs exec action", i, r.Method, r.Path)
		}
	}
	assertBody(t, seen[0].Body, map[string]any{
		"command": []any{"py-spy", "dump", "--pid", "1"},
		"rank":    float64(7),
	})
	// A call that names no rank sends none: rank 0 is the server's default to
	// apply, and restating it here would make two spellings of one request.
	var noRank map[string]any
	if err := json.Unmarshal(seen[1].Body, &noRank); err != nil {
		t.Fatalf("body 1: %v", err)
	}
	if _, set := noRank["rank"]; set {
		t.Fatalf("a call without a rank sent one anyway: %s", seen[1].Body)
	}

	// The reply is the hub's answer, so an agent reads the command's output and
	// exit code without a second call.
	if !strings.Contains(responses[2], "exitCode") {
		t.Fatalf("kp_train_exec reply does not carry the command's result: %s", responses[2])
	}

	// The hub's plural is asserted against the kind table, so a rename cannot
	// leave MCP posting to a path the hub no longer serves.
	entry, err := kinds.LookupKind("trainjob")
	if err != nil {
		t.Fatalf("kind trainjob is not in the hub's kind table: %v", err)
	}
	if got := "/v1/" + entry.Plural; got != "/v1/trainjobs" {
		t.Fatalf("kpctl mcp posts /v1/trainjobs but the kind table serves %s", got)
	}
}

// The whole-job counterpart of kp_train_exec. A tool that ran py-spy itself
// would have to know the image, the rank count and the timeouts, and would send
// back one dump per rank for the model to diff by eye; what this pins is that
// the request is the job (plus what the caller chose to narrow) and that the
// reply is already grouped, because grouping is the part a model cannot do
// reliably and the server can.
func TestTrainDumpStacksFansOutOverStdio(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.Path, Body: body})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"job":"llama3-70b-pretrain","collected":119,"failed":9,`+
			`"groups":[{"stack":"Thread 1 (waiting)","ranks":[0,1,2]}],`+
			`"ranks":[{"rank":127,"group":-1,"error":"timed out after 15s"}]}`)
	}))
	defer srv.Close()

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_train_dump_stacks",` +
			`"arguments":{"job":"llama3-70b-pretrain"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_train_dump_stacks",` +
			`"arguments":{"job":"llama3-70b-pretrain","ranks":[0,127],"timeoutSeconds":5,` +
			`"command":["gdb","-p","1","-batch","-ex","bt"]}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	responses := decodeResponses(t, out.String())
	if !strings.Contains(responses[1], `"kp_train_dump_stacks"`) {
		t.Fatalf("tools/list does not offer kp_train_dump_stacks: %s", responses[1])
	}

	if len(seen) != 2 {
		t.Fatalf("%d hub calls, want 2: %+v", len(seen), seen)
	}
	for i, r := range seen {
		if r.Method != http.MethodPost || r.Path != "/v1/trainjobs/llama3-70b-pretrain:dumpStacks" {
			t.Fatalf("call %d = %s %s, want POST to the trainjobs dumpStacks action", i, r.Method, r.Path)
		}
	}
	// A bare call sends the job and nothing else: the defaults -- every rank,
	// the built-in sampler, the server's timeout -- belong to the server, and
	// restating them here would be a second place for them to drift.
	var bare map[string]any
	if err := json.Unmarshal(seen[0].Body, &bare); err != nil {
		t.Fatalf("body 0: %v", err)
	}
	if len(bare) != 0 {
		t.Fatalf("a call naming only the job sent more than that: %s", seen[0].Body)
	}
	assertBody(t, seen[1].Body, map[string]any{
		"ranks":          []any{float64(0), float64(127)},
		"timeoutSeconds": float64(5),
		"command":        []any{"gdb", "-p", "1", "-batch", "-ex", "bt"},
	})

	// The reply is the server's grouping, so the model reads the distinct
	// stacks and which ranks failed rather than diffing 128 dumps itself.
	// The envelope JSON-escapes the payload, so the field names are matched
	// without their quotes.
	for _, want := range []string{"groups", "failed", "timed out after 15s"} {
		if !strings.Contains(responses[2], want) {
			t.Fatalf("kp_train_dump_stacks reply is missing %s: %s", want, responses[2])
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

// A retried identical call must converge on the object the first one created.
// An agent retries after a timeout by design, and a second training job is a
// worse outcome than any name this could pick — so the derived name is a digest
// of the arguments, and asking twice with the same arguments names the same
// object. The hub answers a duplicate create with the existing object.
func TestCreateBodyDerivesAStableName(t *testing.T) {
	args := func() map[string]any {
		return map[string]any{"algorithm": "grpo", "rollout": map[string]any{"replicas": float64(2)}}
	}
	first := createBody("rl", args(), "acme")
	again := createBody("rl", args(), "acme")
	if first["name"] != again["name"] {
		t.Fatalf("the same call derived two names: %v then %v", first["name"], again["name"])
	}
	if name, _ := first["name"].(string); !strings.HasPrefix(name, "rl-") {
		t.Fatalf("derived name %q does not carry the kind prefix", first["name"])
	}
	if first["workspace"] != "acme" {
		t.Fatalf("workspace = %v, want the session's", first["workspace"])
	}
	// Different arguments are different work, and must not collide.
	if other := createBody("rl", map[string]any{"algorithm": "ppo"}, "acme"); other["name"] == first["name"] {
		t.Fatalf("two different jobs were given the same name %q", first["name"])
	}
}

// A caller that named the object, or chose a tenant, is stating an intent the
// server must not overwrite.
func TestCreateBodyKeepsWhatTheCallerStated(t *testing.T) {
	body := createBody("claim", map[string]any{"pool": "p", "name": "mine", "workspace": "other"}, "acme")
	if body["name"] != "mine" {
		t.Fatalf("name = %v, want the caller's", body["name"])
	}
	if body["workspace"] != "other" {
		t.Fatalf("workspace = %v, want the caller's", body["workspace"])
	}
}

func TestMCPSchemaWorksOffline(t *testing.T) {
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	// No ServerURL, no APIKey: kp_schema must still succeed offline.
	a := &ui.Attributes{}
	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kp_schema","arguments":{"kind":"DevBox"}}}` + "\n"
	var out bytes.Buffer
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	var resp rpcResponse
	if err := json.Unmarshal(out.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if resp.Error != nil {
		t.Fatalf("expected offline kp_schema to succeed, got error: %+v", resp.Error)
	}
	if !strings.Contains(out.String(), "DevBox") {
		t.Fatalf("expected DevBox schema in output, got: %s", out.String())
	}
}

func TestMCPLogsImageBuildInventoryAndEnvWorkspace(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.RequestURI(), Body: body})
		if strings.Contains(r.URL.Path, "/logs") {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			fmt.Fprint(w, "line1\nline2\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()

	t.Setenv(ui.EnvWorkspace, "env-ws")

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kp_instancetype_list","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"kp_image_build","arguments":{"name":"my-build","source":"https://git.example/repo.git","dockerfile":"Dockerfile.gpu","target":"reg/app:v1"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_logs","arguments":{"kind":"devbox","name":"box-1","tailLines":50}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	// Notice Workspace is empty on Attributes so it must come from client.Workspace (KP_WORKSPACE).
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	if len(seen) != 3 {
		t.Fatalf("expected 3 API calls, got %d: %+v", len(seen), seen)
	}
	if seen[0].Path != "/v1/instancetypes" {
		t.Fatalf("kp_instancetype_list hit %q, want /v1/instancetypes", seen[0].Path)
	}
	if seen[1].Path != "/v1/imagebuilds" {
		t.Fatalf("kp_image_build hit %q, want /v1/imagebuilds", seen[1].Path)
	}
	var buildBody map[string]any
	if err := json.Unmarshal(seen[1].Body, &buildBody); err != nil {
		t.Fatalf("unmarshal build body: %v", err)
	}
	if buildBody["workspace"] != "env-ws" || buildBody["mode"] != "BuildKit" || buildBody["targetImage"] != "reg/app:v1" {
		t.Fatalf("unexpected imagebuild payload: %s", seen[1].Body)
	}
	bc, _ := buildBody["buildContext"].(map[string]any)
	if bc["gitURL"] != "https://git.example/repo.git" || bc["dockerfile"] != "Dockerfile.gpu" {
		t.Fatalf("unexpected buildContext: %v", bc)
	}
	if seen[2].Path != "/v1/devboxes/box-1/logs?tailLines=50" {
		t.Fatalf("kp_logs hit %q, want /v1/devboxes/box-1/logs?tailLines=50", seen[2].Path)
	}
	responses := decodeResponses(t, out.String())
	if !strings.Contains(responses[2], `line1\\nline2\\n`) {
		t.Fatalf("expected streamed log text in MCP response, got: %s", responses[2])
	}
}

func TestMCPDevBoxCreateStandardFields(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.RequestURI(), Body: body})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()

	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kp_devbox_create","arguments":{"workspace":"acme","name":"box-1","image":"ubuntu:24.04","instanceType":"cpu-2c4g","resourcePool":"cpu-aux","systemDisk":{"sizeGiB":120,"storageClassName":"fast-nvme","retentionDaysAfterStop":7},"access":{"ssh":{"publicKeys":["ssh-ed25519 AAAA alice@host"]},"ports":[{"name":"web","port":8080,"protocol":"HTTP"}]},"lifecycle":{"idleShutdownMinutes":45,"maxRuntimeHours":24}}}}` + "\n"
	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if len(seen) != 1 || seen[0].Path != "/v1/devboxes" {
		t.Fatalf("unexpected calls: %+v", seen)
	}
	var payload map[string]any
	if err := json.Unmarshal(seen[0].Body, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	sd, _ := payload["systemDisk"].(map[string]any)
	access, _ := payload["access"].(map[string]any)
	sshCfg, _ := access["ssh"].(map[string]any)
	keys, _ := sshCfg["publicKeys"].([]any)
	lc, _ := payload["lifecycle"].(map[string]any)
	if payload["name"] != "box-1" || payload["instanceType"] != "cpu-2c4g" || payload["resourcePool"] != "cpu-aux" || sd["sizeGiB"] != float64(120) || sd["retentionDaysAfterStop"] != float64(7) || len(keys) != 1 || lc["maxRuntimeHours"] != float64(24) {
		t.Fatalf("unexpected MCP devbox create payload: %s", seen[0].Body)
	}
}

func TestMCPDevBoxCreateZeroConfig(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.RequestURI(), Body: body})
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	}))
	defer srv.Close()

	in := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kp_devbox_create","arguments":{"workspace":"acme","name":"box-zero"}}}` + "\n"
	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	if len(seen) != 1 || seen[0].Path != "/v1/devboxes" {
		t.Fatalf("unexpected calls: %+v", seen)
	}
	var payload map[string]any
	if err := json.Unmarshal(seen[0].Body, &payload); err != nil {
		t.Fatalf("unmarshal payload: %v", err)
	}
	if payload["name"] != "box-zero" || payload["workspace"] != "acme" {
		t.Fatalf("unexpected zero-config MCP payload: %s", seen[0].Body)
	}
}

func TestMCPNewToolsAndCallToolErrorResult(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.RequestURI(), Body: body})
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/v1/devboxes/missing" {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"code":"NOT_FOUND","message":"no such devbox","retryable":false}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	// Verify tool catalogue schemas match implementation.
	tools := MCPTools()
	toolMap := map[string]Tool{}
	for _, tl := range tools {
		toolMap[tl.Name] = tl
	}
	for _, reqName := range []string{"kp_inventory", "kp_list", "kp_get", "kp_apply", "kp_delete", "kp_sandbox_release"} {
		if _, ok := toolMap[reqName]; !ok {
			t.Fatalf("missing MCP tool %s", reqName)
		}
	}
	imgDesc, _ := toolMap["kp_image_build"].InputSchema["properties"].(map[string]any)["buildContext"].(map[string]any)["description"].(string)
	if !strings.Contains(imgDesc, "inlineFiles") || strings.Contains(imgDesc, "inlineDockerfile") {
		t.Fatalf("unexpected kp_image_build buildContext description: %q", imgDesc)
	}

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kp_inventory","arguments":{}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"kp_list","arguments":{"kind":"trainjob","labelSelector":"team=a"}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_get","arguments":{"kind":"devbox","name":"missing"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_apply","arguments":{"manifest":"kind: DevBox"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kp_sandbox_release","arguments":{"claim":"c1"}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"kp_delete","arguments":{"kind":"devbox","name":"box-1"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"kp_inventory","arguments":{"resourcePool":"h100"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	want := []struct{ method, path string }{
		{http.MethodGet, "/v1/inventory"},
		{http.MethodGet, "/v1/trainjobs?labelSelector=team%3Da"},
		{http.MethodGet, "/v1/devboxes/missing"},
		{http.MethodPost, "/v1/apply"},
		{http.MethodPost, "/v1/sandboxclaims/c1:release"},
		{http.MethodDelete, "/v1/devboxes/box-1"},
		{http.MethodGet, "/v1/inventory?resourcePool=h100"},
	}
	if len(seen) != len(want) {
		t.Fatalf("seen = %+v, want %d calls", seen, len(want))
	}
	for i, w := range want {
		if seen[i].Method != w.method || seen[i].Path != w.path {
			t.Fatalf("call %d = %s %s, want %s %s", i, seen[i].Method, seen[i].Path, w.method, w.path)
		}
	}

	// API errors must return CallToolResult{isError: true} instead of JSON-RPC -32603.
	responses := decodeResponses(t, out.String())
	var rpcErrCheck struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
		Error *rpcError `json:"error"`
	}
	if err := json.Unmarshal([]byte(responses[2]), &rpcErrCheck); err != nil {
		t.Fatalf("decode error response: %v", err)
	}
	if rpcErrCheck.Error != nil || !rpcErrCheck.Result.IsError || len(rpcErrCheck.Result.Content) == 0 || !strings.Contains(rpcErrCheck.Result.Content[0].Text, "NOT_FOUND") {
		t.Fatalf("expected MCP CallToolResult isError=true with NOT_FOUND, got: %s", responses[2])
	}
}

func TestMCPInferLifecycleTools(t *testing.T) {
	var seen []recorded
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		seen = append(seen, recorded{Method: r.Method, Path: r.URL.RequestURI(), Body: body})
		if strings.Contains(r.URL.Path, "/logs") {
			w.Header().Set("Content-Type", "text/plain")
			_, _ = io.WriteString(w, "ok\n")
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer srv.Close()

	in := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"kp_infer_instances","arguments":{"service":"qwen"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"kp_infer_exec","arguments":{"service":"qwen","replica":1,"command":["nvidia-smi"]}}}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_infer_promote","arguments":{"service":"qwen","revision":"rev-2"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_infer_rollback","arguments":{"service":"qwen"}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kp_infer_isolate","arguments":{"service":"qwen","pod":"qwen-0","isolated":false}}}`,
		`{"jsonrpc":"2.0","id":6,"method":"tools/call","params":{"name":"kp_infer_recreate","arguments":{"service":"qwen","pod":"qwen-0"}}}`,
		`{"jsonrpc":"2.0","id":7,"method":"tools/call","params":{"name":"kp_logs","arguments":{"kind":"inferservice","name":"qwen","canary":true,"tailLines":20}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Workspace: "acme"}
	cmd := &cobra.Command{}
	cmd.SetContext(t.Context())
	if err := Serve(cmd, a, strings.NewReader(in), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}

	want := []struct{ method, path string }{
		{http.MethodGet, "/v1/inferservices/qwen/instances"},
		{http.MethodPost, "/v1/inferservices/qwen:exec"},
		{http.MethodPost, "/v1/inferservices/qwen:promote"},
		{http.MethodPost, "/v1/inferservices/qwen:rollback"},
		{http.MethodPost, "/v1/inferservices/qwen:unisolateInstance"},
		{http.MethodPost, "/v1/inferservices/qwen:recreateInstance"},
		{http.MethodGet, "/v1/inferservices/qwen/logs?canary=true&tailLines=20"},
	}
	if len(seen) != len(want) {
		t.Fatalf("seen = %+v, want %d calls", seen, len(want))
	}
	for i, w := range want {
		if seen[i].Method != w.method || seen[i].Path != w.path {
			t.Fatalf("call %d = %s %s, want %s %s", i, seen[i].Method, seen[i].Path, w.method, w.path)
		}
	}
}
