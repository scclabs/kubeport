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

package hub

// The wire surface, exported for hub/server.
//
// Everything here is a one-line alias onto a handler implemented beside the
// logic it needs. The split exists so the route table lives in its own package
// (see hub/server), not so the handlers move: a handler that needs `call`,
// `scoped` or the kind dispatch would drag half of package hub with it, and
// the facade would then be the whole package renamed.
//
// Keeping the aliases thin also keeps one fact true: there is exactly one
// implementation of each endpoint, and hub/server cannot accidentally grow a
// second one that answers the same question differently.

import "net/http"

// Health answers the liveness probe.
//
// It counts live tunnels so an operator can tell "the process is up" from
// "the process is up and the fleet is attached" without a second call.
func (h *Hub) HealthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
		"mode":   string(h.effectiveMode()),
		"agents": h.pool.TunnelCount(),
	})
}

// Ready answers the readiness probe.
//
// Readiness is process-level on purpose: the hub is a relay, and a hub with no
// reachable cluster is still ready to say so. Making a cluster outage fail
// readiness would pull every hub replica out of service at once.
func (h *Hub) ReadyHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

// VersionHandler reports the hub build.
func (h *Hub) VersionHandler(w http.ResponseWriter, r *http.Request) { h.version(w, r) }

// ListKindsHandler publishes the kind table.
func (h *Hub) ListKindsHandler(w http.ResponseWriter, r *http.Request) { h.listKinds(w, r) }

// WhoamiHandler reports the caller's server-side identity.
func (h *Hub) WhoamiHandler(w http.ResponseWriter, r *http.Request) { h.whoami(w, r) }

// AuthMethodsHandler lists which sign-in routes exist, without naming an
// account, a provider or a policy; it is public by design.
func (h *Hub) AuthMethodsHandler(w http.ResponseWriter, r *http.Request) { h.authMethods(w, r) }

// LoginHandler mints a session from a password.
func (h *Hub) LoginHandler(w http.ResponseWriter, r *http.Request) { h.login(w, r) }

// LogoutHandler drops the caller's session.
func (h *Hub) LogoutHandler(w http.ResponseWriter, r *http.Request) { h.logout(w, r) }

// OIDCStartHandler begins authorization code with PKCE.
func (h *Hub) OIDCStartHandler(w http.ResponseWriter, r *http.Request) { h.oidcStart(w, r) }

// OIDCCallbackHandler finishes an SSO login.
func (h *Hub) OIDCCallbackHandler(w http.ResponseWriter, r *http.Request) { h.oidcCallback(w, r) }

// ApplyHandler runs a server-side apply of one manifest.
func (h *Hub) ApplyHandler(w http.ResponseWriter, r *http.Request) { h.apply(w, r) }

// ListClustersHandler is the cross-cluster inventory.
func (h *Hub) ListClustersHandler(w http.ResponseWriter, r *http.Request) { h.listClusters(w, r) }

// JoinClusterHandler mints a single-use enrollment token.
func (h *Hub) JoinClusterHandler(w http.ResponseWriter, r *http.Request) { h.joinCluster(w, r) }

// EnrollAgentHandler exchanges a token for a CA-signed agent certificate.
func (h *Hub) EnrollAgentHandler(w http.ResponseWriter, r *http.Request) { h.enrollAgent(w, r) }

// GetClusterHandler returns one cluster.
func (h *Hub) GetClusterHandler(w http.ResponseWriter, r *http.Request) { h.getCluster(w, r) }

// ClusterOverviewHandler summarizes one cluster for the console's landing card.
func (h *Hub) ClusterOverviewHandler(w http.ResponseWriter, r *http.Request) {
	h.clusterOverview(w, r)
}

// ClusterInventoryHandler is per-flavor startable capacity for one cluster.
func (h *Hub) ClusterInventoryHandler(w http.ResponseWriter, r *http.Request) {
	h.clusterInventory(w, r)
}

// FleetInventoryHandler is the same, across every visible cluster.
func (h *Hub) FleetInventoryHandler(w http.ResponseWriter, r *http.Request) { h.fleetInventory(w, r) }

// WorkspaceOverviewHandler answers "what does this tenant have, everywhere".
func (h *Hub) WorkspaceOverviewHandler(w http.ResponseWriter, r *http.Request) {
	h.workspaceOverview(w, r)
}

// ProxyVolumeFileHandler relays a volume file operation to the per-tenant
// kp-fileagent, because the hub has no mount of the tenant's storage.
func (h *Hub) ProxyVolumeFileHandler(w http.ResponseWriter, r *http.Request) {
	h.proxyVolumeFile(w, r)
}

// MeteringHandler is the cross-cluster usage rollup.
func (h *Hub) MeteringHandler(w http.ResponseWriter, r *http.Request) { h.metering(w, r) }

