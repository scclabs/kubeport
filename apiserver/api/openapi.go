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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"sync"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

const apiDocVersion = "v1"

var (
	cachedOpenAPIOnce sync.Once
	cachedOpenAPIJSON []byte
	cachedOpenAPIETag string
)

// CachedOpenAPIJSON returns the pre-serialized full OpenAPI 3.1 JSON document
// and its strong ETag, computed once per process.
func CachedOpenAPIJSON() (raw []byte, etag string) {
	cachedOpenAPIOnce.Do(func() {
		raw, err := json.Marshal(Build())
		if err != nil {
			cachedOpenAPIJSON = []byte("{}")
			return
		}
		sum := sha256.Sum256(raw)
		cachedOpenAPIJSON = raw
		cachedOpenAPIETag = `"` + hex.EncodeToString(sum[:8]) + `"`
	})
	return cachedOpenAPIJSON, cachedOpenAPIETag
}

// ServeCachedOpenAPI writes the pre-serialized full OpenAPI 3.1 document with
// ETag conditional GET support (304 Not Modified).
func ServeCachedOpenAPI(w http.ResponseWriter, r *http.Request) {
	raw, etag := CachedOpenAPIJSON()
	ServeJSONWithETag(w, r, raw, etag)
}

// ServeJSONWithETag writes pre-serialized JSON bytes with ETag conditional GET
// handling (304 Not Modified).
func ServeJSONWithETag(w http.ResponseWriter, r *http.Request, raw []byte, etag string) {
	if etag != "" {
		w.Header().Set("ETag", etag)
		if r != nil && strings.TrimSpace(r.Header.Get("If-None-Match")) == etag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}

// Handler serves the cached gateway OpenAPI 3.1 document.
func Handler() http.HandlerFunc {
	return ServeCachedOpenAPI
}

// Build returns the gateway's full OpenAPI 3.1 document covering all
// management/catalog/troubleshooting endpoints plus every pinned subchart CRD
// in contracts/crds/ and core PersistentVolumeClaim.
func Build() map[string]any {
	return BuildWithOverrides(nil, nil)
}

// BuildFiltered returns the OpenAPI 3.1 document. When installed is non-nil,
// CRD routes and schemas are filtered to the "group/plural" keys present in
// installed (management endpoints and core PersistentVolumeClaim stay included).
func BuildFiltered(installed map[string]bool) map[string]any {
	return BuildWithOverrides(installed, nil)
}

// BuildWithOverrides builds the OpenAPI 3.1 document with optional live CRD
// schema overrides keyed by "<group>/<version>/<Kind>". Any CRD not present in
// liveSchemas falls back to its pinned compile-time contracts/crds/ snapshot.
func BuildWithOverrides(installed map[string]bool, liveSchemas map[string]map[string]any) map[string]any {
	paths := map[string]any{
		"/healthz": map[string]any{
			"get": publicOperation(operation("System", "Liveness probe", nil,
				map[string]any{"200": jsonResponse("Process is alive.", schemaRef("HealthResponse"))})),
		},
		"/readyz": map[string]any{
			"get": publicOperation(operation("System", "Readiness probe", nil,
				map[string]any{"200": jsonResponse("Process is ready.", schemaRef("ReadyResponse"))})),
		},
		"/.well-known/jwks.json": map[string]any{
			"get": publicOperation(operation("Auth", "Public Ed25519 STS JWKS", nil,
				map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS.", schemaRef("JWKSResponse"))})),
		},
		"/v1/version": map[string]any{
			"get": publicOperation(operation("System", "Server version & cluster brand", nil,
				map[string]any{"200": jsonResponse("Version and cluster identity.", schemaRef("VersionResponse"))})),
		},
		"/v1/auth/config": map[string]any{
			"get": publicOperation(operation("Auth", "Console login modes (public)", nil,
				map[string]any{"200": jsonResponse("Credential modes the console login page may offer.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"mode":      map[string]any{"type": "string", "enum": []any{"keys", "anonymous", "oidc"}},
						"anonymous": map[string]any{"type": "boolean"},
						"key":       map[string]any{"type": "boolean"},
						"password":  map[string]any{"type": "boolean"},
						"oidc": map[string]any{
							"type":                 "object",
							"additionalProperties": false,
							"properties": map[string]any{
								"enabled":     map[string]any{"type": "boolean"},
								"issuer":      map[string]any{"type": "string"},
								"clientId":    map[string]any{"type": "string"},
								"scopes":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
								"redirectUri": map[string]any{"type": "string"},
							},
						},
					},
				})})),
		},
		"/v1/auth/login": map[string]any{
			"post": publicOperation(operationWithDescAndExample("Auth", "auth_login", "Password login for managed console accounts",
				"Verify a managed user's username and password and mint a short-lived Ed25519 console session token.",
				nil,
				jsonRequestBody("#/components/schemas/LoginRequest", map[string]any{"user": "alice", "password": "change-me"}),
				map[string]any{
					"200": jsonResponse("Signed EdDSA console session token.", schemaRef("LoginResponse")),
					"401": errorResponse("Invalid username or password (UNAUTHENTICATED)."),
					"429": errorResponse("Too many failed attempts (CLUSTER_BUSY)."),
				})),
		},
		"/v1/whoami": map[string]any{
			"get": operation("Auth", "Authenticated principal & allowed namespaces", nil,
				map[string]any{
					"200": jsonResponse("Caller identity.", schemaRef("WhoamiResponse")),
					"401": errorResponse("Missing or invalid Bearer credential (UNAUTHENTICATED)."),
				}),
		},
		"/v1/admin/users": map[string]any{
			"get": operation("Auth", "List managed and bootstrap users (cluster-admin)", nil,
				map[string]any{"200": jsonResponse("User list (hashes omitted).", map[string]any{"type": "object"})}),
			"post": operation("Auth", "Create a managed user and mint a one-time API key (cluster-admin)", nil,
				map[string]any{"200": jsonResponse("Created user with one-time plaintext API key.", map[string]any{"type": "object"})}),
		},
		"/v1/admin/users/{user}": map[string]any{
			"patch": operation("Auth", "Update a managed user's role, namespaces, password, or limits (cluster-admin)",
				[]any{pathParam("user", "Target username")},
				map[string]any{"200": jsonResponse("Updated user record.", map[string]any{"type": "object"})}),
			"delete": operation("Auth", "Delete a managed user (cluster-admin)",
				[]any{pathParam("user", "Target username")},
				map[string]any{"200": jsonResponse("Deleted user confirmation.", map[string]any{"type": "object"})}),
		},
		"/v1/admin/users/{user}/rotate": map[string]any{
			"post": operation("Auth", "Rotate a managed user's API key (cluster-admin)",
				[]any{pathParam("user", "Target username")},
				map[string]any{"200": jsonResponse("Rotated one-time plaintext API key.", map[string]any{"type": "object"})}),
		},
		"/v1/auth/verify": map[string]any{
			"get": operationWithDesc("Auth", "auth_verify_get", "Edge forward-auth verification (GET)", "",
				[]any{
					queryParamEx("namespace", "target namespace", "default"),
					queryParam("workspace", "legacy alias for namespace"),
					queryParamEx("audience", "expected STS JWT audience (e.g. metrics, fileserver, grafana)", "metrics"),
					queryParamEx("scope", "required credential/STS scope (e.g. metrics:read)", "metrics:read"),
					boolQueryParam("require_namespace", "when true, reject requests without a resolved non-empty namespace"),
				},
				map[string]any{
					"200": jsonResponse("Verified request identity.", schemaRef("AuthVerifyResponse")),
					"401": errorResponse("Missing or invalid credential (UNAUTHENTICATED)."),
					"403": errorResponse("Namespace, audience, or scope denied (FORBIDDEN)."),
				}),
			"post": operationWithDesc("Auth", "auth_verify_post", "Edge forward-auth verification (POST)", "",
				[]any{
					queryParamEx("namespace", "target namespace", "default"),
					queryParam("workspace", "legacy alias for namespace"),
					queryParamEx("audience", "expected STS JWT audience (e.g. metrics, fileserver, grafana)", "metrics"),
					queryParamEx("scope", "required credential/STS scope (e.g. metrics:read)", "metrics:read"),
					boolQueryParam("require_namespace", "when true, reject requests without a resolved non-empty namespace"),
				},
				map[string]any{
					"200": jsonResponse("Verified request identity.", schemaRef("AuthVerifyResponse")),
					"401": errorResponse("Missing or invalid credential (UNAUTHENTICATED)."),
					"403": errorResponse("Namespace, audience, or scope denied (FORBIDDEN)."),
				}),
		},
		"/v1/sts/token": map[string]any{
			"post": operationWithDescAndExample("Auth", "Mint Ed25519 STS JWT", "Mint a short-lived Ed25519 STS token scoped to cluster + namespace.",
				"Accepts namespace (or legacy workspace), audience, scope, resource, ttl_seconds.",
				nil,
				jsonRequestBody("#/components/schemas/STSTokenRequest", map[string]any{"namespace": "default", "audience": "fileserver", "scope": "files:rw", "ttl_seconds": 900}),
				map[string]any{"200": jsonResponse("Signed EdDSA JWT.", schemaRef("STSTokenResponse"))}),
		},
		"/v1/openapi.json": map[string]any{
			"get": publicOperation(operation("System", "Gateway OpenAPI 3.1 document",
				[]any{boolQueryParam("installed", "when true, filter CRD paths to operators currently installed in the cluster")},
				map[string]any{"200": jsonResponse("OpenAPI 3.1 JSON document.", map[string]any{"type": "object"})})),
		},
		"/v1/overview": map[string]any{
			"get": operation("Overview", "Cluster overview & resource counts",
				[]any{queryParamEx("namespace", "optional namespace filter", "default")},
				map[string]any{"200": jsonResponse("Cluster overview.", schemaRef("OverviewResponse"))}),
		},
		"/v1/namespaces/{namespace}/overview": map[string]any{
			"get": operation("Overview", "Namespace resource summary",
				[]any{namespacePathParam()},
				map[string]any{"200": jsonResponse("Namespace overview.", schemaRef("NamespaceOverviewResponse"))}),
		},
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
		"LoginRequest": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"user":     map[string]any{"type": "string", "description": "Managed username."},
				"password": map[string]any{"type": "string", "format": "password", "description": "Account password."},
			},
			"required": []string{"user", "password"},
		},
		"LoginResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"accessToken": map[string]any{"type": "string", "description": "Signed EdDSA console session token."},
				"tokenType":   map[string]any{"type": "string", "description": "Always Bearer."},
				"expiresAt":   map[string]any{"type": "string", "format": "date-time", "description": "Absolute session expiry timestamp."},
				"user":        map[string]any{"type": "object", "description": "Authenticated user record (hashes omitted)."},
				"session":     map[string]any{"type": "string", "description": "Session audience (kubeport-console)."},
			},
			"required": []string{"accessToken", "tokenType", "expiresAt"},
		},
		"WhoamiResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"user":             map[string]any{"type": "string", "description": "Authenticated subject."},
				"keyID":            map[string]any{"type": "string", "description": "API key identifier when authenticated with a static key."},
				"principal":        map[string]any{"type": "string", "description": "Fully qualified principal used for Kubernetes impersonation."},
				"role":             map[string]any{"type": "string", "enum": []any{"cluster-admin", "workspace-admin", "workspace-member"}, "description": "Effective authorization role."},
				"namespaces":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Namespaces this credential may target ([\"*\"] means cluster-wide)."},
				"scopes":           map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Optional data-plane scope restrictions (e.g. [\"metrics:read\"])."},
				"isClusterAdmin":   map[string]any{"type": "boolean", "description": "Whether the credential carries cluster-admin scope."},
				"canManageUsers":   map[string]any{"type": "boolean", "description": "Whether the caller may manage users via /v1/admin/users."},
				"usersManagedHere": map[string]any{"type": "boolean", "description": "Whether the ConfigMap user registry is enabled on this gateway."},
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
				"audience":      map[string]any{"type": "string", "description": "STS token audience when kind is sts-jwt."},
				"scope":         map[string]any{"type": "string", "description": "STS token scope when kind is sts-jwt."},
				"scopes":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Credential scope restrictions when kind is credential."},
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
				"namespaces": map[string]any{"type": "integer", "description": "Number of namespaces in the cluster (cluster admins only; omitted for namespace-scoped callers)."},
				"workloads":  map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}, "description": "Per-kind workload counts: devboxes, imagebuilds, models, traintasks, traintaskgroups, benchmarks, inferenceservices."},
				"volumes":    map[string]any{"type": "integer", "description": "Active (non-trashed, non-system) data volumes."},
				"pods":       schemaRef("PodCounts"),
				"workspace":  schemaRef("WorkspaceSummary"),
			},
		},
		"WorkspaceSummary": map[string]any{
			"type":        "object",
			"description": "Read-only spec/status of the Workspace owning the requested namespace (quota, resource/storage pools, queues). Present only when ?namespace= is given and a Workspace owns it.",
			"properties": map[string]any{
				"name":   map[string]any{"type": "string", "description": "Workspace name."},
				"spec":   map[string]any{"type": "object", "additionalProperties": true, "description": "Workspace spec as stored (workspace.scclabs.dev)."},
				"status": map[string]any{"type": "object", "additionalProperties": true, "description": "Workspace status as stored."},
			},
			"required": []string{"name"},
		},
		"NamespaceOverviewResponse": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"namespace": map[string]any{"type": "string", "description": "Target namespace."},
				"workloads": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}, "description": "Per-kind workload counts in this namespace."},
				"volumes":   map[string]any{"type": "integer", "description": "Active data volumes in this namespace."},
				"pods":      schemaRef("PodCounts"),
				"workspace": schemaRef("WorkspaceSummary"),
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
		{"name": "Overview", "description": "Single-cluster & namespace summaries", "x-scope": "Cluster-scoped", "x-cli": "kpctl cluster status"},
		{"name": "Auth", "description": "Identity, STS token minting, JWKS, and edge auth verification", "x-scope": "Cluster-scoped", "x-cli": "kpctl auth"},
		{"name": "System", "description": "OpenAPI, version, and health endpoints", "x-scope": "Cluster-scoped", "x-cli": "kpctl version"},
	}
	registerDomainOpenAPI(paths, &tags)
	registerCRDOpenAPI(paths, schemas, &tags, installed, liveSchemas)
	registerK8sProxyOpenAPI(paths, &tags)
	xTagGroups := buildTagGroups(tags)
	decorateOperations(paths)

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":   "kubeport Management & Aggregation Gateway (kp-apiserver)",
			"version": apiDocVersion,
			"description": "Stateless single-cluster Kubernetes management, authentication, catalog, troubleshooting, " +
				"and zero-translation CRD REST aggregation gateway. Every pinned operator CRD is exposed with native " +
				"Kubernetes OpenAPI 3.1 schemas under concise /v1/[namespaces/{namespace}/]{plural} paths (and raw " +
				"/v1/k8s/... aliases) without field translation or business reconciliation.",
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

