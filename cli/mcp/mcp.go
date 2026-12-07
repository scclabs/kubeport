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

// Package mcp implements kpctl's capability-adaptive Model Context Protocol
// server (`kpctl mcp serve`) exposing read-only management catalogs, metering
// aggregation, troubleshooting (:diagnose/:logs/:exec), and FileServer STS
// data-plane tools.
package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/version"
)

const (
	rpcParseError     = -32700
	rpcMethodNotFound = -32601
	rpcInvalidParams  = -32602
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
		if len(bytes.TrimSpace(line)) == 0 {
			if err == io.EOF {
				return nil
			}
			continue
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
	ctx := context.Background()
	if cmd != nil && cmd.Context() != nil {
		ctx = cmd.Context()
	}
	reply := func(result any, rerr *rpcError) rpcResponse {
		return rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: result, Error: rerr}
	}

	switch req.Method {
	case "initialize":
		return reply(map[string]any{
			"protocolVersion": "2024-11-05",
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": "kpctl-mcp", "version": version.Version},
		}, nil)
	case "notifications/initialized", "ping":
		return reply(map[string]any{}, nil)
	case "tools/list":
		return reply(map[string]any{"tools": ResolveMCPTools(ctx, a)}, nil)
	case "tools/call":
		var params struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return reply(nil, &rpcError{Code: rpcInvalidParams, Message: err.Error()})
		}
		res, isErr := callTool(ctx, a, params.Name, params.Arguments)
		raw, _ := json.Marshal(res)
		return reply(map[string]any{
			"content": []map[string]any{{"type": "text", "text": string(raw)}},
			"isError": isErr,
		}, nil)
	default:
		return reply(nil, &rpcError{Code: rpcMethodNotFound, Message: "unknown method: " + req.Method})
	}
}

type toolSpec struct {
	tool    Tool
	feature string
}

func allToolSpecs() []toolSpec {
	return []toolSpec{
		{
			tool: Tool{
				Name:        "kp_capabilities",
				Description: "Inspect installed operator modules, gateway capabilities, and discovered cluster defaults.",
				InputSchema: objectSchema(nil, nil),
			},
		},
		{
			feature: "instanceTypes",
			tool: Tool{
				Name:        "kp_instancetypes_list",
				Description: "List available GPU/CPU InstanceTypes with real-time fragmentation-aware schedulable slot counts.",
				InputSchema: objectSchema(map[string]any{
					"namespace": stringProp("Target namespace (omit for cluster-admin full list)."),
				}, nil),
			},
		},
		{
			feature: "storageClasses",
			tool: Tool{
				Name:        "kp_storageclasses_list",
				Description: "List sanitized StorageClasses available to the cluster or namespace (without CSI parameters).",
				InputSchema: objectSchema(map[string]any{
					"namespace": stringProp("Target namespace (omit for cluster-admin catalog)."),
				}, nil),
			},
		},
		{
			feature: "usage",
			tool: Tool{
				Name:        "kp_usage_query",
				Description: "Aggregate namespace ResourceUsage metering records over a time window.",
				InputSchema: objectSchema(map[string]any{
					"namespace": stringProp("Target namespace."),
					"from":      stringProp("RFC3339 inclusive start timestamp."),
					"to":        stringProp("RFC3339 inclusive end timestamp."),
					"groupBy":   enumProp("Grouping dimension.", "workload", "kind", "instanceType"),
				}, nil),
			},
		},
		{
			feature: "diagnose",
			tool: Tool{
				Name:        "kp_workload_diagnose",
				Description: "Aggregate 4-dimensional troubleshooting diagnostics (Conditions + Kueue + Pods/CrashLogs + Warning Events) for a workload or volume.",
				InputSchema: objectSchema(map[string]any{
					"namespace": stringProp("Target namespace."),
					"kind":      enumProp("Resource kind.", "DevBox", "ImageBuild", "TrainTask", "TrainTaskGroup", "BenchmarkSuite", "InferenceService", "Volume"),
					"name":      stringProp("Resource name."),
				}, []string{"kind", "name"}),
			},
		},
		{
			feature: "diagnose",
			tool: Tool{
				Name:        "kp_workload_logs_exec",
				Description: "Fetch container logs or run a non-interactive command inside a workload's owned pod via 8-hop owner traversal.",
				InputSchema: objectSchema(map[string]any{
					"action":    enumProp("Operation.", "logs", "exec"),
					"namespace": stringProp("Target namespace."),
					"kind":      enumProp("Workload kind.", "DevBox", "TrainTask", "TrainTaskGroup", "BenchmarkSuite", "InferenceService", "ImageBuild"),
					"name":      stringProp("Workload name."),
					"pod":       stringProp("Explicit pod name override."),
					"container": stringProp("Container name override."),
					"tailLines": intProp("Trailing log lines for logs."),
					"previous":  boolProp("Fetch previous terminated container logs."),
					"rank":      intProp("Distributed worker rank."),
					"replica":   intProp("Replica index."),
					"command":   stringArrayProp("Command array for exec."),
				}, []string{"action", "kind", "name"}),
			},
		},
		{
			feature: "fileSession",
			tool: Tool{
				Name:        "kp_volume_transfer",
				Description: "Mint a short-lived FileServer STS WebDAV session or list files inside the namespace FileServer.",
				InputSchema: objectSchema(map[string]any{
					"action":    enumProp("Action.", "session", "ls"),
					"namespace": stringProp("Target namespace."),
					"scope":     enumProp("STS token scope.", "files:rw", "files:ro"),
					"path":      stringProp("Remote WebDAV path for ls (default /)."),
				}, []string{"action"}),
			},
		},
	}
}