// JWKSHandler publishes the Hub's Ed25519 public keys at /.well-known/jwks.json.
func (h *Hub) JWKSHandler(w http.ResponseWriter, r *http.Request) { h.jwks(w, r) }

// STSTokenHandler mints short-lived Ed25519 data-plane JWTs at POST /v1/sts/token.
func (h *Hub) STSTokenHandler(w http.ResponseWriter, r *http.Request) { h.stsToken(w, r) }

// V1WorkspaceMeteringHandler serves GET /v1/workspaces/{workspace}/metering.
func (h *Hub) V1WorkspaceMeteringHandler(w http.ResponseWriter, r *http.Request) {
	h.v1WorkspaceMetering(w, r)
}

// V1MeteringRecordsHandler serves GET /v1/metering/records and
// GET /v1/workspaces/{workspace}/meteringRecords.
func (h *Hub) V1MeteringRecordsHandler(w http.ResponseWriter, r *http.Request) {
	h.meteringRecords(w, r)
}

// V1TenantsHandler serves GET/POST /v1/tenants.
func (h *Hub) V1TenantsHandler(w http.ResponseWriter, r *http.Request) {
	h.v1Tenants(w, r)
}

// V1TenantHandler serves GET/DELETE /v1/tenants/{tenant} and
// POST /v1/tenants/{tenant}:suspend|:resume.
func (h *Hub) V1TenantHandler(w http.ResponseWriter, r *http.Request) {
	h.v1Tenant(w, r)
}

// V1TenantMeteringRecordsHandler serves GET /v1/tenants/{tenant}/meteringRecords.
func (h *Hub) V1TenantMeteringRecordsHandler(w http.ResponseWriter, r *http.Request) {
	h.v1TenantMeteringRecords(w, r)
}

// V1UsersHandler serves GET/POST /v1/users and /api/v1/users.
func (h *Hub) V1UsersHandler(w http.ResponseWriter, r *http.Request) {
	h.v1Users(w, r)
}

// V1UserHandler serves GET/PATCH/DELETE /v1/users/{user} and
// POST /v1/users/{user}:enable|:disable|:resetPassword.
func (h *Hub) V1UserHandler(w http.ResponseWriter, r *http.Request) {
	h.v1User(w, r)
}

// V1PricingHandler serves GET/POST /v1/pricing and /api/v1/pricing.
func (h *Hub) V1PricingHandler(w http.ResponseWriter, r *http.Request) {
	h.v1Pricing(w, r)
}

// V1PricingItemHandler serves GET/DELETE /v1/pricing/{id} and /api/v1/pricing/{id}.
func (h *Hub) V1PricingItemHandler(w http.ResponseWriter, r *http.Request) {
	h.v1PricingItem(w, r)
}

// V1WorkspaceRoutingQueuesHandler serves GET/POST /v1/workspaces/{workspace}/routingQueues (fleet mode).
func (h *Hub) V1WorkspaceRoutingQueuesHandler(w http.ResponseWriter, r *http.Request) {
	h.v1WorkspaceRoutingQueues(w, r)
}

// V1WorkspaceRoutingQueueHandler serves GET/DELETE /v1/workspaces/{workspace}/routingQueues/{queue} (fleet mode).
func (h *Hub) V1WorkspaceRoutingQueueHandler(w http.ResponseWriter, r *http.Request) {
	h.v1WorkspaceRoutingQueue(w, r)
}

// V1WorkspaceWorkloadsHandler serves GET /v1/workspaces/{workspace}/workloads.
func (h *Hub) V1WorkspaceWorkloadsHandler(w http.ResponseWriter, r *http.Request) {
	h.v1WorkspaceWorkloads(w, r)
}

// V1WorkspaceCollectionHandler serves /v1/workspaces/{workspace}/{collection}[/{name}[:action]].
func (h *Hub) V1WorkspaceCollectionHandler(w http.ResponseWriter, r *http.Request) {
	h.v1WorkspaceCollection(w, r)
}

// V1CollectionHandler serves /v1/{collection}[/{name}[:action]].
func (h *Hub) V1CollectionHandler(w http.ResponseWriter, r *http.Request) {
	h.v1Collection(w, r)
}

// HandleClusterKindHandler routes /clusters/{cluster}/kinds/{kind}[/{name}]
// by folding path segments into the headers the shared handler already reads.
func (h *Hub) HandleClusterKindHandler(w http.ResponseWriter, r *http.Request) {
	h.handleClusterKind(w, r)
}

// ActiveClusterHandler routes /{kind}[/{name}] against the caller's cluster.
func (h *Hub) ActiveClusterHandler(w http.ResponseWriter, r *http.Request) {
	h.handleActiveClusterAPI(w, r)
}
