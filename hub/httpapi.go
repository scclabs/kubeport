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
	writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "agents": h.pool.TunnelCount()})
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

// RPCHandler is the ConnectRPC surface, authenticated by the same path as REST.
func (h *Hub) RPCHandler() http.Handler { return h.rpcHandler() }

// HandleClusterKindHandler routes /clusters/{cluster}/kinds/{kind}[/{name}]
// by folding path segments into the headers the shared handler already reads.
func (h *Hub) HandleClusterKindHandler(w http.ResponseWriter, r *http.Request) {
	h.handleClusterKind(w, r)
}

// ActiveClusterHandler routes /{kind}[/{name}] against the caller's cluster.
func (h *Hub) ActiveClusterHandler(w http.ResponseWriter, r *http.Request) {
	h.handleActiveClusterAPI(w, r)
}

// ProxyKubernetesHandler is the native Kubernetes API passthrough.
func (h *Hub) ProxyKubernetesHandler(w http.ResponseWriter, r *http.Request) {
	h.proxyKubernetes(w, r)
}
