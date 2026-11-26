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
	"net/http"
	"sort"

	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
)

// version is the documented API version. It moves with the API server's build
// only when the wire shape changes, which is what a client pinning it expects.
const version = "v1alpha1"

// The semantic API's OpenAPI document.
//
// Generated from the kind table rather than hand-written: every kind the API
// server can address gets the same five operations, so a document that listed
// them by hand would be correct on the day it was written and wrong the day a
// CRD was added. Clients that read it — an agent generating calls, a form
// generator, a type checker — therefore never learn about a kind the API server
// does not serve.
//
// OpenAPI 3.1, not 3.0: 3.1 schemas are JSON Schema 2020-12, which is what the
// `kpctl schema` output already is, so the two agree field for field.

// Handler serves the document as JSON.
func Handler() http.HandlerFunc {
	return func(w http.ResponseWriter, _ *http.Request) {
		WriteJSON(w, http.StatusOK, Build())
	}
}

// Build returns the OpenAPI 3.1 document.
func Build() map[string]any {
	paths := map[string]any{}
	tags := make([]map[string]any, 0, len(kinds.Kinds)+6)
	moduleTags := map[string][]string{}
	var unknownModules []string

	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		name := "/api/v1/" + k.Plural
		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/workspaces/{workspace}/" + k.Plural
		}
		ref := "#/components/schemas/" + k.Kind
		namespaced := k.Namespaced
		scopeLabel := "Cluster-scoped"
		if namespaced {
			scopeLabel = "Workspace-scoped"
		}

		apiListParams := []any{
			queryParam("workspace", "read from this tenant workspace only"),
			queryParam("labelSelector", "label selector, as in kubectl"),
			queryParam("view", `response view: "summary" (default) or "full"`),
		}
		if k.Kind == "ClusterImage" {
			apiListParams = append(apiListParams, queryParam("scope", `filter visibility scope ("Public" or "Workspace")`))
		}
		listSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{"type": "array", "items": refOrNil(ref)},
				"total": map[string]any{"type": "integer"},
			},
		}
		paths[name] = map[string]any{
			"get": operationWithDesc(k.Kind, "list "+k.Plural, "List "+k.Plural+".",
				"List "+k.Kind+" resources ("+scopeLabel+", "+k.Group+"/"+k.Version+") under /api/v1. Supports view=summary (compact list projection, default) or view=full (raw Kubernetes CRD objects), plus kubectl-style labelSelector filtering.",
				apiListParams, map[string]any{"200": jsonResponse("A page of objects.", listSchema)}),
			"post": operationWithDesc(k.Kind, "create "+k.Plural, "Create one "+k.Kind+". Honors Idempotency-Key and kubeport.scclabs.dev/idempotency-key.",
				"Create a "+k.Kind+" under the caller's RBAC-impersonated identity. Accepts either a full CRD envelope (apiVersion/kind/metadata/spec) or a flat JSON shorthand with \"name\" and spec fields. Honors Idempotency-Key for 24h safe retries.",
				[]any{workspaceParam(namespaced), idempotencyKeyParam()},
				map[string]any{
					"201": jsonResponse("The created object.", map[string]any{"$ref": ref}),
					"409": errorResponse("An object of that name already exists."),
				}, bodyRef(&k.Kind)),
		}
		paths[name+"/{name}"] = map[string]any{
			"get": operationWithDesc(k.Kind, "get "+k.Plural, "Read one "+k.Kind+".",
				"Fetch a single "+k.Kind+" object by metadata.name under the caller's impersonated Kubernetes RBAC scope.",
				[]any{nameParam(), workspaceParam(namespaced)},
				map[string]any{"200": jsonResponse("The object.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}),
			"delete": operationWithDesc(k.Kind, "delete "+k.Plural, "Delete one "+k.Kind+".",
				"Delete a "+k.Kind+" object by metadata.name. Returns deleted=false with reason=NotFound when the resource is already absent.",
				[]any{nameParam(), workspaceParam(namespaced)},
				map[string]any{"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
					"404": errorResponse("No such object.")}),
		}
		actionItemOps := map[string]any{
			"post": actionOperation(k.Kind, "act on "+k.Plural,
				"Invoke a named action on one "+k.Kind+".",
				kindActionDescription(k.Kind),
				[]any{nameParam(), workspaceParam(namespaced), actionParamForKind(k.Kind)},
				map[string]any{"200": jsonResponse("The object or action result.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}, actionBodySchema(k.Kind)),
		}
		if k.Kind == "SandboxClaim" {
			actionItemOps["get"] = operationWithDesc(k.Kind, "download from "+k.Plural,
				"Download a tar archive from a SandboxClaim pod via :download action.",
				"Stream a tar archive from the container filesystem of the Sandbox bound to this SandboxClaim. Set {action} to \"download\" and pass ?path=/path/inside/sandbox.",
				[]any{nameParam(), workspaceParam(namespaced), actionParamForKind(k.Kind), queryParam("path", "container source path")},
				map[string]any{"200": map[string]any{"description": "Tar stream.", "content": map[string]any{"application/x-tar": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}})
		}
		paths[name+"/{name}:{action}"] = actionItemOps

		v1ListParams := make([]any, 0, 4)
		v1ItemParams := make([]any, 0, 3)
		v1PostParams := make([]any, 0, 2)
		if k.Namespaced {
			v1ListParams = append(v1ListParams, workspacePathParam())
			v1ItemParams = append(v1ItemParams, workspacePathParam())
			v1PostParams = append(v1PostParams, workspacePathParam())
		}
		v1ListParams = append(v1ListParams,
			queryParam("labelSelector", "label selector, as in kubectl"),
			queryParam("view", `response view: "summary" (default) or "full"`),
		)
		if k.Kind == "ClusterImage" {
			v1ListParams = append(v1ListParams, queryParam("scope", `filter visibility scope ("Public" or "Workspace")`))
		}
		v1ItemParams = append(v1ItemParams, nameParam())
		v1PostParams = append(v1PostParams, idempotencyKeyParam())

		paths[v1Base] = map[string]any{
			"get": operationWithDesc(k.Kind, "v1 list "+k.Plural, "List "+k.Plural+" via the canonical /v1 REST API.",
				"Canonical Google AIP list endpoint for "+k.Kind+" ("+scopeLabel+"). Defaults to view=summary; pass view=full for complete CRD status and spec payloads.",
				v1ListParams, map[string]any{"200": jsonResponse("A page of objects.", listSchema)}),
			"post": operationWithDesc(k.Kind, "v1 create "+k.Plural, "Create one "+k.Kind+" via the canonical /v1 REST API. Honors Idempotency-Key (24h replay/conflict).",
				"Canonical Google AIP create endpoint for "+k.Kind+". Validates workspace authorization, impersonates caller RBAC, and honors Idempotency-Key (returns 409 IDEMPOTENCY_CONFLICT if the same key is reused with a different payload).",
				v1PostParams,
				map[string]any{
					"201": jsonResponse("The created object.", map[string]any{"$ref": ref}),
					"409": errorResponse("Conflict or Idempotency-Key payload mismatch."),
				}, bodyRef(&k.Kind)),
		}
		paths[v1Base+"/{name}"] = map[string]any{
			"get": operationWithDesc(k.Kind, "v1 get "+k.Plural, "Read one "+k.Kind+" via the canonical /v1 REST API.",
				"Fetch one "+k.Kind+" object by metadata.name via the canonical /v1 AIP endpoint.",
				v1ItemParams,
				map[string]any{"200": jsonResponse("The object.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}),
			"delete": operationWithDesc(k.Kind, "v1 delete "+k.Plural, "Delete one "+k.Kind+" via the canonical /v1 REST API.",
				"Delete one "+k.Kind+" object by metadata.name via the canonical /v1 AIP endpoint.",
				v1ItemParams,
				map[string]any{"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
					"404": errorResponse("No such object.")}),
		}
		v1ActionParams := append(append([]any(nil), v1ItemParams...), actionParamForKind(k.Kind), idempotencyKeyParam())
		v1ActionOps := map[string]any{
			"post": actionOperation(k.Kind, "v1 act on "+k.Plural,
				"Invoke a named action on one "+k.Kind+" via the canonical /v1 REST API.",
				kindActionDescription(k.Kind),
				v1ActionParams,
				map[string]any{"200": jsonResponse("The object or action result.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}, actionBodySchema(k.Kind)),
		}
		if k.Kind == "SandboxClaim" {
			v1ActionOps["get"] = operationWithDesc(k.Kind, "v1 download from "+k.Plural,
				"Download a tar archive from a SandboxClaim pod via :download action.",
				"Stream a tar archive from the container filesystem of the Sandbox bound to this SandboxClaim via /v1.",
				append(append([]any(nil), v1ItemParams...), actionParamForKind(k.Kind), queryParam("path", "container source path")),
				map[string]any{"200": map[string]any{"description": "Tar stream.", "content": map[string]any{"application/x-tar": map[string]any{"schema": map[string]any{"type": "string", "format": "binary"}}}}})
		}
		paths[v1Base+"/{name}:{action}"] = v1ActionOps

		switch k.Kind {
		case "DevBox", "TrainJob", "InferService", "RLJob", "Sandbox", "SandboxClaim", "ImageBuild":
			logParams := []any{
				queryParam("container", "container name (default: primary container)"),
				queryParam("follow", `"true" to stream live logs`),
				queryParam("tailLines", "trailing lines to return (1-10000, default 200)"),
				queryParam("previous", `"true" for previous terminated container logs`),
			}
			apiLogParams := append([]any{nameParam(), workspaceParam(namespaced)}, logParams...)
			v1LogParams := append(append([]any(nil), v1ItemParams...), logParams...)
			logResp := map[string]any{"200": map[string]any{"description": "Plain-text pod log stream.", "content": map[string]any{"text/plain": map[string]any{"schema": map[string]any{"type": "string"}}}}}
			paths[name+"/{name}/logs"] = map[string]any{
				"get": operationWithDesc(k.Kind, "stream logs for "+k.Plural, "Stream pod logs for one "+k.Kind+".",
					"Stream stdout/stderr logs from the primary workload pod of this "+k.Kind+". Use follow=true for chunked live streaming and tailLines to bound initial history.",
					apiLogParams, logResp),
			}
			paths[v1Base+"/{name}/logs"] = map[string]any{
				"get": operationWithDesc(k.Kind, "v1 stream logs for "+k.Plural, "Stream pod logs for one "+k.Kind+" via /v1.",
					"Canonical /v1 endpoint to stream stdout/stderr logs from the primary workload pod of this "+k.Kind+".",
					v1LogParams, logResp),
			}
		}

		tags = append(tags, map[string]any{
			"name":        k.Kind,
			"description": kindTagDescription(k, scopeLabel),
			"x-scope":     scopeLabel,
			"x-group":     k.Group + "/" + k.Version,
			"x-plural":    k.Plural,
			"x-module":    k.Module,
			"x-aliases":   k.Aliases,
		})
		if _, exists := moduleTags[k.Module]; !exists && !isKnownModule(k.Module) {
			unknownModules = append(unknownModules, k.Module)
		}
		moduleTags[k.Module] = append(moduleTags[k.Module], k.Kind)
	}

	jwksOp := operationWithDesc("STS", "get jwks", "Public Ed25519 JWKS for offline STS JWT verification by edge data-plane gateways.",
		"Returns the active RFC 8037 OKP (Ed25519) JSON Web Key Set. Public by design so Envoy/Gateway API and SSH gateways can verify short-lived STS JWTs offline without hitting kp-apiserver on the data path.",
		nil, map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS.", map[string]any{"type": "object"})})
	paths["/.well-known/jwks.json"] = map[string]any{"get": jwksOp}
	paths["/v1/.well-known/jwks.json"] = map[string]any{
		"get": operationWithDesc("STS", "v1 get jwks", "Public Ed25519 JWKS for offline STS JWT verification by edge data-plane gateways.",
			"Alias of /.well-known/jwks.json under the /v1 prefix.",
			nil, map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS.", map[string]any{"type": "object"})}),
	}
	stsTokenBody := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"audience":    map[string]any{"type": "string", "description": "intended edge service audience, e.g. ssh-gateway, infer-gateway, o11y-gateway"},
			"cluster":     map[string]any{"type": "string", "description": "optional cluster name (must match this server's cluster if provided)"},
			"workspace":   map[string]any{"type": "string", "description": "target workspace to bind into the STS token"},
			"scope":       map[string]any{"type": "string", "description": "space-delimited data-plane capabilities, e.g. ssh:connect or infer:read"},
			"resource":    map[string]any{"type": "string", "description": "optional specific workload/resource name"},
			"ttl_seconds": map[string]any{"type": "integer", "description": "requested token lifetime in seconds (capped server-side)"},
		},
		"example": map[string]any{
			"workspace":   "default",
			"audience":    "ssh-gateway",
			"scope":       "ssh:connect",
			"ttl_seconds": 900,
		},
	}
	paths["/healthz"] = map[string]any{
		"get": operationWithDesc("System", "liveness probe", "API server liveness probe.",
			"Public liveness check returning {status: \"ok\", cluster}. Used by Kubernetes probes and load balancers.",
			nil, map[string]any{"200": jsonResponse("Alive.", map[string]any{"type": "object"})}),
	}
	paths["/readyz"] = map[string]any{
		"get": operationWithDesc("System", "readiness probe", "API server readiness probe.",
			"Public readiness check verifying the local cluster inventory informers and API server wiring are ready to serve traffic.",
			nil, map[string]any{"200": jsonResponse("Ready.", map[string]any{"type": "object"})}),
	}
	versionOp := operationWithDesc("System", "version", "API server build and brand metadata.",
		"Public endpoint returning version, brand name, and logical cluster identifier so kpctl and the UI inspector match the server.",
		nil, map[string]any{"200": jsonResponse("Version metadata.", map[string]any{"type": "object"})})
	paths["/v1/version"] = map[string]any{"get": versionOp}
	paths["/api/v1/version"] = map[string]any{"get": versionOp}
	kindsOp := operationWithDesc("System", "list kinds", "List every addressable resource kind supported by kp-apiserver.",
		"Returns the authoritative registry of addressable CRDs (name, kind, group, version, plural, scope, aliases) without requiring raw K8s discovery.",
		nil, map[string]any{"200": jsonResponse("Kind metadata list.", map[string]any{"type": "object"})})
	paths["/v1/kinds"] = map[string]any{"get": kindsOp}
	paths["/api/v1/kinds"] = map[string]any{"get": kindsOp}
	openAPIOp := operationWithDesc("System", "openapi schema", "OpenAPI 3.1 document describing every endpoint and CRD schema.",
		"Generates the live OpenAPI 3.1 specification (with JSON Schema 2020-12 definitions and x-tagGroups) directly from pkg/kinds and pkg/schema.",
		nil, map[string]any{"200": jsonResponse("OpenAPI JSON specification.", map[string]any{"type": "object"})})
	paths["/v1/openapi.json"] = map[string]any{"get": openAPIOp}
	paths["/api/v1/openapi.json"] = map[string]any{"get": openAPIOp}

	authMethodsOp := operationWithDesc("Auth", "auth methods", "Advertises whether password or OIDC login is configured (public).",
		"Public pre-authentication discovery endpoint returning {password: bool, oidc: bool} so UI clients know which sign-in controls to display.",
		nil, map[string]any{"200": jsonResponse("Supported sign-in methods.", map[string]any{"type": "object"})})
	paths["/v1/auth/methods"] = map[string]any{"get": authMethodsOp}
	paths["/api/v1/auth/methods"] = map[string]any{"get": authMethodsOp}
	authVerifyOp := operationWithDesc("Auth", "verify auth", "Edge Gateway API ext-authz callback validating API keys, sessions, or STS JWTs.",
		"Stateless forward-auth endpoint used by Envoy SecurityPolicy / Gateway API routes. Validates Authorization Bearer or X-Api-Key credentials, checks optional workspace membership, and emits identity response headers (X-Kubeport-User, X-Kubeport-Workspace).",
		[]any{queryParam("workspace", "optional workspace scope override")},
		map[string]any{
			"200": jsonResponse("Authenticated identity and role headers.", map[string]any{"type": "object"}),
			"401": errorResponse("Missing or invalid credentials."),
			"403": errorResponse("Caller is not authorized for the requested workspace."),
		})
	paths["/v1/auth/verify"] = map[string]any{"get": authVerifyOp, "post": authVerifyOp}
	paths["/api/v1/auth/verify"] = map[string]any{"get": authVerifyOp, "post": authVerifyOp}
	loginBody := map[string]any{
		"type":     "object",
		"required": []string{"user", "password"},
		"properties": map[string]any{
			"user":     map[string]any{"type": "string", "description": "account login identifier (e.g. alice@acme)"},
			"password": map[string]any{"type": "string", "description": "plaintext password verified against bcrypt hash in --accounts-file"},
		},
		"example": map[string]any{
			"user":     "alice@acme",
			"password": "change-me",
		},
	}
	loginOp := operationWithDesc("Auth", "password login", "Exchange a user login and password for a bearer session token.",
		"Authenticates a user from --accounts-file and issues a 12-hour bearer session token (kp_sess_...). Rate-limited per client IP and account.",
		nil,
		map[string]any{
			"200": jsonResponse("Session token and expiry.", map[string]any{"type": "object"}),
			"401": errorResponse("Invalid credentials."),
			"429": errorResponse("Too many login attempts."),
		}, loginBody)
	paths["/v1/auth/login"] = map[string]any{"post": loginOp}
	paths["/api/v1/auth/login"] = map[string]any{"post": loginOp}
	logoutOp := operationWithDesc("Auth", "logout", "Invalidate the caller's session token.",
		"Revokes the caller's active bearer session token. Always returns 204 No Content even if the token is already expired or absent.",
		nil, map[string]any{"204": map[string]any{"description": "Session terminated."}})
	paths["/v1/auth/logout"] = map[string]any{"post": logoutOp}
	paths["/api/v1/auth/logout"] = map[string]any{"post": logoutOp}
	oidcStartOp := operationWithDesc("Auth", "oidc start", "Redirect the browser to the configured OIDC provider with PKCE.",
		"Initiates Authorization Code + PKCE login against --oidc-issuer and redirects the browser to the identity provider.",
		nil, map[string]any{"302": map[string]any{"description": "Redirect to OIDC authorize endpoint."}})
	paths["/v1/auth/oidc/start"] = map[string]any{"get": oidcStartOp}
	paths["/api/v1/auth/oidc/start"] = map[string]any{"get": oidcStartOp}
	oidcCallbackOp := operationWithDesc("Auth", "oidc callback", "Complete an OIDC authorization code exchange and redirect back to the console.",
		"Handles the OIDC authorization callback, exchanges the code with PKCE, issues a kp_sess_... token, and redirects back with the token in the URL fragment.",
		[]any{queryParam("state", "PKCE state token"), queryParam("code", "authorization code")},
		map[string]any{"302": map[string]any{"description": "Redirect to console with session token."}})
	paths["/v1/auth/oidc/callback"] = map[string]any{"get": oidcCallbackOp}
	paths["/api/v1/auth/oidc/callback"] = map[string]any{"get": oidcCallbackOp}

	applyBody := map[string]any{
		"type":     "object",
		"required": []string{"manifest"},
		"properties": map[string]any{
			"manifest": map[string]any{"type": "string", "description": "JSON or YAML manifest for one addressable kind"},
		},
		"example": map[string]any{
			"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: demo-box\n  namespace: default\nspec:\n  image: registry.example.com/kubeport/base:latest\n",
		},
	}
	applyOp := operationWithDesc("System", "server-side apply", "Server-side apply one YAML or JSON resource manifest as the caller's impersonated identity.",
		"Strips status and server-managed metadata fields, enforces workspace & admin RBAC guards, and submits a Kubernetes Server-Side Apply patch (also accepts raw YAML/JSON body directly).",
		[]any{queryParam("workspace", "optional workspace override"), idempotencyKeyParam()},
		map[string]any{
			"200": jsonResponse("Apply result (created or configured).", map[string]any{"type": "object"}),
			"400": errorResponse("Invalid manifest."),
		}, applyBody)
	paths["/v1/apply"] = map[string]any{"post": applyOp}
	paths["/api/v1/apply"] = map[string]any{"post": applyOp}

	wsOverviewOp := operationWithDesc("System", "workspace overview", "Read quota and per-kind object counts for one workspace.",
		"Aggregates live object counts across all namespaced kubeport kinds inside the target workspace namespace.",
		[]any{workspacePathParam()},
		map[string]any{"200": jsonResponse("Workspace overview.", map[string]any{"type": "object"})})
	paths["/v1/workspaces/{workspace}/overview"] = map[string]any{"get": wsOverviewOp}
	paths["/api/v1/workspaces/{workspace}/overview"] = map[string]any{"get": wsOverviewOp}

	stsOp := operationWithDesc("STS", "issue sts token", "Mint a short-lived Ed25519 JWT bounded to the caller's workspace.",
		"Issues an EdDSA (Ed25519) JWT scoped to one workspace/cluster and audience for direct data-plane connections (SSH gateway, inference UI, observability gateway).",
		nil,
		map[string]any{
			"200": jsonResponse("Signed STS JWT and expiry.", map[string]any{"type": "object"}),
			"403": errorResponse("Requested workspace exceeds caller scope."),
		}, stsTokenBody)
	paths["/v1/sts/token"] = map[string]any{"post": stsOp}
	paths["/api/v1/sts/token"] = map[string]any{"post": stsOp}
	paths["/v1/iam:mintScopedToken"] = map[string]any{
		"post": operationWithDesc("STS", "mint scoped token", "Mint a short-lived Ed25519 JWT bounded to the caller's workspace (AIP alias for /v1/sts/token).",
			"Canonical Google AIP custom method alias for /v1/sts/token.",
			nil,
			map[string]any{
				"200": jsonResponse("Signed STS JWT and expiry.", map[string]any{"type": "object"}),
				"403": errorResponse("Requested workspace exceeds caller scope."),
			}, stsTokenBody),
	}
	meteringOp := operationWithDesc("Metering", "usage totals", "Exact-decimal usage totals across authorized workspaces.",
		"Aggregates pure physical UsageRecord quantities (using exact big.Rat decimal arithmetic with zero pricing fields) grouped by metric and instance type.",
		[]any{queryParam("workspace", "filter by workspace"), queryParam("from", "RFC3339 window start"), queryParam("to", "RFC3339 window end")},
		map[string]any{"200": jsonResponse("Totals and cluster split.", map[string]any{"type": "object"})})
	paths["/v1/metering"] = map[string]any{"get": meteringOp}
	paths["/api/v1/metering"] = map[string]any{"get": meteringOp}
	paths["/v1/workspaces/{workspace}/metering"] = map[string]any{
		"get": operationWithDesc("Metering", "v1 workspace metering", "Exact-decimal usage totals for one workspace.",
			"Aggregates exact-decimal physical usage totals scoped to the path workspace.",
			[]any{workspacePathParam(), queryParam("from", "RFC3339 window start"), queryParam("to", "RFC3339 window end")},
			map[string]any{"200": jsonResponse("Totals and cluster split.", map[string]any{"type": "object"})}),
	}
	meteringRecordParams := []any{
		queryParam("workspace", "filter by workspace"),
		queryParam("metric", "filter by usage metric (e.g. gpu-hour, cpu-hour, storage-gib-hour)"),
		queryParam("from", "RFC3339 window start"),
		queryParam("to", "RFC3339 window end"),
		queryParam("page_size", "maximum records per page (default 100, max 1000)"),
		queryParam("page_token", "opaque cursor from previous response"),
	}
	paths["/v1/metering/records"] = map[string]any{
		"get": operationWithDesc("Metering", "v1 list metering records", "Cursor-paginated raw physical metering records with externalLabels (zero pricing fields).",
			"Outbox endpoint designed for upstream billing/CRM systems (such as kubeport-cloud). Returns cursor-paginated physical usage windows and opaque externalLabels.",
			meteringRecordParams,
			map[string]any{"200": jsonResponse("A page of pure physical metering records.", map[string]any{"$ref": "#/components/schemas/MeteringPage"})}),
	}
	paths["/v1/workspaces/{workspace}/meteringRecords"] = map[string]any{
		"get": operationWithDesc("Metering", "v1 list workspace metering records", "Cursor-paginated raw physical metering records for one workspace.",
			"Workspace-scoped cursor-paginated outbox stream of pure physical UsageRecord entries.",
			append([]any{workspacePathParam()}, meteringRecordParams[1:]...),
			map[string]any{"200": jsonResponse("A page of pure physical metering records.", map[string]any{"$ref": "#/components/schemas/MeteringPage"})}),
	}
	volumeFSParams := []any{
		map[string]any{"name": "volume", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
		map[string]any{"name": "action", "in": "path", "required": true, "schema": map[string]any{"type": "string", "enum": []string{"ls", "cat", "put"}}},
		workspaceParam(false),
		queryParam("path", "target path inside the SharedVolume"),
	}
	paths["/api/v1/volumes/{volume}/fs/{action}"] = map[string]any{
		"get": operationWithDesc("Volumes", "list or read volume files", "Relay ls or cat against the workspace's kp-fileagent service.",
			"Proxies directory listings (action=ls) or file/tar reads (action=cat) inside a SharedVolume via the workspace kp-fileagent pod.",
			volumeFSParams,
			map[string]any{"200": jsonResponse("Directory listing or file tar stream.", map[string]any{"type": "object"})}),
		"put": operationWithDesc("Volumes", "upload archive into volume", "Extract a tar archive into a SharedVolume directory via kp-fileagent.",
			"Streams a tar archive request body into the target directory on a SharedVolume via kp-fileagent (action=put).",
			volumeFSParams,
			map[string]any{"200": jsonResponse("Upload status.", map[string]any{"type": "object"})}),
		"post": operationWithDesc("Volumes", "upload archive into volume (POST)", "Extract a tar archive into a SharedVolume directory via kp-fileagent.",
			"POST alias for uploading/extracting a tar archive into a SharedVolume directory via kp-fileagent.",
			volumeFSParams,
			map[string]any{"200": jsonResponse("Upload status.", map[string]any{"type": "object"})}),
	}
	paths["/v1/overview"] = map[string]any{
		"get": operationWithDesc("System", "v1 get overview", "Single-cluster platform overview, local cluster health, and running pod counts.",
			"Returns local cluster identity, discovered Kubernetes version, readiness phase, and live running/total pod counts scoped to the caller.",
			nil, map[string]any{"200": jsonResponse("System overview.", map[string]any{"$ref": "#/components/schemas/SystemOverview"})}),
	}
	paths["/v1/inventory"] = map[string]any{
		"get": operationWithDesc("System", "v1 startable capacity", "Per-flavor startable counts, from the in-memory inventory cache.",
			"Reads the SharedInformer inventory cache (InstanceType + ResourcePool) to report real discrete startable instance slots per flavor. Respects workspace pool reservations for non-admins.",
			nil, map[string]any{"200": jsonResponse("Capacity per flavor.", map[string]any{"$ref": "#/components/schemas/Inventory"})}),
	}
	paths["/v1/whoami"] = map[string]any{
		"get": operationWithDesc("Identity", "v1 who am I", "The caller's server-side identity.",
			"Resolves the caller's bearer token and Workspace membership into the exact principal, groups, platformAdmin flag, and per-workspace roles used for Kubernetes impersonation.",
			nil, map[string]any{"200": jsonResponse("The principal.", map[string]any{"$ref": "#/components/schemas/Principal"})}),
	}
	paths["/api/v1/overview"] = map[string]any{
		"get": operationWithDesc("System", "get overview", "Single-cluster platform overview, local cluster health, and running pod counts.",
			"Legacy /api/v1 alias of /v1/overview.",
			nil, map[string]any{"200": jsonResponse("System overview.", map[string]any{"$ref": "#/components/schemas/SystemOverview"})}),
	}
	paths["/api/v1/inventory"] = map[string]any{
		"get": operationWithDesc("System", "startable capacity", "Per-flavor startable counts, from the in-memory inventory cache.",
			"Legacy /api/v1 alias of /v1/inventory.",
			nil, map[string]any{"200": jsonResponse("Capacity per flavor.", map[string]any{"$ref": "#/components/schemas/Inventory"})}),
	}
	paths["/api/v1/whoami"] = map[string]any{
		"get": operationWithDesc("Identity", "who am I", "The caller's server-side identity, exactly as impersonated against the cluster.",
			"Legacy /api/v1 alias of /v1/whoami.",
			nil, map[string]any{"200": jsonResponse("The principal.", map[string]any{"$ref": "#/components/schemas/Principal"})}),
	}

	tags = append(tags,
		map[string]any{"name": "System", "description": "Local platform overview, startable capacity, kind discovery, OpenAPI, and server-side apply.", "x-scope": "Platform"},
		map[string]any{"name": "Auth", "description": "Authentication methods, password login, logout, OIDC PKCE SSO, and edge ext-authz verification.", "x-scope": "Platform"},
		map[string]any{"name": "Volumes", "description": "File operations proxied to per-workspace kp-fileagent.", "x-scope": "Platform"},
		map[string]any{"name": "Metering", "description": "Physical usage metering outbox and exact-decimal aggregations.", "x-scope": "Platform"},
		map[string]any{"name": "Identity", "description": "Caller principal, RBAC groups, and workspace role resolution (/whoami).", "x-scope": "Platform"},
		map[string]any{"name": "STS", "description": "Short-lived Ed25519 data-plane tokens and public RFC 8037 JWKS.", "x-scope": "Platform"},
	)
	sort.Slice(tags, func(i, j int) bool {
		ni, _ := tags[i]["name"].(string)
		nj, _ := tags[j]["name"].(string)
		return ni < nj
	})

	tagGroups := buildTagGroups(moduleTags, unknownModules)

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "kubeport apiserver",
			"version":     version,
			"description": "Stateless single-cluster REST-only control plane API. External callers integrate strictly through kp-apiserver REST endpoints; Kubernetes API servers and operators are never exposed externally.",
		},
		"servers":     []any{map[string]any{"url": "/"}},
		"security":    []any{map[string][]string{"bearer": {}}},
		"paths":       paths,
		"tags":        tags,
		"x-tagGroups": tagGroups,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearer": map[string]any{
					"type":        "http",
					"scheme":      "bearer",
					"description": "An API key (kp_sk_...), a session token (kp_sess_...) from /v1/auth/login, or a trusted delegated JWT.",
				},
			},
			"schemas": componentSchemas(),
		},
	}
}

type tagGroupSpec struct {
	Name         string
	Description  string
	Modules      []string
	PlatformTags []string
}

var domainTagGroups = []tagGroupSpec{
	{
		Name:         "Platform & System",
		Description:  "Health probes, build version, kind discovery, OpenAPI schema, server-side apply, cluster/workspace overview, capacity inventory, and caller identity.",
		PlatformTags: []string{"System", "Identity"},
	},
	{
		Name:         "Authentication & STS",
		Description:  "Authentication method discovery, password login, OIDC PKCE SSO, edge forward-auth verification, and Ed25519 STS data-plane token minting.",
		PlatformTags: []string{"Auth", "STS"},
	},
	{
		Name:        "Workspace & Tenancy",
		Description: "Multi-tenant Workspace boundaries, compute InstanceTypes, ResourcePools, SSHKeys, and Kueue Queues.",
		Modules:     []string{"workspace"},
	},
	{
		Name:        "Interactive Dev Machines",
		Description: "GPU/CPU AI development environments (DevBox) with SSH access, persistent root disks, and live image commits.",
		Modules:     []string{"devbox"},
	},
	{
		Name:        "Training & Benchmarks",
		Description: "Distributed training jobs (DDP/MPI/Ray/Torchrun), multi-job groups/sweeps, and fabric/model benchmark suites.",
		Modules:     []string{"train"},
	},
	{
		Name:        "Inference & Serving",
		Description: "Scalable single-node and distributed model inference deployments with autoscaling and progressive rollouts.",
		Modules:     []string{"infer"},
	},
	{
		Name:        "RL & Sandboxes",
		Description: "Reinforcement learning orchestration (rollout + env + trainer) and warm-pooled isolated code-execution sandboxes.",
		Modules:     []string{"rl", "sandbox"},
	},
	{
		Name:        "Images & Registries",
		Description: "Curated ClusterImages, OCI registries, workspace repositories, and BuildKit/Snapshot ImageBuilds.",
		Modules:     []string{"image"},
	},
	{
		Name:         "Storage & Volumes",
		Description:  "Cloud block disks, shared parallel volumes, public datasets, object storage mounts, and kp-fileagent file transfer.",
		Modules:      []string{"storage"},
		PlatformTags: []string{"Volumes"},
	},
	{
		Name:        "Model & Dataset Catalog",
		Description: "Versioned AI models and datasets synced from HuggingFace, S3, OCI, or SharedVolumes.",
		Modules:     []string{"catalog"},
	},
	{
		Name:        "Gateway & Network",
		Description: "Shared/Dedicated SSH & HTTP gateways, L7 GatewayRoutes, and workspace NetworkAccessPolicies.",
		Modules:     []string{"gateway"},
	},
	{
		Name:         "Metering & Usage",
		Description:  "Exact-decimal physical resource usage aggregations, outbox records, and raw UsageRecord CRDs.",
		PlatformTags: []string{"Metering"},
		Modules:      []string{"metering"},
	},
}

func isKnownModule(mod string) bool {
	for i := range domainTagGroups {
		for _, m := range domainTagGroups[i].Modules {
			if m == mod {
				return true
			}
		}
	}
	return false
}

func buildTagGroups(moduleTags map[string][]string, unknownModules []string) []map[string]any {
	groups := make([]map[string]any, 0, len(domainTagGroups)+1)
	for i := range domainTagGroups {
		spec := &domainTagGroups[i]
		tagList := make([]string, 0, len(spec.PlatformTags)+6)
		tagList = append(tagList, spec.PlatformTags...)
		for _, mod := range spec.Modules {
			tagList = append(tagList, moduleTags[mod]...)
		}
		if len(tagList) == 0 {
			continue
		}
		groups = append(groups, map[string]any{
			"name":        spec.Name,
			"description": spec.Description,
			"tags":        tagList,
		})
	}
	if len(unknownModules) > 0 {
		sort.Strings(unknownModules)
		var extra []string
		for _, mod := range unknownModules {
			extra = append(extra, moduleTags[mod]...)
		}
		if len(extra) > 0 {
			groups = append(groups, map[string]any{
				"name":        "Other Resources",
				"description": "Additional resource kinds registered in pkg/kinds.",
				"tags":        extra,
			})
		}
	}
	return groups
}

func kindTagDescription(k *kinds.Kind, scopeLabel string) string {
	desc := scopeLabel + " resource (" + k.Group + "/" + k.Version + ", plural `" + k.Plural + "`)."
	if len(k.Aliases) > 0 {
		desc += " Aliases: " + joinComma(k.Aliases) + "."
	}
	return desc
}

func joinComma(items []string) string {
	out := ""
	for i, s := range items {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

func kindActionDescription(kind string) string {
	base := "Invoke a named lifecycle or control action on one " + kind + "."
	switch kind {
	case "DevBox":
		return base + " Supports :stop/:suspend/:freeze, :start/:resume/:unsuspend/:unfreeze, :resize ({\"instanceType\":\"...\"}), and :commitImage/:commit ({\"targetImage\":\"...\"})."
	case "SandboxClaim":
		return base + " Supports :exec ({\"command\":[\"sh\",\"-c\",\"...\"]}), :upload (tar stream), :download (GET ?path=...), and :release."
	case "InferService":
		return base + " Supports :scale ({\"replicas\":N}), :rollout ({\"image\":\"...\"}), :pause, and :unpause."
	case "TrainJob", "TrainJobGroup", "RLJob":
		return base + " Supports :stop/:suspend/:freeze and :start/:resume/:unsuspend/:unfreeze (optional {\"reason\":\"...\"})."
	case "Workspace":
		return base + " Supports :suspend/:freeze and :resume/:unsuspend/:unfreeze to freeze or restore workspace workloads."
	case "SSHGateway", "HTTPGateway", "GatewayRoute", "SSHRoute", "NetworkAccessPolicy":
		return base + " Supports :enable and :disable."
	default:
		return base + " Standard actions apply a declarative spec merge patch under the caller's RBAC identity."
	}
}

func actionParamForKind(kind string) map[string]any {
	desc := "named action: stop, suspend, freeze, start, resume, unsuspend, unfreeze, pause, unpause, scale, rollout, resize, release, enable, disable"
	switch kind {
	case "DevBox":
		desc = "DevBox action: stop, suspend, freeze, start, resume, unsuspend, unfreeze, resize, commitImage, commit"
	case "SandboxClaim":
		desc = "SandboxClaim action: exec, upload, download, release"
	case "InferService":
		desc = "InferService action: scale, rollout, pause, unpause, stop, start, suspend, resume"
	}
	return map[string]any{
		"name":        "action",
		"in":          "path",
		"required":    true,
		"description": desc,
		"schema":      map[string]any{"type": "string"},
	}
}

func actionBodySchema(kind string) map[string]any {
	props := map[string]any{
		"reason": map[string]any{"type": "string", "description": "optional suspension reason recorded in annotations (for :stop/:suspend/:freeze)"},
	}
	var example map[string]any
	switch kind {
	case "DevBox":
		props["instanceType"] = map[string]any{"type": "string", "description": "target InstanceType flavor (for :resize)"}
		props["resourcePool"] = map[string]any{"type": "string", "description": "optional ResourcePool override (for :resize)"}
		props["targetImage"] = map[string]any{"type": "string", "description": "destination OCI image reference (for :commitImage)"}
		props["repository"] = map[string]any{"type": "string", "description": "optional ImageRepository name (for :commitImage)"}
		example = map[string]any{"reason": "idle maintenance"}
	case "InferService":
		props["replicas"] = map[string]any{"type": "integer", "description": "desired replica count (for :scale)"}
		props["image"] = map[string]any{"type": "string", "description": "new serving container image (for :rollout)"}
		props["strategy"] = map[string]any{"type": "string", "description": "optional rollout strategy (for :rollout)"}
		props["canaryTrafficPercent"] = map[string]any{"type": "integer", "description": "optional canary weight percent (for :rollout)"}
		example = map[string]any{"replicas": 2}
	case "SandboxClaim":
		props["command"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "command argv to execute (for :exec)"}
		props["container"] = map[string]any{"type": "string", "description": "optional target container name (for :exec)"}
		example = map[string]any{"command": []string{"python3", "-c", "print('ok')"}}
	default:
		example = map[string]any{}
	}
	return map[string]any{
		"type":       "object",
		"properties": props,
		"example":    example,
	}
}

func componentSchemas() map[string]any {
	out := map[string]any{
		"Error": map[string]any{
			"type":     "object",
			"required": []string{"code", "message"},
			"properties": map[string]any{
				"code":      map[string]any{"type": "string"},
				"message":   map[string]any{"type": "string"},
				"hint":      map[string]any{"type": "string"},
				"retryable": map[string]any{"type": "boolean"},
			},
		},
		"Principal": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"principal":      map[string]any{"type": "string", "description": "user@org, the impersonated identity"},
				"user":           map[string]any{"type": "string"},
				"keyID":          map[string]any{"type": "string"},
				"platformAdmin":  map[string]any{"type": "boolean"},
				"groups":         map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"workspaces":     map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"workspaceRoles": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}, "description": "effective member roles keyed by workspace name"},
			},
		},
		"SystemOverview": map[string]any{
			"type":     "object",
			"required": []string{"cluster"},
			"properties": map[string]any{
				"cluster": map[string]any{
					"type":     "object",
					"required": []string{"name", "displayName", "region", "phase", "ready"},
					"properties": map[string]any{
						"name":                map[string]any{"type": "string"},
						"displayName":         map[string]any{"type": "string"},
						"region":              map[string]any{"type": "string"},
						"phase":               map[string]any{"type": "string"},
						"kubernetesVersion":   map[string]any{"type": "string"},
						"enabledCapabilities": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
						"ready":               map[string]any{"type": "boolean"},
					},
				},
				"pods": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"running": map[string]any{"type": "integer"},
						"total":   map[string]any{"type": "integer"},
					},
				},
			},
		},
		"Inventory": map[string]any{
			"type":     "object",
			"required": []string{"synced", "availability"},
			"properties": map[string]any{
				"cluster": map[string]any{"type": "string"},
				"synced":  map[string]any{"type": "boolean"},
				"error":   map[string]any{"type": "string"},
				"availability": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"pool":      map[string]any{"type": "string"},
							"flavor":    map[string]any{"type": "string"},
							"gpus":      map[string]any{"type": "integer"},
							"gpuType":   map[string]any{"type": "string"},
							"freeGPU":   map[string]any{"type": "integer"},
							"startable": map[string]any{"type": "integer"},
						},
					},
				},
			},
		},
		"MeteringRecord": map[string]any{
			"type":     "object",
			"required": []string{"id", "workspace", "cluster", "metric", "quantity"},
			"properties": map[string]any{
				"id":             map[string]any{"type": "string"},
				"workspace":      map[string]any{"type": "string"},
				"cluster":        map[string]any{"type": "string"},
				"workloadUid":    map[string]any{"type": "string"},
				"workloadKind":   map[string]any{"type": "string"},
				"instanceType":   map[string]any{"type": "string"},
				"resourceType":   map[string]any{"type": "string"},
				"metric":         map[string]any{"type": "string"},
				"quantity":       map[string]any{"type": "string", "description": "exact decimal physical usage quantity (pricing-free for Layer 3 outbox)"},
				"usageSeconds":   map[string]any{"type": "integer"},
				"externalLabels": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"windowStart":    map[string]any{"type": "string", "format": "date-time"},
				"windowEnd":      map[string]any{"type": "string", "format": "date-time"},
				"createdAt":      map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"MeteringPage": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items":           map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/MeteringRecord"}},
				"next_page_token": map[string]any{"type": "string"},
				"total_size":      map[string]any{"type": "integer"},
			},
		},
	}
	// One schema per kind, from the same catalog `kpctl schema` prints.
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		props := map[string]any{
			"apiVersion": map[string]any{"type": "string"},
			"kind":       map[string]any{"type": "string"},
			"metadata":   map[string]any{"$ref": "#/components/schemas/ObjectMeta"},
			"spec":       map[string]any{"type": "object", "description": "see /api/v1/kinds and `kpctl schema " + k.Name + "`"},
			"status":     map[string]any{"type": "object"},
		}
		required := []string{"metadata"}
		entry, ok := schema.Lookup(k.Kind)
		if !ok {
			entry, ok = schema.Lookup(k.Name)
		}
		if ok {
			fields := map[string]any{}
			specRequired := []string{}
			for field, doc := range entry.Spec {
				fields[field] = fieldSchema(doc)
				if doc.Required {
					specRequired = append(specRequired, field)
				}
			}
			specSchema := map[string]any{"type": "object", "properties": fields}
			if len(specRequired) > 0 {
				sort.Strings(specRequired)
				specSchema["required"] = specRequired
			}
			props["spec"] = specSchema
			required = append(required, "spec")
		}
		kindSchema := map[string]any{"type": "object", "required": required, "properties": props}
		if ok && entry.Example != nil {
			kindSchema["example"] = entry.Example
		}
		out[k.Kind] = kindSchema
	}
	out["ObjectMeta"] = map[string]any{
		"type":     "object",
		"required": []string{"name"},
		"properties": map[string]any{
			"name":              map[string]any{"type": "string"},
			"namespace":         map[string]any{"type": "string"},
			"labels":            map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			"annotations":       map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
			"creationTimestamp": map[string]any{"type": "string", "format": "date-time"},
		},
	}
	return out
}

