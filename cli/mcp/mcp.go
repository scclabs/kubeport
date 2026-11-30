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
// server (`kpctl mcp serve`).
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
			"protocolVersion": "2025-06-18",
			"serverInfo":      map[string]string{"name": "kpctl", "version": version.Version},
			"capabilities":    map[string]any{"tools": map[string]any{"listChanged": false}},
		}, nil)

	case "notifications/initialized", "initialized":
		return reply(nil, nil)

	case "ping":
		return reply(map[string]any{}, nil)

	case "tools/list":
		return reply(map[string]any{"tools": ResolveMCPTools(ctx, a)}, nil)

	case "tools/call":
		var params struct {
			Name      string          `json:"name"`
			Arguments json.RawMessage `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &params); err != nil {
			return reply(nil, &rpcError{Code: rpcInvalidParams, Message: err.Error()})
		}
		result, err := callTool(ctx, a, params.Name, params.Arguments)
		if err != nil {
			var apiErr *ui.Error
			if ui.AsError(err, &apiErr) {
				if apiErr.Code == "INVALID_PARAMS" || apiErr.Code == "UNKNOWN_TOOL" {
					return reply(nil, &rpcError{Code: rpcInvalidParams, Message: apiErr.Message, Data: apiErr})
				}
				payload := map[string]any{
					"code":      apiErr.Code,
					"message":   apiErr.Message,
					"hint":      apiErr.Hint,
					"retryable": apiErr.Retryable,
				}
				return reply(map[string]any{
					"content": []map[string]string{{"type": "text", "text": mustJSON(payload)}},
					"isError": true,
				}, nil)
			}
			return reply(map[string]any{
				"content": []map[string]string{{"type": "text", "text": mustJSON(map[string]any{"code": "ERROR", "message": err.Error(), "retryable": false})}},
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

// MCPTools returns the complete catalog of 11 cohesive KubePort domain MCP tools.
func MCPTools() []Tool {
	return []Tool{
		{
			Name:        "kp_capabilities",
			Description: "Inspect cluster operator modules, enabled features, platform defaults, and caller/namespace overview.",
			InputSchema: objSchema(map[string]any{
				"namespace": strProp("optional namespace to include overview summary"),
			}),
		},
		{
			Name:        "kp_instancetypes_list",
			Description: "List available InstanceType compute flavors along with live node schedulable slot counts.",
			InputSchema: objSchema(map[string]any{
				"namespace": strProp("target namespace (defaults to session namespace)"),
				"name":      strProp("optional specific InstanceType name"),
			}),
		},
		{
			Name:        "kp_volume_manage",
			Description: "List StorageClasses, create/list/get/update/soft-trash/purge/restore/expand/diagnose namespace volumes (syncing FileServer/default automatically).",
			InputSchema: objSchema(map[string]any{
				"action":             enumProp("classes", "create", "list", "get", "update", "trash", "restore", "expand", "diagnose"),
				"namespace":          strProp("target namespace"),
				"name":               strProp("volume name or StorageClass name for action=classes"),
				"size":               strProp("storage size for create/expand (e.g. 50Gi)"),
				"storageClass":       strProp("optional StorageClass from action=classes"),
				"accessMode":         enumProp("ReadWriteMany", "ReadWriteOnce", "ReadOnlyMany"),
				"exposeInFileServer": map[string]any{"type": "boolean"},
				"displayName":        strProp("for action=update: human-friendly name"),
				"description":        strProp("for action=update: free-form description"),
				"state":              enumProp("active", "trashed", "all"),
				"purge":              map[string]any{"type": "boolean", "description": "for trash action: hard delete immediately"},
				"force":              map[string]any{"type": "boolean", "description": "for trash action: proceed despite stopped workloads still referencing the volume"},
			}, "action"),
		},
		{
			Name:        "kp_volume_transfer",
			Description: "Mint a short-lived Ed25519 STS FileServer session to list, upload, or download files inside namespace volumes.",
			InputSchema: objSchema(map[string]any{
				"action":     enumProp("session", "list", "upload", "download"),
				"namespace":  strProp("target namespace"),
				"remotePath": strProp("path inside FileServer (e.g. /datasets/train.py)"),
				"content":    strProp("UTF-8 content to upload when action=upload"),
			}, "action"),
		},
		{
			Name:        "kp_devbox_manage",
			Description: "Create, inspect (including SSH command), resize (with clean GPU->CPU field removal), power-cycle, commit, or delete DevBoxes.",
			InputSchema: objSchema(map[string]any{
				"action":       enumProp("create", "list", "get", "delete", "resize", "stop", "start", "restart", "reset-rootdisk", "commit"),
				"namespace":    strProp("target namespace"),
				"name":         strProp("DevBox name"),
				"spec":         map[string]any{"type": "object", "description": "DevBoxCreateRequest, DevBoxResizeRequest, or DevBoxCommitRequest fields"},
				"instanceType": strProp("shorthand InstanceType for create/resize"),
				"image":        strProp("container image for create"),
			}, "action"),
		},
		{
			Name:        "kp_imagebuild_manage",
			Description: "Submit rootless BuildKit image builds (Dockerfile, Git, or baseImage+script), inspect status, or delete builds.",
			InputSchema: objSchema(map[string]any{
				"action":    enumProp("create", "list", "get", "delete"),
				"namespace": strProp("target namespace"),
				"name":      strProp("ImageBuild name"),
				"spec":      map[string]any{"type": "object", "description": "ImageBuildCreateRequest fields"},
			}, "action"),
		},
		{
			Name:        "kp_model_manage",
			Description: "List models, register an external OCI artifact, prewarm a ModelCache, export PVC weights to ModelHub, or delete caches/exports.",
			InputSchema: objSchema(map[string]any{
				"action":    enumProp("list", "get", "register", "cache", "export", "delete"),
				"namespace": strProp("target namespace"),
				"name":      strProp("model artifact, cache, or export name"),
				"spec":      map[string]any{"type": "object", "description": "ModelRegisterRequest, ModelCacheRequest, or ModelExportRequest fields"},
			}, "action"),
		},
		{
			Name:        "kp_traintask_manage",
			Description: "Submit distributed TrainTasks, sweeps (TrainTaskGroups), or NCCL/storage Benchmarks, list/get status, stop, or delete.",
			InputSchema: objSchema(map[string]any{
				"action":    enumProp("create", "list", "get", "stop", "delete", "group_create", "group_list", "benchmark"),
				"namespace": strProp("target namespace"),
				"name":      strProp("resource name"),
				"spec":      map[string]any{"type": "object", "description": "TrainTaskCreateRequest, TrainTaskGroupCreateRequest, or BenchmarkCreateRequest payload"},
			}, "action"),
		},
		{
			Name:        "kp_infer_manage",
			Description: "Deploy or update 5-in-1 InferenceService + ModelRoute + TokenRateLimitPolicy + LoRABindings, scale, suspend/unsuspend, rollout, or delete.",
			InputSchema: objSchema(map[string]any{
				"action":    enumProp("create", "patch", "list", "get", "delete", "scale", "suspend", "unsuspend", "rollout"),
				"namespace": strProp("target namespace"),
				"name":      strProp("InferenceService name"),
				"replicas":  map[string]any{"type": "integer"},
				"spec":      map[string]any{"type": "object", "description": "InferenceCreateRequest or InferenceRolloutRequest payload"},
			}, "action"),
		},
		{
			Name:        "kp_workload_diagnose",
			Description: "Aggregate 4-dimensional troubleshooting context (conditions, Kueue admission, pods/crash logs, Warning Events) or metering usage summary.",
			InputSchema: objSchema(map[string]any{
				"kind":      enumProp("DevBox", "TrainTask", "TrainTaskGroup", "BenchmarkSuite", "InferenceService", "ImageBuild", "Usage"),
				"namespace": strProp("target namespace"),
				"name":      strProp("workload name (required except kind=Usage)"),
				"groupBy":   enumProp("workload", "kind", "instanceType"),
			}, "kind"),
		},
		{
			Name:        "kp_workload_logs_exec",
			Description: "Read pod logs or run a non-interactive diagnostic command inside a Pod or higher-level workload (resolved across multi-hop TrainJob/JobSet/Job).",
			InputSchema: objSchema(map[string]any{
				"mode":           enumProp("logs", "exec"),
				"kind":           strProp("workload kind (DevBox, TrainTask, TrainTaskGroup, BenchmarkSuite, InferenceService, ImageBuild)"),
				"name":           strProp("workload name"),
				"namespace":      strProp("target namespace"),
				"command":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"container":      strProp("optional container name"),
				"tailLines":      map[string]any{"type": "integer"},
				"previous":       map[string]any{"type": "boolean"},
				"rank":           map[string]any{"type": "integer"},
				"replica":        map[string]any{"type": "integer"},
				"timeoutSeconds": map[string]any{"type": "integer"},
			}, "mode", "name"),
		},
	}
}

// ResolveMCPTools queries /v1/capabilities and /v1/whoami to expose only
// tools backed by installed operators and permitted for the caller's privilege level.
func ResolveMCPTools(ctx context.Context, a *ui.Attributes) []Tool {
	all := MCPTools()
	cl, err := apiclient.NewClient(a)
	if err != nil {
		return all
	}
	var caps domainv1.CapabilitiesResponse
	if cErr := cl.Get(ctx, "/v1/capabilities", &caps); cErr != nil || len(caps.Features) == 0 {
		return all
	}
	featureMap := map[string]string{
		"kp_instancetypes_list": "instanceTypes",
		"kp_volume_transfer":    "fileSession",
		"kp_devbox_manage":      "devboxes",
		"kp_imagebuild_manage":  "imageBuilds",
		"kp_model_manage":       "models",
		"kp_traintask_manage":   "trainTasks",
		"kp_infer_manage":       "inferences",
	}

	out := make([]Tool, 0, len(all))
	for _, t := range all {
		if feat, gated := featureMap[t.Name]; gated && !caps.Features[feat] {
			continue
		}
		out = append(out, t)
	}
	return out
}

func callTool(ctx context.Context, a *ui.Attributes, name string, raw json.RawMessage) (any, error) {
	var args map[string]any
	if len(raw) > 0 && string(raw) != "null" {
		if err := json.Unmarshal(raw, &args); err != nil {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: err.Error()}
		}
	}
	if args == nil {
		args = map[string]any{}
	}

	scoped := *a
	if ns := strArg(args, "namespace"); ns != "" {
		scoped.Namespace = ns
	}
	if ik := strArg(args, "idempotencyKey"); ik != "" {
		scoped.IdempotencyKey = ik
	}

	cl, err := apiclient.NewClient(&scoped)
	if err != nil {
		return nil, err
	}

	switch name {
	case "kp_capabilities":
		var caps domainv1.CapabilitiesResponse
		if err := cl.Get(ctx, "/v1/capabilities", &caps); err != nil {
			return nil, err
		}
		res := map[string]any{"capabilities": caps}
		if cl.TargetNamespace() != "" {
			var ov any
			if oErr := cl.Get(ctx, cl.NamespacedPath(true, "overview"), &ov); oErr == nil {
				res["overview"] = ov
			}
		}
		return res, nil

	case "kp_instancetypes_list":
		segs := []string{"instancetypes"}
		if n := strArg(args, "name"); n != "" {
			segs = append(segs, n)
		}
		var out any
		err = cl.Get(ctx, cl.NamespacedPath(cl.TargetNamespace() != "", segs...), &out)
		return out, err

	case "kp_volume_manage":
		return callVolumeManage(ctx, cl, args)

	case "kp_volume_transfer":
		return callVolumeTransfer(ctx, cl, args)

	case "kp_devbox_manage":
		return callDevBoxManage(ctx, cl, args)

	case "kp_imagebuild_manage":
		return callSimpleDomainCRUD(ctx, cl, "imagebuilds", args)

	case "kp_model_manage":
		return callModelManage(ctx, cl, args)

	case "kp_traintask_manage":
		return callTrainManage(ctx, cl, args)

	case "kp_infer_manage":
		return callInferManage(ctx, cl, args)

	case "kp_workload_diagnose":
		return callWorkloadDiagnose(ctx, cl, args)

	case "kp_workload_logs_exec":
		return callLogsOrExec(ctx, cl, args)

	default:
		return nil, &ui.Error{Code: "UNKNOWN_TOOL", Message: "unknown tool " + name}
	}
}

func doJSON(ctx context.Context, cl *apiclient.Client, method, path string, body any) (any, error) {
	var out any
	err := cl.Do(ctx, method, path, body, &out)
	return out, err
}

func callVolumeManage(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	act := strArg(args, "action")
	vName := strArg(args, "name")
	switch act {
	case "classes":
		segs := []string{"storageclasses"}
		if sc := strArg(args, "name"); sc != "" {
			segs = append(segs, sc)
		}
		if cl.TargetNamespace() != "" {
			return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, segs...), nil)
		}
		return doJSON(ctx, cl, http.MethodGet, "/v1/"+strings.Join(segs, "/"), nil)
	case "list":
		p := cl.NamespacedPath(true, "volumes")
		if st := strArg(args, "state"); st != "" {
			p += "?state=" + url.QueryEscape(st)
		}
		return doJSON(ctx, cl, http.MethodGet, p, nil)
	case "get":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "volumes", vName), nil)
	case "diagnose":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "volumes", vName)+":diagnose", nil)
	case "create":
		body := map[string]any{"name": vName, "size": strArg(args, "size")}
		if sc := strArg(args, "storageClass"); sc != "" {
			body["storageClass"] = sc
		}
		if am := strArg(args, "accessMode"); am != "" {
			body["accessMode"] = am
		}
		if exp, ok := args["exposeInFileServer"].(bool); ok {
			body["exposeInFileServer"] = exp
		}
		if v := strArg(args, "displayName"); v != "" {
			body["displayName"] = v
		}
		if v := strArg(args, "description"); v != "" {
			body["description"] = v
		}
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "volumes"), body)
	case "update":
		body := map[string]any{}
		if v, ok := args["displayName"].(string); ok {
			body["displayName"] = v
		}
		if v, ok := args["description"].(string); ok {
			body["description"] = v
		}
		if exp, ok := args["exposeInFileServer"].(bool); ok {
			body["exposeInFileServer"] = exp
		}
		if len(body) == 0 {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "update requires displayName, description, or exposeInFileServer"}
		}
		return doJSON(ctx, cl, http.MethodPatch, cl.NamespacedPath(true, "volumes", vName), body)
	case "trash":
		p := cl.NamespacedPath(true, "volumes", vName)
		if purge, _ := args["purge"].(bool); purge {
			p += "?purge=true"
		}
		if force, _ := args["force"].(bool); force {
			if strings.Contains(p, "?") {
				p += "&force=true"
			} else {
				p += "?force=true"
			}
		}
		return doJSON(ctx, cl, http.MethodDelete, p, nil)
	case "restore":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "volumes", vName)+":restore", map[string]any{})
	case "expand":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "volumes", vName)+":expand", map[string]any{"size": strArg(args, "size")})
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "unknown volume action: " + act}
	}
}

func callVolumeTransfer(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	act := strArg(args, "action")
	scope := "files:ro"
	if act == "upload" || act == "session" {
		scope = "files:rw"
	}
	sess, err := cl.FileSession(ctx, scope, 900)
	if err != nil {
		return nil, err
	}
	if act == "session" {
		return sess, nil
	}
	if sess.URL == "" {
		return nil, &ui.Error{Code: "FILESERVER_NOT_READY", Message: "FileServer URL not ready (phase: " + sess.FileServerPhase + ")"}
	}
	rp := strArg(args, "remotePath")
	switch act {
	case "list":
		entries, err := cl.WebDAVList(ctx, sess.URL, sess.AccessToken, rp)
		if err != nil {
			return nil, err
		}
		return map[string]any{"url": sess.URL, "path": rp, "entries": entries}, nil
	case "upload":
		content := strArg(args, "content")
		if err := cl.WebDAVUpload(ctx, sess.URL, sess.AccessToken, rp, strings.NewReader(content)); err != nil {
			return nil, err
		}
		return map[string]any{"uploaded": rp, "bytes": len(content)}, nil
	case "download":
		var buf bytes.Buffer
		if err := cl.WebDAVDownload(ctx, sess.URL, sess.AccessToken, rp, &buf); err != nil {
			return nil, err
		}
		return map[string]any{"path": rp, "content": buf.String()}, nil
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "unknown transfer action: " + act}
	}
}

func callDevBoxManage(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	act := strArg(args, "action")
	dName := strArg(args, "name")
	spec := specMap(args)
	if dName != "" && spec["name"] == nil {
		spec["name"] = dName
	}
	if it := strArg(args, "instanceType"); it != "" && spec["instanceType"] == nil {
		spec["instanceType"] = it
	}
	if img := strArg(args, "image"); img != "" && spec["image"] == nil {
		spec["image"] = img
	}

	switch act {
	case "list":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "devboxes"), nil)
	case "get":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "devboxes", dName), nil)
	case "create":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "devboxes"), spec)
	case "delete":
		return doJSON(ctx, cl, http.MethodDelete, cl.NamespacedPath(true, "devboxes", dName), nil)
	case "resize", "stop", "start", "restart", "reset-rootdisk", "commit":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "devboxes", dName)+":"+act, spec)
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "unknown devbox action: " + act}
	}
}

func callSimpleDomainCRUD(ctx context.Context, cl *apiclient.Client, plural string, args map[string]any) (any, error) {
	act := strArg(args, "action")
	rName := strArg(args, "name")
	spec := specMap(args)
	if rName != "" && spec["name"] == nil {
		spec["name"] = rName
	}
	switch act {
	case "list":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, plural), nil)
	case "get":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, plural, rName), nil)
	case "create":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, plural), spec)
	case "delete":
		return doJSON(ctx, cl, http.MethodDelete, cl.NamespacedPath(true, plural, rName), nil)
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: fmt.Sprintf("unknown %s action: %s", plural, act)}
	}
}

func callModelManage(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	act := strArg(args, "action")
	mName := strArg(args, "name")
	spec := specMap(args)
	switch act {
	case "list":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "models"), nil)
	case "get":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "models", mName), nil)
	case "register":
		if mName != "" && spec["name"] == nil {
			spec["name"] = mName
		}
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "models"), spec)
	case "cache":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "models", mName)+":cache", spec)
	case "export":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "models:export"), spec)
	case "delete":
		return doJSON(ctx, cl, http.MethodDelete, cl.NamespacedPath(true, "models", mName), nil)
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "unknown model action: " + act}
	}
}

func callTrainManage(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	act := strArg(args, "action")
	tName := strArg(args, "name")
	spec := specMap(args)
	if tName != "" && spec["name"] == nil {
		spec["name"] = tName
	}
	switch act {
	case "list", "get", "create", "delete":
		return callSimpleDomainCRUD(ctx, cl, "traintasks", args)
	case "stop":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "traintasks", tName)+":stop", spec)
	case "group_list":
		return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, "traintaskgroups"), nil)
	case "group_create":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "traintaskgroups"), spec)
	case "benchmark":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "benchmarks"), spec)
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "unknown train action: " + act}
	}
}

func callInferManage(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	act := strArg(args, "action")
	iName := strArg(args, "name")
	spec := specMap(args)
	if iName != "" && spec["name"] == nil {
		spec["name"] = iName
	}
	switch act {
	case "list", "get", "create", "delete":
		return callSimpleDomainCRUD(ctx, cl, "inferenceservices", args)
	case "patch":
		return doJSON(ctx, cl, http.MethodPatch, cl.NamespacedPath(true, "inferenceservices", iName), spec)
	case "scale":
		if r, ok := intArg(args, "replicas"); ok {
			spec["replicas"] = r
		}
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "inferenceservices", iName)+":scale", spec)
	case "suspend", "unsuspend", "rollout":
		return doJSON(ctx, cl, http.MethodPost, cl.NamespacedPath(true, "inferenceservices", iName)+":"+act, spec)
	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "unknown inference action: " + act}
	}
}

func callWorkloadDiagnose(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	kind := strArg(args, "kind")
	if strings.EqualFold(kind, "Usage") {
		p := cl.NamespacedPath(true, "usage")
		if gb := strArg(args, "groupBy"); gb != "" {
			p += "?groupBy=" + url.QueryEscape(gb)
		}
		return doJSON(ctx, cl, http.MethodGet, p, nil)
	}
	wName := strArg(args, "name")
	if wName == "" {
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "name is required for workload diagnose"}
	}
	plural := map[string]string{
		"devbox":           "devboxes",
		"traintask":        "traintasks",
		"inferenceservice": "inferenceservices",
		"imagebuild":       "imagebuilds",
	}[strings.ToLower(kind)]
	if plural == "" {
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "diagnose supports DevBox, TrainTask, InferenceService, ImageBuild, or Usage"}
	}
	return doJSON(ctx, cl, http.MethodGet, cl.NamespacedPath(true, plural, wName)+":diagnose", nil)
}

func callLogsOrExec(ctx context.Context, cl *apiclient.Client, args map[string]any) (any, error) {
	mode := strArg(args, "mode")
	wName := strArg(args, "name")
	kindArg := strArg(args, "kind")
	if kindArg == "" {
		kindArg = "Pod"
	}
	kindName, plural, err := resolveMCPKind(kindArg)
	if err != nil {
		return nil, err
	}
	switch mode {
	case "logs":
		q := url.Values{}
		if c := strArg(args, "container"); c != "" {
			q.Set("container", c)
		}
		if tl, ok := intArg(args, "tailLines"); ok {
			q.Set("tailLines", strconv.Itoa(tl))
		}
		if prev, ok := args["previous"].(bool); ok && prev {
			q.Set("previous", "true")
		}
		if rk, ok := intArg(args, "rank"); ok {
			q.Set("rank", strconv.Itoa(rk))
		}
		if rp, ok := intArg(args, "replica"); ok {
			q.Set("replica", strconv.Itoa(rp))
		}
		p := cl.NamespacedPath(true, plural, wName) + ":logs"
		if enc := q.Encode(); enc != "" {
			p += "?" + enc
		}
		resp, err := cl.Stream(ctx, http.MethodGet, p, nil, "")
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if err != nil {
			return nil, &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
		}
		return map[string]any{"kind": kindName, "name": wName, "logs": string(raw)}, nil

	case "exec":
		cmds, err := parseStringSlice(args["command"])
		if err != nil || len(cmds) == 0 {
			return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "command must be a non-empty string array"}
		}
		body := map[string]any{"command": cmds}
		for _, opt := range []string{"container"} {
			if v := strArg(args, opt); v != "" {
				body[opt] = v
			}
		}
		for _, opt := range []string{"timeoutSeconds", "rank", "replica"} {
			if v, ok := intArg(args, opt); ok {
				body[opt] = v
			}
		}
		var out any
		err = cl.Post(ctx, cl.NamespacedPath(true, plural, wName)+":exec", body, &out)
		return out, err

	default:
		return nil, &ui.Error{Code: "INVALID_PARAMS", Message: "mode must be logs or exec"}
	}
}

// mcpDomainKinds is the closed workload-kind registry for logs/exec.
var mcpDomainKinds = map[string]struct {
	kind   string
	plural string
}{
	"devbox":           {"DevBox", "devboxes"},
	"traintask":        {"TrainTask", "traintasks"},
	"traintaskgroup":   {"TrainTaskGroup", "traintaskgroups"},
	"benchmark":        {"BenchmarkSuite", "benchmarks"},
	"benchmarksuite":   {"BenchmarkSuite", "benchmarks"},
	"benchmarks":       {"BenchmarkSuite", "benchmarks"},
	"inferenceservice": {"InferenceService", "inferenceservices"},
	"imagebuild":       {"ImageBuild", "imagebuilds"},
}

func resolveMCPKind(resourceArg string) (kind, plural string, err error) {
	if k, ok := mcpDomainKinds[strings.ToLower(strings.TrimSpace(resourceArg))]; ok {
		return k.kind, k.plural, nil
	}
	return "", "", &ui.Error{
		Code:    "UNKNOWN_RESOURCE",
		Message: "unknown workload kind " + resourceArg,
		Hint:    "logs/exec support DevBox, TrainTask, TrainTaskGroup, BenchmarkSuite, InferenceService, and ImageBuild",
	}
}

func objSchema(props map[string]any, required ...string) map[string]any {
	s := map[string]any{"type": "object", "properties": props}
	if len(required) > 0 {
		s["required"] = required
	}
	return s
}

func strProp(desc string) map[string]any {
	return map[string]any{"type": "string", "description": desc}
}

func enumProp(vals ...string) map[string]any {
	return map[string]any{"type": "string", "enum": vals}
}

func strArg(args map[string]any, key string) string {
	s, _ := args[key].(string)
	return strings.TrimSpace(s)
}

func intArg(args map[string]any, key string) (int, bool) {
	v, exists := args[key]
	if !exists || v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case float64:
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	default:
		return 0, false
	}
}

func specMap(args map[string]any) map[string]any {
	out := map[string]any{}
	if m, ok := args["spec"].(map[string]any); ok {
		for k, v := range m {
			out[k] = v
		}
	}
	return out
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