// MCPTools returns the full static tool catalog (used for docs and tests).
func MCPTools() []Tool {
	specs := allToolSpecs()
	out := make([]Tool, 0, len(specs))
	for _, s := range specs {
		out = append(out, s.tool)
	}
	return out
}

// ResolveMCPTools filters tools dynamically against GET /v1/capabilities.
func ResolveMCPTools(ctx context.Context, a *ui.Attributes) []Tool {
	specs := allToolSpecs()
	cl, err := apiclient.NewClient(a)
	if err != nil {
		return MCPTools()
	}
	var caps domainv1.CapabilitiesResponse
	if err := cl.Get(ctx, "/v1/capabilities", &caps); err != nil {
		return MCPTools()
	}

	out := make([]Tool, 0, len(specs))
	for _, sp := range specs {
		if sp.feature != "" && !caps.Features[sp.feature] {
			continue
		}
		out = append(out, sp.tool)
	}
	return out
}

func callTool(ctx context.Context, base *ui.Attributes, name string, args map[string]any) (res any, isErr bool) {
	attrs := *base
	if ns := strArg(args, "namespace"); ns != "" {
		attrs.Namespace = ns
	}
	cl, err := apiclient.NewClient(&attrs)
	if err != nil {
		return errObj(err), true
	}

	var out any
	switch name {
	case "kp_capabilities":
		err = cl.Get(ctx, "/v1/capabilities", &out)
	case "kp_instancetypes_list":
		if ns := cl.TargetNamespace(); ns != "" {
			if !validMCPResourceName(ns) {
				err = fmt.Errorf("invalid namespace %q", ns)
				break
			}
			err = cl.Get(ctx, cl.NamespacedPath(true, "instancetypes"), &out)
		} else {
			err = cl.Get(ctx, "/v1/instancetypes", &out)
		}
	case "kp_storageclasses_list":
		if ns := cl.TargetNamespace(); ns != "" {
			if !validMCPResourceName(ns) {
				err = fmt.Errorf("invalid namespace %q", ns)
				break
			}
			err = cl.Get(ctx, cl.NamespacedPath(true, "storageclasses"), &out)
		} else {
			err = cl.Get(ctx, "/v1/storageclasses", &out)
		}
	case "kp_usage_query":
		out, err = callUsageQuery(ctx, cl, args)
	case "kp_workload_diagnose":
		out, err = callWorkloadDiagnose(ctx, cl, args)
	case "kp_workload_logs_exec":
		out, err = callWorkloadLogsExec(ctx, cl, args)
	case "kp_volume_transfer":
		out, err = callVolumeTransfer(ctx, cl, args)
	default:
		return map[string]any{"code": "UNKNOWN_TOOL", "message": "unknown MCP tool: " + name}, true
	}

	if err != nil {
		return errObj(err), true
	}
	return out, false
}