// fieldSchema maps a catalog FieldDoc onto a valid JSON Schema 2020-12 property.
func fieldSchema(d schema.FieldDoc) map[string]any {
	var s map[string]any
	switch d.Type {
	case "[]string":
		items := map[string]any{"type": "string"}
		if len(d.Enum) > 0 {
			items["enum"] = d.Enum
		}
		s = map[string]any{"type": "array", "items": items}
	case "[]integer":
		s = map[string]any{"type": "array", "items": map[string]any{"type": "integer"}}
	case "[]object":
		s = map[string]any{"type": "array", "items": map[string]any{"type": "object"}}
	case "map[string]string":
		s = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}}
	default:
		s = map[string]any{"type": d.Type}
		if len(d.Enum) > 0 {
			s["enum"] = d.Enum
		}
	}
	if d.Note != "" {
		s["description"] = d.Note
	}
	return s
}

func refOrNil(ref string) map[string]any { return map[string]any{"$ref": ref} }

func operationWithDesc(kind, id, summary, description string, params []any, responses map[string]any, body ...map[string]any) map[string]any {
	op := map[string]any{
		"operationId": id,
		"summary":     summary,
		"tags":        []string{kind},
		"responses":   responses,
	}
	if description != "" {
		op["description"] = description
	}
	if len(params) > 0 {
		op["parameters"] = params
	}
	if len(body) > 0 && body[0] != nil {
		op["requestBody"] = map[string]any{
			"required": true,
			"content":  map[string]any{"application/json": map[string]any{"schema": body[0]}},
		}
	}
	return op
}

