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
	"strings"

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
		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/workspaces/{workspace}/" + k.Plural
		}
		ref := "#/components/schemas/" + k.Kind
		scopeLabel := "Cluster-scoped"
		if k.Namespaced {
			scopeLabel = "Workspace-scoped"
		}

		listSchema := map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{"type": "array", "items": refOrNil(ref)},
				"total": map[string]any{"type": "integer"},
			},
		}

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
			v1ListParams = append(v1ListParams, queryParam("scope", `filter compatible workload scope ("devbox" | "train" | "infer" | "rl" | "sandbox")`))
		}
		v1ItemParams = append(v1ItemParams, nameParam())
		v1PostParams = append(v1PostParams, idempotencyKeyParam())

		paths[v1Base] = map[string]any{
			"get": operationWithDesc(k.Kind, "v1 list "+k.Plural, "List "+k.Plural+" via the canonical /v1 REST API.",
				"Canonical Google AIP list endpoint for "+k.Kind+" ("+scopeLabel+", "+k.Group+"/"+k.Version+"). Defaults to view=summary; pass view=full for complete CRD status and spec payloads, plus kubectl-style labelSelector filtering.",
				v1ListParams, map[string]any{"200": jsonResponse("A page of objects.", listSchema)}),
			"post": operationWithDesc(k.Kind, "v1 create "+k.Plural, "Create one "+k.Kind+" via the canonical /v1 REST API. Honors Idempotency-Key (24h replay/conflict).",
				"Canonical Google AIP create endpoint for "+k.Kind+". Validates physical workspace isolation bounds, accepts full CRD manifests or flat JSON shorthands, and honors Idempotency-Key (returns 409 IDEMPOTENCY_CONFLICT if the same key is reused with a different payload).",
				v1PostParams,
				map[string]any{
					"201": jsonResponse("The created object.", map[string]any{"$ref": ref}),
					"409": errorResponse("Conflict or Idempotency-Key payload mismatch."),
				}, createBodyRef(&k.Kind)),
		}
		v1DeleteParams := append([]any(nil), v1ItemParams...)
		deleteResponses := map[string]any{
			"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
			"404": errorResponse("No such object."),
		}
		if k.Kind == "Workspace" {
			v1DeleteParams = append(v1DeleteParams, queryParam("force", `"true" to bypass non-empty workspace protection and delete even when resources exist`))
			deleteResponses["409"] = errorResponse("Workspace still contains active resources (pass ?force=true to override).")
		}
		paths[v1Base+"/{name}"] = map[string]any{
			"get": operationWithDesc(k.Kind, "v1 get "+k.Plural, "Read one "+k.Kind+" via the canonical /v1 REST API.",
				"Fetch one "+k.Kind+" object by metadata.name via the canonical /v1 AIP endpoint.",
				v1ItemParams,
				map[string]any{"200": jsonResponse("The object.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}),
			"patch": operationWithDesc(k.Kind, "v1 patch "+k.Plural, "Patch one "+k.Kind+" via the canonical /v1 REST API.",
				"Apply an RFC 7396 JSON/YAML merge patch to one "+k.Kind+" object by metadata.name. Server-managed metadata and status fields are stripped; Workspace patches enforce N+1 cluster capacity headroom before persisting.",
				append(append([]any(nil), v1ItemParams...), idempotencyKeyParam()),
				map[string]any{
					"200": jsonResponse("The patched object.", map[string]any{"$ref": ref}),
					"400": errorResponse("Invalid merge patch payload."),
					"404": errorResponse("No such object."),
					"409": errorResponse("Capacity, quota, or Idempotency-Key conflict."),
				}, patchBodyRef(&k.Kind)),
			"delete": operationWithDesc(k.Kind, "v1 delete "+k.Plural, "Delete one "+k.Kind+" via the canonical /v1 REST API.",
				"Delete one "+k.Kind+" object by metadata.name via the canonical /v1 AIP endpoint. Returns deleted=false with reason=NotFound when already absent.",
				v1DeleteParams,
				deleteResponses),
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
				"Stream a tar archive from the container filesystem of the Sandbox bound to this SandboxClaim via /v1. Set {action} to \"download\" and pass ?path=/path/inside/sandbox.",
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
			v1LogParams := append(append([]any(nil), v1ItemParams...), logParams...)
			if k.Kind == "InferService" {
				v1LogParams = append(v1LogParams,
					queryParam("pod", "filter to a specific InferService pod name"),
					queryParam("replica", "filter to a 0-based replica index"),
					queryParam("role", "filter disaggregated P/D role (prefill | decode)"),
					queryParam("canary", `"true" to select canary-track pod logs`),
				)
				paths[v1Base+"/{name}/instances"] = map[string]any{
					"get": operationWithDesc(k.Kind, "v1 list instances for "+k.Plural, "List serving pods and isolation/rollout metadata for one InferService.",
						"Lists active serving pods owned by this InferService along with phase, readiness, serving/isolated state, revision, track, role, restarts, node, and podIP.",
						v1ItemParams, map[string]any{"200": jsonResponse("Serving instance list.", map[string]any{"type": "object"})}),
				}
			}
			logResp := map[string]any{"200": map[string]any{"description": "Plain-text pod log stream.", "content": map[string]any{"text/plain": map[string]any{"schema": map[string]any{"type": "string"}}}}}
			paths[v1Base+"/{name}/logs"] = map[string]any{
				"get": operationWithDesc(k.Kind, "v1 stream logs for "+k.Plural, "Stream pod logs for one "+k.Kind+" via /v1.",
					"Canonical /v1 endpoint to stream stdout/stderr logs from the primary workload pod of this "+k.Kind+". Use follow=true for chunked live streaming and tailLines to bound initial history.",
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
			"audience":    map[string]any{"type": "string", "description": "intended edge service audience, e.g. ssh-gateway, infer-gateway"},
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
	kindsOp := operationWithDesc("System", "list kinds", "List every addressable resource kind supported by kp-apiserver.",
		"Returns the authoritative registry of addressable CRDs (name, kind, group, version, plural, scope, aliases) without requiring raw K8s discovery.",
		nil, map[string]any{"200": jsonResponse("Kind metadata list.", map[string]any{"type": "object"})})
	paths["/v1/kinds"] = map[string]any{"get": kindsOp}
	openAPIOp := operationWithDesc("System", "openapi schema", "OpenAPI 3.1 document describing every endpoint and CRD schema.",
		"Generates the live OpenAPI 3.1 specification (with JSON Schema 2020-12 definitions and x-tagGroups) directly from pkg/kinds and pkg/schema.",
		nil, map[string]any{"200": jsonResponse("OpenAPI JSON specification.", map[string]any{"type": "object"})})
	paths["/v1/openapi.json"] = map[string]any{"get": openAPIOp}

	authVerifyOp := operationWithDesc("Auth", "verify auth", "Edge Gateway API ext-authz callback validating API keys, trusted JWTs, or STS JWTs.",
		"Stateless forward-auth endpoint used by Envoy SecurityPolicy / Gateway API routes. Validates Authorization Bearer or X-Api-Key credentials, checks optional workspace membership, and emits identity response headers (X-Kubeport-User, X-Kubeport-Workspace).",
		[]any{queryParam("workspace", "optional workspace scope override")},
		map[string]any{
			"200": jsonResponse("Authenticated identity and role headers.", map[string]any{"type": "object"}),
			"401": errorResponse("Missing or invalid credentials."),
			"403": errorResponse("Caller is not authorized for the requested workspace."),
		})
	paths["/v1/auth/verify"] = map[string]any{"get": authVerifyOp, "post": authVerifyOp}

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
	applyOp := operationWithDesc("System", "server-side apply", "Server-side apply one YAML or JSON resource manifest.",
		"Strips status and server-managed metadata fields, enforces workspace spec binding and pool/volume physical isolation, and submits a Kubernetes Server-Side Apply patch (also accepts raw YAML/JSON body directly). Pass ?dryRun=true to validate without persisting.",
		[]any{queryParam("workspace", "optional workspace override"), queryParam("dryRun", `"true" to run server-side dry-run validation without persisting`), idempotencyKeyParam()},
		map[string]any{
			"200": jsonResponse("Apply result (created or configured).", map[string]any{"type": "object"}),
			"400": errorResponse("Invalid manifest."),
		}, applyBody)
	paths["/v1/apply"] = map[string]any{"post": applyOp}

	wsOverviewOp := operationWithDesc("System", "workspace overview", "Read quota and per-kind object counts for one workspace.",
		"Aggregates live object counts across all namespaced kubeport kinds inside the target workspace namespace.",
		[]any{workspacePathParam()},
		map[string]any{"200": jsonResponse("Workspace overview.", map[string]any{"type": "object"})})
	paths["/v1/workspaces/{workspace}/overview"] = map[string]any{"get": wsOverviewOp}

	wsCapacityOp := operationWithDesc("System", "workspace capacity", "Read a workspace's logical GPU guarantees and cluster capacity headroom.",
		"Joins the cached Workspace computeQuotas/spotQuota with live on-demand, tidal, and IaaS spot ResourcePool headroom.",
		[]any{workspacePathParam()},
		map[string]any{
			"200": jsonResponse("Workspace capacity view.", map[string]any{"type": "object"}),
			"404": errorResponse("Workspace not found in cluster inventory."),
		})
	paths["/v1/workspaces/{workspace}/capacity"] = map[string]any{"get": wsCapacityOp}

	stsOp := operationWithDesc("STS", "issue sts token", "Mint a short-lived Ed25519 JWT bounded to the caller's workspace.",
		"Issues an EdDSA (Ed25519) JWT scoped to one workspace/cluster and audience for direct data-plane connections (SSH gateway, inference gateway, volume/sandbox endpoints).",
		nil,
		map[string]any{
			"200": jsonResponse("Signed STS JWT and expiry.", map[string]any{"type": "object"}),
			"403": errorResponse("Requested workspace exceeds caller scope."),
		}, stsTokenBody)
	paths["/v1/sts/token"] = map[string]any{"post": stsOp}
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
	paths["/v1/volumes/{volume}/fs/{action}"] = map[string]any{
		"get": operationWithDesc("Volumes", "list or read volume files", "Relay ls or cat against the workspace's kp-fileagent service.",
			"Proxies directory listings (action=ls) or file/tar reads (action=cat) inside a SharedVolume via the workspace kp-fileagent pod. Select workspace via X-Kubeport-Workspace header or ?workspace=.",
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
	v1VolumeFSParams := []any{
		workspacePathParam(),
		map[string]any{"name": "volume", "in": "path", "required": true, "schema": map[string]any{"type": "string"}},
		map[string]any{"name": "action", "in": "path", "required": true, "schema": map[string]any{"type": "string", "enum": []string{"ls", "cat", "put"}}},
		queryParam("path", "target path inside the SharedVolume"),
	}
	paths["/v1/workspaces/{workspace}/volumes/{volume}/fs/{action}"] = map[string]any{
		"get": operationWithDesc("Volumes", "v1 list or read workspace volume files", "Relay ls or cat against the workspace's kp-fileagent service.",
			"Canonical workspace-scoped AIP endpoint proxying directory listings (action=ls) or file/tar reads (action=cat) inside a SharedVolume via kp-fileagent.",
			v1VolumeFSParams,
			map[string]any{"200": jsonResponse("Directory listing or file tar stream.", map[string]any{"type": "object"})}),
		"put": operationWithDesc("Volumes", "v1 upload archive into workspace volume", "Extract a tar archive into a workspace SharedVolume directory via kp-fileagent.",
			"Canonical workspace-scoped AIP endpoint streaming a tar archive body into a SharedVolume directory via kp-fileagent (action=put).",
			v1VolumeFSParams,
			map[string]any{"200": jsonResponse("Upload status.", map[string]any{"type": "object"})}),
		"post": operationWithDesc("Volumes", "v1 upload archive into workspace volume (POST)", "Extract a tar archive into a workspace SharedVolume directory via kp-fileagent.",
			"POST alias for uploading/extracting a tar archive into a workspace SharedVolume directory via kp-fileagent.",
			v1VolumeFSParams,
			map[string]any{"200": jsonResponse("Upload status.", map[string]any{"type": "object"})}),
	}
	paths["/v1/overview"] = map[string]any{
		"get": operationWithDesc("System", "v1 get overview", "Single-cluster platform overview, local cluster health, and running pod counts.",
			"Returns local cluster identity, discovered Kubernetes version, readiness phase, and live running/total pod counts scoped to the caller.",
			nil, map[string]any{"200": jsonResponse("System overview.", map[string]any{"$ref": "#/components/schemas/SystemOverview"})}),
	}
	paths["/v1/inventory"] = map[string]any{
		"get": operationWithDesc("System", "v1 startable capacity", "Per-flavor startable counts, from the in-memory inventory cache.",
			"Reads the SharedInformer inventory cache (InstanceType + ResourcePool + Workspace) to report real discrete startable instance slots per flavor, optionally filtered by ?workspace=, ?resourcePool= (alias ?pool=).",
			[]any{
				queryParam("workspace", "optional Workspace name to intersect discrete physical capacity with logical quota headroom"),
				queryParam("resourcePool", "optional ResourcePool name filter"),
				queryParam("pool", "alias for resourcePool"),
			},
			map[string]any{"200": jsonResponse("Capacity per flavor.", map[string]any{"$ref": "#/components/schemas/Inventory"})}),
	}
	paths["/v1/whoami"] = map[string]any{
		"get": operationWithDesc("Identity", "v1 who am I", "The caller's authenticated identity.",
			"Resolves the caller's bearer token into its user, optional keyID, and formatted principal.",
			nil, map[string]any{"200": jsonResponse("The principal.", map[string]any{"$ref": "#/components/schemas/Principal"})}),
	}

	tags = append(tags,
		map[string]any{"name": "System", "description": "Local platform overview, startable capacity, kind discovery, OpenAPI, and server-side apply.", "x-scope": "Platform"},
		map[string]any{"name": "Auth", "description": "Edge ext-authz verification for API keys, trusted delegated JWTs, and STS JWTs.", "x-scope": "Platform"},
		map[string]any{"name": "Volumes", "description": "File operations proxied to per-workspace kp-fileagent.", "x-scope": "Platform"},
		map[string]any{"name": "Metering", "description": "Physical usage metering outbox and exact-decimal aggregations.", "x-scope": "Platform"},
		map[string]any{"name": "Identity", "description": "Caller principal resolution (/whoami).", "x-scope": "Platform"},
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
					"description": "An API key (kp_sk_...) or a trusted delegated Bearer JWT.",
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
		Description:  "Edge forward-auth verification and Ed25519 STS data-plane token minting.",
		PlatformTags: []string{"Auth", "STS"},
	},
	{
		Name:        "Workspace & Tenancy",
		Description: "Multi-tenant Workspace boundaries, compute InstanceTypes, ResourcePools, and Kueue-projected workspace queues.",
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
		return base + " Supports :scale, :rollout, :pause, :unpause, :promote, :rollback, :exec, :recreateInstance, :isolateInstance, and :unisolateInstance."
	case "TrainJob":
		return base + " Supports :stop/:suspend/:freeze, :start/:resume/:unsuspend/:unfreeze (optional {\"reason\":\"...\"}), :exec ({\"rank\":0,\"command\":[\"...\"]}), and :dumpStacks ({\"ranks\":[0],\"timeoutSeconds\":15})."
	case "TrainJobGroup", "RLJob":
		return base + " Supports :stop/:suspend/:freeze and :start/:resume/:unsuspend/:unfreeze (optional {\"reason\":\"...\"})."
	case "Workspace":
		return base + " Supports :suspend/:freeze and :resume/:unsuspend/:unfreeze to freeze or restore workspace workloads."
	case "SSHGateway", "HTTPGateway", "GatewayRoute", "SSHRoute", "NetworkAccessPolicy":
		return base + " Supports :enable and :disable."
	default:
		return base + " Standard actions apply a declarative spec merge patch against the cluster resource."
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
		desc = "InferService action: scale, rollout, pause, unpause, promote, rollback, exec, recreateInstance, isolateInstance, unisolateInstance"
	case "TrainJob":
		desc = "TrainJob action: stop, suspend, freeze, start, resume, unsuspend, unfreeze, exec, dumpStacks"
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
		props["revision"] = map[string]any{"type": "string", "description": "target revision hash or number (for :promote or :rollback)"}
		props["pod"] = map[string]any{"type": "string", "description": "target serving pod name (for :exec, :recreateInstance, :isolateInstance, :unisolateInstance)"}
		props["replica"] = map[string]any{"type": "integer", "description": "0-based replica index (for :exec or :recreateInstance)"}
		props["role"] = map[string]any{"type": "string", "description": "disaggregated P/D role prefill | decode (for :exec)"}
		props["canary"] = map[string]any{"type": "boolean", "description": "target canary track pod (for :exec)"}
		props["command"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "command argv to execute (for :exec)"}
		props["container"] = map[string]any{"type": "string", "description": "optional target container name (for :exec)"}
		example = map[string]any{"replicas": 2}
	case "SandboxClaim":
		props["command"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "command argv to execute (for :exec)"}
		props["container"] = map[string]any{"type": "string", "description": "optional target container name (for :exec)"}
		example = map[string]any{"command": []string{"python3", "-c", "print('ok')"}}
	case "TrainJob":
		props["command"] = map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "command argv to execute (for :exec or custom :dumpStacks)"}
		props["container"] = map[string]any{"type": "string", "description": "optional target container name (for :exec or :dumpStacks)"}
		props["rank"] = map[string]any{"type": "integer", "description": "0-based worker rank (for :exec)"}
		props["ranks"] = map[string]any{"type": "array", "items": map[string]any{"type": "integer"}, "description": "worker ranks to dump (empty means all ranks, for :dumpStacks)"}
		props["timeoutSeconds"] = map[string]any{"type": "integer", "description": "per-rank timeout seconds (for :dumpStacks)"}
		example = map[string]any{"timeoutSeconds": 15}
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
				"principal": map[string]any{"type": "string", "description": "formatted caller identifier (user or user@keyID)"},
				"user":      map[string]any{"type": "string"},
				"keyID":     map[string]any{"type": "string"},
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
						"name":              map[string]any{"type": "string"},
						"displayName":       map[string]any{"type": "string"},
						"region":            map[string]any{"type": "string"},
						"phase":             map[string]any{"type": "string"},
						"kubernetesVersion": map[string]any{"type": "string"},
						"ready":             map[string]any{"type": "boolean"},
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
							"cluster":              map[string]any{"type": "string"},
							"pool":                 map[string]any{"type": "string"},
							"flavor":               map[string]any{"type": "string"},
							"gpus":                 map[string]any{"type": "integer"},
							"gpuType":              map[string]any{"type": "string"},
							"freeGPU":              map[string]any{"type": "integer"},
							"startable":            map[string]any{"type": "integer"},
							"reclaimableStartable": map[string]any{"type": "integer"},
							"fragmented":           map[string]any{"type": "boolean"},
							"availabilityKind":     map[string]any{"type": "string"},
							"availabilityState":    map[string]any{"type": "string"},
							"nextTransitionAt":     map[string]any{"type": "string"},
						},
					},
				},
				"instanceTypes": map[string]any{
					"type": "array",
					"items": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"cluster":              map[string]any{"type": "string"},
							"flavor":               map[string]any{"type": "string"},
							"hardwareFamily":       map[string]any{"type": "string"},
							"gpus":                 map[string]any{"type": "integer"},
							"gpuType":              map[string]any{"type": "string"},
							"rdma":                 map[string]any{"type": "boolean"},
							"freeGPU":              map[string]any{"type": "integer"},
							"reclaimableSpotGPU":   map[string]any{"type": "integer"},
							"physicalStartable":    map[string]any{"type": "integer"},
							"reclaimableStartable": map[string]any{"type": "integer"},
							"quotaRemainingGPUs":   map[string]any{"type": "integer"},
							"quotaCeilingGPUs":     map[string]any{"type": "integer"},
							"startable":            map[string]any{"type": "integer"},
							"state":                map[string]any{"type": "string"},
							"reason":               map[string]any{"type": "string"},
						},
					},
				},
			},
		},
		"MeteringRecord": map[string]any{
			"type":     "object",
			"required": []string{"id", "workspace", "cluster", "metric", "quantity"},
			"properties": map[string]any{
				"id":                 map[string]any{"type": "string"},
				"workspace":          map[string]any{"type": "string"},
				"cluster":            map[string]any{"type": "string"},
				"workloadName":       map[string]any{"type": "string"},
				"workloadKind":       map[string]any{"type": "string"},
				"instanceType":       map[string]any{"type": "string"},
				"resourceType":       map[string]any{"type": "string"},
				"resourcePool":       map[string]any{"type": "string"},
				"queueClass":         map[string]any{"type": "string"},
				"actualProvisioning": map[string]any{"type": "string"},
				"billingMode":        map[string]any{"type": "string"},
				"metric":             map[string]any{"type": "string"},
				"quantity":           map[string]any{"type": "string", "description": "exact decimal physical usage quantity (pricing-free for Layer 3 outbox)"},
				"usageSeconds":       map[string]any{"type": "integer"},
				"externalLabels":     map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"windowStart":        map[string]any{"type": "string", "format": "date-time"},
				"windowEnd":          map[string]any{"type": "string", "format": "date-time"},
				"createdAt":          map[string]any{"type": "string", "format": "date-time"},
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
			"spec":       map[string]any{"type": "object", "description": "see /v1/kinds and `kpctl schema " + k.Name + "`"},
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
			createFields := map[string]any{
				"name": map[string]any{"type": "string", "description": "resource name (DNS-1123 label; maps to metadata.name)"},
			}
			createRequired := []string{"name"}
			patchSpecFields := map[string]any{}
			for field, doc := range entry.Spec {
				fs := fieldSchema(doc)
				fields[field] = fs
				if doc.Required {
					specRequired = append(specRequired, field)
				}
				if k.Namespaced && field == "workspace" {
					continue
				}
				createFields[field] = fs
				patchSpecFields[field] = fs
				if doc.Required {
					createRequired = append(createRequired, field)
				}
			}
			specSchema := map[string]any{"type": "object", "properties": fields}
			if len(specRequired) > 0 {
				sort.Strings(specRequired)
				specSchema["required"] = specRequired
			}
			props["spec"] = specSchema
			required = append(required, "spec")

			if len(createRequired) > 1 {
				sort.Strings(createRequired[1:])
			}
			out[k.Kind+"CreateRequest"] = map[string]any{
				"type":       "object",
				"required":   createRequired,
				"properties": createFields,
				"example":    buildCreateExample(k, entry),
			}
			out[k.Kind+"PatchRequest"] = map[string]any{
				"type": "object",
				"properties": map[string]any{
					"metadata": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"labels":      map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
							"annotations": map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
						},
					},
					"spec": map[string]any{
						"type":       "object",
						"properties": patchSpecFields,
					},
				},
				"example": buildPatchExample(k, entry),
			}
		} else {
			out[k.Kind+"CreateRequest"] = map[string]any{
				"type":     "object",
				"required": []string{"name"},
				"properties": map[string]any{
					"name": map[string]any{"type": "string", "description": "resource name (DNS-1123 label; maps to metadata.name)"},
				},
				"example": map[string]any{"name": "example-" + strings.ToLower(k.Kind)},
			}
			out[k.Kind+"PatchRequest"] = map[string]any{
				"type": "object",
				"properties": map[string]any{
					"spec": map[string]any{"type": "object"},
				},
				"example": map[string]any{"spec": map[string]any{}},
			}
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
	case "map[string]integer":
		s = map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "integer"}}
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

func createBodyRef(kind *string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + *kind + "CreateRequest"}
}

func patchBodyRef(kind *string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + *kind + "PatchRequest"}
}

func buildCreateExample(k *kinds.Kind, entry schema.SchemaEntry) map[string]any {
	exName := "example-" + strings.ToLower(k.Kind)
	ex := map[string]any{"name": exName}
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
		for fk, fv := range spec {
			if k.Namespaced && fk == "workspace" {
				continue
			}
			ex[fk] = fv
		}
	}
	return ex
}

func buildPatchExample(k *kinds.Kind, entry schema.SchemaEntry) map[string]any {
	patchSpec := map[string]any{}
	if exMap, ok := entry.Example.(map[string]any); ok {
		if spec, _ := exMap["spec"].(map[string]any); spec != nil {
			for fk, fv := range spec {
				if k.Namespaced && fk == "workspace" {
					continue
				}
				patchSpec[fk] = fv
			}
		}
	}
	if len(patchSpec) == 0 {
		if _, hasDisplayName := entry.Spec["displayName"]; hasDisplayName {
			patchSpec["displayName"] = "Updated " + k.Kind
		}
	}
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
