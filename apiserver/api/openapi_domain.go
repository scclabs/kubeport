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
// troubleshooting, data-plane session, and whitelisted Kubernetes passthrough
// routes to the static OpenAPI document.
func registerDomainOpenAPI(paths map[string]any, tags, xTagGroups *[]map[string]any) {
	paths["/v1/capabilities"] = map[string]any{
		"get": operationWithDesc("Capabilities", "Get cluster capabilities", "Discover active operator modules, feature flags, and platform defaults.",
			"Returns runtime CRD capability matrix and discovered StorageClass / Ingress / SSHGateway defaults.",
			nil, map[string]any{"200": jsonResponse("Cluster capability matrix.", schemaRef("CapabilitiesResponse"))}),
	}

	paths["/v1/instancetypes"] = map[string]any{
		"get": operation("InstanceTypes", "List all InstanceTypes", nil, map[string]any{"200": jsonResponse("InstanceTypes.", listSchemaRef("InstanceTypeView"))}),
	}
	paths["/v1/instancetypes/{name}"] = map[string]any{
		"get": operation("InstanceTypes", "Get one InstanceType with real-time slot count", []any{nameParam()},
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
		"get": operation("StorageClasses", "Get one StorageClass from the catalog", []any{nameParam()},
			map[string]any{"200": jsonResponse("Storage class.", schemaRef("StorageClassView"))}),
	}
	paths["/v1/namespaces/{namespace}/storageclasses"] = map[string]any{
		"get": operationWithDesc("StorageClasses", "List StorageClasses available to a namespace", "Catalog filtered by the Workspace storagePools allowlist.",
			"Discover which classes and access modes the tenant may select when creating PVCs.",
			[]any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Storage catalog.", schemaRef("StorageClassListResponse"))}),
	}
	paths["/v1/namespaces/{namespace}/storageclasses/{name}"] = map[string]any{
		"get": operation("StorageClasses", "Get one namespace-visible StorageClass", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Storage class.", schemaRef("StorageClassView"))}),
	}

	paths["/v1/namespaces/{namespace}/usage"] = map[string]any{
		"get": operation("Usage", "Query namespace metering usage",
			[]any{
				namespacePathParam(),
				queryParam("from", "RFC3339 inclusive start time"),
				queryParam("to", "RFC3339 inclusive end time"),
				queryParam("groupBy", "workload (default) | kind | instanceType"),
			},
			map[string]any{"200": jsonResponse("Aggregated usage.", schemaRef("UsageQueryResponse"))}),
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
		"get": operation("Troubleshooting", "Diagnose Volume provisioning and resizing", []any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Volume diagnosis.", schemaRef("DiagnoseResponse"))}),
	}

	for _, w := range []struct {
		plural string
		kind   string
	}{
		{"devboxes", "DevBox"},
		{"imagebuilds", "ImageBuild"},
		{"traintasks", "TrainTask"},
		{"traintaskgroups", "TrainTaskGroup"},
		{"benchmarks", "BenchmarkSuite"},
		{"inferenceservices", "InferenceService"},
	} {
		base := "/v1/namespaces/{namespace}/" + w.plural
		addDiagnosePath(paths, base, "Troubleshooting", w.kind)
		addLogsExecPaths(paths, base, "Troubleshooting", w.kind)
	}

	k8sPathParam := map[string]any{
		"name":        "path",
		"in":          "path",
		"required":    true,
		"description": "Whitelisted Kubernetes resource path, e.g. apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes",
		"schema":      map[string]any{"type": "string"},
	}
	k8sResp := map[string]any{"200": jsonResponse("Native Kubernetes resource or list.", map[string]any{"type": "object"})}
	paths["/v1/k8s/{path}"] = map[string]any{
		"get":    operationWithDesc("KubernetesProxy", "k8s_proxy_get", "Read or watch whitelisted Kubernetes CRD/PVC", "Zero-translation authenticated passthrough enforcing namespace isolation and GVR allowlist.", []any{k8sPathParam}, k8sResp),
		"post":   operationWithDesc("KubernetesProxy", "k8s_proxy_post", "Create whitelisted Kubernetes CRD/PVC", "Zero-translation passthrough stamping kubeport.scclabs.dev/created-by on creation.", []any{k8sPathParam}, k8sResp),
		"put":    operationWithDesc("KubernetesProxy", "k8s_proxy_put", "Replace whitelisted Kubernetes CRD/PVC", "Zero-translation passthrough validating path/body namespace and name.", []any{k8sPathParam}, k8sResp),
		"patch":  operationWithDesc("KubernetesProxy", "k8s_proxy_patch", "Patch or Server-Side Apply whitelisted Kubernetes CRD/PVC", "Supports application/apply-patch+yaml and application/merge-patch+json without modifying business fields.", []any{k8sPathParam}, k8sResp),
		"delete": operationWithDesc("KubernetesProxy", "k8s_proxy_delete", "Delete whitelisted Kubernetes CRD/PVC", "Zero-translation passthrough enforcing namespace scope.", []any{k8sPathParam}, k8sResp),
	}

	*tags = append(*tags,
		map[string]any{"name": "Capabilities", "description": "Live CRD capability probing and platform defaults", "x-scope": "Cluster-scoped", "x-cli": "kpctl capabilities"},
		map[string]any{"name": "InstanceTypes", "description": "Compute flavors with real-time GPU fragmentation-aware slot availability", "x-scope": "Cluster or Namespace", "x-cli": "kpctl types", "x-feature": "instanceTypes", "x-collectionPath": "/v1/namespaces/{namespace}/instancetypes"},
		map[string]any{"name": "StorageClasses", "description": "Sanitized storage catalog without CSI parameters", "x-scope": "Cluster or Namespace", "x-cli": "kpctl storageclass", "x-feature": "storageClasses", "x-collectionPath": "/v1/namespaces/{namespace}/storageclasses"},
		map[string]any{"name": "Usage", "description": "Time-windowed ResourceUsage metering aggregation", "x-scope": "Namespaced", "x-cli": "kpctl usage", "x-feature": "usage"},
		map[string]any{"name": "Troubleshooting", "description": "8-hop owner-graph :logs, :exec, :diagnose, and FileServer STS sessions", "x-scope": "Namespaced", "x-cli": "kpctl diagnose | logs | exec | volume session"},
		map[string]any{"name": "KubernetesProxy", "description": "Whitelisted zero-translation Kubernetes API passthrough for native CRDs & PVCs", "x-scope": "Cluster or Namespace"},
	)

	*xTagGroups = append(*xTagGroups,
		map[string]any{"name": "Catalogs & Metering", "tags": []string{"Capabilities", "InstanceTypes", "StorageClasses", "Usage"}},
		map[string]any{"name": "Operations & Proxy", "tags": []string{"Troubleshooting", "KubernetesProxy"}},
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
				queryParam("container", "container name"),
				queryParam("tailLines", "number of trailing lines"),
				boolQueryParam("follow", "stream live log output"),
				boolQueryParam("previous", "read previous terminated container logs"),
				queryParam("role", "worker role for multi-pod workloads"),
				queryParam("rank", "worker rank for multi-pod workloads"),
				queryParam("replica", "replica index"),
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
