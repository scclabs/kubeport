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
	"strings"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

const apiDocVersion = "v1"

// Handler serves the static domain OpenAPI 3.1 document.
func Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, Build())
	}
}

// Build returns the gateway's static, strongly typed OpenAPI 3.1 document.
//
// The document is deterministic and derived only from pkg/domain/v1 DTOs: it
// never reflects live Kubernetes discovery, so a client can generate a typed
// SDK from it and rely on the same contract regardless of which operator
// subcharts happen to be installed.
func Build() map[string]any {
	paths := map[string]any{
		"/healthz": map[string]any{"get": operation("System", "Liveness probe", nil, map[string]any{"200": jsonResponse("ok", map[string]any{"type": "object"})})},
		"/readyz":  map[string]any{"get": operation("System", "Readiness probe", nil, map[string]any{"200": jsonResponse("ready", map[string]any{"type": "object"})})},
		"/.well-known/jwks.json": map[string]any{"get": operation("Auth", "Public Ed25519 STS JWKS", nil,
			map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS", map[string]any{"type": "object"})})},
		"/v1/version": map[string]any{"get": operation("System", "Server version & brand", nil,
			map[string]any{"200": jsonResponse("version", map[string]any{"type": "object"})})},
		"/v1/whoami": map[string]any{"get": operation("Auth", "Authenticated principal & allowed namespaces", nil,
			map[string]any{"200": jsonResponse("principal", map[string]any{"type": "object"})})},
		"/v1/auth/verify": map[string]any{
			"get":  operation("Auth", "Edge forward-auth verification", []any{queryParam("namespace", "target namespace"), queryParam("workspace", "legacy alias for namespace")}, map[string]any{"200": jsonResponse("verified", map[string]any{"type": "object"})}),
			"post": operation("Auth", "Edge forward-auth verification", []any{queryParam("namespace", "target namespace"), queryParam("workspace", "legacy alias for namespace")}, map[string]any{"200": jsonResponse("verified", map[string]any{"type": "object"})}),
		},
		"/v1/sts/token": map[string]any{
			"post": operationWithDescAndExample("Auth", "Mint Ed25519 STS JWT", "Mint a short-lived Ed25519 STS token scoped to cluster + namespace.",
				"Accepts namespace (or legacy workspace), audience, scope, resource, ttl_seconds.",
				nil,
				jsonRequestBody("#/components/schemas/STSTokenRequest", map[string]any{"namespace": "default", "audience": "fileserver", "scope": "files:rw", "ttl_seconds": 900}),
				map[string]any{"200": jsonResponse("Signed EdDSA JWT", map[string]any{"type": "object"})}),
		},
		"/v1/openapi.json": map[string]any{"get": operation("System", "Static domain OpenAPI 3.1 document", nil,
			map[string]any{"200": jsonResponse("OpenAPI 3.1 JSON", map[string]any{"type": "object"})})},
		"/v1/overview": map[string]any{"get": operation("Overview", "Cluster overview & domain resource counts",
			[]any{queryParam("namespace", "optional namespace filter")},
			map[string]any{"200": jsonResponse("overview", map[string]any{"type": "object"})})},
		"/v1/namespaces/{namespace}/overview": map[string]any{"get": operation("Overview", "Namespace domain resource summary",
			[]any{namespacePathParam()}, map[string]any{"200": jsonResponse("namespace overview", map[string]any{"type": "object"})})},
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
		"ExecRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"container": map[string]any{"type": "string"},
				"pod":       map[string]any{"type": "string"},
				"role":      map[string]any{"type": "string"},
				"rank":      map[string]any{"type": "integer"},
				"replica":   map[string]any{"type": "integer"},
			},
			"required": []string{"command"},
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
	maps.Copy(schemas, domainv1.DomainComponentSchemas())

	tags := []map[string]any{
		{"name": "Overview", "description": "Single-cluster & namespace domain summaries"},
		{"name": "Auth", "description": "Identity, STS token minting, JWKS, and edge auth verification"},
		{"name": "System", "description": "OpenAPI, version, and health endpoints"},
	}
	xTagGroups := []map[string]any{
		{"name": "Platform", "tags": []string{"Overview", "Auth", "System"}},
	}
	registerDomainOpenAPI(paths, &tags, &xTagGroups)

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "kubeport Domain API (kp-apiserver)",
			"version": apiDocVersion,
			"description": "Stateless single-cluster domain orchestration gateway. " +
				"Every path is a strongly typed product-domain endpoint under /v1/namespaces/{namespace}/... " +
				"(with compatible /v1/workspaces/{namespace}/... aliases). Dynamic CRD passthrough, " +
				"generic collection CRUD, and multi-document apply are intentionally not exposed.",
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

func ensurePathMap(paths map[string]any, p string) map[string]any {
	if cur, ok := paths[p].(map[string]any); ok {
		return cur
	}
	m := map[string]any{}
	paths[p] = m
	return m
}
