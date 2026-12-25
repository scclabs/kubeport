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

import (
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/version"
)

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status": "ok",
	})
}

func (s *Server) ready(w http.ResponseWriter, _ *http.Request) {
	if !s.isReady() {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"status": "not_ready"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	ver := version.Version
	if ver == "" {
		ver = "dev"
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"version":   ver,
		"commit":    version.Commit,
		"buildDate": version.BuildDate,
		"brand":     s.brandName(),
		"cluster":   s.cfg.ClusterName,
	})
}

func (s *Server) caller(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), "provide a valid Bearer token (workspace ServiceAccount JWT, static API key, or OIDC JWT)"))
		return nil, false
	}
	if p.HasRestrictedScopes() {
		writeErr(w, api.Forbidden(
			"caller "+p.QualifiedUser()+" is restricted to scopes ["+strings.Join(p.Scopes, ",")+"] and cannot access control-plane API",
			"use an unrestricted control-plane key or target a data-plane gateway",
		))
		return nil, false
	}
	return p, true
}

func (s *Server) requireNamespace(w http.ResponseWriter, r *http.Request, p *identity.Principal) (string, bool) {
	ns := resolveRequestedNamespace(r)
	if ns == "" {
		writeErr(w, api.BadRequest("namespace is required", "use /v1/namespaces/{namespace}/..."))
		return "", false
	}
	if !identity.IsValidNamespaceName(ns) {
		writeErr(w, api.BadRequest("invalid namespace name "+ns, "namespace must be a valid RFC-1123 DNS label"))
		return "", false
	}
	if !p.AllowsNamespace(ns) {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
		return "", false
	}
	if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
		writeErr(w, err)
		return "", false
	}
	return ns, true
}

func (s *Server) requireFeature(w http.ResponseWriter, r *http.Request, feature string) bool {
	if feature == "" {
		return true
	}
	s.syncDiscovery(r.Context(), false)
	if !s.cache.FeatureEnabled(r.Context(), feature) {
		writeErr(w, &api.Error{
			Status:  http.StatusNotImplemented,
			Code:    api.CodeCapabilityDisabled,
			Message: "capability " + feature + " is not enabled on this cluster",
			Hint:    "enable the corresponding operator subchart or check GET /v1/capabilities",
		})
		return false
	}
	return true
}

// authConfig is public: the login page needs to know which credential modes
// the gateway offers before the caller has any credential.
func (s *Server) authConfig(w http.ResponseWriter, _ *http.Request) {
	mode := "keys"
	if s.cfg.AllowAnonymous {
		mode = "anonymous"
	}
	accNS := s.cfg.WorkspaceAccountsNamespace
	if accNS == "" {
		accNS = auth.DefaultWorkspaceAccountsNS
	}
	mgrNS := s.cfg.WorkspaceManagersNamespace
	if mgrNS == "" {
		mgrNS = auth.DefaultWorkspaceManagersNS
	}
	out := map[string]any{
		"mode":      mode,
		"anonymous": s.cfg.AllowAnonymous,
		"key":       true,
		"workspace": map[string]any{
			"enabled":           true,
			"accountsNamespace": accNS,
			"managersNamespace": mgrNS,
		},
	}
	if s.cfg.OIDCIssuer != "" && s.cfg.OIDCClientID != "" {
		scopes := s.cfg.OIDCScopes
		if len(scopes) == 0 {
			scopes = []string{"openid", "profile", "email"}
		}
		oidc := map[string]any{
			"enabled":  true,
			"issuer":   s.cfg.OIDCIssuer,
			"clientId": s.cfg.OIDCClientID,
			"scopes":   scopes,
		}
		if s.cfg.OIDCRedirectURI != "" {
			oidc["redirectUri"] = s.cfg.OIDCRedirectURI
		}
		out["mode"] = "oidc"
		out["oidc"] = oidc
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	out := map[string]any{
		"user":           p.User,
		"keyID":          p.KeyID,
		"principal":      p.QualifiedUser(),
		"role":           p.EffectiveRole(),
		"isClusterAdmin": p.IsClusterAdmin(),
		"canManageUsers": p.CanManageUsers(),
	}
	if len(p.Namespaces) > 0 {
		out["namespaces"] = p.Namespaces
	}
	if len(p.Scopes) > 0 {
		out["scopes"] = p.Scopes
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	s.syncDiscovery(r.Context(), false)

	ns := resolveRequestedNamespace(r)
	if ns == "" && !p.IsClusterAdmin() {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" cannot read the cluster-wide overview",
			"pass ?namespace= or use /v1/namespaces/{namespace}/overview"))
		return
	}
	if ns != "" {
		if !identity.IsValidNamespaceName(ns) {
			writeErr(w, api.BadRequest("invalid namespace name "+ns, ""))
			return
		}
		if !p.AllowsNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
			return
		}
		if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
			writeErr(w, err)
			return
		}
	}

	out := map[string]any{
		"cluster":   s.localClusterItem(r.Context()),
		"workloads": s.domainCounts(r.Context(), ns),
		"volumes":   s.volumeCount(r.Context(), ns),
		"pods":      s.podCounts(r.Context(), p, ns),
	}
	if p.IsClusterAdmin() {
		out["namespaces"] = s.countNamespaces(r.Context())
	}
	if ws := s.workspaceSummaryForCaller(r.Context(), ns, p); ws != nil {
		out["workspace"] = ws
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) namespaceOverview(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	ns := strings.TrimSpace(chi.URLParam(r, "namespace"))
	if ns == "" {
		writeErr(w, api.BadRequest("namespace is required", "use /v1/namespaces/{namespace}/overview"))
		return
	}
	if !identity.IsValidNamespaceName(ns) {
		writeErr(w, api.BadRequest("invalid namespace name "+ns, ""))
		return
	}
	if !p.AllowsNamespace(ns) {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
		return
	}
	if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
		writeErr(w, err)
		return
	}
	s.syncDiscovery(r.Context(), false)
	out := map[string]any{
		"namespace": ns,
		"workloads": s.domainCounts(r.Context(), ns),
		"volumes":   s.volumeCount(r.Context(), ns),
		"pods":      s.podCounts(r.Context(), p, ns),
	}
	if ws := s.workspaceSummaryForCaller(r.Context(), ns, p); ws != nil {
		out["workspace"] = ws
	}
	writeJSON(w, http.StatusOK, out)
}

// ListItem describes the cluster served by this gateway.
type ListItem struct {
	Name              string `json:"name"`
	DisplayName       string `json:"displayName"`
	Region            string `json:"region"`
	Phase             string `json:"phase"`
	KubernetesVersion string `json:"kubernetesVersion,omitempty"`
	Ready             bool   `json:"ready"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	if status <= 0 {
		status = http.StatusOK
	}
	api.WriteJSON(w, status, v)
}

func writeErr(w http.ResponseWriter, err error) { api.WriteErr(w, err, FromAPI) }
