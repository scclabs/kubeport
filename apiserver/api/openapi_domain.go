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

// registerDomainOpenAPI adds the gateway's management, catalog, metering,
// troubleshooting, and data-plane session routes to the OpenAPI document.
func registerDomainOpenAPI(paths map[string]any, tags *[]map[string]any) {
	paths["/v1/capabilities"] = map[string]any{
		"get": operationWithDesc("Capabilities", "Get cluster capabilities", "Discover active operator modules, feature flags, and platform defaults.",
			"Returns runtime CRD capability matrix and discovered StorageClass / Ingress / SSHGateway defaults.",
			nil, map[string]any{"200": jsonResponse("Cluster capability matrix.", schemaRef("CapabilitiesResponse"))}),
	}

	paths["/v1/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List all InstanceTypes",
			[]any{boolQueryParam("raw", "when true (cluster-admin only), return native InstanceTypeList CR instead of InstanceTypeView")},
			map[string]any{"200": jsonResponse("InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/instancetypes/{name}"] = map[string]any{
		"get": operation("InstanceTypes", "Get one InstanceType with real-time slot count",
			[]any{nameParam(), boolQueryParam("raw", "when true (cluster-admin only), return native InstanceType CR instead of InstanceTypeView")},
			map[string]any{"200": jsonResponse("InstanceType.", schemaRef("InstanceTypeView"))}),
	}
	paths["/v1/namespaces/{namespace}/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List namespace-available InstanceTypes with real-time slot counts", []any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Available InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/namespaces/{namespace}/instancetypes/{name}"] = map[string]any{
		"get": operation("InstanceTypes", "Get one namespace-available InstanceType", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("InstanceType.", schemaRef("InstanceTypeView"))}),
	}

	paths["/v1/storageclasses"] = map[string]any{
		"get": operationWithDesc("StorageClasses", "List the cluster storage catalog", "Cluster-admin catalog of usable StorageClasses.",
			"Returns curated storage metadata (access modes, expansion support, defaults) without exposing CSI parameters or credentials.",
			nil, map[string]any{"200": jsonResponse("Storage catalog.", schemaRef("StorageClassListResponse"))}),
	}
	paths["/v1/storageclasses/{name}"] = map[string]any{
		"get": operation("StorageClasses", "Get one StorageClass from the catalog", []any{nameParamEx("standard-ssd")},
			map[string]any{"200": jsonResponse("Storage class.", schemaRef("StorageClassView"))}),
	}
	paths["/v1/namespaces/{namespace}/storageclasses"] = map[string]any{
		"get": operationWithDesc("StorageClasses", "List StorageClasses available to a namespace", "Catalog filtered by the Workspace storagePools allowlist.",
			"Discover which classes and access modes the tenant may select when creating PVCs.",
			[]any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Storage catalog.", schemaRef("StorageClassListResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/storageclasses/{name}"] = map[string]any{
		"get": operation("StorageClasses", "Get one namespace-visible StorageClass", []any{namespacePathParam(), nameParamEx("standard-ssd")},
			map[string]any{"200": jsonResponse("Storage class.", schemaRef("StorageClassView"))}),
	}

	paths["/v1/namespaces/{namespace}/usage"] = map[string]any{
		"get": operation("Usage", "Query namespace metering usage",
			[]any{
				namespacePathParam(),
				queryParamEx("from", "RFC3339 inclusive start time", "2026-01-01T00:00:00Z"),
				queryParamEx("to", "RFC3339 inclusive end time", "2026-01-02T00:00:00Z"),
				queryParamEx("groupBy", "workload (default) | kind | instanceType", "workload"),
			},
			map[string]any{"200": jsonResponse("Aggregated usage.", schemaRef("UsageQueryResponse"))}),
	}

	paths["/v1/images/public"] = map[string]any{
		"get": operationWithDesc("Images", "list_public_images", "List platform public images",
			"Returns curated images from the configured Harbor public project (cached for 30s).",
			[]any{
				queryParamEx("category", "filter by image.scclabs.dev/category", "training"),
				queryParamEx("framework", "filter by framework (e.g. pytorch, vllm)", "pytorch"),
				queryParamEx("cuda", "filter by CUDA version", "12.4"),
				queryParam("q", "case-insensitive substring search"),
			},
			map[string]any{"200": jsonResponse("Public image catalog.", schemaRef("PublicImageListResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/image-quota"] = map[string]any{
		"get": operationWithDesc("Images", "get_namespace_image_quota", "Get namespace Harbor project quota",
			"Queries storage and artifact quota/usage for the tenant Harbor project using the gateway's dedicated non-admin platform System Robot.",
			[]any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Harbor project quota.", schemaRef("ImageQuotaResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/image-repositories"] = map[string]any{
		"get": operationWithDesc("Images", "list_namespace_image_repositories", "List private Harbor repositories",
			"Lists OCI repositories inside the tenant Harbor project.",
			[]any{
				namespacePathParam(),
				queryParamEx("page", "1-based page number", 1),
				queryParamEx("pageSize", "items per page (max 100)", 20),
				queryParam("q", "repository name substring filter"),
			},
			map[string]any{"200": jsonResponse("Private image repositories.", schemaRef("ImageRepositoryListResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/image-repositories/{repository}/artifacts"] = map[string]any{
		"get": operationWithDesc("Images", "list_namespace_image_artifacts", "List OCI artifacts in a private repository",
			"Lists tags, digests, metadata, and Trivy scan summaries for a tenant Harbor repository.",
			[]any{
				namespacePathParam(),
				pathParam("repository", "OCI repository path relative to the Harbor project (percent-encode slashes, e.g. alice%2Fdevbox)"),
				queryParamEx("page", "1-based page number", 1),
				queryParamEx("pageSize", "items per page (max 100)", 20),
				queryParam("q", "tag substring filter"),
			},
			map[string]any{"200": jsonResponse("OCI artifacts.", schemaRef("ImageArtifactListResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/image-repositories/{repository}/artifacts/{reference}"] = map[string]any{
		"get": operationWithDesc("Images", "get_namespace_image_artifact", "Get one OCI artifact by tag or digest",
			"Fetches one OCI artifact from the tenant Harbor repository.",
			[]any{
				namespacePathParam(),
				pathParam("repository", "OCI repository path relative to the Harbor project"),
				pathParam("reference", "OCI tag or sha256:<64-hex> digest"),
			},
			map[string]any{"200": jsonResponse("OCI artifact.", schemaRef("ImageArtifactView"))}),
		"delete": operationWithDesc("Images", "delete_namespace_image_artifact", "Delete one OCI artifact by tag or digest",
			"Deletes an OCI artifact from the tenant Harbor repository (requires namespace write role; audited).",
			[]any{
				namespacePathParam(),
				pathParam("repository", "OCI repository path relative to the Harbor project"),
				pathParam("reference", "OCI tag or sha256:<64-hex> digest"),
			},
			map[string]any{"200": jsonResponse("Deletion receipt.", map[string]any{"type": "object"})}),
	}
	paths["/v1/namespaces/{namespace}/image-robots"] = map[string]any{
		"get": operationWithDesc("Images", "list_namespace_image_robots", "List external docker push/pull robot tokens",
			"Lists kubeport-managed project-level Harbor robot tokens (kp-* prefix) for the tenant project without exposing secrets.",
			[]any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Managed project robot tokens.", schemaRef("ImageRobotListResponse"))}),
		"post": operationWithDescAndExample("Images", "create_namespace_image_robot", "Mint an external docker push/pull robot token",
			"Creates a scoped single-project Harbor Project Robot (kp-* prefix, pull or pull+push only) for external docker login/push/pull and returns the one-time secret.",
			[]any{namespacePathParam()},
			jsonRequestBody("#/components/schemas/ImageRobotCreateRequest", map[string]any{
				"name":         "ci-deploy",
				"description":  "GitHub Actions push token",
				"access":       "write",
				"durationDays": 30,
			}),
			map[string]any{"201": jsonResponse("Minted robot token with one-time secret.", schemaRef("ImageRobotCreateResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/image-robots/{robotId}"] = map[string]any{
		"delete": operationWithDesc("Images", "delete_namespace_image_robot", "Revoke an external docker push/pull robot token",
			"Revokes a kubeport-managed project-level Harbor robot token after verifying single-project ownership and kp-* prefix.",
			[]any{
				namespacePathParam(),
				pathParam("robotId", "Numeric Harbor robot ID owned by this namespace project"),
			},
			map[string]any{"200": jsonResponse("Revocation receipt.", map[string]any{"type": "object"})}),
	}

	paths["/v1/namespaces/{namespace}/volumes:file-session"] = map[string]any{
		"post": operationWithDescAndExample("Troubleshooting", "Mint short-lived FileServer STS session",
			"Wake existing FileServer/default and mint Ed25519 STS JWT.",
			"Wakes the namespace FileServer/default via last-active heartbeat and returns a short-lived Ed25519 STS JWT for WebDAV access.",
			[]any{namespacePathParam()},
			jsonRequestBody("#/components/schemas/FileSessionRequest", map[string]any{"scope": "files:rw", "ttlSeconds": 900}),
			map[string]any{"200": jsonResponse("STS file session.", schemaRef("FileSessionResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/volumes/{name}:diagnose"] = map[string]any{
		"get": operation("Troubleshooting", "Diagnose Volume provisioning and resizing", []any{namespacePathParam(), nameParamEx("shared-data")},
			map[string]any{"200": jsonResponse("Volume diagnosis.", schemaRef("DiagnoseResponse"))}),
	}
	// CLI compatibility alias for BenchmarkSuite troubleshooting.
	addDiagnosePath(paths, "/v1/namespaces/{namespace}/benchmarks", "Troubleshooting", "BenchmarkSuite")
	addLogsExecPaths(paths, "/v1/namespaces/{namespace}/benchmarks", "Troubleshooting", "BenchmarkSuite")

	*tags = append(*tags,
		map[string]any{"name": "Capabilities", "description": "Live CRD capability probing and platform defaults", "x-scope": "Cluster-scoped", "x-cli": "kpctl capabilities"},
		map[string]any{"name": "InstanceTypes", "description": "Compute flavors with real-time GPU fragmentation-aware slot availability (GET) and admin CRD management (POST/PUT/PATCH/DELETE)", "x-scope": "Cluster or Namespace", "x-cli": "kpctl types", "x-feature": "instanceTypes", "x-collectionPath": "/v1/namespaces/{namespace}/instancetypes", "x-viewSchema": "InstanceTypeView", "x-createSchema": "InstanceType"},
		map[string]any{"name": "StorageClasses", "description": "Sanitized storage catalog without CSI parameters", "x-scope": "Cluster or Namespace", "x-cli": "kpctl storageclass", "x-feature": "storageClasses", "x-collectionPath": "/v1/namespaces/{namespace}/storageclasses", "x-viewSchema": "StorageClassView"},
		map[string]any{"name": "Usage", "description": "Time-windowed ResourceUsage metering aggregation", "x-scope": "Namespaced", "x-cli": "kpctl usage", "x-feature": "usage"},
		map[string]any{"name": "Images", "description": "Stateless Harbor v2 public image catalog, private repository browser/delete, quota, and scoped external docker push/pull Project Robot tokens", "x-scope": "Cluster or Namespace", "x-feature": "images"},
		map[string]any{"name": "Troubleshooting", "description": "8-hop owner-graph :logs, :exec, :diagnose, and FileServer STS sessions", "x-scope": "Namespaced", "x-cli": "kpctl diagnose | logs | exec | volume session"},
	)
}

func registerK8sProxyOpenAPI(paths map[string]any, tags *[]map[string]any) {
	k8sPathParam := map[string]any{
		"name":        "path",
		"in":          "path",
		"required":    true,
		"description": "Whitelisted Kubernetes resource path, e.g. apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes",
		"example":     "apis/devbox.scclabs.dev/v1alpha1/namespaces/default/devboxes",
		"schema":      map[string]any{"type": "string"},
	}
	k8sResp := map[string]any{"200": jsonResponse("Native Kubernetes resource or list.", map[string]any{"type": "object"})}
	paths["/v1/k8s/{path}"] = map[string]any{
		"get":    operationWithDesc("KubernetesProxy", "k8s_proxy_get", "Read or watch whitelisted Kubernetes CRD/PVC", "Raw Kubernetes path alias for zero-translation authenticated passthrough.", []any{k8sPathParam}, k8sResp),
		"post":   operationWithDesc("KubernetesProxy", "k8s_proxy_post", "Create whitelisted Kubernetes CRD/PVC", "Raw Kubernetes path alias stamping kubeport.scclabs.dev/created-by on creation.", []any{k8sPathParam}, k8sResp),
		"put":    operationWithDesc("KubernetesProxy", "k8s_proxy_put", "Replace whitelisted Kubernetes CRD/PVC", "Raw Kubernetes path alias validating path/body namespace and name.", []any{k8sPathParam}, k8sResp),
		"patch":  operationWithDesc("KubernetesProxy", "k8s_proxy_patch", "Patch or Server-Side Apply whitelisted Kubernetes CRD/PVC", "Supports merge-patch, Server-Side Apply, JSON Patch, and strategic-merge-patch.", []any{k8sPathParam}, k8sResp),
		"delete": operationWithDesc("KubernetesProxy", "k8s_proxy_delete", "Delete whitelisted Kubernetes CRD/PVC", "Raw Kubernetes path alias enforcing namespace scope.", []any{k8sPathParam}, k8sResp),
	}

	*tags = append(*tags,
		map[string]any{"name": "KubernetesProxy", "description": "Raw /v1/k8s/{api,apis}/... passthrough alias for native CRDs & PVCs", "x-scope": "Cluster or Namespace"},
	)
}

func addDiagnosePath(paths map[string]any, basePath, tag, kindLabel string) {
	paths[basePath+"/{name}:diagnose"] = map[string]any{
		"get": operation(tag, "Diagnose "+kindLabel+" (Conditions + Kueue + Pods/CrashLog + Events)",
			[]any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("4-dimensional diagnosis.", schemaRef("DiagnoseResponse"))}),
	}
}

func addLogsExecPaths(paths map[string]any, basePath, tag, kindLabel string) {
	paths[basePath+"/{name}:logs"] = map[string]any{
		"get": operation(tag, "Stream or fetch "+kindLabel+" container logs",
			[]any{
				namespacePathParam(),
				nameParam(),
				queryParam("pod", "explicit pod name override"),
				queryParamEx("container", "container name", "main"),
				queryParamEx("tailLines", "number of trailing lines", "100"),
				boolQueryParam("follow", "stream live log output"),
				boolQueryParam("previous", "read previous terminated container logs"),
				queryParamEx("role", "worker role for multi-pod workloads", "worker"),
				queryParamEx("rank", "worker rank for multi-pod workloads", "0"),
				queryParamEx("replica", "replica index", "0"),
			},
			map[string]any{"200": map[string]any{
				"description": "Log text stream.",
				"content":     map[string]any{"text/plain": map[string]any{"schema": map[string]any{"type": "string"}}},
			}}),
	}
	paths[basePath+"/{name}:exec"] = map[string]any{
		"post": operationWithDescAndExample(tag, "Execute command in "+kindLabel+" pod", "Execute a non-interactive command inside an owned container.", "",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/ExecRequest", map[string]any{"command": []string{"nvidia-smi"}}),
			map[string]any{"200": jsonResponse("Command stdout, stderr, and exit code.", schemaRef("ExecResponse"))}),
	}
}