func callUsageQuery(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	if err := ensureNS(cl); err != nil {
		return nil, err
	}
	q := url.Values{}
	if from := strArg(args, "from"); from != "" {
		q.Set("from", from)
	}
	if to := strArg(args, "to"); to != "" {
		q.Set("to", to)
	}
	if gb := strArg(args, "groupBy"); gb != "" {
		switch gb {
		case "workload", "kind", "instanceType":
			q.Set("groupBy", gb)
		default:
			return nil, fmt.Errorf("unsupported groupBy %q", gb)
		}
	}
	p := cl.NamespacedPath(true, "usage")
	if enc := q.Encode(); enc != "" {
		p += "?" + enc
	}
	var out any
	err := cl.Get(ctx, p, &out)
	return out, err
}

func callWorkloadDiagnose(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	if err := ensureNS(cl); err != nil {
		return nil, err
	}
	kind := strArg(args, "kind")
	name := strArg(args, "name")
	if !validMCPResourceName(name) {
		return nil, fmt.Errorf("invalid resource name %q", name)
	}
	plural, ok := diagnosePlural(kind)
	if !ok {
		return nil, fmt.Errorf("unsupported diagnose kind %q", kind)
	}
	var out any
	err := cl.Get(ctx, cl.NamespacedPath(true, plural, name)+":diagnose", &out)
	return out, err
}

func diagnosePlural(kind string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "devbox", "devboxes":
		return "devboxes", true
	case "imagebuild", "imagebuilds":
		return "imagebuilds", true
	case "traintask", "traintasks":
		return "traintasks", true
	case "traintaskgroup", "traintaskgroups":
		return "traintaskgroups", true
	case "benchmark", "benchmarks", "benchmarksuite", "benchmarksuites":
		return "benchmarks", true
	case "inferenceservice", "inferenceservices":
		return "inferenceservices", true
	case "volume", "volumes", "pvc":
		return "volumes", true
	default:
		return "", false
	}
}

func callWorkloadLogsExec(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	if err := ensureNS(cl); err != nil {
		return nil, err
	}
	action := strArg(args, "action")
	kind := strArg(args, "kind")
	name := strArg(args, "name")
	if !validMCPResourceName(name) {
		return nil, fmt.Errorf("invalid workload name %q", name)
	}
	plural, ok := diagnosePlural(kind)
	if !ok || plural == "volumes" {
		return nil, fmt.Errorf("unsupported workload kind %q", kind)
	}
	switch action {
	case "logs":
		q := url.Values{}
		if pod := strArg(args, "pod"); pod != "" {
			if !validMCPResourceName(pod) {
				return nil, fmt.Errorf("invalid pod name %q", pod)
			}
			q.Set("pod", pod)
		}
		if c := strArg(args, "container"); c != "" {
			if !validMCPResourceName(c) {
				return nil, fmt.Errorf("invalid container name %q", c)
			}
			q.Set("container", c)
		}
		if tl, ok := intArg(args, "tailLines"); ok {
			if tl < 1 || tl > 10000 {
				return nil, fmt.Errorf("tailLines must be between 1 and 10000")
			}
			q.Set("tailLines", strconv.Itoa(tl))
		}
		if boolArg(args, "previous") {
			q.Set("previous", "true")
		}
		if rank, ok := intArg(args, "rank"); ok {
			if rank < 0 {
				return nil, fmt.Errorf("rank must be non-negative")
			}
			q.Set("rank", strconv.Itoa(rank))
		}
		if replica, ok := intArg(args, "replica"); ok {
			if replica < 0 {
				return nil, fmt.Errorf("replica must be non-negative")
			}
			q.Set("replica", strconv.Itoa(replica))
		}
		p := cl.NamespacedPath(true, plural, name) + ":logs"
		if enc := q.Encode(); enc != "" {
			p += "?" + enc
		}
		resp, err := cl.Stream(ctx, http.MethodGet, p, nil, "")
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
		if err != nil {
			return nil, err
		}
		return map[string]any{"logs": string(raw)}, nil
	case "exec":
		cmd := strSliceArg(args, "command")
		if len(cmd) == 0 {
			return nil, fmt.Errorf("command is required for exec")
		}
		body := map[string]any{"command": cmd}
		if pod := strArg(args, "pod"); pod != "" {
			if !validMCPResourceName(pod) {
				return nil, fmt.Errorf("invalid pod name %q", pod)
			}
			body["pod"] = pod
		}
		if c := strArg(args, "container"); c != "" {
			if !validMCPResourceName(c) {
				return nil, fmt.Errorf("invalid container name %q", c)
			}
			body["container"] = c
		}
		if rank, ok := intArg(args, "rank"); ok {
			if rank < 0 {
				return nil, fmt.Errorf("rank must be non-negative")
			}
			body["rank"] = rank
		}
		if replica, ok := intArg(args, "replica"); ok {
			if replica < 0 {
				return nil, fmt.Errorf("replica must be non-negative")
			}
			body["replica"] = replica
		}
		var out any
		err := cl.Post(ctx, cl.NamespacedPath(true, plural, name)+":exec", body, &out)
		return out, err
	default:
		return nil, fmt.Errorf("unsupported action %q", action)
	}
}

