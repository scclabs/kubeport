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
	"net/http"
	"sort"
	"strings"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
)

const apiDocVersion = "v1"

// Handler serves the OpenAPI 3.1 document from the default core catalogs.
func Handler() http.HandlerFunc {
	return HandlerFrom(kinds.DefaultCoreCatalog, schema.DefaultCoreCatalog)
}

// HandlerFrom serves a dynamically populated OpenAPI 3.1 document reading live
// discovered resources from kc and schemas from sc.
func HandlerFrom(kc *kinds.Catalog, sc *schema.Catalog) http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, BuildFrom(kc, sc))
	}
}

// Build returns the OpenAPI 3.1 document using core built-in catalogs.
func Build() map[string]any {
	return BuildFrom(kinds.DefaultCoreCatalog, schema.DefaultCoreCatalog)
}

// BuildFrom dynamically builds the OpenAPI 3.1 document from the supplied
// kind and schema catalogs.
func BuildFrom(kc *kinds.Catalog, sc *schema.Catalog) map[string]any {
	if kc == nil {
		kc = kinds.DefaultCoreCatalog
	}
	if sc == nil {
		sc = schema.DefaultCoreCatalog
	}

	allKinds := kc.All()
	paths := map[string]any{}
	tagGroups := map[string][]string{}
	tags := make([]map[string]any, 0, len(allKinds)+6)

	for i := range allKinds {
		k := &allKinds[i]
		v1Base := "/v1/" + k.Plural
		scopeLabel := "Cluster-scoped"
		if k.Namespaced {
			v1Base = "/v1/namespaces/{namespace}/" + k.Plural
			scopeLabel = "Namespaced"
		}
		ref := "#/components/schemas/" + k.Kind
		listSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kind":  map[string]any{"type": "string"},
				"items": map[string]any{"type": "array", "items": map[string]any{"$ref": ref}},
				"total": map[string]any{"type": "integer"},
			},
		}

		v1ListParams := make([]any, 0, 4)
		v1ItemParams := make([]any, 0, 3)
		v1PostParams := make([]any, 0, 2)
		if k.Namespaced {
			v1ListParams = append(v1ListParams, namespacePathParam())
			v1ItemParams = append(v1ItemParams, namespacePathParam())
			v1PostParams = append(v1PostParams, namespacePathParam())
		}
		v1ListParams = append(v1ListParams,
			queryParam("labelSelector", "label selector, as in kubectl"),
			queryParam("view", `response view: "summary" (default) or "full"`),
		)
		if !k.Namespaced && k.Group == "" && k.Kind == "Namespace" {
			v1ListParams = append(v1ListParams, queryParam("scope", `namespace filter: "all" (default) or "kubeport" (only KubePort/scclabs.dev namespaces)`))
		}
		v1ItemParams = append(v1ItemParams, nameParam())
		v1PostParams = append(v1PostParams, idempotencyKeyParam())

		colOps := map[string]any{
			"get": operationWithDesc(k.Kind, "List "+k.Plural, "List "+k.Plural+" via /v1 REST API.",
				"Canonical list endpoint for "+k.Kind+" ("+scopeLabel+", "+k.APIVersion()+").",
				v1ListParams, map[string]any{"200": jsonResponse("A page of objects.", listSchema)}),
		}
		itemOps := map[string]any{
			"get": operationWithDesc(k.Kind, "Get "+k.Kind, "Get one "+k.Kind+".",
				"Fetch one "+k.Kind+" object directly from Kubernetes.",
				v1ItemParams, map[string]any{
					"200": jsonResponse("Full object.", map[string]any{"$ref": ref}),
					"404": errorResponse("Not found."),
				}),
		}

		if !k.ReadOnly {
			entry, _ := sc.Lookup(k.Kind, kc)
			createEx := buildCreateExample(k, &entry)
			patchEx := buildPatchExample(k, &entry)

			colOps["post"] = operationWithDescAndExample(k.Kind, "Create "+k.Kind, "Create one "+k.Kind+".",
				"Creates one "+k.Kind+" in Kubernetes (honors 24h Idempotency-Key).",
				v1PostParams, jsonRequestBody(ref, createEx), map[string]any{
					"201": jsonResponse("Created object.", map[string]any{"$ref": ref}),
					"409": errorResponse("Already exists or idempotency conflict."),
				})
			itemOps["patch"] = operationWithDescAndExample(k.Kind, "Patch "+k.Kind, "Merge-patch one "+k.Kind+".",
				"Applies JSON Merge Patch (application/merge-patch+json) to spec/metadata.",
				v1ItemParams, jsonRequestBody(ref, patchEx), map[string]any{
					"200": jsonResponse("Patched object.", map[string]any{"$ref": ref}),
				})
			itemOps["delete"] = operationWithDesc(k.Kind, "Delete "+k.Kind, "Delete one "+k.Kind+".",
				"Deletes one "+k.Kind+" idempotently.",
				v1ItemParams, map[string]any{
					"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
				})
		}
		paths[v1Base] = colOps
		paths[v1Base+"/{name}"] = itemOps

		if k.Namespaced {
			paths[v1Base+"/{name}:logs"] = map[string]any{
				"get": operationWithDesc(k.Kind, "Stream logs", "Stream pod logs for "+k.Kind+".",
					"Resolves owning/matching pod logs cleanly within the target namespace.",
					append(slicesClone(v1ItemParams),
						queryParam("pod", "target pod name override"),
						queryParam("container", "container name"),
						queryParam("tailLines", "trailing lines (default 200)"),
						queryParam("follow", "stream live logs when true"),
					),
					map[string]any{"200": map[string]any{"description": "Plain-text log stream"}}),
			}
			paths[v1Base+"/{name}:exec"] = map[string]any{
				"post": operationWithDescAndExample(k.Kind, "Exec command", "Run one non-interactive command in a pod for "+k.Kind+".",
					"Executes command inside the pod associated with "+k.Kind+" in the namespace.",
					v1ItemParams,
					jsonRequestBody("#/components/schemas/ExecRequest", map[string]any{"command": []string{"uname", "-a"}}),
					map[string]any{"200": jsonResponse("Stdout, stderr, exitCode.", map[string]any{"type": "object"})}),
			}
		}

		if !k.ReadOnly && k.Group != "" {
			for _, act := range []struct {
				verb, summary string
				example       any
			}{
				{"suspend", "Set spec.suspend=true on " + k.Kind, map[string]any{"reason": "maintenance"}},
				{"unsuspend", "Set spec.suspend=false on " + k.Kind, map[string]any{}},
				{"scale", "Patch spec.replicas on " + k.Kind, map[string]any{"replicas": 1}},
			} {
				paths[v1Base+"/{name}:"+act.verb] = map[string]any{
					"post": operationWithDescAndExample(k.Kind, k.Kind+" :"+act.verb, act.summary,
						"Generic merge-patch action targeting "+k.Kind+".",
						v1ItemParams, jsonRequestBody("#/components/schemas/ActionRequest", act.example),
						map[string]any{"200": jsonResponse("Updated object.", map[string]any{"$ref": ref})}),
				}
			}
		}

		groupTag := k.Group
		if groupTag == "" {
			groupTag = "core/v1"
		}
		tagGroups[groupTag] = append(tagGroups[groupTag], k.Kind)
		tagObj := map[string]any{
			"name":        k.Kind,
			"description": scopeLabel + " resource (`" + k.APIVersion() + "`, plural `" + k.Plural + "`).",
			"x-scope":     scopeLabel,
			"x-group":     k.APIVersion(),
			"x-plural":    k.Plural,
		}
		if len(k.Aliases) > 0 {
			tagObj["x-aliases"] = k.Aliases
		}
		tags = append(tags, tagObj)
	}

	paths["/healthz"] = map[string]any{"get": operation("System", "Liveness probe", nil, map[string]any{"200": jsonResponse("ok", map[string]any{"type": "object"})})}
	paths["/readyz"] = map[string]any{"get": operation("System", "Readiness probe", nil, map[string]any{"200": jsonResponse("ready", map[string]any{"type": "object"})})}
	paths["/.well-known/jwks.json"] = map[string]any{"get": operation("Auth", "Public Ed25519 STS JWKS", nil, map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS", map[string]any{"type": "object"})})}
	paths["/v1/version"] = map[string]any{"get": operation("System", "Server version & brand", nil, map[string]any{"200": jsonResponse("version", map[string]any{"type": "object"})})}
	paths["/v1/whoami"] = map[string]any{"get": operation("Auth", "Authenticated principal & allowed namespaces", nil, map[string]any{"200": jsonResponse("principal", map[string]any{"type": "object"})})}
	paths["/v1/auth/verify"] = map[string]any{
		"get":  operation("Auth", "Edge forward-auth verification", []any{queryParam("namespace", "target namespace"), queryParam("workspace", "legacy alias for namespace")}, map[string]any{"200": jsonResponse("verified", map[string]any{"type": "object"})}),
		"post": operation("Auth", "Edge forward-auth verification", []any{queryParam("namespace", "target namespace"), queryParam("workspace", "legacy alias for namespace")}, map[string]any{"200": jsonResponse("verified", map[string]any{"type": "object"})}),
	}
	paths["/v1/sts/token"] = map[string]any{
		"post": operationWithDescAndExample("Auth", "Mint Ed25519 STS JWT", "Mint a short-lived Ed25519 STS token scoped to cluster + namespace.",
			"Accepts namespace (or legacy workspace), audience, scope, resource, ttl_seconds.",
			nil,
			jsonRequestBody("#/components/schemas/STSTokenRequest", map[string]any{"namespace": "default", "audience": "fileserver", "scope": "files:rw", "ttl_seconds": 900}),
			map[string]any{"200": jsonResponse("Signed EdDSA JWT", map[string]any{"type": "object"})}),
	}
	paths["/v1/kinds"] = map[string]any{"get": operation("System", "List discovered & built-in kinds", nil, map[string]any{"200": jsonResponse("kind list", map[string]any{"type": "object"})})}
	paths["/v1/openapi.json"] = map[string]any{"get": operation("System", "Dynamic OpenAPI 3.1 document", nil, map[string]any{"200": jsonResponse("OpenAPI 3.1 JSON", map[string]any{"type": "object"})})}
	paths["/v1/overview"] = map[string]any{"get": operation("Overview", "Cluster overview & discovered resource groups", []any{queryParam("namespace", "optional namespace filter")}, map[string]any{"200": jsonResponse("overview", map[string]any{"type": "object"})})}
	paths["/v1/namespaces/{namespace}/overview"] = map[string]any{"get": operation("Overview", "Namespace resource summary", []any{namespacePathParam()}, map[string]any{"200": jsonResponse("namespace overview", map[string]any{"type": "object"})})}
	paths["/v1/apply"] = map[string]any{
		"post": operationWithDescAndExample("Apply", "Server-Side Apply", "Declaratively apply single or multi-document YAML/JSON manifests.",
			"Resolves kinds dynamically against cluster discovery, strips status/managedFields, and checks namespace authorization.",
			[]any{queryParam("dryRun", "validate without persisting when true"), namespaceHeaderParam(false), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/ApplyRequest", map[string]any{"manifest": "apiVersion: v1\nkind: Namespace\nmetadata:\n  name: demo\n"}),
			map[string]any{"200": jsonResponse("apply result", map[string]any{"type": "object"})}),
	}
	paths["/v1/namespaces/{namespace}/apply"] = map[string]any{
		"post": operationWithDescAndExample("Apply", "Namespaced Server-Side Apply", "Declaratively apply single or multi-document YAML/JSON manifests scoped to a target namespace.",
			"Defaults omitted metadata.namespace to {namespace}, rejects conflicting metadata.namespace, and enforces fail-closed namespace authorization.",
			[]any{namespacePathParam(), queryParam("dryRun", "validate without persisting when true"), idempotencyKeyParam()},
			jsonRequestBody("#/components/schemas/ApplyRequest", map[string]any{"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: box-1\nspec:\n  image: ubuntu:24.04\n"}),
			map[string]any{"200": jsonResponse("apply result", map[string]any{"type": "object"})}),
	}

	schemas := map[string]any{
		"Error": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code":      map[string]any{"type": "string"},
				"message":   map[string]any{"type": "string"},
				"hint":      map[string]any{"type": "string"},
				"retryable": map[string]any{"type": "boolean"},
			},
			"required": []string{"code", "message"},
		},
		"ApplyRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"manifest": map[string]any{"type": "string"},
				"cluster":  map[string]any{"type": "string"},
			},
			"required": []string{"manifest"},
		},
		"ExecRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"container": map[string]any{"type": "string"},
				"pod":       map[string]any{"type": "string"},
				"rank":      map[string]any{"type": "integer"},
			},
			"required": []string{"command"},
		},
		"ActionRequest": map[string]any{
			"type":                 "object",
			"additionalProperties": true,
		},
		"STSTokenRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"namespace":   map[string]any{"type": "string"},
				"workspace":   map[string]any{"type": "string"},
				"audience":    map[string]any{"type": "string"},
				"scope":       map[string]any{"type": "string"},
				"resource":    map[string]any{"type": "string"},
				"ttl_seconds": map[string]any{"type": "integer"},
			},
		},
	}

	for i := range allKinds {
		k := &allKinds[i]
		entry, _ := sc.Lookup(k.Kind, kc)
		schemas[k.Kind] = componentSchemaForKind(k, &entry)
	}
	maps.Copy(schemas, domainv1.DomainComponentSchemas())

	tags = append(tags,
		map[string]any{"name": "Overview", "description": "Single-cluster & namespace overview endpoints"},
		map[string]any{"name": "Auth", "description": "Identity, STS token minting, JWKS, and edge auth verification"},
		map[string]any{"name": "Apply", "description": "Multi-document YAML/JSON Server-Side Apply"},
		map[string]any{"name": "System", "description": "Discovery, OpenAPI, version, and health endpoints"},
	)

	groupNames := make([]string, 0, len(tagGroups))
	for g := range tagGroups {
		groupNames = append(groupNames, g)
	}
	sort.Slice(groupNames, func(i, j int) bool {
		ti, tj := groupSortTier(groupNames[i]), groupSortTier(groupNames[j])
		if ti != tj {
			return ti < tj
		}
		return groupNames[i] < groupNames[j]
	})
	xTagGroups := make([]map[string]any, 0, len(groupNames)+1)
	xTagGroups = append(xTagGroups, map[string]any{"name": "Platform", "tags": []string{"Overview", "Auth", "Apply", "System"}})
	for _, g := range groupNames {
		tList := tagGroups[g]
		sort.Strings(tList)
		xTagGroups = append(xTagGroups, map[string]any{"name": g, "tags": tList})
	}
	registerDomainOpenAPI(paths, allKinds, &tags, &xTagGroups)

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "kubeport REST API (kp-apiserver)",
			"version": apiDocVersion,
			"description": "Stateless single-cluster Kubernetes API gateway & dynamic CRD explorer. " +
				"Discovers installed CustomResourceDefinitions live at runtime and serves namespace-scoped CRUD under /v1/namespaces/{namespace}/{plural} " +
				"(with compatible /v1/workspaces/{namespace}/{plural} aliases).",
		},
		"servers": []map[string]any{{"url": "/"}},
		"security": []map[string]any{
			{"bearerAuth": []string{}},
		},
		"tags":        tags,
		"x-tagGroups": xTagGroups,
		"paths":       paths,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearerAuth": map[string]any{
					"type":         "http",
					"scheme":       "bearer",
					"bearerFormat": "API Key or JWT",
				},
			},
			"schemas": schemas,
		},
	}
}

