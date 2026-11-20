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

// Package mcp is the Model Context Protocol server `kpctl mcp serve` runs.
//
// It lives in its own package for the same reason pkg/schema does: the
// protocol loop, the tool schemas and the calls behind them are one unit that
// an MCP host depends on, and none of them needs the rest of the CLI. The
// cobra wiring that starts it stays in cli/.
package mcp

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"

	"github.com/spf13/cobra"

	kpcli "github.com/scclabs/kubeport/cli/cmd"
	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/schema"
)

// JSON-RPC 2.0 error codes used by the MCP surface.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

// JSON-RPC envelope types. MCP is request/notification based, so every
// inbound message is routed by method and the id is echoed back.

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Tool is one MCP tool definition.
type Tool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
}

// Serve runs the stdio JSON-RPC loop until r is exhausted.
func Serve(cmd *cobra.Command, a *ui.Attributes, r io.Reader, w io.Writer) error {
	in := bufio.NewReaderSize(r, 1<<20)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)

	for {
		line, err := in.ReadBytes('\n')
		if len(line) == 0 && err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}

		var req rpcRequest
		if unmarshalErr := json.Unmarshal(line, &req); unmarshalErr != nil {
			_ = enc.Encode(rpcResponse{
				JSONRPC: "2.0",
				Error:   &rpcError{Code: rpcParseError, Message: unmarshalErr.Error()},
			})
			continue
		}

		resp := handleRPC(cmd, a, &req)
		// Notifications (no id) never get a response.
		if len(req.ID) != 0 {
			_ = enc.Encode(resp)
		}
		if err == io.EOF {
			return nil
		}
	}
}

func handleRPC(cmd *cobra.Command, a *ui.Attributes, req *rpcRequest) rpcResponse {
	reply := func(result any, rerr *rpcError) rpcResponse {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr}
	}

	switch req.Method {
	case "initialize":
		return reply(map[string]any{
			"protocolVersion": "2025-06-18",
			"serverInfo": map[string]string{
				"name":    "kpctl",
				"version": kpcli.Version,
			},
			"capabilities": map[string]any{
				"tools": map[string]any{"listChanged": false},
			},
		}, nil)

	case "notifications/initialized", "initialized":
		return reply(nil, nil)

	case "ping":
		return reply(map[string]any{}, nil)

	case "tools/list":
		return reply(map[string]any{"tools": MCPTools()}, nil)

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return reply(nil, &rpcError{Code: rpcInvalidParams, Message: err.Error()})
		}
		result, err := callTool(cmd, a, params.Name, params.Arguments)
		if err != nil {
			var apiErr *ui.Error
			if ok := ui.AsError(err, &apiErr); ok {
				return reply(nil, &rpcError{Code: rpcInternalError, Message: apiErr.Code, Data: apiErr})
			}
			return reply(nil, &rpcError{Code: rpcInternalError, Message: err.Error()})
		}
		return reply(map[string]any{
			"content": []map[string]string{
				{"type": "text", "text": mustJSON(result)},
			},
			"isError": false,
		}, nil)

	default:
		return reply(nil, &rpcError{Code: rpcMethodNotFound, Message: "unknown method " + req.Method})
	}
}

