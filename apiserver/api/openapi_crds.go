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
	"fmt"
	"slices"
	"strings"

	"github.com/scclabs/kubeport/contracts"
)

// crdFeatureBySubchart maps a subchart name to its /v1/capabilities feature flag.
var crdFeatureBySubchart = map[string]string{
	"datadock":      "datasets",
	"devbox":        "devboxes",
	"fileserver":    "fileSession",
	"imgbuild":      "imageBuilds",
	"infersvc":      "inferences",
	"metering":      "usage",
	"modelhub":      "models",
	"sshgw":         "sshRoutes",
	"trainjob":      "trainTasks",
	"voltrash":      "volumeTrash",
	"workspace":     "workspaces",
	"observability": "observability",
}

// tagGroupSpec defines one infrastructure domain category in x-tagGroups
// (shared by OpenAPI Explorer category pills and the Resource Browser dropdown).
type tagGroupSpec struct {
	name    string
	labelZh string
	shortEn string
	shortZh string
	tags    []string
}

var gatewayTagGroups = []tagGroupSpec{
	{
		name: "Platform & Auth", labelZh: "平台与鉴权", shortEn: "Platform", shortZh: "平台",
		tags: []string{"Overview", "Auth", "Capabilities", "System", "Workspace", "WorkspaceTemplate", "NamespaceAccess", "NamespaceQuota", "NamespaceQueue", "NamespaceStorage", "NamespaceObservability", "MetricsTenant", "MetricsView", "TenantAlertRule"},
	},
	{
		name: "Compute", labelZh: "计算", shortEn: "Compute", shortZh: "计算",
		tags: []string{"InstanceTypes", "ResourcePool", "DevBox", "DevBoxCommit", "DevBoxOperation", "DevBoxTemplate", "TrainTask", "TrainTaskGroup", "BenchmarkSuite", "InferenceService"},
	},
	{
		name: "Storage & Data", labelZh: "存储与数据", shortEn: "Storage", shortZh: "存储",
		tags: []string{"StorageClasses", "PersistentVolumeClaim", "TrashedVolume", "FileServer", "ClusterDataset", "ClusterDatasetPool", "Dataset"},
	},
	{
		name: "Artifacts & Models", labelZh: "镜像与模型", shortEn: "Models", shortZh: "模型",
		tags: []string{"Images", "ImageBuild", "ImagePrewarm", "NamespaceRegistry", "ClusterModelPool", "ClusterModel", "Model", "ModelSyncJob", "ModelWarmup", "LoRABinding"},
	},
	{
		name: "Networking", labelZh: "网络与路由", shortEn: "Network", shortZh: "网络",
		tags: []string{"NamespaceNetwork", "SSHGatewayClass", "SSHGateway", "SSHRoute", "SSHAccessPolicy", "SSHReferenceGrant", "ModelRoute", "RolloutChannel", "TokenRateLimitPolicy"},
	},
	{
		name: "Metering", labelZh: "计量", shortEn: "Metering", shortZh: "计量",
		tags: []string{"Usage", "ResourceMeter", "ResourceUsage", "ResourceUsageSummary"},
	},
	{
		name: "Operations", labelZh: "排障与透传", shortEn: "Ops", shortZh: "运维",
		tags: []string{"Troubleshooting", "KubernetesProxy"},
	},
}

// registerCRDOpenAPI loads every pinned CRD from contracts/crds/ (plus core
// PersistentVolumeClaim) and registers strongly-typed OpenAPI 3.1 schemas,
// concise zero-translation REST paths, and Inspector tag metadata.
//
// When installed is non-nil, only CRDs whose "group/plural" key is present in
// installed are included (core PersistentVolumeClaim is always included).
// When liveSchemas contains an entry for "<group>/<version>/<Kind>", it
// overrides the compile-time CRD snapshot so live cluster CRD upgrades appear
// immediately without rebuilding kp-apiserver.
func registerCRDOpenAPI(paths, schemas map[string]any, tags *[]map[string]any, installed map[string]bool, liveSchemas map[string]map[string]any) {
	registerSharedK8sSchemas(schemas)

	// Core PersistentVolumeClaim (always available in Kubernetes).
	registerPVCOpenAPI(paths, schemas, tags)

	crds, err := contracts.LoadCRDs()
	if err != nil {
		return
	}

	for i := range crds {
		crd := crds[i]
		if installed != nil && !installed[crd.Group+"/"+crd.Plural] {
			continue
		}
		if live := liveSchemas[crd.Group+"/"+crd.Version+"/"+crd.Kind]; live != nil {
			crd.Schema = live
			if desc, ok := live["description"].(string); ok && strings.TrimSpace(desc) != "" {
				crd.Description = strings.TrimSpace(desc)
			}
		}
		registerOneCRD(&crd, paths, schemas, tags)
	}
}

