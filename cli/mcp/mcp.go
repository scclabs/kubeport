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
package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
	"github.com/scclabs/kubeport/pkg/version"
)

// JSON-RPC 2.0 error codes used by the MCP surface.
const (
	rpcParseError     = -32700
	rpcInvalidRequest = -32600
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
	rpcInternalError  = -32603
)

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
				"version": version.Version,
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
					"content": []map[string]string{{"type": "text", "text": mustJSON(payload)}},
					"isError": true,
				}, nil)
			}
			payload := map[string]any{"code": "ERROR", "message": err.Error(), "retryable": false}
			if result != nil {
				payload["partial"] = result
			}
			return reply(map[string]any{
				"content": []map[string]string{{"type": "text", "text": mustJSON(payload)}},
				"isError": true,
			}, nil)
		}
		return reply(map[string]any{
			"content": []map[string]string{{"type": "text", "text": mustJSON(result)}},
			"isError": false,
		}, nil)

	default:
		return reply(nil, &rpcError{Code: rpcMethodNotFound, Message: "unknown method " + req.Method})
	}
}

// MCPTools returns the dynamic Kubernetes/kubeport MCP tool catalog.
func MCPTools() []Tool {
	return []Tool{
		{
			Name:        "kp_kinds",
			Description: "List built-in core Kubernetes kinds and dynamically discovered non-secret/non-RBAC CRDs available on kp-apiserver.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"namespaced": map[string]any{"type": "boolean", "description": "optional filter for namespaced (true) or cluster-scoped (false) kinds"},
				},
			},
		},
		{
			Name:        "kp_schema",
			Description: "Return the OpenAPI v3 schema and minimal example manifest for a core or discovered CRD kind.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind": map[string]any{"type": "string", "description": "Kind, singular, plural, or shortName (e.g. Pod, DevBox, trainjobs)"},
				},
				"required": []string{"kind"},
			},
		},
		{
			Name:        "kp_list",
			Description: "List Kubernetes resources of a core or dynamically discovered CRD kind in a namespace or across all permitted namespaces.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":          map[string]any{"type": "string"},
					"namespace":     map[string]any{"type": "string", "description": "target Kubernetes namespace (defaults to active session namespace)"},
					"allNamespaces": map[string]any{"type": "boolean", "description": "list across all permitted namespaces instead of scoping to one"},
					"labelSelector": map[string]any{"type": "string", "description": "optional Kubernetes label selector"},
				},
				"required": []string{"kind"},
			},
		},
		{
			Name:        "kp_get",
			Description: "Fetch one Kubernetes resource by kind, name, and optional namespace.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"namespace": map[string]any{"type": "string"},
				},
				"required": []string{"kind", "name"},
			},
		},
		{
			Name:        "kp_apply",
			Description: "Server-side apply one or more Kubernetes YAML/JSON manifests. Accepts either a raw multi-document YAML string in manifest or a single JSON object in object.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"manifest":       map[string]any{"type": "string", "description": "YAML or JSON manifest text (single or multi-doc)"},
					"object":         map[string]any{"type": "object", "description": "single structured Kubernetes resource object"},
					"namespace":      map[string]any{"type": "string"},
					"idempotencyKey": map[string]any{"type": "string"},
				},
			},
		},
		{
			Name:        "kp_delete",
			Description: "Delete one Kubernetes resource by kind and name.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"namespace": map[string]any{"type": "string"},
				},
				"required": []string{"kind", "name"},
			},
		},
		{
			Name:        "kp_action",
			Description: "Invoke a standard lifecycle action on a resource: suspend, unsuspend, or scale.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"kind":      map[string]any{"type": "string"},
					"name":      map[string]any{"type": "string"},
					"action":    map[string]any{"type": "string", "enum": []string{"suspend", "unsuspend", "scale"}},
					"namespace": map[string]any{"type": "string"},
					"replicas":  map[string]any{"type": "integer", "description": "target replica/worker count for scale action"},
					"reason":    map[string]any{"type": "string", "description": "optional suspension reason"},
				},
				"required": []string{"kind", "name", "action"},
			},
		},
		{
			Name:        "kp_logs",
			Description: "Read logs from a Pod or higher-level workload (resolved automatically via ownerReferences and labels).",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":      map[string]any{"type": "string"},
					"kind":      map[string]any{"type": "string", "default": "Pod"},
					"namespace": map[string]any{"type": "string"},
					"container": map[string]any{"type": "string"},
					"tailLines": map[string]any{"type": "integer", "default": 200},
					"previous":  map[string]any{"type": "boolean"},
					"rank":      map[string]any{"type": "integer"},
					"replica":   map[string]any{"type": "integer"},
				},
				"required": []string{"name"},
			},
		},
		{
			Name:        "kp_exec",
			Description: "Execute a non-interactive command inside a Pod or higher-level workload container and return stdout, stderr, and exitCode.",
			InputSchema: map[string]any{
				"type": "object",
				"properties": map[string]any{
					"name":           map[string]any{"type": "string"},
					"command":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"kind":           map[string]any{"type": "string", "default": "Pod"},
					"namespace":      map[string]any{"type": "string"},
					"container":      map[string]any{"type": "string"},
					"timeoutSeconds": map[string]any{"type": "integer"},
					"rank":           map[string]any{"type": "integer"},
					"replica":        map[string]any{"type": "integer"},
				},
				"required": []string{"name", "command"},
			},
		},
	}
}

