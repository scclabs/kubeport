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
		"/healthz": publicOperation(operation("System", "Liveness probe", nil,
			map[string]any{"200": jsonResponse("Process is alive.", schemaRef("HealthResponse"))})),
		"/readyz": publicOperation(operation("System", "Readiness probe", nil,
			map[string]any{"200": jsonResponse("Process is ready.", schemaRef("ReadyResponse"))})),
		"/.well-known/jwks.json": publicOperation(operation("Auth", "Public Ed25519 STS JWKS", nil,
			map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS.", schemaRef("JWKSResponse"))})),
		"/v1/version": publicOperation(operation("System", "Server version & cluster brand", nil,
			map[string]any{"200": jsonResponse("Version and cluster identity.", schemaRef("VersionResponse"))})),
		"/v1/whoami": operation("Auth", "Authenticated principal & allowed namespaces", nil,
			map[string]any{
				"200": jsonResponse("Caller identity.", schemaRef("WhoamiResponse")),
				"401": errorResponse("Missing or invalid Bearer credential (UNAUTHENTICATED)."),
			}),
		"/v1/auth/verify": map[string]any{
			"get": operation("Auth", "Edge forward-auth verification",
				[]any{queryParam("namespace", "target namespace"), queryParam("workspace", "legacy alias for namespace")},
				map[string]any{
					"200": jsonResponse("Verified request identity.", schemaRef("AuthVerifyResponse")),
					"401": errorResponse("Missing or invalid credential (UNAUTHENTICATED)."),
				}),
			"post": operation("Auth", "Edge forward-auth verification",
				[]any{queryParam("namespace", "target namespace"), queryParam("workspace", "legacy alias for namespace")},
				map[string]any{
					"200": jsonResponse("Verified request identity.", schemaRef("AuthVerifyResponse")),
					"401": errorResponse("Missing or invalid credential (UNAUTHENTICATED)."),
				}),
		},
		"/v1/sts/token": map[string]any{
			"post": operationWithDescAndExample("Auth", "Mint Ed25519 STS JWT", "Mint a short-lived Ed25519 STS token scoped to cluster + namespace.",
				"Accepts namespace (or legacy workspace), audience, scope, resource, ttl_seconds.",
				nil,
				jsonRequestBody("#/components/schemas/STSTokenRequest", map[string]any{"namespace": "default", "audience": "fileserver", "scope": "files:rw", "ttl_seconds": 900}),
				map[string]any{"200": jsonResponse("Signed EdDSA JWT.", schemaRef("STSTokenResponse"))}),
		},
		"/v1/openapi.json": publicOperation(operation("System", "Static domain OpenAPI 3.1 document", nil,
			map[string]any{"200": jsonResponse("OpenAPI 3.1 JSON document.", map[string]any{"type": "object"})})),
		"/v1/overview": operation("Overview", "Cluster overview & domain resource counts",
			[]any{queryParam("namespace", "optional namespace filter")},
			map[string]any{"200": jsonResponse("Cluster overview.", schemaRef("OverviewResponse"))}),
		"/v1/namespaces/{namespace}/overview": operation("Overview", "Namespace domain resource summary",
			[]any{namespacePathParam()},
			map[string]any{"200": jsonResponse("Namespace overview.", schemaRef("NamespaceOverviewResponse"))}),
	}

	schemas := map[string]any{
		"Error": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"code":      map[string]any{"type": "string", "description": "Stable machine-readable error code such as NOT_FOUND or CAPABILITY_DISABLED."},
				"message":   map[string]any{"type": "string", "description": "Human-readable failure description."},
				"hint":      map[string]any{"type": "string", "description": "Suggested remediation step."},
				"retryable": map[string]any{"type": "boolean", "description": "Whether retrying the same request may succeed."},
			},
			"required": []string{"code", "message"},
		},
		"HealthResponse": map[string]any{
			"type":       "object",
			"properties": map[string]any{"status": map[string]any{"type": "string", "description": "Always ok."}, "cluster": map[string]any{"type": "string", "description": "Cluster name served by this gateway."}},
			"required":   []string{"status"},
		},
		"ReadyResponse": map[string]any{
			"type":       "object",
			"properties": map[string]any{"status": map[string]any{"type": "string", "description": "Always ready."}},
			"required":   []string{"status"},
		},
		"VersionResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"version":   map[string]any{"type": "string", "description": "Gateway build version."},
				"commit":    map[string]any{"type": "string", "description": "Git commit injected at build time."},
				"buildDate": map[string]any{"type": "string", "description": "Build timestamp."},
				"brand":     map[string]any{"type": "string", "description": "Product brand name."},
				"cluster":   map[string]any{"type": "string", "description": "Cluster name served by this gateway."},
			},
			"required": []string{"version"},
		},
		"WhoamiResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"user":           map[string]any{"type": "string", "description": "Authenticated subject."},
				"keyID":          map[string]any{"type": "string", "description": "API key identifier when authenticated with a static key."},
				"principal":      map[string]any{"type": "string", "description": "Fully qualified principal used for Kubernetes impersonation."},
				"namespaces":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Namespaces this credential may target ([\"*\"] means cluster-wide)."},
				"isClusterAdmin": map[string]any{"type": "boolean", "description": "Whether the credential carries cluster-admin scope."},
			},
			"required": []string{"user", "principal"},
		},
		"AuthVerifyResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"authenticated": map[string]any{"type": "boolean", "description": "Always true on a 200 response."},
				"kind":          map[string]any{"type": "string", "description": "Credential kind: sts-jwt or credential."},
				"user":          map[string]any{"type": "string", "description": "Verified subject."},
				"namespace":     map[string]any{"type": "string", "description": "Authorized namespace, echoed to the edge gateway."},
				"workspace":     map[string]any{"type": "string", "description": "Legacy alias of namespace."},
				"scope":         map[string]any{"type": "string", "description": "STS token scope when kind is sts-jwt."},
			},
			"required": []string{"authenticated"},
		},
		"JWK": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"kty": map[string]any{"type": "string", "description": "Key type (OKP)."},
				"crv": map[string]any{"type": "string", "description": "Curve (Ed25519)."},
				"x":   map[string]any{"type": "string", "description": "Base64url public key."},
				"kid": map[string]any{"type": "string", "description": "Key identifier referenced by STS tokens."},
				"use": map[string]any{"type": "string", "description": "Public key use (sig)."},
				"alg": map[string]any{"type": "string", "description": "Signing algorithm (EdDSA)."},
			},
		},
		"JWKSResponse": map[string]any{
			"type":       "object",
			"properties": map[string]any{"keys": map[string]any{"type": "array", "items": schemaRef("JWK"), "description": "Ed25519 verification keys."}},
			"required":   []string{"keys"},
		},
		"STSTokenResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"access_token": map[string]any{"type": "string", "description": "Signed EdDSA JWT."},
				"token_type":   map[string]any{"type": "string", "description": "Always Bearer."},
				"expires_in":   map[string]any{"type": "integer", "description": "Token lifetime in seconds."},
				"expires_at":   map[string]any{"type": "string", "format": "date-time", "description": "Absolute expiry timestamp."},
				"kid":          map[string]any{"type": "string", "description": "Signing key identifier for JWKS lookup."},
			},
			"required": []string{"access_token", "token_type", "expires_in"},
		},
		"ClusterInfo": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"name":              map[string]any{"type": "string", "description": "Cluster name."},
				"displayName":       map[string]any{"type": "string", "description": "Human-friendly cluster name."},
				"region":            map[string]any{"type": "string", "description": "Region label."},
				"phase":             map[string]any{"type": "string", "description": "Observed cluster phase."},
				"kubernetesVersion": map[string]any{"type": "string", "description": "Kubernetes server version."},
				"ready":             map[string]any{"type": "boolean", "description": "Whether the cluster is reachable and ready."},
			},
		},
		"PodCounts": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"running": map[string]any{"type": "integer", "description": "Pods in Running phase."},
				"total":   map[string]any{"type": "integer", "description": "All visible pods."},
			},
		},
		"OverviewResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"cluster":    schemaRef("ClusterInfo"),
				"namespaces": map[string]any{"type": "integer", "description": "Number of namespaces visible to the caller."},
				"workloads":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}, "description": "Per-domain workload counts: devboxes, imagebuilds, models, traintasks, traintaskgroups, benchmarks, inferenceservices."},
				"volumes":    map[string]any{"type": "integer", "description": "Active (non-trashed, non-system) data volumes."},
				"pods":       schemaRef("PodCounts"),
			},
		},
		"NamespaceOverviewResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"namespace": map[string]any{"type": "string", "description": "Target namespace."},
				"workloads": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}, "description": "Per-domain workload counts in this namespace."},
				"volumes":   map[string]any{"type": "integer", "description": "Active data volumes in this namespace."},
				"pods":      schemaRef("PodCounts"),
			},
			"required": []string{"namespace"},
		},
		"ExecRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"command":   map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Command and arguments to run."},
				"container": map[string]any{"type": "string", "description": "Container override; defaults to the first container."},
				"pod":       map[string]any{"type": "string", "description": "Explicit pod override."},
				"role":      map[string]any{"type": "string", "description": "Worker role for multi-pod workloads."},
				"rank":      map[string]any{"type": "integer", "description": "Worker rank for multi-pod workloads."},
				"replica":   map[string]any{"type": "integer", "description": "Replica index."},
			},
			"required": []string{"command"},
		},
		"ExecResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"pod":       map[string]any{"type": "string", "description": "Pod that ran the command."},
				"stdout":    map[string]any{"type": "string", "description": "Captured standard output."},
				"stderr":    map[string]any{"type": "string", "description": "Captured standard error."},
				"exitCode":  map[string]any{"type": "integer", "description": "Process exit code."},
				"truncated": map[string]any{"type": "boolean", "description": "Whether output hit the 4 MiB capture limit."},
			},
			"required": []string{"stdout", "stderr", "exitCode"},
		},
		"DeletionResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"deleted": map[string]any{"type": "boolean", "description": "Whether an object was removed or trashed."},
				"kind":    map[string]any{"type": "string", "description": "Deleted resource kind."},
				"name":    map[string]any{"type": "string", "description": "Deleted resource name."},
			},
		},
		"STSTokenRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"namespace":   map[string]any{"type": "string", "description": "Target namespace scope."},
				"workspace":   map[string]any{"type": "string", "description": "Legacy alias for namespace."},
				"audience":    map[string]any{"type": "string", "description": "Intended data-plane audience, such as fileserver."},
				"scope":       map[string]any{"type": "string", "description": "Granted scope, such as files:rw."},
				"resource":    map[string]any{"type": "string", "description": "Optional resource path restriction."},
				"ttl_seconds": map[string]any{"type": "integer", "description": "Requested lifetime in seconds."},
			},
		},
	}
	maps.Copy(schemas, domainv1.DomainComponentSchemas())

	tags := []map[string]any{
		{"name": "Overview", "description": "Single-cluster & namespace domain summaries", "x-scope": "Cluster-scoped", "x-cli": "kpctl cluster status"},
		{"name": "Auth", "description": "Identity, STS token minting, JWKS, and edge auth verification", "x-scope": "Cluster-scoped", "x-cli": "kpctl auth"},
		{"name": "System", "description": "OpenAPI, version, and health endpoints", "x-scope": "Cluster-scoped", "x-cli": "kpctl version"},
	}
	xTagGroups := []map[string]any{
		{"name": "Platform", "tags": []string{"Overview", "Auth", "System"}},
	}
	registerDomainOpenAPI(paths, &tags, &xTagGroups)
	decorateOperations(paths)

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "kubeport Domain API (kp-apiserver)",
			"version": apiDocVersion,
			"description": "Stateless single-cluster domain orchestration gateway. " +
				"Every path is a strongly typed product-domain endpoint under /v1/namespaces/{namespace}/... " +
				"(with compatible /v1/workspaces/{namespace}/... aliases). Dynamic CRD passthrough, " +
				"generic collection CRUD, and multi-document apply are intentionally not exposed. " +
				"Write endpoints accept ?dryRun=true for Kubernetes dry-run validation; log streams accept ?follow=true, ?previous=true and ?role=.",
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

