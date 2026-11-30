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

// registerDomainOpenAPI adds the product-domain composition paths to a static
// OpenAPI document. It is intentionally fed no discovery catalog: the domain
// contract is fixed and versioned with the gateway itself.
func registerDomainOpenAPI(paths map[string]any, tags, xTagGroups *[]map[string]any) {
	paths["/v1/capabilities"] = map[string]any{
		"get": operationWithDesc("Capabilities", "Get cluster capabilities", "Discover active operator modules, feature flags, and platform defaults.",
			"Returns runtime CRD capability matrix and discovered StorageClass / Ingress / SSHGateway defaults.",
			nil, map[string]any{"200": jsonResponse("Cluster capability matrix.", map[string]any{"$ref": "#/components/schemas/CapabilitiesResponse"})}),
	}
	paths["/v1/workspaces"] = map[string]any{
		"get": operation("Workspaces", "List Workspaces", nil, map[string]any{"200": jsonResponse("Workspaces.", listSchemaRef("WorkspaceView"))}),
		"post": operationWithDescAndExample("Workspaces", "Create or update Workspace", "Provision Workspace CR and LocalQueue.",
			"Cluster-admin operation that creates/updates a Workspace CR and initializes FileServer/default. "+
				"When the workspace operator is disabled, the gateway degrades to managing native Namespaces (plus an optional ResourceQuota). "+
				"This collection is also the single source for the console's namespace picker.",
			[]any{idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/WorkspaceCreateRequest", map[string]any{"name": "team-a", "displayName": "Team A"}),
			map[string]any{"201": jsonResponse("Workspace.", schemaRef("WorkspaceView"))}),
	}
	paths["/v1/workspaces/{name}"] = map[string]any{
		"get":    operation("Workspaces", "Get Workspace", []any{nameParam()}, map[string]any{"200": jsonResponse("Workspace.", schemaRef("WorkspaceView"))}),
		"delete": operation("Workspaces", "Delete Workspace", []any{nameParam()}, map[string]any{"200": jsonResponse("Deletion status.", schemaRef("DeletionResponse"))}),
	}
	paths["/v1/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List all InstanceTypes", nil, map[string]any{"200": jsonResponse("InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/namespaces/{namespace}/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List namespace-available InstanceTypes with real-time slot counts", []any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Available InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/storageclasses"] = map[string]any{
		"get": operationWithDesc("StorageClasses", "List the cluster storage catalog", "Cluster-admin catalog of usable StorageClasses.",
			"Returns curated storage metadata (access modes, intended use, expansion support, defaults) without exposing CSI parameters or credentials.",
			nil, map[string]any{"200": jsonResponse("Storage catalog.", schemaRef("StorageClassListResponse"))}),
	}
	paths["/v1/storageclasses/{name}"] = map[string]any{
		"get": operation("StorageClasses", "Get one StorageClass from the catalog", []any{nameParam()},
			map[string]any{"200": jsonResponse("Storage class.", schemaRef("StorageClassView"))}),
	}
	paths["/v1/namespaces/{namespace}/storageclasses"] = map[string]any{
		"get": operationWithDesc("StorageClasses", "List StorageClasses available to a namespace", "Catalog filtered by the Workspace storagePools allowlist.",
			"Use this before creating a Volume to discover which classes and access modes the tenant may select.",
			[]any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Storage catalog.", schemaRef("StorageClassListResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/storageclasses/{name}"] = map[string]any{
		"get": operation("StorageClasses", "Get one namespace-visible StorageClass", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Storage class.", schemaRef("StorageClassView"))}),
	}
	paths["/v1/namespaces/{namespace}/volumes"] = map[string]any{
		"get": operation("Volumes", "List namespace data Volumes with capacity summary", []any{namespacePathParam(), queryParam("state", "active (default) | trashed | all")},
			map[string]any{"200": jsonResponse("Volumes with active/trashed capacity and quota summary.", schemaRef("VolumeListResponse"))}),
		"post": operationWithDescAndExample("Volumes", "Create Volume and mount to FileServer/default", "Create PVC and sync FileServer mounts.",
			"ReadWriteOnce volumes default to exposeInFileServer=false; only ReadWriteMany classes can be mounted into the namespace FileServer.",
			[]any{namespacePathParam(), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/VolumeCreateRequest", map[string]any{"name": "datasets", "size": "100Gi", "storageClass": "ceph-fs"}),
			map[string]any{"201": jsonResponse("Created Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}"] = map[string]any{
		"get": operation("Volumes", "Get Volume details", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Volume details.", schemaRef("VolumeView"))}),
		"patch": operationWithDescAndExample("Volumes", "Update Volume metadata or FileServer exposure", "Patch displayName, description, or exposeInFileServer.", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/VolumeUpdateRequest", map[string]any{"displayName": "Training data", "exposeInFileServer": true}),
			map[string]any{"200": jsonResponse("Updated Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
		"delete": operation("Volumes", "Soft-trash or purge Volume", []any{namespacePathParam(), nameParam(),
			queryParam("purge", "permanently delete immediately when true"),
			queryParam("force", "proceed despite stopped workloads or data artifacts still referencing the volume")},
			map[string]any{"200": jsonResponse("Deletion status.", schemaRef("DeletionResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}:restore"] = map[string]any{
		"post": operation("Volumes", "Restore trashed Volume and remount FileServer", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Restored Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}:expand"] = map[string]any{
		"post": operationWithDescAndExample("Volumes", "Expand Bound Volume capacity", "Increase PVC storage request.",
			"Requires the backing StorageClass to allow volume expansion and a Bound, non-trashed PVC. Idempotency-Key is recorded on the PVC.",
			[]any{namespacePathParam(), nameParam(), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/VolumeExpandRequest", map[string]any{"size": "200Gi"}),
			map[string]any{"200": jsonResponse("Expanded Volume.", map[string]any{"$ref": "#/components/schemas/VolumeView"})}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}:diagnose"] = map[string]any{
		"get": operation("Volumes", "Diagnose Volume provisioning and resizing", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Volume diagnosis.", schemaRef("DiagnoseResponse"))}),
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
	paths["/v1/namespaces/{namespace}/devboxes/{name}/commits"] = map[string]any{
		"get": operation("DevBoxes", "List DevBox commits", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("DevBoxCommit list.", listSchemaRef("DevBoxCommitView"))}),
	}
	paths["/v1/namespaces/{namespace}/devboxes/{name}/commits/{commit}"] = map[string]any{
		"get": operation("DevBoxes", "Get one DevBox commit", []any{namespacePathParam(), nameParam(),
			map[string]any{"name": "commit", "in": "path", "required": true, "schema": map[string]any{"type": "string"}}},
			map[string]any{"200": jsonResponse("DevBoxCommit status.", map[string]any{"$ref": "#/components/schemas/DevBoxCommitView"})}),
	}
	for _, act := range []string{"stop", "start", "restart", "reset-rootdisk"} {
		paths["/v1/namespaces/{namespace}/devboxes/{name}:"+act] = map[string]any{
			"post": operation("DevBoxes", "DevBox :"+act, []any{namespacePathParam(), nameParam()},
				map[string]any{"200": jsonResponse("Updated DevBox.", map[string]any{"$ref": "#/components/schemas/DevBoxView"})}),
		}
	}
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/devboxes", "DevBoxes")
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/devboxes", "DevBoxes", "DevBox")

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/imagebuilds", "ImageBuilds", "ImageBuild", "ImageBuildCreateRequest", "ImageBuildView",
		map[string]any{"name": "trainer-img", "outputImage": "my-trainer:v1", "dockerfile": "FROM ubuntu:24.04"})
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/imagebuilds", "ImageBuilds")
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/imagebuilds", "ImageBuilds", "ImageBuild")

	paths["/v1/namespaces/{namespace}/models"] = map[string]any{
		"get": operation("Models", "List Models and cache status", []any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Model views.", listSchemaRef("ModelView"))}),
		"post": operationWithDescAndExample("Models", "Register an external OCI model artifact", "Create a ModelArtifact referencing an external OCI/ModelPack image.",
			"Registers weights already published to an OCI registry so they can be warmed with :cache and mounted through modelMounts.",
			[]any{namespacePathParam(), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/ModelRegisterRequest", map[string]any{"name": "qwen2.5-7b", "repository": "registry.example.com/models/qwen2.5-7b", "versionTag": "v1", "ociDigest": "sha256:...", "artifactType": "FullWeight"}),
			map[string]any{
				"201": jsonResponse("Registered model.", map[string]any{"$ref": "#/components/schemas/ModelView"}),
				"409": errorResponse("Conflict or idempotency mismatch."),
			}),
	}
	paths["/v1/namespaces/{namespace}/models/{name}"] = map[string]any{
		"get": operation("Models", "Get Model or ModelExport status", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Model view.", schemaRef("ModelView"))}),
		"delete": operation("Models", "Delete ModelCache or ModelExport", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Deletion status.", schemaRef("DeletionResponse"))}),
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
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/traintasks", "TrainTasks", "TrainTask")

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/traintaskgroups", "TrainTaskGroups", "TrainTaskGroup", "TrainTaskGroupCreateRequest", "TrainTaskGroupView",
		map[string]any{"name": "sweep-lr"})
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/traintaskgroups", "TrainTaskGroups")
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/traintaskgroups", "TrainTaskGroups", "TrainTaskGroup")

	mergeDomainItemOps(paths, "/v1/namespaces/{namespace}/benchmarks", "Benchmarks", "BenchmarkSuite", "BenchmarkCreateRequest", "BenchmarkView",
		map[string]any{"name": "nccl-check", "preset": "nccl", "nodes": 2})
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/benchmarks", "Benchmarks")
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/benchmarks", "Benchmarks", "BenchmarkSuite")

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
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/inferenceservices", "InferenceServices", "InferenceService")

	paths["/v1/namespaces/{namespace}/usage"] = map[string]any{
		"get": operation("Usage", "Aggregate namespace usage metrics",
			[]any{namespacePathParam(), queryParam("from", "RFC3339 start"), queryParam("to", "RFC3339 end"), queryParam("groupBy", "workload | kind | instanceType")},
			map[string]any{"200": jsonResponse("Usage metrics summary.", map[string]any{"$ref": "#/components/schemas/UsageQueryResponse"})}),
	}

	*tags = append(*tags,
		domainTag("Capabilities", "Cluster operator module matrix & defaults", "capabilities", "Cluster-scoped", "Capabilities", "", "", "kpctl capabilities", "", nil, ""),
		domainTag("Workspaces", "Composed Workspace provisioning & catalog", "workspaces", "Cluster-scoped", "Workspace", "WorkspaceView", "WorkspaceCreateRequest", "", "workspaces", nil, "/v1/workspaces"),
		domainTag("InstanceTypes", "Compute flavors & live node schedulable slots", "instancetypes", "Cluster-scoped", "InstanceType", "InstanceTypeView", "", "kpctl types", "instanceTypes", nil, "/v1/namespaces/{namespace}/instancetypes"),
		domainTag("StorageClasses", "Curated StorageClass catalog & access-mode policy", "storageclasses", "Cluster-scoped", "StorageClass", "StorageClassView", "", "kpctl storageclass", "storageClasses", nil, "/v1/namespaces/{namespace}/storageclasses"),
		domainTag("Volumes", "PVC + FileServer auto-mount + VolTrash recycle bin", "volumes", "Namespaced", "Volume", "VolumeView", "VolumeCreateRequest", "kpctl volume", "volumes", []string{"diagnose"}, "/v1/namespaces/{namespace}/volumes"),
		domainTag("DevBoxes", "Composed interactive DevBox orchestration", "devboxes", "Namespaced", "DevBox", "DevBoxView", "DevBoxCreateRequest", "kpctl devbox", "devboxes", []string{"logs", "exec", "diagnose"}, "/v1/namespaces/{namespace}/devboxes"),
		domainTag("ImageBuilds", "In-cluster BuildKit image builds & prewarming", "imagebuilds", "Namespaced", "ImageBuild", "ImageBuildView", "ImageBuildCreateRequest", "kpctl image", "imageBuilds", []string{"logs", "exec", "diagnose"}, "/v1/namespaces/{namespace}/imagebuilds"),
		domainTag("Models", "ModelArtifact registration, ModelCache warmup & ModelExport", "models", "Namespaced", "Model", "ModelView", "ModelRegisterRequest", "kpctl model", "models", nil, "/v1/namespaces/{namespace}/models"),
		domainTag("TrainTasks", "Distributed TrainTask composition", "traintasks", "Namespaced", "TrainTask", "TrainTaskView", "TrainTaskCreateRequest", "kpctl train", "trainTasks", []string{"logs", "exec", "diagnose"}, "/v1/namespaces/{namespace}/traintasks"),
		domainTag("TrainTaskGroups", "Hyperparameter sweeps & TrainTask groups", "traintaskgroups", "Namespaced", "TrainTaskGroup", "TrainTaskGroupView", "TrainTaskGroupCreateRequest", "kpctl train group", "trainTaskGroups", []string{"logs", "exec", "diagnose"}, "/v1/namespaces/{namespace}/traintaskgroups"),
		domainTag("Benchmarks", "Cluster NCCL & storage benchmarks", "benchmarks", "Namespaced", "BenchmarkSuite", "BenchmarkView", "BenchmarkCreateRequest", "kpctl train benchmark", "benchmarks", []string{"logs", "exec", "diagnose"}, "/v1/namespaces/{namespace}/benchmarks"),
		domainTag("InferenceServices", "5-in-1 MaaS inference orchestration", "inferenceservices", "Namespaced", "InferenceService", "InferenceView", "InferenceCreateRequest", "kpctl infer", "inferences", []string{"logs", "exec", "diagnose"}, "/v1/namespaces/{namespace}/inferenceservices"),
		domainTag("Usage", "Namespace metering aggregation", "usage", "Namespaced", "Usage", "UsageQueryResponse", "", "kpctl usage", "usage", nil, "/v1/namespaces/{namespace}/usage"),
	)

	*xTagGroups = append(*xTagGroups,
		map[string]any{
			"name": "Domain API",
			"tags": []string{
				"Capabilities", "Workspaces", "InstanceTypes", "StorageClasses", "Volumes",
				"DevBoxes", "ImageBuilds", "Models", "TrainTasks", "TrainTaskGroups",
				"Benchmarks", "InferenceServices", "Usage",
			},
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
		map[string]any{"200": jsonResponse("Deletion status.", schemaRef("DeletionResponse"))})
}

func addDiagnosePath(paths map[string]any, basePath, tag string) {
	paths[basePath+"/{name}:diagnose"] = map[string]any{
		"get": operation(tag, "Diagnose "+tag, []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("4-dimensional workload diagnosis.", map[string]any{"$ref": "#/components/schemas/DiagnoseResponse"})}),
	}
}

func addLogsExecPaths(paths map[string]any, basePath, tag, kindName string) {
	paths[basePath+"/{name}:logs"] = map[string]any{
		"get": operation(tag, "Stream "+kindName+" logs",
			[]any{namespacePathParam(), nameParam(),
				queryParam("pod", "target pod name override"),
				queryParam("container", "container name"),
				queryParam("role", "worker role for multi-pod workloads"),
				queryParam("rank", "worker rank for multi-pod workloads"),
				queryParam("replica", "replica index"),
				queryParam("tailLines", "trailing lines (default 200)"),
				queryParam("follow", "stream live logs when true"),
				queryParam("previous", "read the previous terminated container instance when true"),
			}, map[string]any{
				"200": map[string]any{
					"description": "Plain-text log stream. Response headers X-Kubeport-Pod and X-Kubeport-Container identify the resolved pod.",
					"content":     map[string]any{"text/plain": map[string]any{"schema": map[string]any{"type": "string"}}},
				},
			}),
	}
	paths[basePath+"/{name}:exec"] = map[string]any{
		"post": operationWithDescAndExample(tag, "Exec command in "+kindName, "Run one non-interactive command in a workload pod.",
			"Resolves the owning pod (optionally by pod/role/rank/replica) and runs the command in its container.",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/ExecRequest", map[string]any{"command": []string{"uname", "-a"}}),
			map[string]any{"200": jsonResponse("Exec result.", schemaRef("ExecResponse"))}),
	}
}

// domainTag builds one OpenAPI tag with the structured metadata the Inspector
// uses to drive its domain resource browser, capability badges and CLI
// snippets. These extensions are part of the published contract: any client
// can discover a domain's collection path, DTO schemas, backing capability
// feature, supported workload actions and CLI verb without hardcoding them.
func domainTag(name, description, plural, scope, kind, viewSchema, createSchema, cli, feature string, actions []string, collectionPath string) map[string]any {
	t := map[string]any{
		"name":        name,
		"description": description,
		"x-plural":    plural,
		"x-scope":     scope,
		"x-kind":      kind,
	}
	if viewSchema != "" {
		t["x-viewSchema"] = viewSchema
	}
	if createSchema != "" {
		t["x-createSchema"] = createSchema
	}
	if cli != "" {
		t["x-cli"] = cli
	}
	if feature != "" {
		t["x-feature"] = feature
	}
	if len(actions) > 0 {
		t["x-actions"] = actions
	}
	if collectionPath != "" {
		t["x-collectionPath"] = collectionPath
	}
	return t
}
