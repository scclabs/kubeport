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
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

// authVerify validates a caller's API key, trusted delegated JWT, or Ed25519 STS JWT
// for edge Gateway API ext-authz / SecurityPolicy callbacks.
//
// Optional query/header constraints:
//   - audience / X-Kubeport-Expected-Audience: required aud claim for STS tokens.
//   - scope / X-Kubeport-Required-Scope: required scope (e.g. "metrics:read").
//   - require_namespace / X-Kubeport-Require-Namespace: when true, rejects
//     requests that do not resolve a non-empty authorized namespace.
func (s *Server) authVerify(w http.ResponseWriter, r *http.Request) {
	reqNS, err := verifyNamespace(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	expectedAud, err := verifyConstraint(r, "X-Kubeport-Expected-Audience", "audience")
	if err != nil {
		writeErr(w, err)
		return
	}
	requiredScope, err := verifyConstraint(r, "X-Kubeport-Required-Scope", "scope")
	if err != nil {
		writeErr(w, err)
		return
	}
	// Either channel may turn the namespace requirement on; neither can turn it off.
	requireNS := parseBoolParam(r.Header.Get("X-Kubeport-Require-Namespace")) ||
		parseBoolParam(r.URL.Query().Get("require_namespace"))

	token := auth.Bearer(r)
	if token == "" {
		token = strings.TrimSpace(r.Header.Get("X-Api-Key"))
	}

	// Fast path for 3-part Ed25519 STS JWTs minted by /v1/sts/token.
	// Only return immediately on success or explicit audience mismatch; any other
	// verification error falls through to s.authenticate so Workspace SA JWTs and
	// trusted OIDC/JWKS JWTs are verified properly (and invalid 3-part tokens still
	// fail closed inside s.authenticate).
	if s.sts != nil && strings.Count(token, ".") == 2 && !strings.HasPrefix(token, "kp_") {
		claims, err := s.sts.VerifyWithAudience(token, expectedAud)
		if err != nil {
			if errors.Is(err, sts.ErrAudienceMismatch) {
				writeErr(w, api.Forbidden(err.Error(), "mint an STS token with matching audience via POST /v1/sts/token"))
				return
			}
		} else {
			if claims.Cluster != "" && claims.Cluster != s.cfg.ClusterName {
				writeErr(w, api.Forbidden("STS token cluster "+claims.Cluster+" does not match "+s.cfg.ClusterName, ""))
				return
			}
			if requiredScope != "" && !stsScopeAllows(claims.Scope, requiredScope) {
				writeErr(w, api.Forbidden("STS token scope "+claims.Scope+" does not allow "+requiredScope, ""))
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
			if hasControlOrCRLF(ns) {
				writeErr(w, api.Forbidden("STS token namespace contains invalid characters", ""))
				return
			}
			if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
				writeErr(w, err)
				return
			}
			safeSub := sanitizeHeaderValue(claims.Subject)
			safeNS := sanitizeHeaderValue(ns)
			w.Header().Set("X-Kubeport-User", safeSub)
			w.Header().Set("X-Kubeport-Namespace", safeNS)
			w.Header().Set("X-Auth-Request-Namespace", safeNS)
			w.Header().Set("X-Kubeport-Workspace", safeNS)
			w.Header().Set("X-Kubeport-Role", "sts")
			if claims.Audience != "" {
				w.Header().Set("X-Kubeport-Audience", sanitizeHeaderValue(claims.Audience))
			}
			if claims.Scope != "" {
				w.Header().Set("X-Kubeport-Scope", sanitizeHeaderValue(claims.Scope))
			}
			writeJSON(w, http.StatusOK, map[string]any{
				"authenticated": true,
				"kind":          "sts-jwt",
				"user":          claims.Subject,
				"namespace":     ns,
				"workspace":     ns,
				"audience":      claims.Audience,
				"scope":         claims.Scope,
			})
			return
		}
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
	if requiredScope != "" {
		if !p.AllowsScope(requiredScope) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed for scope "+requiredScope, ""))
			return
		}
	} else if p.HasRestrictedScopes() {
		// Fail closed: a scope-restricted credential (e.g. metrics:read) must not
		// pass an /v1/auth/verify callback that did not explicitly request a scope.
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is restricted to scopes ["+strings.Join(p.Scopes, ",")+"]", "specify ?scope= on /v1/auth/verify"))
		return
	}
	if requireNS && reqNS == "" {
		writeErr(w, api.BadRequest("namespace is required for /v1/auth/verify", "pass ?namespace= or X-Kubeport-Namespace"))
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
	safeUser := sanitizeHeaderValue(p.QualifiedUser())
	safeNS := sanitizeHeaderValue(reqNS)
	w.Header().Set("X-Kubeport-User", safeUser)
	w.Header().Set("X-Kubeport-Namespace", safeNS)
	w.Header().Set("X-Auth-Request-Namespace", safeNS)
	w.Header().Set("X-Kubeport-Workspace", safeNS)
	if len(p.Scopes) > 0 {
		w.Header().Set("X-Kubeport-Scopes", sanitizeHeaderValue(strings.Join(p.Scopes, ",")))
	}
	out := map[string]any{
		"authenticated": true,
		"kind":          "credential",
		"user":          p.QualifiedUser(),
		"namespace":     reqNS,
		"workspace":     reqNS,
	}
	if len(p.Scopes) > 0 {
		out["scopes"] = p.Scopes
	}
	writeJSON(w, http.StatusOK, out)
}

// verifyNamespace resolves the target namespace from header/query parameters
// and rejects conflicting values across channels (for example a client-spoofed
// X-Kubeport-Namespace header disagreeing with a gateway-pinned ?namespace=).
func verifyNamespace(r *http.Request) (string, error) {
	ns, err := verifyConstraint(r, api.HeaderNamespace, "namespace")
	if err != nil {
		return "", err
	}
	ws, err := verifyConstraint(r, api.HeaderWorkspace, "workspace")
	if err != nil {
		return "", err
	}
	if ns != "" && ws != "" && ns != ws {
		return "", api.BadRequest("namespace conflicts with workspace", "")
	}
	if ns != "" {
		return ns, nil
	}
	return ws, nil
}

// verifyConstraint reads an ext-authz constraint from the gateway-set header,
// falling back to the query string. Envoy forwards the client's original query
// to the auth service, so a query value that disagrees with the header is a
// client trying to swap the constraint and is rejected.
func verifyConstraint(r *http.Request, header, query string) (string, error) {
	h := strings.TrimSpace(r.Header.Get(header))
	q := strings.TrimSpace(r.URL.Query().Get(query))
	if hasControlOrCRLF(h) || hasControlOrCRLF(q) {
		return "", api.BadRequest(header+" / ?"+query+" contains invalid control characters", "")
	}
	if h != "" && q != "" && h != q {
		return "", api.BadRequest(header+" conflicts with ?"+query+"=", "")
	}
	if h != "" {
		return h, nil
	}
	return q, nil
}

func hasControlOrCRLF(s string) bool {
	for i := range len(s) {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

func sanitizeHeaderValue(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, s)
}

func parseBoolParam(v string) bool {
	if v == "" {
		return false
	}
	b, err := strconv.ParseBool(v)
	return err == nil && b
}

func stsScopeAllows(granted, required string) bool {
	required = strings.TrimSpace(required)
	if required == "" {
		return true
	}
	for _, field := range strings.FieldsFunc(granted, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		if identity.MatchPattern(strings.TrimSpace(field), required) {
			return true
		}
	}
	return false
}
