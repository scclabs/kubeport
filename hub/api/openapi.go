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

// version is the documented API version. It moves with the hub's build only
// when the wire shape changes, which is what a client pinning it expects.
const version = "v1alpha1"

// The semantic API's OpenAPI document.
//
// Generated from the kind table rather than hand-written: every kind the hub
// can address gets the same five operations, so a document that listed them
// by hand would be correct on the day it was written and wrong the day a CRD
// was added. Clients that read it — an agent generating calls, a form
// generator, a type checker — therefore never learn about a kind the hub does
// not serve.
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
	tags := []map[string]string{}

	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		name := "/api/v1/" + k.Plural
		v1Base := "/v1/" + k.Plural
		if k.Namespaced {
			v1Base = "/v1/workspaces/{workspace}/" + k.Plural
		}
		ref := "#/components/schemas/" + k.Kind
		namespaced := k.Namespaced

		paths[name] = map[string]any{
			"get": operation(k.Kind, "list "+k.Plural, "List "+k.Plural+" across the fleet.",
				[]any{
					queryParam("cluster", "read from this cluster only"),
					queryParam("workspace", "read from this tenant workspace only"),
					queryParam("labelSelector", "label selector, as in kubectl"),
					queryParam("view", `response view: "summary" (default) or "full"`),
				}, map[string]any{"200": jsonResponse("A page of objects.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"items": map[string]any{"type": "array", "items": refOrNil(ref)},
						"total": map[string]any{"type": "integer"},
					},
				})}),
			"post": operation(k.Kind, "create "+k.Plural, "Create one "+k.Kind+". Honors Idempotency-Key and scclabs.dev/idempotency-key.",
				[]any{clusterParam(), workspaceParam(namespaced)},
				map[string]any{
					"201": jsonResponse("The created object.", map[string]any{"$ref": ref}),
					"409": errorResponse("An object of that name already exists."),
				}, bodyRef(&k.Kind)),
		}
		paths[name+"/{name}"] = map[string]any{
			"get": operation(k.Kind, "get "+k.Plural, "Read one "+k.Kind+".",
				[]any{nameParam(), clusterParam(), workspaceParam(namespaced)},
				map[string]any{"200": jsonResponse("The object.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}),
			"delete": operation(k.Kind, "delete "+k.Plural, "Delete one "+k.Kind+".",
				[]any{nameParam(), clusterParam(), workspaceParam(namespaced)},
				map[string]any{"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
					"404": errorResponse("No such object.")}),
		}
		paths[name+"/{name}:{action}"] = map[string]any{
			"post": operation(k.Kind, "act on "+k.Plural,
				"Invoke a named action on one "+k.Kind+". The hub only patches spec or status; it never mutates derived resources.",
				[]any{nameParam(), clusterParam(), workspaceParam(namespaced), actionParam()},
				map[string]any{"200": jsonResponse("The object after the action.", map[string]any{"$ref": ref}),
					"404": errorResponse("No such object.")}, optionalBody()),
		}
		v1Params := []any{queryParam("cluster", "target cluster")}
		if k.Namespaced {
			v1Params = append([]any{workspacePathParam()}, v1Params...)
		}
		paths[v1Base] = map[string]any{
			"get": operation(k.Kind, "v1 list "+k.Plural, "List "+k.Plural+" via the canonical /v1 REST API.",
				v1Params, map[string]any{"200": jsonResponse("A page of objects.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"items": map[string]any{"type": "array", "items": refOrNil(ref)},
						"total": map[string]any{"type": "integer"},
					},
				})}),
			"post": operation(k.Kind, "v1 create "+k.Plural, "Create one "+k.Kind+" via the canonical /v1 REST API. Honors Idempotency-Key (24h replay/conflict).",
				append(v1Params, idempotencyKeyParam()),
				map[string]any{
					"201": jsonResponse("The created object.", map[string]any{"$ref": ref}),
					"409": errorResponse("Conflict or Idempotency-Key payload mismatch."),
				}, bodyRef(&k.Kind)),
		}
		tags = append(tags, map[string]string{"name": k.Kind, "description": k.Group + "/" + k.Version})
	}

	jwksOp := operation("STS", "get jwks", "Public Ed25519 JWKS for offline STS JWT verification by spoke data-plane gateways.", nil,
		map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS.", map[string]any{"type": "object"})})
	paths["/.well-known/jwks.json"] = map[string]any{"get": jwksOp}
	paths["/v1/.well-known/jwks.json"] = map[string]any{
		"get": operation("STS", "v1 get jwks", "Public Ed25519 JWKS for offline STS JWT verification by spoke data-plane gateways.", nil,
			map[string]any{"200": jsonResponse("RFC 8037 OKP JWKS.", map[string]any{"type": "object"})}),
	}
	stsTokenBody := map[string]any{
		"type": "object",
		"properties": map[string]any{
			"audience":    map[string]any{"type": "string"},
			"cluster":     map[string]any{"type": "string"},
			"workspace":   map[string]any{"type": "string"},
			"scope":       map[string]any{"type": "string"},
			"resource":    map[string]any{"type": "string"},
			"ttl_seconds": map[string]any{"type": "integer"},
		},
	}
	paths["/v1/sts/token"] = map[string]any{
		"post": operation("STS", "issue sts token", "Mint a short-lived Ed25519 JWT bounded to the caller's authorized cluster and workspace.", nil,
			map[string]any{
				"200": jsonResponse("Signed STS JWT and expiry.", map[string]any{"type": "object"}),
				"403": errorResponse("Requested cluster or workspace exceeds caller scope."),
			}, stsTokenBody),
	}
	paths["/v1/iam:mintScopedToken"] = map[string]any{
		"post": operation("STS", "mint scoped token", "Mint a short-lived Ed25519 JWT bounded to the caller's authorized cluster and workspace (AIP alias for /v1/sts/token).", nil,
			map[string]any{
				"200": jsonResponse("Signed STS JWT and expiry.", map[string]any{"type": "object"}),
				"403": errorResponse("Requested cluster or workspace exceeds caller scope."),
			}, stsTokenBody),
	}
	paths["/v1/workspaces/{workspace}/workloads"] = map[string]any{
		"get": operation("Workloads", "list workspace workloads", "Cursor-paginated desired, observed, and archived workloads from the Hub store.",
			[]any{
				workspacePathParam(),
				queryParam("cluster", "filter by cluster"),
				queryParam("kind", "filter by workload kind"),
				queryParam("phase", "filter by phase"),
				queryParam("page_size", "maximum items per page"),
				queryParam("page_token", "opaque cursor from previous response"),
			},
			map[string]any{"200": jsonResponse("A page of workload records.", map[string]any{"type": "object"})}),
	}
	paths["/v1/workspaces/{workspace}/metering"] = map[string]any{
		"get": operation("Metering", "v1 workspace metering", "Exact-decimal usage totals for one workspace across clusters.",
			[]any{workspacePathParam(), queryParam("from", "RFC3339 window start"), queryParam("to", "RFC3339 window end")},
			map[string]any{"200": jsonResponse("Totals and per-cluster split.", map[string]any{"type": "object"})}),
	}
	meteringRecordParams := []any{
		queryParam("workspace", "filter by workspace"),
		queryParam("cluster", "filter by cluster"),
		queryParam("metric", "filter by usage metric (e.g. gpu-hour, cpu-hour, storage-gib-hour)"),
		queryParam("from", "RFC3339 window start"),
		queryParam("to", "RFC3339 window end"),
		queryParam("page_size", "maximum records per page (default 100, max 1000)"),
		queryParam("page_token", "opaque cursor from previous response"),
	}
	paths["/v1/metering/records"] = map[string]any{
		"get": operation("Metering", "v1 list metering records", "Cursor-paginated raw physical metering records with externalLabels (zero pricing fields).",
			meteringRecordParams,
			map[string]any{"200": jsonResponse("A page of pure physical metering records.", map[string]any{"$ref": "#/components/schemas/MeteringPage"})}),
	}
	paths["/v1/workspaces/{workspace}/meteringRecords"] = map[string]any{
		"get": operation("Metering", "v1 list workspace metering records", "Cursor-paginated raw physical metering records for one workspace.",
			append([]any{workspacePathParam()}, meteringRecordParams[1:]...),
			map[string]any{"200": jsonResponse("A page of pure physical metering records.", map[string]any{"$ref": "#/components/schemas/MeteringPage"})}),
	}
	paths["/v1/tenants"] = map[string]any{
		"get": operation("Tenants", "v1 list tenants", "List tenants (Platform Admin sees all; Tenant Admin sees only own tenant(s)).",
			[]any{
				queryParam("status", "filter by ACTIVE or SUSPENDED"),
			},
			map[string]any{
				"200": jsonResponse("Tenants visible to the caller.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/Tenant"}},
						"total": map[string]any{"type": "integer"},
					},
				}),
			}),
		"post": operation("Tenants", "v1 create tenant", "Create or update a tenant (Platform Admin only).",
			[]any{idempotencyKeyParam()},
			map[string]any{
				"201": jsonResponse("The created tenant.", map[string]any{"$ref": "#/components/schemas/Tenant"}),
				"400": errorResponse("Invalid tenant payload."),
			}, map[string]any{"$ref": "#/components/schemas/Tenant"}),
	}
	paths["/v1/tenants/{tenant}"] = map[string]any{
		"get": operation("Tenants", "v1 get tenant", "Read one tenant by ID or slug.",
			[]any{tenantPathParam()},
			map[string]any{
				"200": jsonResponse("The tenant.", map[string]any{"$ref": "#/components/schemas/Tenant"}),
				"404": errorResponse("No such tenant."),
			}),
		"delete": operation("Tenants", "v1 delete tenant", "Delete one tenant (Platform Admin only).",
			[]any{tenantPathParam()},
			map[string]any{
				"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
			}),
	}
	paths["/v1/tenants/{tenant}:suspend"] = map[string]any{
		"post": operation("Tenants", "v1 suspend tenant", "Suspend a tenant and report affected workspaces.",
			[]any{tenantPathParam(), idempotencyKeyParam()},
			map[string]any{
				"200": jsonResponse("Updated tenant and affected workspaces.", map[string]any{"type": "object"}),
				"404": errorResponse("No such tenant."),
			}, optionalBody()),
	}
	paths["/v1/tenants/{tenant}:resume"] = map[string]any{
		"post": operation("Tenants", "v1 resume tenant", "Resume a previously suspended tenant.",
			[]any{tenantPathParam(), idempotencyKeyParam()},
			map[string]any{
				"200": jsonResponse("Updated tenant and affected workspaces.", map[string]any{"type": "object"}),
				"404": errorResponse("No such tenant."),
			}, optionalBody()),
	}
	paths["/v1/tenants/{tenant}/meteringRecords"] = map[string]any{
		"get": operation("Tenants", "v1 list tenant metering records", "Cursor-paginated raw physical metering records for a tenant (accessible by Platform Admin or that tenant's Tenant Admin).",
			append([]any{tenantPathParam()}, meteringRecordParams...),
			map[string]any{
				"200": jsonResponse("A page of pure physical metering records.", map[string]any{"$ref": "#/components/schemas/MeteringPage"}),
				"404": errorResponse("No such tenant."),
			}),
	}
	paths["/v1/users"] = map[string]any{
		"get": operation("Users", "v1 list users", "List managed users (Platform Admin sees all; Tenant Admin sees users in their own tenant).",
			[]any{
				queryParam("tenant_id", "filter by owning tenant ID"),
				queryParam("role", "filter by platform_admin, tenant_admin, or user"),
			},
			map[string]any{
				"200": jsonResponse("Managed users visible to the caller.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/User"}},
						"total": map[string]any{"type": "integer"},
					},
				}),
			}),
		"post": operation("Users", "v1 create user", "Create or update a managed user (Platform Admin: any role/tenant; Tenant Admin: own tenant, non-platform_admin).",
			[]any{idempotencyKeyParam()},
			map[string]any{
				"201": jsonResponse("The created user.", map[string]any{"$ref": "#/components/schemas/User"}),
				"400": errorResponse("Invalid user payload or weak password."),
				"403": errorResponse("Insufficient privileges for target tenant or role."),
			}, map[string]any{"$ref": "#/components/schemas/User"}),
	}
	paths["/v1/users/{user}"] = map[string]any{
		"get": operation("Users", "v1 get user", "Read one managed user.",
			[]any{userPathParam()},
			map[string]any{
				"200": jsonResponse("The user.", map[string]any{"$ref": "#/components/schemas/User"}),
				"404": errorResponse("No such user."),
			}),
		"patch": operation("Users", "v1 update user", "Update a managed user's profile, role, workspaces, or password.",
			[]any{userPathParam(), idempotencyKeyParam()},
			map[string]any{
				"200": jsonResponse("The updated user.", map[string]any{"$ref": "#/components/schemas/User"}),
				"403": errorResponse("Insufficient privileges."),
			}, map[string]any{"$ref": "#/components/schemas/User"}),
		"delete": operation("Users", "v1 delete user", "Delete one managed user.",
			[]any{userPathParam()},
			map[string]any{
				"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
			}),
	}
	paths["/v1/pricing"] = map[string]any{
		"get": operation("Pricing", "v1 list spec prices", "List configured per-spec reference unit prices used for usage statistics.",
			[]any{
				queryParam("instance_type", "filter by InstanceType name or *"),
				queryParam("resource_pool", "filter by ResourcePool name"),
				queryParam("metric", "filter by usage metric (e.g. gpu-hour, cpu-hour, storage-gib-hour)"),
			},
			map[string]any{
				"200": jsonResponse("Configured spec prices.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/SpecPrice"}},
						"total": map[string]any{"type": "integer"},
					},
				}),
			}),
		"post": operation("Pricing", "v1 upsert spec price", "Create or update a per-spec unit price for usage statistics (Platform Admin only).",
			[]any{idempotencyKeyParam()},
			map[string]any{
				"201": jsonResponse("The saved spec price.", map[string]any{"$ref": "#/components/schemas/SpecPrice"}),
				"400": errorResponse("Invalid spec price payload."),
				"403": errorResponse("Platform Admin required."),
			}, map[string]any{"$ref": "#/components/schemas/SpecPrice"}),
	}
	paths["/v1/pricing/{id}"] = map[string]any{
		"get": operation("Pricing", "v1 get spec price", "Read one spec price rule.",
			[]any{priceIDPathParam()},
			map[string]any{
				"200": jsonResponse("The spec price.", map[string]any{"$ref": "#/components/schemas/SpecPrice"}),
				"404": errorResponse("No such spec price."),
			}),
		"delete": operation("Pricing", "v1 delete spec price", "Delete one spec price rule (Platform Admin only).",
			[]any{priceIDPathParam()},
			map[string]any{
				"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
			}),
	}
	paths["/v1/workspaces/{workspace}/routingQueues"] = map[string]any{
		"get": operation("Queues", "v1 list workspace routing queues", "List cluster-anchored routing queues for a global workspace (fleet mode only).",
			[]any{workspacePathParam()},
			map[string]any{
				"200": jsonResponse("Routing queues.", map[string]any{
					"type": "object",
					"properties": map[string]any{
						"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/RoutingQueue"}},
						"total": map[string]any{"type": "integer"},
					},
				}),
				"501": errorResponse("Not available in standalone mode."),
			}),
		"post": operation("Queues", "v1 create workspace routing queue", "Bind a logical queue under a global workspace to a physical spoke cluster and resource pool.",
			[]any{workspacePathParam(), idempotencyKeyParam()},
			map[string]any{
				"201": jsonResponse("The created routing queue.", map[string]any{"$ref": "#/components/schemas/RoutingQueue"}),
				"501": errorResponse("Not available in standalone mode."),
			}, map[string]any{"$ref": "#/components/schemas/RoutingQueue"}),
	}
	paths["/v1/workspaces/{workspace}/routingQueues/{queue}"] = map[string]any{
		"get": operation("Queues", "v1 get workspace routing queue", "Read one cluster-anchored routing queue.",
			[]any{workspacePathParam(), queuePathParam()},
			map[string]any{
				"200": jsonResponse("The routing queue.", map[string]any{"$ref": "#/components/schemas/RoutingQueue"}),
				"404": errorResponse("No such routing queue."),
				"501": errorResponse("Not available in standalone mode."),
			}),
		"delete": operation("Queues", "v1 delete workspace routing queue", "Delete one cluster-anchored routing queue.",
			[]any{workspacePathParam(), queuePathParam()},
			map[string]any{
				"200": jsonResponse("Deletion status.", map[string]any{"type": "object"}),
				"501": errorResponse("Not available in standalone mode."),
			}),
	}
	paths["/v1/clusters"] = map[string]any{
		"get": operation("Clusters", "v1 list clusters", "Every ManagedCluster the hub knows, with health.", nil,
			map[string]any{"200": jsonResponse("The fleet.", map[string]any{"$ref": "#/components/schemas/ClusterList"})}),
	}
	paths["/v1/inventory"] = map[string]any{
		"get": operation("Clusters", "v1 startable capacity", "Per-flavor startable counts, from the aggregator cache.", nil,
			map[string]any{"200": jsonResponse("Capacity per cluster and flavor.", map[string]any{"type": "object"})}),
	}
	paths["/v1/whoami"] = map[string]any{
		"get": operation("Identity", "v1 who am I", "The caller's server-side identity.", nil,
			map[string]any{"200": jsonResponse("The principal.", map[string]any{"$ref": "#/components/schemas/Principal"})}),
	}
	paths["/api/v1/clusters"] = map[string]any{
		"get": operation("Clusters", "list clusters", "Every ManagedCluster the hub knows, with health.", nil,
			map[string]any{"200": jsonResponse("The fleet.", map[string]any{"$ref": "#/components/schemas/ClusterList"})}),
	}
	paths["/api/v1/inventory"] = map[string]any{
		"get": operation("Clusters", "startable capacity", "Per-flavor startable counts, from the aggregator cache.", nil,
			map[string]any{"200": jsonResponse("Capacity per cluster and flavor.", map[string]any{"type": "object"})}),
	}
	paths["/api/v1/metering"] = map[string]any{
		"get": operation("Metering", "usage totals", "Sum UsageRecords for one tenant across every cluster.",
			[]any{workspaceParam(true), queryParam("from", "RFC3339 window start"), queryParam("to", "RFC3339 window end")},
			map[string]any{"200": jsonResponse("Totals and the per-cluster split.", map[string]any{"type": "object"})}),
	}
	paths["/api/v1/whoami"] = map[string]any{
		"get": operation("Identity", "who am I", "The caller's server-side identity, exactly as the spokes impersonate it.", nil,
			map[string]any{"200": jsonResponse("The principal.", map[string]any{"$ref": "#/components/schemas/Principal"})}),
	}

	tags = append(tags,
		map[string]string{"name": "Clusters", "description": "compute cluster inventory and health"},
		map[string]string{"name": "Metering", "description": "physical usage metering outbox and cost-attributed usage statistics"},
		map[string]string{"name": "Pricing", "description": "per-spec reference pricing management for usage statistics"},
		map[string]string{"name": "Identity", "description": "who the caller is"},
		map[string]string{"name": "Queues", "description": "cluster-anchored fleet routing queues"},
		map[string]string{"name": "STS", "description": "short-lived Ed25519 data-plane tokens and public JWKS"},
		map[string]string{"name": "Tenants", "description": "organizational tenant governance"},
		map[string]string{"name": "Users", "description": "platform and tenant user account management"},
		map[string]string{"name": "Workloads", "description": "unified Hub workload ledger"},
	)
	sort.Slice(tags, func(i, j int) bool { return tags[i]["name"] < tags[j]["name"] })

	return map[string]any{
		"openapi": "3.1.0",
		"info": map[string]any{
			"title":       "kubeport hub",
			"version":     version,
			"description": "Unified REST-only control plane API over every compute cluster. External callers integrate strictly through kp-hub REST endpoints; spoke Kubernetes API servers and operators are never exposed externally.",
		},
		"servers":  []any{map[string]any{"url": "/"}},
		"security": []any{map[string][]string{"bearer": {}}},
		"paths":    paths,
		"tags":     tags,
		"components": map[string]any{
			"securitySchemes": map[string]any{
				"bearer": map[string]any{
					"type":        "http",
					"scheme":      "bearer",
					"description": "An API key (kp_sk_...) or a session token from /api/v1/auth/login.",
				},
			},
			"schemas": componentSchemas(),
		},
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
				"principal":     map[string]any{"type": "string", "description": "user@tenant, the impersonated identity"},
				"user":          map[string]any{"type": "string"},
				"keyID":         map[string]any{"type": "string"},
				"tenant":        map[string]any{"type": "string"},
				"adminTenants":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"platformAdmin": map[string]any{"type": "boolean"},
				"groups":        map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"workspaces":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"clusters":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
			},
		},
		"ClusterListItem": map[string]any{
			"type":     "object",
			"required": []string{"name", "displayName", "region", "connectMode", "phase", "ready"},
			"properties": map[string]any{
				"name":                map[string]any{"type": "string"},
				"displayName":         map[string]any{"type": "string"},
				"region":              map[string]any{"type": "string"},
				"connectMode":         map[string]any{"type": "string"},
				"phase":               map[string]any{"type": "string"},
				"kubernetesVersion":   map[string]any{"type": "string"},
				"enabledCapabilities": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"ready":               map[string]any{"type": "boolean"},
				"agentConnected":      map[string]any{"type": "boolean"},
				"agentSilent":         map[string]any{"type": "boolean"},
				"agentVersion":        map[string]any{"type": "string"},
				"lastHeartbeatAt":     map[string]any{"type": "string", "format": "date-time"},
				"heartbeatCount":      map[string]any{"type": "integer"},
			},
		},
		"ClusterList": map[string]any{
			"type": "object",
			"properties": map[string]any{
				"items": map[string]any{"type": "array", "items": map[string]any{"$ref": "#/components/schemas/ClusterListItem"}},
				"total": map[string]any{"type": "integer"},
			},
		},
		"Tenant": map[string]any{
			"type":     "object",
			"required": []string{"slug"},
			"properties": map[string]any{
				"id":                   map[string]any{"type": "string"},
				"slug":                 map[string]any{"type": "string"},
				"displayName":          map[string]any{"type": "string"},
				"admins":               map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"allowedResourcePools": map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"allowedStoragePools":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"quota":                map[string]any{"type": "object"},
				"status":               map[string]any{"type": "string", "enum": []string{"ACTIVE", "SUSPENDED"}},
				"suspendReason":        map[string]any{"type": "string"},
				"externalLabels":       map[string]any{"type": "object", "additionalProperties": map[string]any{"type": "string"}},
				"createdAt":            map[string]any{"type": "string", "format": "date-time"},
				"updatedAt":            map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"User": map[string]any{
			"type":     "object",
			"required": []string{"username"},
			"properties": map[string]any{
				"id":          map[string]any{"type": "string"},
				"username":    map[string]any{"type": "string"},
				"displayName": map[string]any{"type": "string"},
				"email":       map[string]any{"type": "string"},
				"role":        map[string]any{"type": "string", "enum": []string{"platform_admin", "tenant_admin", "user"}},
				"tenantId":    map[string]any{"type": "string"},
				"workspaces":  map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"clusters":    map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"groups":      map[string]any{"type": "array", "items": map[string]any{"type": "string"}},
				"disabled":    map[string]any{"type": "boolean"},
				"createdAt":   map[string]any{"type": "string", "format": "date-time"},
				"updatedAt":   map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"SpecPrice": map[string]any{
			"type":     "object",
			"required": []string{"instanceType", "metric", "unitPrice"},
			"properties": map[string]any{
				"id":           map[string]any{"type": "string"},
				"instanceType": map[string]any{"type": "string", "description": "InstanceType name or * for default"},
				"resourcePool": map[string]any{"type": "string", "description": "optional ResourcePool narrowing"},
				"metric":       map[string]any{"type": "string", "enum": []string{"gpu-hour", "cpu-hour", "storage-gib-hour", "registry-gib", "object-gib", "sandbox-second"}},
				"unitPrice":    map[string]any{"type": "string", "description": "non-negative exact decimal unit price"},
				"currency":     map[string]any{"type": "string", "description": "ISO currency code, default CNY"},
				"description":  map[string]any{"type": "string"},
				"createdAt":    map[string]any{"type": "string", "format": "date-time"},
				"updatedAt":    map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"RoutingQueue": map[string]any{
			"type":     "object",
			"required": []string{"name", "cluster"},
			"properties": map[string]any{
				"id":             map[string]any{"type": "string"},
				"workspace":      map[string]any{"type": "string"},
				"name":           map[string]any{"type": "string"},
				"cluster":        map[string]any{"type": "string"},
				"resourcePool":   map[string]any{"type": "string"},
				"guaranteedGpus": map[string]any{"type": "integer"},
				"burstGpus":      map[string]any{"type": "integer"},
				"priorityClass":  map[string]any{"type": "string"},
				"createdAt":      map[string]any{"type": "string", "format": "date-time"},
				"updatedAt":      map[string]any{"type": "string", "format": "date-time"},
			},
		},
		"MeteringRecord": map[string]any{
			"type":     "object",
			"required": []string{"id", "workspace", "cluster", "metric", "quantity"},
			"properties": map[string]any{
				"id":             map[string]any{"type": "string"},
				"tenantId":       map[string]any{"type": "string"},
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
		out[k.Kind] = map[string]any{"type": "object", "required": required, "properties": props}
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

func operation(kind, id, summary string, params []any, responses map[string]any, body ...map[string]any) map[string]any {
	op := map[string]any{
		"operationId": id,
		"summary":     summary,
		"tags":        []string{kind},
		"responses":   responses,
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

func bodyRef(kind *string) map[string]any {
	return map[string]any{"$ref": "#/components/schemas/" + *kind}
}

// optionalBody lets an action carry parameters but does not require them.
func optionalBody() map[string]any { return nil }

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

func clusterParam() map[string]any {
	return map[string]any{"name": HeaderCluster, "in": "header", "required": false,
		"description": "target cluster; the query parameter `cluster` is equivalent",
		"schema":      map[string]any{"type": "string"}}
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

func actionParam() map[string]any {
	return map[string]any{"name": "action", "in": "path", "required": true,
		"description": "one of the kind's actions, e.g. start, stop, scale, logs",
		"schema":      map[string]any{"type": "string"}}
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

func tenantPathParam() map[string]any {
	return map[string]any{"name": "tenant", "in": "path", "required": true,
		"description": "tenant ID or slug",
		"schema":      map[string]any{"type": "string"}}
}

func userPathParam() map[string]any {
	return map[string]any{"name": "user", "in": "path", "required": true,
		"description": "managed user ID or username",
		"schema":      map[string]any{"type": "string"}}
}

func priceIDPathParam() map[string]any {
	return map[string]any{"name": "id", "in": "path", "required": true,
		"description": "spec pricing rule ID",
		"schema":      map[string]any{"type": "string"}}
}

func queuePathParam() map[string]any {
	return map[string]any{"name": "queue", "in": "path", "required": true,
		"description": "routing queue name under the workspace",
		"schema":      map[string]any{"type": "string"}}
}
