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
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/sts"
)

// jwks answers GET /.well-known/jwks.json with the API server's public Ed25519 JWKS.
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
// strictly bounded to the caller's authorized cluster and namespace scope.
func (s *Server) stsToken(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	var body struct {
		Audience   string `json:"audience"`
		Cluster    string `json:"cluster"`
		Namespace  string `json:"namespace"`
		Workspace  string `json:"workspace"`
		Scope      string `json:"scope"`
		Resource   string `json:"resource"`
		TTLSeconds int64  `json:"ttl_seconds"`
	}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10))
		if err != nil {
			writeErr(w, api.BadRequest("read request body: "+err.Error(), ""))
			return
		}
		if len(bytes.TrimSpace(raw)) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeErr(w, api.BadRequest("invalid json body: "+err.Error(), ""))
				return
			}
		}
	}
	if body.Cluster == "" {
		body.Cluster = r.Header.Get(api.HeaderCluster)
	}
	if body.Cluster == "" {
		body.Cluster = s.cfg.ClusterName
	}
	ns := strings.TrimSpace(body.Namespace)
	if ns == "" {
		ns = strings.TrimSpace(body.Workspace)
	}
	if ns == "" {
		ns = resolveRequestedNamespace(r)
	}
	if err := s.checkCluster(body.Cluster); err != nil {
		writeErr(w, err)
		return
	}
	if ns != "" {
		if !p.AllowsNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
			return
		}
		if err := s.requireNamespaceExists(r.Context(), body.Cluster, ns); err != nil {
			writeErr(w, err)
			return
		}
		if !p.CanWriteNamespace(ns) && !isReadOnlySTSScope(body.Scope) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and may only mint read-only STS scopes", "pass a :read or :ro scope"))
			return
		}
	} else if !p.AllowsNamespace("*") {
		writeErr(w, api.BadRequest("namespace is required for namespace-restricted credentials", "pass namespace in the STS request body or X-Kubeport-Namespace"))
		return
	}

	var ttl time.Duration
	if body.TTLSeconds > 0 {
		ttl = time.Duration(body.TTLSeconds) * time.Second
	}
	resp, err := s.sts.Issue(&sts.TokenRequest{
		Subject:   p.QualifiedUser(),
		Audience:  body.Audience,
		Namespace: ns,
		Workspace: ns,
		Cluster:   body.Cluster,
		Scope:     body.Scope,
		Resource:  body.Resource,
		TTL:       ttl,
	})
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	writeJSON(w, http.StatusOK, resp)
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