// buildTagGroups organizes all active OpenAPI tags into the 7 infrastructure
// domain groups (dropping empty groups under ?installed=true and placing any
// newly added CRDs into an "Other" fallback group).
func buildTagGroups(tags []map[string]any) []map[string]any {
	presentTags := make(map[string]bool, len(tags))
	orderedPresent := make([]string, 0, len(tags))
	for _, tg := range tags {
		if name, _ := tg["name"].(string); name != "" && !presentTags[name] {
			presentTags[name] = true
			orderedPresent = append(orderedPresent, name)
		}
	}

	placed := make(map[string]bool, len(tags))
	groups := make([]map[string]any, 0, len(gatewayTagGroups)+1)
	for _, spec := range gatewayTagGroups {
		var memberTags []string
		for _, t := range spec.tags {
			if presentTags[t] {
				memberTags = append(memberTags, t)
				placed[t] = true
			}
		}
		if len(memberTags) > 0 {
			groups = append(groups, map[string]any{
				"name":       spec.name,
				"x-label-zh": spec.labelZh,
				"x-short-en": spec.shortEn,
				"x-short-zh": spec.shortZh,
				"tags":       memberTags,
			})
		}
	}
	var extra []string
	for _, t := range orderedPresent {
		if !placed[t] {
			extra = append(extra, t)
		}
	}
	if len(extra) > 0 {
		groups = append(groups, map[string]any{
			"name":       "Other",
			"x-label-zh": "其他资源",
			"x-short-en": "Other",
			"x-short-zh": "其他",
			"tags":       extra,
		})
	}
	return groups
}