func actionOperation(kind, id, summary, description string, params []any, responses, body map[string]any) map[string]any {
	op := operationWithDesc(kind, id, summary, description, params, responses)
	if body != nil {
		op["requestBody"] = map[string]any{
			"required": false,
			"content":  map[string]any{"application/json": map[string]any{"schema": body}},
		}
	}
	return op
}

func bodyRef(kind *string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + *kind}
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
	return map[string]any{"name": name, "in": "query", "required": false,
		"description": description, "schema": map[string]any{"type": "string"}}
}

func workspaceParam(needed bool) map[string]any {
	return map[string]any{"name": HeaderWorkspace, "in": "header", "required": needed,
		"description": "tenant workspace for a namespaced kind",
		"schema":      map[string]any{"type": "string"}}
}

func nameParam() map[string]any {
	return map[string]any{"name": "name", "in": "path", "required": true,
		"schema": map[string]any{"type": "string"}}
}

func workspacePathParam() map[string]any {
	return map[string]any{"name": "workspace", "in": "path", "required": true,
		"description": "global tenant workspace name",
		"schema":      map[string]any{"type": "string"}}
}

func idempotencyKeyParam() map[string]any {
	return map[string]any{"name": "Idempotency-Key", "in": "header", "required": false,
		"description": "client-generated idempotency token (24h replay/conflict window)",
		"schema":      map[string]any{"type": "string"}}
}