func callVolumeTransfer(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	if err := ensureNS(cl); err != nil {
		return nil, err
	}
	action := strArg(args, "action")
	scope := strArg(args, "scope")
	if scope != "" && scope != "files:rw" && scope != "files:ro" {
		return nil, fmt.Errorf("unsupported scope %q", scope)
	}
	switch action {
	case "session":
		return cl.FileSession(ctx, scope, 900)
	case "ls":
		remotePath := strArg(args, "path")
		if remotePath == "" {
			remotePath = "/"
		}
		if !validRemoteWebDAVPath(remotePath) {
			return nil, fmt.Errorf("invalid remote path %q", remotePath)
		}
		sess, err := cl.FileSession(ctx, "files:ro", 300)
		if err != nil {
			return nil, err
		}
		if sess.URL == "" {
			return nil, fmt.Errorf("FileServer URL is empty (phase: %s)", sess.FileServerPhase)
		}
		entries, err := cl.WebDAVList(ctx, sess.URL, sess.AccessToken, remotePath)
		if err != nil {
			return nil, err
		}
		return map[string]any{"url": sess.URL, "path": remotePath, "entries": entries}, nil
	default:
		return nil, fmt.Errorf("unsupported volume transfer action %q", action)
	}
}

func ensureNS(cl *apiclient.Client) error {
	ns := cl.TargetNamespace()
	if ns == "" {
		return fmt.Errorf("namespace is required")
	}
	if !validMCPResourceName(ns) {
		return fmt.Errorf("invalid namespace %q", ns)
	}
	return nil
}

func validMCPResourceName(name string) bool {
	if name == "" || len(name) > 253 || name == "." || name == ".." || strings.Contains(name, "..") {
		return false
	}
	for i := range len(name) {
		b := name[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
		switch b {
		case '/', '\\', '?', '#', '%', ';':
			return false
		}
	}
	return true
}

func validRemoteWebDAVPath(p string) bool {
	if p == "" || strings.ContainsAny(p, "\\?#\x00\r\n") {
		return false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}

func errObj(err error) map[string]any {
	return map[string]any{"code": "ERROR", "message": err.Error()}
}

func objectSchema(props map[string]any, required []string) map[string]any {
	if props == nil {
		props = map[string]any{}
	}
	m := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		m["required"] = required
	}
	return m
}

func stringProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(desc string, values ...string) map[string]any {
	return map[string]any{"type": "string", "description": desc, "enum": values}
}

func intProp(desc string) map[string]any {
	return map[string]any{"type": "integer", "description": desc}
}

func boolProp(desc string) map[string]any {
	return map[string]any{"type": "boolean", "description": desc}
}

func stringArrayProp(desc string) map[string]any {
	return map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": desc}
}

func strArg(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return strings.TrimSpace(v)
}

func boolArg(args map[string]any, key string) bool {
	v, _ := args[key].(bool)
	return v
}

func intArg(args map[string]any, key string) (int, bool) {
	v, ok := args[key]
	if !ok || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	default:
		return 0, false
	}
}

func strSliceArg(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, it := range raw {
		if s, ok := it.(string); ok {
			out = append(out, s)
		}
	}
	return out
}