// MCPTools is the tool catalogue exposed to MCP hosts.
//
// Descriptions state when to use each tool, because that is the text a host
// model actually reads to choose one.
func MCPTools() []Tool {
	return []Tool{
		{
			Name:        "kp_cluster_list",
			Description: "List every kubeport compute cluster with region, connection mode, health and enabled capabilities. Call this first to discover valid --cluster values.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "kp_instancetype_list",
			Description: "List instance types with the number of instances startable right now in each cluster. Use before submitting a job so the request matches real free capacity.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "kp_devbox_create",
			Description: "Create an interactive GPU or CPU development machine with a persistent system disk.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace":    map[string]any{"type": "string"},
					"name":         map[string]any{"type": "string"},
					"image":        map[string]any{"type": "string"},
					"instanceType": map[string]any{"type": "string"},
					"resourcePool": map[string]any{"type": "string"},
					"cluster":      map[string]any{"type": "string"},
				},
				"required": []string{"name", "image", "instanceType", "resourcePool"},
			},
		},
		{
			Name:        "kp_train_submit",
			Description: "Submit a distributed training job. Pass the TrainJob spec fields directly; the call waits for the acceptance response. The workspace and the object name are filled from the session unless the spec sets them.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"spec": map[string]any{"type": "object"}},
				"required":   []string{"spec"},
			},
		},
		{
			Name:        "kp_image_build",
			Description: "Build a container image from a Dockerfile or a source repository and push it to the workspace registry. Returns an ImageBuild whose status carries the image reference the devbox or job should then use.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":       map[string]any{"type": "string"},
					"source":     map[string]any{"type": "string", "description": "git URL or image reference"},
					"dockerfile": map[string]any{"type": "string", "description": "path to the Dockerfile inside the context"},
					"context":    map[string]any{"type": "string", "description": "build context, defaults to the source root"},
					"target":     map[string]any{"type": "string", "description": "multi-stage build target"},
					"args":       map[string]any{"type": "object", "description": "build args, string to string"},
				},
				"required": []string{"name", "source"},
			},
		},
		{
			Name:        "kp_rl_submit",
			Description: "Submit a reinforcement-learning job (rollout + trainer + environment roles). Pass the RLJob spec fields directly: framework, algorithm (grpo for group-relative policy optimization), rollout, trainer, and optionally environment with the claim from kp_sandbox_claim. The workspace and the object name are filled from the session unless the spec sets them.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"spec": map[string]any{"type": "object"}},
				"required":   []string{"spec"},
			},
		},
		{
			Name:        "kp_sandbox_claim",
			Description: "Claim a warm isolated sandbox and return its exec endpoint. Prefer this over creating pods when an agent needs to run untrusted code. The claim is named after the request unless a name is given; the reply carries the name the exec call needs.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"pool":       map[string]any{"type": "string"},
					"ttlSeconds": map[string]any{"type": "integer", "default": 1800},
					"name":       map[string]any{"type": "string", "description": "optional claim name; defaults to one derived from the request"},
					"workspace":  map[string]any{"type": "string"},
					"cluster":    map[string]any{"type": "string"},
				},
				"required": []string{"pool"},
			},
		},
		{
			Name:        "kp_sandbox_exec",
			Description: "Execute a command inside a claimed sandbox and return stdout, stderr and the exit code.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"claim":   map[string]any{"type": "string"},
					"command": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				},
				"required": []string{"claim", "command"},
			},
		},
		{
			Name:        "kp_logs",
			Description: "Fetch recent logs for a workload (devbox, trainjob, inferservice, rljob) to diagnose a failure.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string", "enum": []string{"devbox", "trainjob", "inferservice", "rljob"}},
					"name":      map[string]any{"type": "string"},
					"tailLines": map[string]any{"type": "integer", "default": 200},
				},
				"required": []string{"kind", "name"},
			},
		},
		{
			Name:        "kp_schema",
			Description: "Return the JSON Schema and a minimal example for a kubeport kind, so generated manifests are valid on the first attempt.",
			InputSchema: map[string]any{
				"type":       "object",
				"properties": map[string]any{"kind": map[string]any{"type": "string"}},
				"required":   []string{"kind"},
			},
		},
	}
}

// devboxCreateFields is the devbox create payload the hub accepts, mirroring
// the kp_devbox_create schema. Listing it once keeps the schema and the body
// from drifting apart.
var devboxCreateFields = []string{"name", "image", "instanceType", "resourcePool"}

// createBody completes a create payload with the two fields the hub's route
// requires and an agent should not have to supply.
//
//   - metadata.name. The hub refuses a manifest without a name, and a claim or
//     a job is named by the platform rather than by the model. Supplying one is
//     allowed; omitting it derives one from the arguments, so a retried
//     identical call converges on the object the first call created instead of
//     submitting the work twice. That is the retry an agent performs after a
//     timeout, and duplicating a job is worse than any name it could pick.
//   - spec.workspace. Every namespaced kind in the contract requires it. The
//     session already resolved the tenant, so the server states it once here
//     instead of asking every model to echo it back — and a model that echoed a
//     different one would have the call rejected by the spoke, or accept it and
//     record the job against the wrong tenant.
//
// A body that already carries either field keeps it: the caller who named the
// object means it.
func createBody(prefix string, body map[string]any, workspace string) map[string]any {
	if body == nil {
		body = map[string]any{}
	}
	if workspace != "" {
		if _, set := body["workspace"]; !set {
			body["workspace"] = workspace
		}
	}
	if n, ok := body["name"].(string); ok && n != "" {
		return body
	}
	// encoding/json sorts map keys, so the digest is stable across calls and
	// across processes.
	raw, err := json.Marshal(body)
	if err != nil {
		raw = []byte(fmt.Sprint(body))
	}
	sum := sha256.Sum256(raw)
	body["name"] = fmt.Sprintf("%s-%s", prefix, hex.EncodeToString(sum[:4]))
	return body
}

