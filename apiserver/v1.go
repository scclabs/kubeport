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
	"bytes"
	"net/http"
	"strings"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

var allowedSTSAudiences = map[string]bool{
	"":              true,
	"kubeport":      true,
	"fileserver":    true,
	"observability": true,
	"sshgw":         true,
	"ssh-gateway":   true,
	"inference":     true,
}

var allowedSTSScopes = map[string]bool{
	"files:ro":         true,
	"files:read":       true,
	"files:rw":         true,
	"metrics:read":     true,
	"ssh:connect":      true,
	"inference:invoke": true,
}

// jwks answers GET /.well-known/jwks.json and GET /v1/.well-known/jwks.json.
func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, s.sts.JWKS())
}

// capabilities answers GET /v1/capabilities with live operator discovery and defaults.
func (s *Server) capabilities(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	s.syncDiscovery(r.Context(), false)
	writeJSON(w, http.StatusOK, s.cache.Capabilities(r.Context()))
}

// stsToken answers POST /v1/sts/token, minting a short-lived Ed25519 JWT
// strictly bounded to the caller's authorized namespace and allowlisted
// data-plane audience/scope (S-09, S-31).
func (s *Server) stsToken(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	var body struct {
		Audience   string `json:"audience"`
		Namespace  string `json:"namespace"`
		Scope      string `json:"scope"`
		Resource   string `json:"resource"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	raw, err := api.ReadBodyOptional(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := api.UnmarshalBodyStrict(raw, &body); err != nil {
			writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
			return
		}
	}

	aud := strings.TrimSpace(body.Audience)
	if !allowedSTSAudiences[aud] {
		writeErr(w, api.BadRequest("unsupported STS audience "+aud, "allowed audiences: fileserver, observability, sshgw, inference"))
		return
	}
	if body.TTLSeconds < 0 {
		writeErr(w, api.BadRequest("ttl_seconds must be non-negative", ""))
		return
	}
	if res := strings.TrimSpace(body.Resource); res != "" {
		if strings.Contains(res, "..") || hasControlChars(res) {
			writeErr(w, api.BadRequest("invalid STS resource restriction", ""))
			return
		}
	}
	if scope := strings.TrimSpace(body.Scope); scope != "" {
		if !validateSTSScopes(scope) {
			writeErr(w, api.BadRequest("unsupported STS scope "+scope, "allowed scopes: files:ro, files:rw, metrics:read, ssh:connect, inference:invoke"))
			return
		}
	}

	ns := strings.TrimSpace(body.Namespace)
	if ns == "" {
		ns = resolveRequestedNamespace(r)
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
		if !p.CanWriteNamespace(ns) && !isReadOnlySTSScope(body.Scope) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and may only mint read-only STS scopes", "pass a :read or :ro scope"))
			return
		}
	} else if !p.IsClusterAdmin() {
		writeErr(w, api.BadRequest("namespace is required for namespace-restricted credentials", "pass namespace in the STS request body or X-Kubeport-Namespace"))
		return
	}

	ttl := sts.ClampTTLSeconds(body.TTLSeconds)
	resp, err := s.sts.Issue(&sts.TokenRequest{
		Subject:   p.QualifiedUser(),
		Audience:  aud,
		Namespace: ns,
		Workspace: ns,
		Cluster:   s.cfg.ClusterName,
		Scope:     strings.TrimSpace(body.Scope),
		Resource:  strings.TrimSpace(body.Resource),
		TTL:       ttl,
	})
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	writeJSON(w, http.StatusOK, resp)
}

func validateSTSScopes(scope string) bool {
	fields := strings.FieldsFunc(strings.TrimSpace(scope), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		if !allowedSTSScopes[strings.TrimSpace(f)] {
			return false
		}
	}
	return true
}

func isReadOnlySTSScope(scope string) bool {
	fields := strings.FieldsFunc(strings.TrimSpace(scope), func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	})
	if len(fields) == 0 {
		return false
	}
	for _, f := range fields {
		s := strings.TrimSpace(f)
		if !strings.HasSuffix(s, ":read") && !strings.HasSuffix(s, ":ro") {
			return false
		}
	}
	return true
}

func hasControlChars(s string) bool {
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}