func callTool(cmd *cobra.Command, a *ui.Attributes, name string, raw json.RawMessage) (any, error) {
	var args map[string]any
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: err.Error()}
		}
	}
	if args == nil {
		args = map[string]any{}
	}

	str := func(k string) string {
		s, _ := args[k].(string)
		return strings.TrimSpace(s)
	}
	reqStr := func(k string) (string, error) {
		v := str(k)
		if v == "" {
			return "", &ui.Error{Code: "INVALID_PARAMS", Message: k + " is required"}
		}
		return v, nil
	}

	nsOverride := str("namespace")
	if nsOverride == "" {
		nsOverride = str("workspace")
	}
	effAttrs := a
	if nsOverride != "" || str("idempotencyKey") != "" {
		cloned := *a
		if nsOverride != "" {
			cloned.Namespace = nsOverride
			cloned.Workspace = nsOverride
		}
		if idk := str("idempotencyKey"); idk != "" {
			cloned.IdempotencyKey = idk
		}
		effAttrs = &cloned
	}

	ctx := cmd.Context()

	if name == "kp_schema" {
		kindName, err := reqStr("kind")
		if err != nil {
			return nil, err
		}
		return callSchemaTool(ctx, effAttrs, kindName)
	}

	client, err := apiclient.NewClient(effAttrs)
	if err != nil {
		return nil, err
	}

	var out any
	switch name {
	case "kp_kinds":
		var resp struct {
			Items []kinds.Kind `json:"items"`
		}
		if err := client.Get(ctx, "/v1/kinds", &resp); err != nil {
			return nil, err
		}
		if filterNS, ok := args["namespaced"].(bool); ok {
			filtered := make([]kinds.Kind, 0, len(resp.Items))
			for i := range resp.Items {
				k := &resp.Items[i]
				if k.Namespaced == filterNS {
					filtered = append(filtered, *k)
				}
			}
			resp.Items = filtered
		}
		out = map[string]any{"items": resp.Items, "total": len(resp.Items)}

	case "kp_list":
		kindArg, err := reqStr("kind")
		if err != nil {
			return nil, err
		}
		k := resolveMCPKind(ctx, client, kindArg)
		allNS, _ := args["allNamespaces"].(bool)
		path := client.NamespacedPath(k.Namespaced && !allNS, k.Plural)
		if sel := str("labelSelector"); sel != "" {
			path += "?labelSelector=" + url.QueryEscape(sel)
		}
		err = client.Get(ctx, path, &out)
		return out, err

	case "kp_get":
		kindArg, err := reqStr("kind")
		if err != nil {
			return nil, err
		}
		resName, err := reqStr("name")
		if err != nil {
			return nil, err
		}
		k := resolveMCPKind(ctx, client, kindArg)
		path := client.NamespacedPath(k.Namespaced, k.Plural, resName)
		err = client.Get(ctx, path, &out)
		return out, err

	case "kp_apply":
		manifest := str("manifest")
		if manifest == "" {
			obj, ok := args["object"].(map[string]any)
			if !ok || len(obj) == 0 {
				return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "manifest (string) or object (map) is required"}
			}
			yb, err := yaml.Marshal(obj)
			if err != nil {
				return nil, &ui.Error{Code: "INVALID_PARAMS", Message: err.Error()}
			}
			manifest = string(yb)
		}
		path := "/v1/apply"
		if client.TargetNamespace() != "" {
			path = client.NamespacedPath(true, "apply")
		}
		err = client.DoRaw(ctx, http.MethodPost, path, []byte(manifest), "application/yaml", &out)
		return out, err

	case "kp_delete":
		kindArg, err := reqStr("kind")
		if err != nil {
			return nil, err
		}
		resName, err := reqStr("name")
		if err != nil {
			return nil, err
		}
		k := resolveMCPKind(ctx, client, kindArg)
		path := client.NamespacedPath(k.Namespaced, k.Plural, resName)
		err = client.Delete(ctx, path, &out)
		return out, err

	case "kp_action":
		kindArg, err := reqStr("kind")
		if err != nil {
			return nil, err
		}
		resName, err := reqStr("name")
		if err != nil {
			return nil, err
		}
		action, err := reqStr("action")
		if err != nil {
			return nil, err
		}
		switch action {
		case "suspend", "unsuspend", "scale":
		default:
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: fmt.Sprintf("unsupported action %q", action)}
		}
		body := map[string]any{}
		if r := str("reason"); r != "" {
			body["reason"] = r
		}
		if rep, exists := args["replicas"]; exists && rep != nil {
			body["replicas"] = rep
		}
		k := resolveMCPKind(ctx, client, kindArg)
		path := client.NamespacedPath(k.Namespaced, k.Plural, resName) + ":" + action
		err = client.Post(ctx, path, body, &out)
		return out, err

	case "kp_logs":
		resName, err := reqStr("name")
		if err != nil {
			return nil, err
		}
		kindArg := str("kind")
		if kindArg == "" {
			kindArg = "Pod"
		}
		k := resolveMCPKind(ctx, client, kindArg)
		q := url.Values{}
		if c := str("container"); c != "" {
			q.Set("container", c)
		}
		if tl, ok := args["tailLines"]; ok && tl != nil {
			q.Set("tailLines", fmt.Sprint(tl))
		}
		if prev, ok := args["previous"].(bool); ok && prev {
			q.Set("previous", "true")
		}
		if rk, ok := args["rank"]; ok && rk != nil {
			q.Set("rank", fmt.Sprint(rk))
		}
		if rp, ok := args["replica"]; ok && rp != nil {
			q.Set("replica", fmt.Sprint(rp))
		}
		path := client.NamespacedPath(k.Namespaced, k.Plural, resName) + ":logs"
		if enc := q.Encode(); enc != "" {
			path += "?" + enc
		}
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
			"kind": k.Kind,
			"name": resName,
			"logs": string(rawLogs),
		}

	case "kp_exec":
		resName, err := reqStr("name")
		if err != nil {
			return nil, err
		}
		cmdSlice, err := parseStringSlice(args["command"])
		if err != nil || len(cmdSlice) == 0 {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "command must be a non-empty array of strings"}
		}
		kindArg := str("kind")
		if kindArg == "" {
			kindArg = "Pod"
		}
		k := resolveMCPKind(ctx, client, kindArg)
		body := map[string]any{"command": cmdSlice}
		if c := str("container"); c != "" {
			body["container"] = c
		}
		if ts, ok := args["timeoutSeconds"]; ok && ts != nil {
			if n, err := strconv.Atoi(fmt.Sprint(ts)); err == nil && n > 0 {
				body["timeoutSeconds"] = n
			}
		}
		if rk, ok := args["rank"]; ok && rk != nil {
			body["rank"] = rk
		}
		if rp, ok := args["replica"]; ok && rp != nil {
			body["replica"] = rp
		}
		path := client.NamespacedPath(k.Namespaced, k.Plural, resName) + ":exec"
		err = client.Post(ctx, path, body, &out)
		return out, err

	default:
		return nil, &ui.Error{Code: "UNKNOWN_TOOL", Message: "unknown tool " + name}
	}
	return out, err
}