// publicOperation marks an operation as requiring no credential.
func publicOperation(op map[string]any) map[string]any {
	op["security"] = []any{}
	return op
}

// platformTags lists the tags whose endpoints are served by the gateway itself
// rather than by an optional operator module.
var platformTags = map[string]bool{
	"Overview":        true,
	"Auth":            true,
	"System":          true,
	"Capabilities":    true,
	"KubernetesProxy": true,
}

// decorateOperations completes every operation with shared 401/403 (and 501 for
// operator-backed endpoints) response contracts.
func decorateOperations(paths map[string]any) {
	for _, rawItem := range paths {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		for _, rawOp := range item {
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
					responses["501"] = errorResponse("The operator module backing this endpoint is not installed (CAPABILITY_DISABLED).")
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

func queryParamEx(name, description string, example any) map[string]any {
	p := queryParam(name, description)
	if example != nil {
		p["example"] = example
	}
	return p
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

func nameParam() map[string]any {
	return map[string]any{
		"name":     "name",
		"in":       "path",
		"required": true,
		"schema":   map[string]any{"type": "string"},
	}
}

func nameParamEx(example string) map[string]any {
	p := nameParam()
	if example != "" {
		p["example"] = example
	}
	return p
}

func namespacePathParam() map[string]any {
	return pathParam("namespace", "target Kubernetes namespace")
}

func pathParam(name, description string) map[string]any {
	return map[string]any{
		"name":        name,
		"in":          "path",
		"required":    true,
		"description": description,
		"schema":      map[string]any{"type": "string"},
	}
}

func listSchemaRef(viewSchema string) map[string]any {
	return map[string]any{
		"type": "object",
		"properties": map[string]any{
			"items": map[string]any{"type": "array", "items": schemaRef(viewSchema)},
			"total": map[string]any{"type": "integer"},
		},
	}
}
