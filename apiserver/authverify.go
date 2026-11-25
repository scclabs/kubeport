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

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
)

// authVerify validates a caller's API key, session token, or Ed25519 STS JWT
// for edge Gateway API ext-authz / SecurityPolicy callbacks.
//
// Optional workspace authorization is enforced when ?workspace=<ws> or
// X-Kubeport-Workspace is supplied. On success, returns 200 OK and echoes
// X-Kubeport-User, X-Kubeport-Workspace, and X-Kubeport-Role headers for
// forwarding to upstream backends.
func (s *Server) authVerify(w http.ResponseWriter, r *http.Request) {
	queryWS := strings.TrimSpace(r.URL.Query().Get("workspace"))
	reqWS := queryWS
	if reqWS == "" {
		reqWS = strings.TrimSpace(r.Header.Get(api.HeaderWorkspace))
	}

	token := auth.Bearer(r)
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Api-Key"))
	}

	// Fast path for 3-part Ed25519 STS JWTs minted by /v1/sts/token.
	if s.sts != nil && strings.Count(token, ".") == 2 && !strings.HasPrefix(token, auth.SessionPrefix) {
		claims, err := s.sts.Verify(token)
		if err != nil {
			writeErr(w, api.Unauthenticated("invalid STS token: "+err.Error(), "mint a fresh token via POST /v1/sts/token"))
			return
		}
		if claims.Cluster != "" && claims.Cluster != s.cfg.ClusterName {
			writeErr(w, api.Forbidden("STS token cluster "+claims.Cluster+" does not match "+s.cfg.ClusterName, ""))
			return
		}
		if s.users != nil && claims.Subject != "" {
			if rec, ok := s.users.get(claims.Subject); ok && rec != nil && rec.Disabled {
				writeErr(w, api.Unauthenticated(auth.ErrAccountDisabled.Error(), "account is disabled"))
				return
			}
		}
		if reqWS != "" && claims.Workspace != reqWS {
			writeErr(w, api.Forbidden("STS token workspace "+claims.Workspace+" does not match "+reqWS, ""))
			return
		}
		ws := claims.Workspace
		if ws == "" {
			ws = reqWS
		}
		if ws == "" {
			writeErr(w, api.Forbidden("STS token has no workspace scope", ""))
			return
		}
		w.Header().Set("X-Kubeport-User", claims.Subject)
		w.Header().Set("X-Kubeport-Workspace", ws)
		w.Header().Set("X-Kubeport-Role", "sts")
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"kind":          "sts-jwt",
			"user":          claims.Subject,
			"workspace":     ws,
			"scope":         claims.Scope,
		})
		return
	}

	// Standard API key or session token path (also honors X-Api-Key by synthesizing Authorization).
	authReq := r
	if auth.Bearer(r) == "" && token != "" {
		authReq = r.Clone(r.Context())
		authReq.Header = r.Header.Clone()
		authReq.Header.Set("Authorization", "Bearer "+token)
	}
	p, err := s.authenticate(authReq)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), "supply a valid API key, session token, or STS JWT"))
		return
	}
	if reqWS == "" {
		reqWS = resolveWorkspace(p, "")
	}
	if !p.IsPlatformAdmin() && reqWS == "" {
		writeErr(w, api.Forbidden("workspace scope is required", "supply ?workspace=<ws> or a single-workspace credential"))
		return
	}
	if reqWS != "" {
		if err := p.Authorize(reqWS); err != nil {
			writeErr(w, api.Forbidden(err.Error(), "caller is not authorized for workspace "+reqWS))
			return
		}
	}
	role := "user"
	if p.IsPlatformAdmin() {
		role = "platform_admin"
	}
	w.Header().Set("X-Kubeport-User", p.QualifiedUser())
	w.Header().Set("X-Kubeport-Workspace", reqWS)
	w.Header().Set("X-Kubeport-Role", role)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"kind":          "credential",
		"user":          p.QualifiedUser(),
		"workspace":     reqWS,
		"role":          role,
	})
}
