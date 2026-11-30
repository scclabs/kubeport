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

package api

import (
	"maps"

	"github.com/scclabs/kubeport/pkg/kinds"
)

func registerDomainOpenAPI(paths map[string]any, allKinds []kinds.Kind, tags, xTagGroups *[]map[string]any) {
	paths["/v1/capabilities"] = map[string]any{
		"get": operationWithDesc("Capabilities", "Get cluster capabilities", "Discover active operator modules, feature flags, and platform defaults.",
			"Returns runtime CRD capability matrix and discovered StorageClass / Ingress / SSHGateway defaults.",
			nil, map[string]any{"200": jsonResponse("Cluster capability matrix.", map[string]any{"$ref": "#/components/schemas/CapabilitiesResponse"})}),
	}
	paths["/v1/workspaces"] = map[string]any{
		"get": operation("Workspaces", "List Workspaces", nil, map[string]any{"200": jsonResponse("Workspaces.", listSchemaRef("WorkspaceView"))}),
		"post": operationWithDescAndExample("Workspaces", "Create or update Workspace", "Provision Workspace CR and LocalQueue.",
			"Cluster-admin operation that creates/updates Workspace CR and initializes FileServer/default.",
			[]any{idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/WorkspaceCreateRequest", map[string]any{"name": "team-a", "displayName": "Team A"}),
			map[string]any{"201": jsonResponse("Workspace.", map[string]any{"$ref": "#/components/schemas/WorkspaceView"})}),
	}
	paths["/v1/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List all InstanceTypes", nil, map[string]any{"200": jsonResponse("InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/namespaces/{namespace}/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List namespace-available InstanceTypes with real-time slot counts", []any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Available InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/namespaces/{namespace}/ssh-keys"] = map[string]any{
		"get": operation("SSHKeys", "Get caller's default SSH keys", []any{namespacePathParam()},
			map[string]any{"200": jsonResponse("SSH keys.", map[string]any{"$ref": "#/components/schemas/SSHKeysView"})}),
		"put": operationWithDescAndExample("SSHKeys", "Save caller's default SSH keys", "Validate and persist SSH public keys in namespace.", "",
			[]any{namespacePathParam()},
			jsonRequestBody("#/components/schemas/SSHKeysUpdateRequest", map[string]any{"keys": []string{"ssh-ed25519 AAAA..."}}),
			map[string]any{"200": jsonResponse("Saved SSH keys.", map[string]any{"$ref": "#/components/schemas/SSHKeysView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes"] = map[string]any{
		"get": operation("Volumes", "List namespace data Volumes", []any{namespacePathParam(), queryParam("state", "active (default) | trashed | all")},
			map[string]any{"200": jsonResponse("Volumes.", listSchemaRef("VolumeView"))}),
		"post": operationWithDescAndExample("Volumes", "Create Volume and mount to FileServer/default", "Create PVC and sync FileServer mounts.", "",
			[]any{namespacePathParam(), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/VolumeCreateRequest", map[string]any{"name": "datasets", "size": "100Gi"}),
			map[string]any{"201": jsonResponse("Created Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}"] = map[string]any{
		"get": operation("Volumes", "Get Volume details", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Volume details.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
		"delete": operation("Volumes", "Soft-trash or purge Volume", []any{namespacePathParam(), nameParam(), queryParam("purge", "permanently delete immediately when true")},
			map[string]any{"200": jsonResponse("Deletion status.", map[string]any{"type": "object"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}:restore"] = map[string]any{
		"post": operation("Volumes", "Restore trashed Volume and remount FileServer", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Restored Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}:expand"] = map[string]any{
		"post": operationWithDescAndExample("Volumes", "Expand Bound Volume capacity", "Increase PVC storage request.", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/VolumeExpandRequest", map[string]any{"size": "200Gi"}),
			map[string]any{"200": jsonResponse("Expanded Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes:file-session"] = map[string]any{
		"post": operationWithDescAndExample("Volumes", "Mint short-lived FileServer STS session", "Ensure FileServer/default and mint Ed25519 STS JWT.", "",
			[]any{namespacePathParam()},
			jsonRequestBody("#/components/schemas/FileSessionRequest", map[string]any{"scope": "files:rw", "ttlSeconds": 900}),
			map[string]any{"200": jsonResponse("STS file session.", map[string]any{"$ref": "#/components/schemas/FileSessionResponse"})}),
	}

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/devboxes", "DevBoxes", "DevBox", "DevBoxCreateRequest", "DevBoxView",
		map[string]any{"name": "pt-dev", "image": "ubuntu:24.04", "instanceType": "cpu-2c7g"})
	paths["/v1/namespaces/{namespace}/devboxes/{name}:resize"] = map[string]any{
		"post": operationWithDescAndExample("DevBoxes", "Resize DevBox InstanceType", "Atomically replace compute & GPU scheduling fields via split-SSA.", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/DevBoxResizeRequest", map[string]any{"instanceType": "gpu-5090-rdma-1x"}),
			map[string]any{"200": jsonResponse("Updated DevBox.", map[string]any{"$ref": "#/components/schemas/DevBoxView"})}),
	}
	paths["/v1/namespaces/{namespace}/devboxes/{name}:commit"] = map[string]any{
		"post": operationWithDescAndExample("DevBoxes", "Snapshot DevBox to OCI image", "Create DevBoxCommit (and optional ImagePrewarm).", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/DevBoxCommitRequest", map[string]any{"repository": "my-env", "tag": "v1"}),
			map[string]any{"201": jsonResponse("DevBoxCommit status.", map[string]any{"$ref": "#/components/schemas/DevBoxCommitView"})}),
	}
	for _, act := range []string{"stop", "start", "restart", "reset-rootdisk"} {
		paths["/v1/namespaces/{namespace}/devboxes/{name}:"+act] = map[string]any{
			"post": operation("DevBoxes", "DevBox :"+act, []any{namespacePathParam(), nameParam()},
				map[string]any{"200": jsonResponse("Updated DevBox.", map[string]any{"$ref": "#/components/schemas/DevBoxView"})}),
		}
	}
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/devboxes", "DevBoxes")

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/imagebuilds", "ImageBuilds", "ImageBuild", "ImageBuildCreateRequest", "ImageBuildView",
		map[string]any{"name": "trainer-img", "outputImage": "my-trainer:v1", "dockerfile": "FROM ubuntu:24.04"})
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/imagebuilds", "ImageBuilds")

	paths["/v1/namespaces/{namespace}/models"] = map[string]any{
		"get": operation("Models", "List Models and cache status", []any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Model views.", listSchemaRef("ModelView"))}),
	}
	paths["/v1/namespaces/{namespace}/models/{name}"] = map[string]any{
		"get": operation("Models", "Get Model or ModelExport status", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Model view.", map[string]any{"$ref": "#/components/schemas/ModelView"})}),
		"delete": operation("Models", "Delete ModelCache or ModelExport", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Deleted.", map[string]any{"type": "object"})}),
	}
	paths["/v1/namespaces/{namespace}/models/{name}:cache"] = map[string]any{
		"post": operationWithDescAndExample("Models", "Prewarm ModelCache", "Trigger cluster ModelCache warmup.", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/ModelCacheRequest", map[string]any{"strategy": "SharedFilesystem"}),
			map[string]any{"200": jsonResponse("Model view.", map[string]any{"$ref": "#/components/schemas/ModelView"})}),
	}
	paths["/v1/namespaces/{namespace}/models:export"] = map[string]any{
		"post": operationWithDescAndExample("Models", "Export PVC artifacts to ModelHub", "Create ModelExport from active PVC.", "",
			[]any{namespacePathParam(), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/ModelExportRequest", map[string]any{"sourceVolume": "datasets", "targetArtifact": "ft-model:v1"}),
			map[string]any{"201": jsonResponse("ModelExport status.", map[string]any{"$ref": "#/components/schemas/ModelExportView"})}),
	}

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/traintasks", "TrainTasks", "TrainTask", "TrainTaskCreateRequest", "TrainTaskView",
		map[string]any{"name": "sft-run", "image": "pytorch:25.08", "command": []string{"torchrun", "train.py"}, "instanceType": "gpu-5090-rdma-1x"})
	paths["/v1/namespaces/{namespace}/traintasks/{name}:stop"] = map[string]any{
		"post": operation("TrainTasks", "Stop TrainTask", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Stopped TrainTask.", map[string]any{"$ref": "#/components/schemas/TrainTaskView"})}),
	}
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/traintasks", "TrainTasks")

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/traintaskgroups", "TrainTaskGroups", "TrainTaskGroup", "TrainTaskGroupCreateRequest", "TrainTaskGroupView",
		map[string]any{"name": "sweep-lr"})
	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/benchmarks", "Benchmarks", "BenchmarkSuite", "BenchmarkCreateRequest", "BenchmarkView",
		map[string]any{"name": "nccl-check", "preset": "nccl", "nodes": 2})

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/inferenceservices", "InferenceServices", "InferenceService", "InferenceCreateRequest", "InferenceView",
		map[string]any{"name": "qwen-svc", "image": "vllm/vllm-openai:v0.6.0", "instanceType": "gpu-5090-rdma-1x", "route": map[string]any{"enabled": true}})
	if item, ok := paths["/v1/namespaces/{namespace}/inferenceservices/{name}"].(map[string]any); ok {
		item["patch"] = operationWithDescAndExample("InferenceServices", "Update composed InferenceService bundle",
			"Re-compile InferenceService and synchronize or prune ModelRoute, TokenRateLimitPolicy, and LoRABindings.", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/InferenceCreateRequest", map[string]any{"replicas": 2, "rateLimit": nil}),
			map[string]any{"200": jsonResponse("Updated InferenceView.", map[string]any{"$ref": "#/components/schemas/InferenceView"})})
	}
	paths["/v1/namespaces/{namespace}/inferenceservices/{name}:scale"] = map[string]any{
		"post": operationWithDescAndExample("InferenceServices", "Scale InferenceService replicas", "", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/InferenceScaleRequest", map[string]any{"replicas": 2}),
			map[string]any{"200": jsonResponse("Scaled InferenceView.", map[string]any{"$ref": "#/components/schemas/InferenceView"})}),
	}
	paths["/v1/namespaces/{namespace}/inferenceservices/{name}:rollout"] = map[string]any{
		"post": operationWithDescAndExample("InferenceServices", "Advance InferenceService rollout or RL RolloutChannel", "", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/InferenceRolloutRequest", map[string]any{"strategy": "Canary", "canaryWeight": 20}),
			map[string]any{"200": jsonResponse("Rollout InferenceView.", map[string]any{"$ref": "#/components/schemas/InferenceView"})}),
	}
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/inferenceservices", "InferenceServices")

	paths["/v1/namespaces/{namespace}/usage"] = map[string]any{
		"get": operation("Usage", "Aggregate namespace usage metrics",
			[]any{namespacePathParam(), queryParam("from", "RFC3339 start"), queryParam("to", "RFC3339 end"), queryParam("groupBy", "workload | kind | instanceType")},
			map[string]any{"200": jsonResponse("Usage metrics summary.", map[string]any{"$ref": "#/components/schemas/UsageQueryResponse"})}),
	}

	// Raw (Admin) endpoints for cluster-wide escape hatch (/v1/raw/...).
	paths["/v1/raw/apply"] = paths["/v1/apply"]
	paths["/v1/raw/namespaces/{namespace}/apply"] = paths["/v1/namespaces/{namespace}/apply"]
	for i := range allKinds {
		k := &allKinds[i]
		v1Path := "/v1/" + k.Plural
		rawPath := "/v1/raw/" + k.Plural
		if k.Namespaced {
			v1Path = "/v1/namespaces/{namespace}/" + k.Plural
			rawPath = "/v1/raw/namespaces/{namespace}/" + k.Plural
		}
		if col, ok := paths[v1Path].(map[string]any); ok {
			paths[rawPath] = cloneRawOps(col, "RawAdmin")
		}
		if item, ok := paths[v1Path+"/{name}"].(map[string]any); ok {
			paths[rawPath+"/{name}"] = cloneRawOps(item, "RawAdmin")
		}
	}

	*tags = append(*tags,
		map[string]any{"name": "Capabilities", "description": "Cluster operator module matrix & defaults"},
		map[string]any{"name": "Workspaces", "description": "Composed Workspace provisioning & catalog"},
		map[string]any{"name": "InstanceTypes", "description": "Compute flavors & live node schedulable slots"},
		map[string]any{"name": "SSHKeys", "description": "Per-user namespace SSH public key preferences"},
		map[string]any{"name": "Volumes", "description": "PVC + FileServer auto-mount + VolTrash recycle bin"},
		map[string]any{"name": "DevBoxes", "description": "Composed interactive DevBox orchestration"},
		map[string]any{"name": "ImageBuilds", "description": "In-cluster BuildKit image builds & prewarming"},
		map[string]any{"name": "Models", "description": "ModelRegistry/ModelCache warmup & ModelExport"},
		map[string]any{"name": "TrainTasks", "description": "Distributed TrainTask composition"},
		map[string]any{"name": "TrainTaskGroups", "description": "Hyperparameter sweeps & TrainTask groups"},
		map[string]any{"name": "Benchmarks", "description": "Cluster NCCL & storage benchmarks"},
		map[string]any{"name": "InferenceServices", "description": "5-in-1 MaaS inference orchestration"},
		map[string]any{"name": "Usage", "description": "Namespace metering aggregation"},
		map[string]any{"name": "RawAdmin", "description": "Cluster-admin dynamic CRD escape hatch (/v1/raw/...)"},
	)

	*xTagGroups = append(*xTagGroups,
		map[string]any{
			"name": "Domain API",
			"tags": []string{
				"Capabilities", "Workspaces", "InstanceTypes", "SSHKeys", "Volumes",
				"DevBoxes", "ImageBuilds", "Models", "TrainTasks", "TrainTaskGroups",
				"Benchmarks", "InferenceServices", "Usage",
			},
		},
		map[string]any{
			"name": "Raw (Admin)",
			"tags": []string{"RawAdmin"},
		},
	)
}

func mergeDomainItemOps(paths map[string]any, basePath, tag, kindName, reqSchema, viewSchema string, ex any) {
	col := ensurePathMap(paths, basePath)
	col["get"] = operation(tag, "List "+kindName, []any{namespacePathParam()},
		map[string]any{"200": jsonResponse(kindName+" list.", listSchemaRef(viewSchema))})
	col["post"] = operationWithDescAndExample(tag, "Create "+kindName, "Create "+kindName+" via product composition.", "",
		[]any{namespacePathParam(), idempotencyKeyParam()},
		jsonRequestBody("#/components/schemas/"+reqSchema, ex),
		map[string]any{
			"201": jsonResponse("Created "+kindName+".", map[string]any{"$ref": "#/components/schemas/" + viewSchema}),
			"409": errorResponse("Conflict or idempotency mismatch."),
		})

	item := ensurePathMap(paths, basePath+"/{name}")
	item["get"] = operation(tag, "Get "+kindName, []any{namespacePathParam(), nameParam()},
		map[string]any{
			"200": jsonResponse(kindName+" view.", map[string]any{"$ref": "#/components/schemas/" + viewSchema}),
			"404": errorResponse("Not found."),
		})
	item["delete"] = operation(tag, "Delete "+kindName, []any{namespacePathParam(), nameParam()},
		map[string]any{"200": jsonResponse("Deletion status.", map[string]any{"type": "object"})})
}

func addDiagnosePath(paths map[string]any, basePath, tag string) {
	paths[basePath+"/{name}:diagnose"] = map[string]any{
		"get": operation(tag, "Diagnose "+tag, []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("4-dimensional workload diagnosis.", map[string]any{"$ref": "#/components/schemas/DiagnoseResponse"})}),
	}
}

func ensurePathMap(paths map[string]any, p string) map[string]any {
	if cur, ok := paths[p].(map[string]any); ok {
		return cur
	}
	m := map[string]any{}
	paths[p] = m
	return m
}

func listSchemaRef(viewSchema string) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"kind":  map[string]any{"type": "string"},
			"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/" + viewSchema}},
			"total": map[string]any{"type": "integer"},
		},
	}
}

func cloneRawOps(src map[string]any, tag string) map[string]any {
	out := make(map[string]any, len(src))
	for method, rawOp := range src {
		opMap, ok := rawOp.(map[string]any)
		if !ok {
			continue
		}
		cp := maps.Clone(opMap)
		cp["tags"] = []string{tag}
		if oid, ok := cp["operationId"].(string); ok {
			cp["operationId"] = "raw_" + oid
		}
		out[method] = cp
	}
	return out
}