func registerOneCRD(crd *contracts.CRDContract, paths, schemas map[string]any, tags *[]map[string]any) {
	schemas[crd.Kind] = crd.Schema
	schemas[crd.ListKind] = k8sListSchema(crd.Kind, crd.ListKind)

	policy, hasPolicy := contracts.LookupResource(crd.Group, crd.Version, crd.Plural)
	readOnly := !hasPolicy || !policy.Writes
	adminWriteOnly := !crd.Namespaced || (hasPolicy && policy.AdminWriteOnly)
	example := contracts.ExampleObject(crd)
	patchEx := contracts.PatchExampleObject(crd)
	jsonPatchEx := contracts.JSONPatchExample(crd)
	gvrDesc := fmt.Sprintf("Native Kubernetes `%s/%s` `%s` resource (zero field translation).", crd.Group, crd.Version, crd.Kind)

	// InstanceTypes is special: GET returns the enriched InstanceTypeView
	// catalog with real-time GPU slot counts (registered in registerDomainOpenAPI),
	// while cluster-admin writes and /status forward directly to the native CRD.
	if crd.Plural == "instancetypes" {
		if item, ok := paths["/v1/instancetypes"].(map[string]any); ok {
			item["post"] = crdCreateOp("InstanceTypes", crd.Kind, crd.Plural, false, true, gvrDesc, example)
		}
		if item, ok := paths["/v1/instancetypes/{name}"].(map[string]any); ok {
			item["put"] = crdReplaceOp("InstanceTypes", crd.Kind, crd.Plural, false, true, gvrDesc, example)
			item["patch"] = crdPatchOp("InstanceTypes", crd.Kind, crd.Plural, false, true, gvrDesc, patchEx, jsonPatchEx)
			item["delete"] = crdDeleteOp("InstanceTypes", crd.Kind, crd.Plural, false, true, gvrDesc)
		}
		if crd.HasStatus {
			paths["/v1/instancetypes/{name}/status"] = map[string]any{
				"get": crdStatusOp("InstanceTypes", crd.Kind, crd.Plural, false, gvrDesc),
			}
		}
		return
	}

	tag := crd.Kind
	var collectionPath string
	var actions []string

	if crd.Namespaced {
		collectionPath = "/v1/namespaces/{namespace}/" + crd.Plural
		colOps := map[string]any{
			"get": crdListOp(tag, crd.Kind, crd.ListKind, crd.Plural, true, gvrDesc),
		}
		if !readOnly {
			colOps["post"] = crdCreateOp(tag, crd.Kind, crd.Plural, true, adminWriteOnly, gvrDesc, example)
		}
		paths[collectionPath] = colOps

		itemPath := collectionPath + "/{name}"
		itemOps := map[string]any{
			"get": crdGetOp(tag, crd.Kind, crd.Plural, true, gvrDesc),
		}
		if !readOnly {
			itemOps["put"] = crdReplaceOp(tag, crd.Kind, crd.Plural, true, adminWriteOnly, gvrDesc, example)
			itemOps["patch"] = crdPatchOp(tag, crd.Kind, crd.Plural, true, adminWriteOnly, gvrDesc, patchEx, jsonPatchEx)
			itemOps["delete"] = crdDeleteOp(tag, crd.Kind, crd.Plural, true, adminWriteOnly, gvrDesc)
		}
		paths[itemPath] = itemOps

		if crd.HasStatus {
			paths[itemPath+"/status"] = map[string]any{
				"get": crdStatusOp(tag, crd.Kind, crd.Plural, true, gvrDesc),
			}
		}

		// Cluster-admin cross-namespace list & watch endpoint.
		paths["/v1/"+crd.Plural] = map[string]any{
			"get": crdAllNamespacesListOp(tag, crd.Kind, crd.ListKind, crd.Plural, gvrDesc),
		}

		if slices.Contains(policy.Actions, "logs") {
			addWorkloadActionPaths(paths, collectionPath, tag, crd.Kind)
			actions = policy.Actions
		}
	} else {
		collectionPath = "/v1/" + crd.Plural
		colOps := map[string]any{
			"get": crdListOp(tag, crd.Kind, crd.ListKind, crd.Plural, false, gvrDesc),
		}
		if !readOnly {
			colOps["post"] = crdCreateOp(tag, crd.Kind, crd.Plural, false, true, gvrDesc, example)
		}
		paths[collectionPath] = colOps

		itemPath := collectionPath + "/{name}"
		itemOps := map[string]any{
			"get": crdGetOp(tag, crd.Kind, crd.Plural, false, gvrDesc),
		}
		if !readOnly {
			itemOps["put"] = crdReplaceOp(tag, crd.Kind, crd.Plural, false, true, gvrDesc, example)
			itemOps["patch"] = crdPatchOp(tag, crd.Kind, crd.Plural, false, true, gvrDesc, patchEx, jsonPatchEx)
			itemOps["delete"] = crdDeleteOp(tag, crd.Kind, crd.Plural, false, true, gvrDesc)
		}
		paths[itemPath] = itemOps

		if crd.HasStatus {
			paths[itemPath+"/status"] = map[string]any{
				"get": crdStatusOp(tag, crd.Kind, crd.Plural, false, gvrDesc),
			}
		}
	}

	desc := crd.Description
	if desc == "" {
		desc = fmt.Sprintf("%s (%s/%s)", crd.Kind, crd.Group, crd.Version)
	}
	scopeLabel := "Namespaced"
	if !crd.Namespaced {
		scopeLabel = "Cluster-scoped"
	}
	tagEntry := map[string]any{
		"name":             tag,
		"description":      desc,
		"x-kind":           crd.Kind,
		"x-plural":         crd.Plural,
		"x-group":          crd.Group,
		"x-version":        crd.Version,
		"x-subchart":       crd.Subchart,
		"x-scope":          scopeLabel,
		"x-collectionPath": collectionPath,
		"x-viewSchema":     crd.Kind,
	}
	if !readOnly {
		tagEntry["x-createSchema"] = crd.Kind
	}
	if feat := crdFeatureBySubchart[crd.Subchart]; feat != "" {
		tagEntry["x-feature"] = feat
	}
	if len(actions) > 0 {
		tagEntry["x-actions"] = actions
	}
	*tags = append(*tags, tagEntry)
}