func groupSortTier(group string) int {
	switch {
	case group == "core/v1":
		return 0
	case strings.HasSuffix(group, ".scclabs.dev"):
		return 1
	default:
		return 2
	}
}

func componentSchemaForKind(k *kinds.Kind, entry *schema.SchemaEntry) map[string]any {
	metadataSchema := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"name":        map[string]any{"type": "string"},
			"namespace":   map[string]any{"type": "string"},
			"labels":      map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			"annotations": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
		},
		"required": []string{"name"},
	}

	if entry != nil && entry.RawSchema != nil {
		if props, ok := entry.RawSchema["properties"].(map[string]any); ok {
			cloned := maps.Clone(props)
			if _, hasMeta := cloned["metadata"]; !hasMeta {
				cloned["metadata"] = metadataSchema
			}
			out := map[string]any{
				"type":       "object",
				"properties": cloned,
			}
			if entry.Example != nil {
				out["example"] = entry.Example
			}
			return out
		}
	}

	specProps := map[string]any{}
	var requiredSpec []string
	for field, doc := range entry.Spec {
		specProps[field] = schema.OpenAPIProperty(doc)
		if doc.Required {
			requiredSpec = append(requiredSpec, field)
		}
	}
	sort.Strings(requiredSpec)
	specSchema := map[string]any{
		"type":       "object",
		"properties": specProps,
	}
	if len(requiredSpec) > 0 {
		specSchema["required"] = requiredSpec
	}

	out := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"apiVersion": map[string]any{"type": "string", "example": k.APIVersion()},
			"kind":       map[string]any{"type": "string", "example": k.Kind},
			"metadata":   metadataSchema,
			"spec":       specSchema,
			"status":     map[string]any{"type": "object", "additionalProperties": true},
		},
	}
	if entry != nil && entry.Example != nil {
		out["example"] = entry.Example
	}
	return out
}