func callSchemaTool(ctx context.Context, a *ui.Attributes, kindName string) (any, error) {
	kindCat := kinds.NewCatalog()
	cat := schema.NewCatalog()
	if cl, err := apiclient.NewClient(a); err == nil {
		var kindsResp struct {
			Items []kinds.Kind `json:"items"`
		}
		if err := cl.Get(ctx, "/v1/kinds", &kindsResp); err == nil && len(kindsResp.Items) > 0 {
			kindCat = kinds.NewCatalog(kindsResp.Items...)
			var oapiDoc struct {
				Components struct {
					Schemas map[string]map[string]any `json:"schemas"`
				} `json:"components"`
			}
			_ = cl.Get(ctx, "/v1/openapi.json", &oapiDoc)
			entries := make([]schema.SchemaEntry, 0, len(kindsResp.Items))
			for i := range kindsResp.Items {
				k := &kindsResp.Items[i]
				rawSchema := oapiDoc.Components.Schemas[k.Kind]
				if rawSchema != nil {
					entries = append(entries, schema.FromOpenAPIv3Schema(*k, rawSchema))
				} else if coreEntry, ok := cat.Lookup(k.Kind, kindCat); ok {
					entries = append(entries, coreEntry)
				} else {
					entries = append(entries, schema.FromOpenAPIv3Schema(*k, nil))
				}
			}
			cat = schema.NewCatalog(entries...)
		}
	}
	entry, ok := cat.Lookup(kindName, kindCat)
	if !ok {
		return nil, &ui.Error{Code: "UNKNOWN_KIND", Message: fmt.Sprintf("unknown kind %q", kindName)}
	}
	return entry, nil
}