func registerPVCOpenAPI(paths, schemas map[string]any, tags *[]map[string]any) {
	const (
		kind     = "PersistentVolumeClaim"
		listKind = "PersistentVolumeClaimList"
		plural   = "persistentvolumeclaims"
	)
	gvrDesc := "Native Kubernetes core `v1` `PersistentVolumeClaim` resource (zero field translation)."
	example := map[string]any{
		"apiVersion": "v1",
		"kind":       kind,
		"metadata":   map[string]any{"name": "workspace-data"},
		"spec": map[string]any{
			"accessModes": []string{"ReadWriteOnce"},
			"resources": map[string]any{
				"requests": map[string]any{"storage": "50Gi"},
			},
		},
	}

	schemas[kind] = pvcSchema()
	schemas[listKind] = k8sListSchema(kind, listKind)

	collectionPath := "/v1/namespaces/{namespace}/" + plural
	paths[collectionPath] = map[string]any{
		"get":  crdListOp(kind, kind, listKind, plural, true, gvrDesc),
		"post": crdCreateOp(kind, kind, plural, true, false, gvrDesc, example),
	}
	pvcPatchEx := map[string]any{
		"spec": map[string]any{
			"resources": map[string]any{"requests": map[string]any{"storage": "100Gi"}},
		},
	}
	pvcJSONPatchEx := []map[string]any{
		{"op": "replace", "path": "/spec/resources/requests/storage", "value": "100Gi"},
	}
	itemPath := collectionPath + "/{name}"
	paths[itemPath] = map[string]any{
		"get":    crdGetOp(kind, kind, plural, true, gvrDesc),
		"put":    crdReplaceOp(kind, kind, plural, true, false, gvrDesc, example),
		"patch":  crdPatchOp(kind, kind, plural, true, false, gvrDesc, pvcPatchEx, pvcJSONPatchEx),
		"delete": crdDeleteOp(kind, kind, plural, true, false, gvrDesc),
	}
	paths[itemPath+"/status"] = map[string]any{
		"get": crdStatusOp(kind, kind, plural, true, gvrDesc),
	}
	paths[itemPath+":diagnose"] = map[string]any{
		"get": operationWithDesc(kind, "diagnosePersistentVolumeClaim", "Diagnose PersistentVolumeClaim provisioning and resizing",
			"Inspects PVC phase, StorageClass binding mode, resize conditions, active workload consumers, and warning events.",
			[]any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("Volume diagnosis.", schemaRef("DiagnoseResponse"))}),
	}
	paths["/v1/"+plural] = map[string]any{
		"get": crdAllNamespacesListOp(kind, kind, listKind, plural, gvrDesc),
	}

	*tags = append(*tags, map[string]any{
		"name":             kind,
		"description":      "Core Kubernetes PersistentVolumeClaims for workspace & workload storage",
		"x-kind":           kind,
		"x-plural":         plural,
		"x-group":          "",
		"x-version":        "v1",
		"x-scope":          "Namespaced",
		"x-collectionPath": collectionPath,
		"x-viewSchema":     kind,
		"x-createSchema":   kind,
		"x-actions":        []string{"diagnose"},
	})
}

func addWorkloadActionPaths(paths map[string]any, basePath, tag, kind string) {
	paths[basePath+"/{name}:diagnose"] = map[string]any{
		"get": operationWithDesc(tag, "diagnose"+kind, "Diagnose "+kind+" (Conditions + Kueue + Pods/CrashLog + Events)",
			"Walks up to 8 hops of ownerReferences to correlate workload conditions, Kueue admission, Pod crashes, and warning events.",
			[]any{namespacePathParam(), nameParam()},
			map[string]any{"200": jsonResponse("4-dimensional diagnosis.", schemaRef("DiagnoseResponse"))}),
	}
	paths[basePath+"/{name}:logs"] = map[string]any{
		"get": operationWithDesc(tag, "logs"+kind, "Stream or fetch "+kind+" container logs",
			"Resolves owned Pods via the 8-hop ownerReferences graph and streams logs from the selected container.",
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
		"post": operationWithDescAndExample(tag, "exec"+kind, "Execute command in "+kind+" pod",
			"Runs a non-interactive command inside a Pod owned by this "+kind+".",
			[]any{namespacePathParam(), nameParam()},
			jsonRequestBody("#/components/schemas/ExecRequest", map[string]any{"command": []string{"nvidia-smi"}}),
			map[string]any{"200": jsonResponse("Command stdout, stderr, and exit code.", schemaRef("ExecResponse"))}),
	}
}

func crdListOp(tag, kind, listKind, plural string, namespaced bool, desc string) map[string]any {
	params := []any{}
	opID := "list" + capitalizeWord(plural)
	summary := "List or watch " + kind + " resources"
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "listNamespaced" + capitalizeWord(plural)
		summary = "List or watch " + kind + " resources in a namespace"
	}
	params = append(params, k8sListQueryParams()...)
	return operationWithDesc(tag, opID, summary, desc, params,
		map[string]any{"200": jsonResponse(listKind+".", schemaRef(listKind))})
}

