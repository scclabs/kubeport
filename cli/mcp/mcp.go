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
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	kpcli "github.com/scclabs/kubeport/cli/cmd"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/kinds"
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
				"version": kpcli.BuildVersion(),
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
				if apiErr.Code == "INVALID_PARAMS" || apiErr.Code == "UNKNOWN_TOOL" {
					return reply(nil, &rpcError{Code: rpcInvalidParams, Message: apiErr.Message, Data: apiErr})
				}
				payload := map[string]any{
					"code":      apiErr.Code,
					"message":   apiErr.Message,
					"hint":      apiErr.Hint,
					"retryable": apiErr.Retryable,
				}
				if result != nil {
					payload["partial"] = result
				}
				return reply(map[string]any{
					"content": []map[string]string{
						{"type": "text", "text": mustJSON(payload)},
					},
					"isError": true,
				}, nil)
			}
			payload := map[string]any{"code": "ERROR", "message": err.Error(), "retryable": false}
			if result != nil {
				payload["partial"] = result
			}
			return reply(map[string]any{
				"content": []map[string]string{
					{"type": "text", "text": mustJSON(payload)},
				},
				"isError": true,
			}, nil)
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
			Description: "Return the compute cluster's region, health, Kubernetes version, and enabled capabilities.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "kp_instancetype_list",
			Description: "List InstanceType catalog specs (CPU, memory, GPU, RDMA). Use kp_inventory for live startable counts per pool.",
			InputSchema: map[string]any{"type": "object", "properties": map[string]any{}},
		},
		{
			Name:        "kp_inventory",
			Description: "List live startable counts per ResourcePool and InstanceType from the cluster inventory cache, optionally filtered by resourcePool.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"resourcePool": map[string]any{"type": "string", "description": "optional ResourcePool name filter"},
				},
			},
		},
		{
			Name:        "kp_devbox_create",
			Description: "Create an interactive GPU or CPU development machine with a persistent system disk. Only name is required; image, instanceType, resourcePool, queue (ondemand), and volumes default automatically.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"workspace":    map[string]any{"type": "string"},
					"name":         map[string]any{"type": "string"},
					"image":        map[string]any{"type": "string"},
					"instanceType": map[string]any{"type": "string"},
					"resourcePool": map[string]any{"type": "string"},
					"queue":        map[string]any{"type": "string"},
					"systemDisk":   map[string]any{"type": "object", "description": "optional system disk config {sizeGiB, storageClassName, persistWorkspace, retentionDaysAfterStop}"},
					"access":       map[string]any{"type": "object", "description": "optional access config {ssh: {enabled, publicKeys}, ports: [{name, port, protocol}]}"},
					"lifecycle":    map[string]any{"type": "object", "description": "optional lifecycle limits {idleShutdownMinutes, maxRuntimeHours}"},
					"volumes":      map[string]any{"type": "array"},
				},
				"required": []string{"name"},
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
			Name:        "kp_train_exec",
			Description: "Run one command inside a single rank of a running TrainJob and return its stdout, stderr and exit code. The rank defaults to 0; the pod is resolved from the job name and the rank, so no pod name is needed. A non-zero exit code is the command's own result, not a failed call.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"job":       map[string]any{"type": "string"},
					"command":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"rank":      map[string]any{"type": "integer", "default": 0, "description": "0-based rank to run in, below the job's spec.workers"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"job", "command"},
			},
		},
		{
			Name:        "kp_train_dump_stacks",
			Description: "Collect one stack per worker rank of a running TrainJob in a single call and return the distinct stacks with the ranks that share each one. This is the read side of a hang: when a job produces no logs, the grouped stacks say which ranks agree and which one is holding the others up. With no command each rank is sampled with py-spy, which the image must provide; a command replaces the sampler and runs in every rank. A rank that times out is reported as a rank without a stack, so a partial answer is still a 200 -- read collected and failed rather than treating the call as all-or-nothing.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"job":            map[string]any{"type": "string"},
					"command":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "optional sampler run in each rank; defaults to the built-in py-spy command"},
					"ranks":          map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "ranks to collect; omit to collect every rank of the job"},
					"timeoutSeconds": map[string]any{"type": "integer", "description": "per-rank time limit, default 15, maximum 300"},
					"container":      map[string]any{"type": "string"},
					"workspace":      map[string]any{"type": "string"},
				},
				"required": []string{"job"},
			},
		},
		{
			Name:        "kp_image_build",
			Description: "Build, snapshot, or import a container image into the workspace registry. Returns an ImageBuild whose status carries the image reference the devbox or job should then use.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":           map[string]any{"type": "string"},
					"mode":           map[string]any{"type": "string", "enum": []string{"BuildKit", "Snapshot", "Import", "Commit", "BaseImageScript"}, "default": "BuildKit"},
					"targetImage":    map[string]any{"type": "string", "description": "destination image reference (registry/repo:tag)"},
					"baseImage":      map[string]any{"type": "string", "description": "base or source image reference"},
					"buildScript":    map[string]any{"type": "string", "description": "shell script to layer onto baseImage in BaseImageScript mode"},
					"buildContext":   map[string]any{"type": "object", "description": "ImageBuild buildContext ({type, gitURL, gitRef, dockerfile, inlineFiles})"},
					"sourceRef":      map[string]any{"type": "string", "description": "source DevBox name for Snapshot mode"},
					"platform":       map[string]any{"type": "string", "description": "target OCI platform (e.g. linux/amd64)"},
					"timeoutSeconds": map[string]any{"type": "integer", "description": "build timeout in seconds"},
					"workspace":      map[string]any{"type": "string"},
				},
				"required": []string{"targetImage"},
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
					"claim":     map[string]any{"type": "string"},
					"command":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"claim", "command"},
			},
		},
		{
			Name:        "kp_sandbox_release",
			Description: "Release a claimed sandbox back to its pool.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"claim":     map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"claim"},
			},
		},
		{
			Name:        "kp_infer_instances",
			Description: "List active serving pods and isolation/rollout metadata for an InferService.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service":   map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"service"},
			},
		},
		{
			Name:        "kp_infer_exec",
			Description: "Run one command inside an InferService serving pod and return stdout, stderr, and exitCode.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service":   map[string]any{"type": "string"},
					"command":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"pod":       map[string]any{"type": "string"},
					"replica":   map[string]any{"type": "integer"},
					"role":      map[string]any{"type": "string"},
					"canary":    map[string]any{"type": "boolean"},
					"container": map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"service", "command"},
			},
		},
		{
			Name:        "kp_infer_promote",
			Description: "Promote a staged Canary or ManualBatch rollout on an InferService.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service":   map[string]any{"type": "string"},
					"revision":  map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"service"},
			},
		},
		{
			Name:        "kp_infer_rollback",
			Description: "Rollback an InferService to a prior ControllerRevision (or 'previous').",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service":   map[string]any{"type": "string"},
					"revision":  map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"service"},
			},
		},
		{
			Name:        "kp_infer_isolate",
			Description: "Cordon (isolated=true) or restore (isolated=false) one serving pod in an InferService without restarting it.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service":   map[string]any{"type": "string"},
					"pod":       map[string]any{"type": "string"},
					"isolated":  map[string]any{"type": "boolean", "default": true},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"service", "pod"},
			},
		},
		{
			Name:        "kp_infer_recreate",
			Description: "Delete and recreate one unhealthy or stuck InferService pod by pod name or replica index.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"service":   map[string]any{"type": "string"},
					"pod":       map[string]any{"type": "string"},
					"replica":   map[string]any{"type": "integer"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"service"},
			},
		},
		{
			Name:        "kp_logs",
			Description: "Fetch recent logs for a workload or build (devbox, trainjob, inferservice, rljob, sandbox, sandboxclaim, imagebuild).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string", "enum": []string{"devbox", "trainjob", "inferservice", "rljob", "sandbox", "sandboxclaim", "imagebuild"}},
					"name":      map[string]any{"type": "string"},
					"tailLines": map[string]any{"type": "integer", "default": 200},
					"pod":       map[string]any{"type": "string", "description": "optional pod selector (for inferservice)"},
					"replica":   map[string]any{"type": "integer", "description": "optional replica index (for inferservice)"},
					"role":      map[string]any{"type": "string", "description": "optional P/D role (for inferservice)"},
					"canary":    map[string]any{"type": "boolean", "description": "optional canary filter (for inferservice)"},
					"container": map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"kind", "name"},
			},
		},
		{
			Name:        "kp_list",
			Description: "List resources of any kubeport kind (use plural, singular, or alias name).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":          map[string]any{"type": "string"},
					"workspace":     map[string]any{"type": "string"},
					"labelSelector": map[string]any{"type": "string"},
					"view":          map[string]any{"type": "string", "enum": []string{"summary", "full"}},
				},
				"required": []string{"kind"},
			},
		},
		{
			Name:        "kp_get",
			Description: "Get one kubeport resource by kind and name.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"kind", "name"},
			},
		},
		{
			Name:        "kp_apply",
			Description: "Server-side apply one YAML or JSON resource manifest.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"manifest":  map[string]any{"type": "string", "description": "JSON or YAML manifest for any kubeport kind"},
					"workspace": map[string]any{"type": "string"},
				},
				"required": []string{"manifest"},
			},
		},
		{
			Name:        "kp_delete",
			Description: "Delete one kubeport resource by kind and name.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"workspace": map[string]any{"type": "string"},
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

// devboxCreateFields is the devbox create payload kp-apiserver accepts, mirroring
// the kp_devbox_create schema. Listing it once keeps the schema and the body
// from drifting apart.
var devboxCreateFields = []string{"name", "image", "instanceType", "resourcePool", "queue", "systemDisk", "access", "lifecycle", "volumes"}

// createBody completes a create payload with the two fields kp-apiserver's route
// requires and an agent should not have to supply.
//
//   - metadata.name. kp-apiserver refuses a manifest without a name, and a claim or
//     a job is named by the platform rather than by the model. Supplying one is
//     allowed; omitting it derives one from the arguments, so a retried
//     identical call converges on the object the first call created instead of
//     submitting the work twice. That is the retry an agent performs after a
//     timeout, and duplicating a job is worse than any name it could pick.
//   - spec.workspace. Every namespaced kind in the contract requires it. The
//     session already resolved the tenant, so the client states it once here
//     instead of asking every model to echo it back — and a model that echoed a
//     different one would have the call rejected by the server, or accept it and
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

	// Offline tool: schema lookup does not require API server connectivity or config.
	if name == "kp_schema" {
		kind := str("kind")
		// Case-insensitive, like `kpctl schema`: a model that says "DevBox"
		// should not be told the kind does not exist.
		entry, ok := schema.Lookup(kind)
		if !ok {
			return nil, &ui.Error{Code: "UNKNOWN_KIND", Message: "no schema for " + kind, Hint: "known: " + fmt.Sprint(schema.Known())}
		}
		return entry, nil
	}

	// Tool calls inherit the session's transport by default.
	callAttrs := *a
	if w := str("workspace"); w != "" {
		callAttrs.Workspace = w
	}

	client, err := apiclient.NewClient(&callAttrs)
	if err != nil {
		return nil, err
	}
	ctx := cmd.Context()

	// Each branch fills `out` and returns it with the call's error, so the
	// agent receives a partial payload alongside a *ui.Error on failure.
	var out any
	switch name {
	case "kp_cluster_list":
		err = client.Get(ctx, "/v1/overview", &out)
	case "kp_instancetype_list":
		err = client.Get(ctx, "/v1/instancetypes", &out)
	case "kp_inventory":
		path := "/v1/inventory"
		pool := strings.TrimSpace(str("resourcePool"))
		if pool == "" {
			pool = strings.TrimSpace(str("pool"))
		}
		if pool != "" {
			path += "?resourcePool=" + url.QueryEscape(pool)
		}
		err = client.Get(ctx, path, &out)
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
		err = client.Post(ctx, "/v1/devboxes", createBody("devbox", body, client.Workspace), &out)
	case "kp_image_build":
		body := map[string]any{}
		for _, k := range []string{"name", "mode", "targetImage", "baseImage", "buildScript", "buildContext", "sourceRef", "platform", "timeoutSeconds"} {
			if v := obj(k); v != nil {
				body[k] = v
			}
		}
		// Backward-compatible mapping for callers passing legacy source/dockerfile/target fields.
		if _, hasMode := body["mode"]; !hasMode {
			body["mode"] = "BuildKit"
		}
		if _, hasTarget := body["targetImage"]; !hasTarget {
			if t := str("target"); t != "" {
				body["targetImage"] = t
			} else if n := str("name"); n != "" {
				body["targetImage"] = n
			}
		}
		if _, hasCtx := body["buildContext"]; !hasCtx {
			if src := str("source"); src != "" {
				bc := map[string]any{"type": "Git", "gitURL": src}
				if df := str("dockerfile"); df != "" {
					bc["dockerfile"] = df
				}
				body["buildContext"] = bc
			}
		}
		err = client.Post(ctx, "/v1/imagebuilds", createBody("build", body, client.Workspace), &out)
	case "kp_train_submit":
		err = client.Post(ctx, "/v1/trainjobs",
			createBody("train", specBody(obj("spec")), client.Workspace), &out)
	case "kp_train_exec":
		job := str("job")
		if job == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "job is required"}
		}
		body := map[string]any{"command": obj("command")}
		// Rank 0 is the server's default, so a caller that does not care which
		// rank it lands in sends no rank at all instead of a field restating
		// the default. A rank that is sent is the caller's choice and travels.
		if rank := obj("rank"); rank != nil {
			body["rank"] = rank
		}
		err = client.Post(ctx, "/v1/trainjobs/"+url.PathEscape(job)+":exec", body, &out)
	case "kp_train_dump_stacks":
		job := str("job")
		if job == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "job is required"}
		}
		body := map[string]any{}
		// Every field is optional: the server's defaults collect every rank
		// with the built-in sampler, so an agent that just wants to know why a
		// job is hung sends the job name and nothing else.
		for _, k := range []string{"command", "ranks", "timeoutSeconds", "container"} {
			if v := obj(k); v != nil {
				body[k] = v
			}
		}
		err = client.Post(ctx, "/v1/trainjobs/"+url.PathEscape(job)+":dumpStacks", body, &out)
	case "kp_rl_submit":
		err = client.Post(ctx, "/v1/rljobs",
			createBody("rl", specBody(obj("spec")), client.Workspace), &out)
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
		err = client.Post(ctx, "/v1/sandboxclaims", createBody("claim", body, client.Workspace), &out)
	case "kp_sandbox_exec":
		claim := str("claim")
		if claim == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "claim is required"}
		}
		path := "/v1/sandboxclaims/" + url.PathEscape(claim) + ":exec"
		err = client.Post(ctx, path, map[string]any{"command": obj("command")}, &out)
	case "kp_sandbox_release":
		claim := str("claim")
		if claim == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "claim is required"}
		}
		path := "/v1/sandboxclaims/" + url.PathEscape(claim) + ":release"
		err = client.Post(ctx, path, nil, &out)
	case "kp_list":
		kindStr := str("kind")
		k, kErr := kinds.LookupKind(kindStr)
		if kErr != nil {
			return nil, &ui.Error{Code: "UNKNOWN_KIND", Message: kErr.Error()}
		}
		q := url.Values{}
		if sel := str("labelSelector"); sel != "" {
			q.Set("labelSelector", sel)
		}
		if view := str("view"); view != "" {
			q.Set("view", view)
		}
		path := "/v1/" + k.Plural
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
		err = client.Get(ctx, path, &out)
	case "kp_get":
		kindStr := str("kind")
		resName := str("name")
		if resName == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "name is required"}
		}
		k, kErr := kinds.LookupKind(kindStr)
		if kErr != nil {
			return nil, &ui.Error{Code: "UNKNOWN_KIND", Message: kErr.Error()}
		}
		err = client.Get(ctx, "/v1/"+k.Plural+"/"+url.PathEscape(resName), &out)
	case "kp_apply":
		manifest := str("manifest")
		if manifest == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "manifest is required"}
		}
		err = client.Post(ctx, "/v1/apply", map[string]any{"manifest": manifest}, &out)
	case "kp_delete":
		kindStr := str("kind")
		resName := str("name")
		if resName == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "name is required"}
		}
		k, kErr := kinds.LookupKind(kindStr)
		if kErr != nil {
			return nil, &ui.Error{Code: "UNKNOWN_KIND", Message: kErr.Error()}
		}
		err = client.Delete(ctx, "/v1/"+k.Plural+"/"+url.PathEscape(resName), &out)
	case "kp_infer_instances":
		svc := str("service")
		if svc == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "service is required"}
		}
		err = client.Get(ctx, "/v1/inferservices/"+url.PathEscape(svc)+"/instances", &out)
	case "kp_infer_exec":
		svc := str("service")
		if svc == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "service is required"}
		}
		body := map[string]any{"command": obj("command")}
		for _, k := range []string{"pod", "replica", "role", "canary", "container"} {
			if v := obj(k); v != nil {
				body[k] = v
			}
		}
		err = client.Post(ctx, "/v1/inferservices/"+url.PathEscape(svc)+":exec", body, &out)
	case "kp_infer_promote":
		svc := str("service")
		if svc == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "service is required"}
		}
		body := map[string]any{}
		if rev := str("revision"); rev != "" {
			body["revision"] = rev
		}
		err = client.Post(ctx, "/v1/inferservices/"+url.PathEscape(svc)+":promote", body, &out)
	case "kp_infer_rollback":
		svc := str("service")
		if svc == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "service is required"}
		}
		body := map[string]any{}
		if rev := str("revision"); rev != "" {
			body["revision"] = rev
		}
		err = client.Post(ctx, "/v1/inferservices/"+url.PathEscape(svc)+":rollback", body, &out)
	case "kp_infer_isolate":
		svc := str("service")
		pod := str("pod")
		if svc == "" || pod == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "service and pod are required"}
		}
		isolated := true
		if rawIso, ok := obj("isolated").(bool); ok {
			isolated = rawIso
		}
		action := "isolateInstance"
		if !isolated {
			action = "unisolateInstance"
		}
		err = client.Post(ctx, "/v1/inferservices/"+url.PathEscape(svc)+":"+action, map[string]any{"pod": pod}, &out)
	case "kp_infer_recreate":
		svc := str("service")
		if svc == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "service is required"}
		}
		body := map[string]any{}
		if p := str("pod"); p != "" {
			body["pod"] = p
		}
		if rep := obj("replica"); rep != nil {
			body["replica"] = rep
		}
		err = client.Post(ctx, "/v1/inferservices/"+url.PathEscape(svc)+":recreateInstance", body, &out)
	case "kp_logs":
		kind := str("kind")
		resName := str("name")
		if resName == "" {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "name is required"}
		}
		plural := kind
		if k, err := kinds.LookupKind(kind); err == nil {
			plural = k.Plural
		}
		q := url.Values{}
		var tail int
		if err := json.Unmarshal(args["tailLines"], &tail); err == nil && tail > 0 {
			q.Set("tailLines", strconv.Itoa(tail))
		} else {
			q.Set("tailLines", "200")
		}
		for _, k := range []string{"pod", "role", "container"} {
			if s := str(k); s != "" {
				q.Set(k, s)
			}
		}
		if rep := obj("replica"); rep != nil {
			q.Set("replica", fmt.Sprint(rep))
		}
		if canary, ok := obj("canary").(bool); ok && canary {
			q.Set("canary", "true")
		}
		path := fmt.Sprintf("/v1/%s/%s/logs?%s", url.PathEscape(plural), url.PathEscape(resName), q.Encode())
		resp, streamErr := client.Stream(ctx, http.MethodGet, path, nil, "")
		if streamErr != nil {
			return nil, streamErr
		}
		defer func() { _ = resp.Body.Close() }()
		rawLogs, readErr := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if readErr != nil {
			return nil, &ui.Error{Code: "LOG_READ_FAILED", Message: readErr.Error()}
		}
		out = map[string]any{
			"kind": kind,
			"name": resName,
			"logs": string(rawLogs),
		}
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