// publicOperation marks an operation as requiring no credential. The global
// document applies bearerAuth, so every unauthenticated path must opt out
// explicitly for generated SDKs and MCP clients to agree with the gateway.
func publicOperation(op map[string]any) map[string]any {
	op["security"] = []any{}
	return op
}

// platformTags lists the tags whose endpoints are served by the gateway itself
// rather than by an optional operator module.
var platformTags = map[string]bool{"Overview": true, "Auth": true, "System": true, "Capabilities": true}

var writeMethods = map[string]bool{http.MethodPost: true, http.MethodPut: true, http.MethodPatch: true, http.MethodDelete: true}

// decorateOperations completes every operation with the gateway's shared
// response vocabulary (401/403 and, for operator-backed domain APIs, 501) and
// the ?dryRun query parameter on write methods. Doing it here keeps each path
// declaration focused on its own contract while guaranteeing no endpoint is
// silently undocumented.
func decorateOperations(paths map[string]any) {
	for _, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		for method, rawOp := range item {
			op, ok := rawOp.(map[string]any)
			if !ok {
				continue
			}
			if _, public := op["security"]; public {
				continue
			}
			responses, ok := op["responses"].(map[string]any)
			if !ok {
				continue
			}
			if _, exists := responses["401"]; !exists {
				responses["401"] = errorResponse("Missing or invalid Bearer credential (UNAUTHENTICATED).")
			}
			if _, exists := responses["403"]; !exists {
				responses["403"] = errorResponse("Caller is not authorized for the target namespace (FORBIDDEN).")
			}
			if !platformTags[operationTag(op)] {
				if _, exists := responses["501"]; !exists {
					responses["501"] = errorResponse("The operator module backing this domain API is not installed (CAPABILITY_DISABLED).")
				}
				if writeMethods[strings.ToUpper(method)] {
					appendParam(op, dryRunParam())
				}
			}
		}
	}
}

func operationTag(op map[string]any) string {
	if tags, ok := op["tags"].([]string); ok && len(tags) > 0 {
		return tags[0]
	}
	return ""
}

func appendParam(op, param map[string]any) {
	params, _ := op["parameters"].([]any)
	for _, existing := range params {
		if m, ok := existing.(map[string]any); ok && m["name"] == param["name"] && m["in"] == param["in"] {
			return
		}
	}
	op["parameters"] = append(params, param)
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
	return jsonResponse(description, schemaRef("Error"))
}

func schemaRef(name string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + name}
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

func boolQueryParam(name, description string) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "query",
		"required":    false,
		"description": description,
		"schema":      map[string]any{"type": "boolean"},
	}
}

func dryRunParam() map[string]any {
	return boolQueryParam("dryRun", "Validate the write with Kubernetes dry-run semantics without persisting (true|1|all).")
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
			"items": map[string]any{"type": "array", "items": schemaRef(viewSchema)},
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