func crdAllNamespacesListOp(tag, kind, listKind, plural, desc string) map[string]any {
	return operationWithDesc(
		tag,
		"listAll"+capitalizeWord(plural),
		"List or watch "+kind+" across all namespaces (cluster-admin)",
		desc+" Requires cluster-admin scope.",
		k8sListQueryParams(),
		map[string]any{"200": jsonResponse(listKind+".", schemaRef(listKind))},
	)
}

func crdCreateOp(tag, kind, _ string, namespaced, adminOnly bool, desc string, example any) map[string]any {
	params := []any{}
	opID := "create" + kind
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "createNamespaced" + kind
	}
	params = append(params,
		queryParamEx("fieldManager", "field manager identifier for server-side field ownership", "kubeport-ui"),
		queryParamEx("dryRun", "set to All to validate without persisting", "All"),
	)
	fullDesc := desc + " Stamps `kubeport.scclabs.dev/created-by` with the authenticated principal."
	if adminOnly {
		fullDesc += " Requires cluster-admin scope."
	}
	return operationWithDescAndExample(tag, opID, "Create "+kind, fullDesc, params,
		k8sWriteRequestBody(kind, example),
		map[string]any{
			"201": jsonResponse("Created "+kind+".", schemaRef(kind)),
			"200": jsonResponse("Existing "+kind+" (idempotent create).", schemaRef(kind)),
		})
}

func crdGetOp(tag, kind, _ string, namespaced bool, desc string) map[string]any {
	params := []any{}
	opID := "get" + kind
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "getNamespaced" + kind
	}
	params = append(params, nameParam(),
		boolQueryParam("includeManagedFields", "when true, retain Kubernetes machinery metadata (managedFields, finalizers, ownerReferences, last-applied-configuration)"),
	)
	return operationWithDesc(tag, opID, "Get "+kind, desc, params,
		map[string]any{
			"200": jsonResponse(kind+".", schemaRef(kind)),
			"404": errorResponse(kind + " not found."),
		})
}

func crdStatusOp(tag, kind, _ string, namespaced bool, desc string) map[string]any {
	params := []any{}
	opID := "get" + kind + "Status"
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "getNamespaced" + kind + "Status"
	}
	params = append(params, nameParam())
	return operationWithDesc(tag, opID, "Read "+kind+" status subresource", desc+" Status is strictly read-only.", params,
		map[string]any{
			"200": jsonResponse(kind+" status.", schemaRef(kind)),
			"404": errorResponse(kind + " not found."),
		})
}

func crdReplaceOp(tag, kind, _ string, namespaced, adminOnly bool, desc string, example any) map[string]any {
	params := []any{}
	opID := "replace" + kind
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "replaceNamespaced" + kind
	}
	params = append(params, nameParam(),
		queryParamEx("fieldManager", "field manager identifier", "kubeport-ui"),
		queryParamEx("dryRun", "set to All to validate without persisting", "All"),
	)
	fullDesc := desc
	if adminOnly {
		fullDesc += " Requires cluster-admin scope."
	}
	return operationWithDescAndExample(tag, opID, "Replace "+kind, fullDesc, params,
		k8sWriteRequestBody(kind, example),
		map[string]any{"200": jsonResponse("Replaced "+kind+".", schemaRef(kind))})
}

