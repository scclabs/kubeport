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

// authVerify validates a caller's API key, trusted delegated JWT, or Ed25519 STS JWT
// for edge Gateway API ext-authz / SecurityPolicy callbacks.
func (s *Server) authVerify(w http.ResponseWriter, r *http.Request) {
	reqNS := resolveRequestedNamespace(r)

	token := auth.Bearer(r)
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Api-Key"))
	}

	// Fast path for 3-part Ed25519 STS JWTs minted by /v1/sts/token.
	if s.sts != nil && strings.Count(token, ".") == 2 && !strings.HasPrefix(token, "kp_") {
		claims, err := s.sts.Verify(token)
		if err != nil {
			writeErr(w, api.Unauthenticated("invalid STS token: "+err.Error(), "mint a fresh token via POST /v1/sts/token"))
			return
		}
		if claims.Cluster != "" && claims.Cluster != s.cfg.ClusterName {
			writeErr(w, api.Forbidden("STS token cluster "+claims.Cluster+" does not match "+s.cfg.ClusterName, ""))
			return
		}
		claimNS := strings.TrimSpace(claims.Namespace)
		if claimNS == "" {
			claimNS = strings.TrimSpace(claims.Workspace)
		}
		if reqNS != "" && claimNS != reqNS {
			writeErr(w, api.Forbidden("STS token namespace "+claimNS+" does not match "+reqNS, ""))
			return
		}
		ns := claimNS
		if ns == "" {
			ns = reqNS
		}
		if ns == "" {
			writeErr(w, api.Forbidden("STS token has no namespace scope", ""))
			return
		}
		if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
			writeErr(w, err)
			return
		}
		w.Header().Set("X-Kubeport-User", claims.Subject)
		w.Header().Set("X-Kubeport-Namespace", ns)
		w.Header().Set("X-Auth-Request-Namespace", ns)
		w.Header().Set("X-Kubeport-Workspace", ns)
		w.Header().Set("X-Kubeport-Role", "sts")
		writeJSON(w, http.StatusOK, map[string]any{
			"authenticated": true,
			"kind":          "sts-jwt",
			"user":          claims.Subject,
			"namespace":     ns,
			"workspace":     ns,
			"scope":         claims.Scope,
		})
		return
	}

	// Standard API key or trusted JWT path.
	authReq := r
	if auth.Bearer(r) == "" && token != "" {
		authReq = r.Clone(r.Context())
		authReq.Header = r.Header.Clone()
		authReq.Header.Set("Authorization", "Bearer "+token)
	}
	p, err := s.authenticate(authReq)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), "supply a valid API key, trusted JWT, or STS JWT"))
		return
	}
	if reqNS != "" {
		if !p.AllowsNamespace(reqNS) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+reqNS, ""))
			return
		}
		if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, reqNS); err != nil {
			writeErr(w, err)
			return
		}
	}
	w.Header().Set("X-Kubeport-User", p.QualifiedUser())
	w.Header().Set("X-Kubeport-Namespace", reqNS)
	w.Header().Set("X-Auth-Request-Namespace", reqNS)
	w.Header().Set("X-Kubeport-Workspace", reqNS)
	writeJSON(w, http.StatusOK, map[string]any{
		"authenticated": true,
		"kind":          "credential",
		"user":          p.QualifiedUser(),
		"namespace":     reqNS,
		"workspace":     reqNS,
	})
}