func resolveMCPKind(ctx context.Context, cl *apiclient.Client, resourceArg string) kinds.Kind {
	cat := kinds.NewCatalog()
	if cl != nil {
		var resp struct {
			Items []kinds.Kind `json:"items"`
		}
		if err := cl.Get(ctx, "/v1/kinds", &resp); err == nil && len(resp.Items) > 0 {
			cat = kinds.NewCatalog(resp.Items...)
		}
	}
	if k, ok := cat.Lookup(resourceArg); ok {
		return k
	}
	lower := strings.ToLower(strings.TrimSpace(resourceArg))
	plural := lower
	if !strings.HasSuffix(plural, "s") {
		plural += "s"
	}
	return kinds.Kind{
		Kind:       resourceArg,
		Plural:     plural,
		Namespaced: plural != "workspaces" && plural != "namespaces" && plural != "nodes",
	}
}

func parseStringSlice(v any) ([]string, error) {
	raw, ok := v.([]any)
	if !ok {
		return nil, fmt.Errorf("expected array")
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		s, ok := item.(string)
		if !ok {
			return nil, fmt.Errorf("expected string element")
		}
		out = append(out, s)
	}
	return out, nil
}

func mustJSON(v any) string {
	raw, err := json.Marshal(v)
	if err != nil {
		return `{"error":"marshal failed"}`
	}
	return string(raw)
}