func crdPatchOp(tag, kind, _ string, namespaced, adminOnly bool, desc string, patchEx any, jsonPatchEx []map[string]any) map[string]any {
	params := []any{}
	opID := "patch" + kind
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "patchNamespaced" + kind
	}
	params = append(params, nameParam(),
		queryParamEx("fieldManager", "field manager identifier (required for Server-Side Apply)", "kubeport-ui"),
		boolQueryParam("force", "force conflict resolution during Server-Side Apply"),
		queryParamEx("dryRun", "set to All to validate without persisting", "All"),
	)
	fullDesc := desc + " Supports merge-patch, Server-Side Apply (`application/apply-patch+yaml`), JSON Patch (`application/json-patch+json`), and strategic-merge-patch."
	if adminOnly {
		fullDesc += " Requires cluster-admin scope."
	}
	return operationWithDescAndExample(tag, opID, "Patch or Server-Side Apply "+kind, fullDesc, params,
		k8sPatchRequestBody(kind, patchEx, jsonPatchEx),
		map[string]any{"200": jsonResponse("Patched "+kind+".", schemaRef(kind))})
}

func crdDeleteOp(tag, kind, _ string, namespaced, adminOnly bool, desc string) map[string]any {
	params := []any{}
	opID := "delete" + kind
	if namespaced {
		params = append(params, namespacePathParam())
		opID = "deleteNamespaced" + kind
	}
	params = append(params, nameParam(),
		queryParamEx("propagationPolicy", "Foreground | Background | Orphan", "Background"),
		queryParamEx("dryRun", "set to All to validate without persisting", "All"),
	)
	fullDesc := desc
	if adminOnly {
		fullDesc += " Requires cluster-admin scope."
	}
	return operationWithDesc(tag, opID, "Delete "+kind, fullDesc, params,
		map[string]any{"200": jsonResponse("Deleted resource or Kubernetes Status.", schemaRef("StatusResponse"))})
}

func k8sListQueryParams() []any {
	return []any{
		queryParamEx("labelSelector", "Kubernetes label selector expression, e.g. app=demo", "app=demo"),
		queryParamEx("fieldSelector", "Kubernetes field selector expression, e.g. metadata.name=pytorch-dev", "metadata.name=pytorch-dev"),
		intQueryParamEx("limit", "maximum number of items returned in one page", 20),
		queryParam("continue", "pagination token from previous metadata.continue"),
		queryParam("resourceVersion", "resourceVersion for list consistency or watch bookmarking"),
		boolQueryParam("watch", "stream Kubernetes watch events as NDJSON"),
		boolQueryParam("includeManagedFields", "when true, retain Kubernetes machinery metadata (managedFields, finalizers, ownerReferences, last-applied-configuration)"),
	}
}

func intQueryParamEx(name, description string, example int) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "query",
		"required":    false,
		"description": description,
		"example":     example,
		"schema":      map[string]any{"type": "integer"},
	}
}

func k8sWriteRequestBody(kind string, example any) map[string]any {
	jsonMedia := map[string]any{"schema": schemaRef(kind)}
	if example != nil {
		jsonMedia["example"] = example
	}
	return map[string]any{
		"required": true,
		"content": map[string]any{
			"application/json":             jsonMedia,
			"application/apply-patch+yaml": map[string]any{"schema": schemaRef(kind)},
		},
	}
}

func k8sPatchRequestBody(kind string, patchEx any, jsonPatchEx []map[string]any) map[string]any {
	mergeMedia := map[string]any{"schema": schemaRef(kind)}
	if patchEx != nil {
		mergeMedia["example"] = patchEx
	}
	jsonPatchMedia := map[string]any{
		"schema": map[string]any{
			"type":  "array",
			"items": schemaRef("JSONPatchOp"),
		},
	}
	if len(jsonPatchEx) > 0 {
		jsonPatchMedia["example"] = jsonPatchEx
	}
	return map[string]any{
		"required": true,
		"content": map[string]any{
			"application/merge-patch+json":           mergeMedia,
			"application/apply-patch+yaml":           map[string]any{"schema": schemaRef(kind)},
			"application/strategic-merge-patch+json": mergeMedia,
			"application/json-patch+json":            jsonPatchMedia,
		},
	}
}

