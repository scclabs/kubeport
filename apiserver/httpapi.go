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

package apiserver

// The wire surface, exported for apiserver/server.
//
// Everything here is a one-line alias onto a handler implemented beside the
// logic it needs. The split exists so the route table lives in its own package
// (see apiserver/server), not so the handlers move: a handler that needs `call`,
// `scoped` or the kind dispatch would drag half of package apiserver with it,
// and the facade would then be the whole package renamed.
//
// Keeping the aliases thin also keeps one fact true: there is exactly one
// implementation of each endpoint, and apiserver/server cannot accidentally
// grow a second one that answers the same question differently.

import "net/http"

// Health answers the liveness probe.
func (s *Server) HealthHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"cluster": s.cfg.ClusterName,
	})
}

// Ready answers the readiness probe.
//
// Readiness is process-level on purpose: the API server is a stateless gateway,
// and an instance whose upstream Kubernetes API server is temporarily busy is
// still running. Making a cluster blip fail readiness would pull every replica
// out of service at once.
func (s *Server) ReadyHandler(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

// VersionHandler reports the API server build.
func (s *Server) VersionHandler(w http.ResponseWriter, r *http.Request) { s.version(w, r) }

// ListKindsHandler publishes the kind table.
func (s *Server) ListKindsHandler(w http.ResponseWriter, r *http.Request) { s.listKinds(w, r) }

// WhoamiHandler reports the caller's server-side identity.
func (s *Server) WhoamiHandler(w http.ResponseWriter, r *http.Request) { s.whoami(w, r) }

// AuthMethodsHandler lists which sign-in routes exist, without naming an
// account, a provider or a policy; it is public by design.
func (s *Server) AuthMethodsHandler(w http.ResponseWriter, r *http.Request) { s.authMethods(w, r) }

// LoginHandler mints a session from a password.
func (s *Server) LoginHandler(w http.ResponseWriter, r *http.Request) { s.login(w, r) }

// LogoutHandler drops the caller's session.
func (s *Server) LogoutHandler(w http.ResponseWriter, r *http.Request) { s.logout(w, r) }

// OIDCStartHandler begins authorization code with PKCE.
func (s *Server) OIDCStartHandler(w http.ResponseWriter, r *http.Request) { s.oidcStart(w, r) }

// OIDCCallbackHandler finishes an SSO login.
func (s *Server) OIDCCallbackHandler(w http.ResponseWriter, r *http.Request) { s.oidcCallback(w, r) }

// ApplyHandler runs a server-side apply of one manifest.
func (s *Server) ApplyHandler(w http.ResponseWriter, r *http.Request) { s.apply(w, r) }

// ListClustersHandler returns the local cluster entry.
func (s *Server) ListClustersHandler(w http.ResponseWriter, r *http.Request) { s.listClusters(w, r) }

// GetClusterHandler returns the local cluster.
func (s *Server) GetClusterHandler(w http.ResponseWriter, r *http.Request) { s.getCluster(w, r) }

// ClusterOverviewHandler summarizes the cluster for the console's landing card.
func (s *Server) ClusterOverviewHandler(w http.ResponseWriter, r *http.Request) {
	s.clusterOverview(w, r)
}

// ClusterInventoryHandler is per-flavor startable capacity for the named cluster.
func (s *Server) ClusterInventoryHandler(w http.ResponseWriter, r *http.Request) {
	s.clusterInventory(w, r)
}

// InventoryHandler returns per-flavor startable capacity for the local cluster.
func (s *Server) InventoryHandler(w http.ResponseWriter, r *http.Request) { s.inventoryList(w, r) }

// WorkspaceOverviewHandler answers "what does this workspace have".
func (s *Server) WorkspaceOverviewHandler(w http.ResponseWriter, r *http.Request) {
	s.workspaceOverview(w, r)
}

// ProxyVolumeFileHandler relays a volume file operation to the per-workspace
// kp-fileagent, because the API server has no mount of the tenant's storage.
func (s *Server) ProxyVolumeFileHandler(w http.ResponseWriter, r *http.Request) {
	s.proxyVolumeFile(w, r)
}

// MeteringHandler is the usage and cost-statistics rollup.
func (s *Server) MeteringHandler(w http.ResponseWriter, r *http.Request) { s.metering(w, r) }

// JWKSHandler publishes the API server's Ed25519 public keys at /.well-known/jwks.json.
func (s *Server) JWKSHandler(w http.ResponseWriter, r *http.Request) { s.jwks(w, r) }

// STSTokenHandler mints short-lived Ed25519 data-plane JWTs at POST /v1/sts/token.
func (s *Server) STSTokenHandler(w http.ResponseWriter, r *http.Request) { s.stsToken(w, r) }

// V1WorkspaceMeteringHandler serves GET /v1/workspaces/{workspace}/metering.
func (s *Server) V1WorkspaceMeteringHandler(w http.ResponseWriter, r *http.Request) {
	s.v1WorkspaceMetering(w, r)
}

// V1MeteringRecordsHandler serves GET /v1/metering/records and
// GET /v1/workspaces/{workspace}/meteringRecords.
func (s *Server) V1MeteringRecordsHandler(w http.ResponseWriter, r *http.Request) {
	s.meteringRecords(w, r)
}

// V1UsersHandler serves GET/POST /v1/users and /api/v1/users.
func (s *Server) V1UsersHandler(w http.ResponseWriter, r *http.Request) {
	s.v1Users(w, r)
}

// V1UserHandler serves GET/PATCH/DELETE /v1/users/{user} and
// POST /v1/users/{user}:enable|:disable|:resetPassword.
func (s *Server) V1UserHandler(w http.ResponseWriter, r *http.Request) {
	s.v1User(w, r)
}

// V1PricingHandler serves GET/POST /v1/pricing and /api/v1/pricing.
func (s *Server) V1PricingHandler(w http.ResponseWriter, r *http.Request) {
	s.v1Pricing(w, r)
}

// V1PricingItemHandler serves GET/DELETE /v1/pricing/{id} and /api/v1/pricing/{id}.
func (s *Server) V1PricingItemHandler(w http.ResponseWriter, r *http.Request) {
	s.v1PricingItem(w, r)
}

// V1WorkspaceCollectionHandler serves /v1/workspaces/{workspace}/{collection}[/{name}[:action]].
func (s *Server) V1WorkspaceCollectionHandler(w http.ResponseWriter, r *http.Request) {
	s.v1WorkspaceCollection(w, r)
}

// V1CollectionHandler serves /v1/{collection}[/{name}[:action]].
func (s *Server) V1CollectionHandler(w http.ResponseWriter, r *http.Request) {
	s.v1Collection(w, r)
}

// HandleClusterKindHandler routes /clusters/{cluster}/kinds/{kind}[/{name}]
// by folding path segments into the headers the shared handler already reads.
func (s *Server) HandleClusterKindHandler(w http.ResponseWriter, r *http.Request) {
	s.handleClusterKind(w, r)
}

// ActiveClusterHandler routes /{kind}[/{name}] against the caller's cluster.
func (s *Server) ActiveClusterHandler(w http.ResponseWriter, r *http.Request) {
	s.handleActiveClusterAPI(w, r)
}