// specBody is the arguments object a submit tool posts as the kind's spec.
func specBody(v any) map[string]any {
	if m, ok := v.(map[string]any); ok {
		return m
	}
	return map[string]any{}
}

func callTool(cmd *cobra.Command, a *ui.Attributes, name string, raw json.RawMessage) (any, error) {
	args := map[string]json.RawMessage{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: err.Error()}
		}
	}
	str := func(key string) string {
		var s string
		_ = json.Unmarshal(args[key], &s)
		return s
	}
	obj := func(key string) any {
		var v any
		_ = json.Unmarshal(args[key], &v)
		return v
	}

	// Tool calls inherit the session's transport by default; a per-call
	// cluster lets one MCP server target several clusters.
	callAttrs := *a
	if c := str("cluster"); c != "" {
		callAttrs.Cluster = c
	}
	if w := str("workspace"); w != "" {
		callAttrs.Workspace = w
	}

	client, err := hubapi.NewClient(&callAttrs)
	if err != nil {
		return nil, err
	}
	ctx := cmd.Context()

	// Each branch fills `out` and returns it with the call's error, so the
	// agent receives a partial payload alongside a *ui.Error on failure.
	var out any
	switch name {
	case "kp_cluster_list":
		err = client.Get(ctx, "/api/v1/clusters", &out)
	case "kp_instancetype_list":
		err = client.Get(ctx, "/api/v1/instancetypes", &out)
	case "kp_devbox_create":
		// Only the documented fields enter the body. Posting the whole
		// arguments object smuggled `cluster` and `workspace` in as spec
		// fields, which the API server then rejects as unknown.
		body := map[string]any{}
		for _, k := range devboxCreateFields {
			if v := obj(k); v != nil {
				body[k] = v
			}
		}
		err = client.Post(ctx, "/api/v1/devboxes", createBody("devbox", body, callAttrs.Workspace), &out)
	case "kp_image_build":
		body := map[string]any{}
		for _, k := range []string{"name", "source", "dockerfile", "context", "target", "args"} {
			if v := obj(k); v != nil {
				body[k] = v
			}
		}
		err = client.Post(ctx, "/api/v1/imagebuilds", createBody("build", body, callAttrs.Workspace), &out)
	case "kp_train_submit":
		err = client.Post(ctx, "/api/v1/trainjobs",
			createBody("train", specBody(obj("spec")), callAttrs.Workspace), &out)
	case "kp_rl_submit":
		err = client.Post(ctx, "/api/v1/rljobs",
			createBody("rl", specBody(obj("spec")), callAttrs.Workspace), &out)
	case "kp_sandbox_claim":
		body := map[string]any{"pool": str("pool")}
		if ttl := obj("ttlSeconds"); ttl != nil {
			body["ttlSeconds"] = ttl
		}
		// A claim is named by the platform unless the caller asks for a
		// particular one, and the name is what the exec call refers back to.
		if n := str("name"); n != "" {
			body["name"] = n
		}
		err = client.Post(ctx, "/api/v1/sandboxclaims", createBody("claim", body, callAttrs.Workspace), &out)
	case "kp_sandbox_exec":
		path := "/api/v1/sandboxclaims/" + str("claim") + ":exec"
		err = client.Post(ctx, path, map[string]any{"command": obj("command")}, &out)
	case "kp_logs":
		path := fmt.Sprintf("/api/v1/%s/%s/logs", str("kind"), str("name"))
		err = client.Get(ctx, path, &out)
	case "kp_schema":
		kind := str("kind")
		// Case-insensitive, like `kpctl schema`: a model that says "DevBox"
		// should not be told the kind does not exist.
		entry, ok := schema.Lookup(kind)
		if !ok {
			return nil, &ui.Error{Code: "UNKNOWN_KIND", Message: "no schema for " + kind, Hint: "known: " + fmt.Sprint(schema.Known())}
		}
		return entry, nil
	default:
		return nil, &ui.Error{Code: "UNKNOWN_TOOL", Message: "unknown tool " + name}
	}
	return out, err
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return `{"error":"marshal failed"}`
	}
	return string(raw)
}