func k8sListSchema(itemKind, listKind string) map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Kubernetes " + listKind + " envelope.",
		"properties": map[string]any{
			"apiVersion": map[string]any{"type": "string"},
			"kind":       map[string]any{"type": "string", "example": listKind},
			"metadata":   schemaRef("ListMeta"),
			"items": map[string]any{
				"type":  "array",
				"items": schemaRef(itemKind),
			},
		},
		"required": []string{"items"},
	}
}

func registerSharedK8sSchemas(schemas map[string]any) {
	schemas["ObjectMeta"] = map[string]any{
		"type":        "object",
		"description": "Standard Kubernetes ObjectMeta.",
		"properties": map[string]any{
			"name":              map[string]any{"type": "string", "description": "DNS-1123 object name unique within its namespace (or cluster)."},
			"generateName":      map[string]any{"type": "string", "description": "Optional prefix used by the server to generate a unique name."},
			"namespace":         map[string]any{"type": "string", "description": "Namespace for namespaced resources; must match path namespace when set."},
			"uid":               map[string]any{"type": "string", "readOnly": true},
			"resourceVersion":   map[string]any{"type": "string", "description": "Opaque optimistic-concurrency version token."},
			"generation":        map[string]any{"type": "integer", "readOnly": true},
			"creationTimestamp": map[string]any{"type": "string", "format": "date-time", "readOnly": true},
			"deletionTimestamp": map[string]any{"type": "string", "format": "date-time", "readOnly": true},
			"labels":            map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			"annotations":       map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		},
	}
	schemas["ListMeta"] = map[string]any{
		"type":        "object",
		"description": "Standard Kubernetes ListMeta.",
		"properties": map[string]any{
			"resourceVersion":    map[string]any{"type": "string"},
			"continue":           map[string]any{"type": "string"},
			"remainingItemCount": map[string]any{"type": "integer"},
		},
	}
	schemas["StatusResponse"] = map[string]any{
		"type":        "object",
		"description": "Kubernetes Status object returned by delete or status operations.",
		"properties": map[string]any{
			"apiVersion": map[string]any{"type": "string"},
			"kind":       map[string]any{"type": "string"},
			"status":     map[string]any{"type": "string", "description": "Success or Failure."},
			"message":    map[string]any{"type": "string"},
			"reason":     map[string]any{"type": "string"},
			"code":       map[string]any{"type": "integer"},
		},
	}
	schemas["JSONPatchOp"] = map[string]any{
		"type":        "object",
		"description": "RFC 6902 JSON Patch operation.",
		"properties": map[string]any{
			"op":    map[string]any{"type": "string", "enum": []string{"add", "remove", "replace", "move", "copy", "test"}},
			"path":  map[string]any{"type": "string", "description": "JSON Pointer target path, e.g. /spec/desiredState."},
			"from":  map[string]any{"type": "string", "description": "Source JSON Pointer for move/copy."},
			"value": map[string]any{"description": "Value to add, replace, or test."},
		},
		"required": []string{"op", "path"},
	}
}

func pvcSchema() map[string]any {
	return map[string]any{
		"type":        "object",
		"description": "Core Kubernetes PersistentVolumeClaim.",
		"properties": map[string]any{
			"apiVersion": map[string]any{"type": "string", "example": "v1"},
			"kind":       map[string]any{"type": "string", "example": "PersistentVolumeClaim"},
			"metadata":   schemaRef("ObjectMeta"),
			"spec": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"accessModes":      map[string]any{"type": "array", "items": map[string]any{"type": "string", "enum": []string{"ReadWriteOnce", "ReadOnlyMany", "ReadWriteMany", "ReadWriteOncePod"}}},
					"storageClassName": map[string]any{"type": "string"},
					"volumeMode":       map[string]any{"type": "string", "enum": []string{"Filesystem", "Block"}},
					"volumeName":       map[string]any{"type": "string"},
					"resources": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"requests": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
							"limits":   map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
						},
					},
				},
			},
			"status": map[string]any{
				"type":     "object",
				"readOnly": true,
				"properties": map[string]any{
					"phase":       map[string]any{"type": "string", "description": "Pending | Bound | Lost"},
					"accessModes": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
					"capacity":    map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				},
			},
		},
		"required": []string{"metadata", "spec"},
	}
}

func capitalizeWord(s string) string {
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + s[1:]
}