func operation(tag, summary string, params []any, responses map[string]any) map[string]any {
	return operationWithDesc(tag, summary, summary, "", params, responses)
}

func operationWithDesc(tag, operationID, summary, desc string, params []any, responses map[string]any) map[string]any {
	op := map[string]any{
		"tags":        []string{tag},
		"operationId": strings.ReplaceAll(strings.ToLower(operationID), " ", "_"),
		"summary":     summary,
		"responses":   responses,
	}
	if desc != "" {
		op["description"] = desc
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	return op
}

func operationWithDescAndExample(tag, operationID, summary, desc string, params []any, reqBody, responses map[string]any) map[string]any {
	op := operationWithDesc(tag, operationID, summary, desc, params, responses)
	if reqBody != nil {
		op["requestBody"] = reqBody
	}
	return op
}

func jsonRequestBody(schemaRef string, example any) map[string]any {
	media := map[string]any{"schema": map[string]any{"$ref": schemaRef}}
	if example != nil {
		media["example"] = example
	}
	return map[string]any{
		"required": true,
		"content":  map[string]any{"application/json": media},
	}
}

func buildCreateExample(k *kinds.Kind, entry *schema.SchemaEntry) map[string]any {
	ex := map[string]any{"name": "example-" + strings.ToLower(k.Kind)}
	if entry == nil {
		return ex
	}
	exMap, ok := entry.Example.(map[string]any)
	if !ok {
		return ex
	}
	if meta, _ := exMap["metadata"].(map[string]any); meta != nil {
		if n, _ := meta["name"].(string); n != "" {
			ex["name"] = n
		}
	}
	if spec, _ := exMap["spec"].(map[string]any); spec != nil {
		ex["spec"] = spec
	}
	return ex
}

func buildPatchExample(k *kinds.Kind, entry *schema.SchemaEntry) map[string]any {
	patchSpec := map[string]any{}
	if entry != nil {
		if exMap, ok := entry.Example.(map[string]any); ok {
			if spec, _ := exMap["spec"].(map[string]any); spec != nil {
				maps.Copy(patchSpec, spec)
			}
		}
		if len(patchSpec) == 0 && len(entry.Spec) > 0 {
			for fk := range entry.Spec {
				patchSpec[fk] = "updated-" + fk
				break
			}
		}
	}
	_ = k
	return map[string]any{"spec": patchSpec}
}

func jsonResponse(description string, body map[string]any) map[string]any {
	return map[string]any{
		"description": description,
		"content":     map[string]any{"application/json": map[string]any{"schema": body}},
	}
}

func errorResponse(description string) map[string]any {
	return jsonResponse(description, map[string]any{"$ref": "#/components/schemas/Error"})
}

func queryParam(name, description string) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "query",
		"required":    false,
		"description": description,
		"schema":      map[string]any{"type": "string"},
	}
}

func namespaceHeaderParam(needed bool) map[string]any {
	return map[string]any{
		"name":        HeaderNamespace,
		"in":          "header",
		"required":    needed,
		"description": "target Kubernetes namespace (or fallback X-Kubeport-Workspace)",
		"schema":      map[string]any{"type": "string"},
	}
}

func nameParam() map[string]any {
	return map[string]any{
		"name":     "name",
		"in":       "path",
		"required": true,
		"schema":   map[string]any{"type": "string"},
	}
}

func namespacePathParam() map[string]any {
	return map[string]any{
		"name":        "namespace",
		"in":          "path",
		"required":    true,
		"description": "target Kubernetes namespace",
		"schema":      map[string]any{"type": "string"},
	}
}

func idempotencyKeyParam() map[string]any {
	return map[string]any{
		"name":        "Idempotency-Key",
		"in":          "header",
		"required":    false,
		"description": "client-generated idempotency token (24h replay/conflict window)",
		"schema":      map[string]any{"type": "string"},
	}
}

func slicesClone(in []any) []any {
	out := make([]any, len(in))
	copy(out, in)
	return out
}
