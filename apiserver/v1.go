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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/sts"
)

const (
	// headerStandardIdemKey is the Google AIP / IETF standard idempotency header.
	headerStandardIdemKey = "Idempotency-Key"
	idempotencyTTL        = 24 * time.Hour
)

// jwks answers GET /.well-known/jwks.json with the API server's public Ed25519
// key set. Public by design so edge data-plane gateways verify STS JWTs offline.
func (s *Server) jwks(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "public, max-age=300")
	writeJSON(w, http.StatusOK, s.sts.JWKS())
}

// stsToken answers POST /v1/sts/token, minting a short-lived Ed25519 JWT
// strictly bounded to the caller's authorized cluster and workspace scope.
func (s *Server) stsToken(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	var body struct {
		Audience   string `json:"audience"`
		Cluster    string `json:"cluster"`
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
	if body.Workspace == "" {
		body.Workspace = r.Header.Get(api.HeaderWorkspace)
	}
	body.Workspace = resolveWorkspace(p, body.Workspace)
	if len(p.Workspaces) > 0 && body.Workspace == "" {
		writeErr(w, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for a workspace-scoped credential",
			Hint:    "specify workspace in the request body or X-Kubeport-Workspace header",
		})
		return
	}
	if err := p.Authorize(body.Workspace); err != nil {
		writeErr(w, api.Forbidden(err.Error(), "requested workspace exceeds caller scope"))
		return
	}
	if _, err := s.localRemote(body.Cluster); err != nil {
		writeErr(w, err)
		return
	}

	var ttl time.Duration
	if body.TTLSeconds > 0 {
		ttl = time.Duration(body.TTLSeconds) * time.Second
	}
	resp, err := s.sts.Issue(&sts.TokenRequest{
		Subject:   p.QualifiedUser(),
		Audience:  body.Audience,
		Workspace: body.Workspace,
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

// v1WorkspaceMetering answers GET /v1/workspaces/{workspace}/metering.
func (s *Server) v1WorkspaceMetering(w http.ResponseWriter, r *http.Request) {
	ws := chi.URLParam(r, "workspace")
	if ws != "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	s.metering(w, r)
}

// v1WorkspaceVolumeFile answers /v1/workspaces/{workspace}/volumes/{volume}/fs/{action}.
func (s *Server) v1WorkspaceVolumeFile(w http.ResponseWriter, r *http.Request) {
	ws := chi.URLParam(r, "workspace")
	if ws != "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	s.proxyVolumeFile(w, r)
}

// v1WorkspaceCollection serves canonical Google AIP workspace-scoped REST paths:
//
//	/v1/workspaces/{workspace}/{collection}[/{name}[:action]]
func (s *Server) v1WorkspaceCollection(w http.ResponseWriter, r *http.Request) {
	ws := chi.URLParam(r, "workspace")
	if ws != "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	if cluster := r.URL.Query().Get("cluster"); cluster != "" && r.Header.Get(api.HeaderCluster) == "" {
		r.Header.Set(api.HeaderCluster, cluster)
	}
	collection := chi.URLParam(r, "collection")
	tail := chi.URLParam(r, "*")
	if isStreamingAction(tail) {
		s.serveKindByPath(w, r, collection, tail)
		return
	}
	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		s.serveKindByPath(rw, req, collection, tail)
	})
}

// v1Collection serves canonical Google AIP top-level collection REST paths:
//
//	/v1/{collection}[/{name}[:action]]
func (s *Server) v1Collection(w http.ResponseWriter, r *http.Request) {
	if cluster := r.URL.Query().Get("cluster"); cluster != "" && r.Header.Get(api.HeaderCluster) == "" {
		r.Header.Set(api.HeaderCluster, cluster)
	}
	if ws := r.URL.Query().Get("workspace"); ws != "" && r.Header.Get(api.HeaderWorkspace) == "" {
		r.Header.Set(api.HeaderWorkspace, ws)
	}
	collection := chi.URLParam(r, "collection")
	tail := chi.URLParam(r, "*")
	if isStreamingAction(tail) {
		s.serveKindByPath(w, r, collection, tail)
		return
	}
	s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
		s.serveKindByPath(rw, req, collection, tail)
	})
}

// isStreamingAction reports whether the path tail addresses an action that the
// JSON idempotency cache must keep its hands off: :upload and :exec stream
// bytes in or out, and :dumpStacks answers with what the cluster is doing *now*,
// which a 24-hour replay of yesterday's hang would misreport.
func isStreamingAction(tail string) bool {
	tail = strings.Trim(tail, "/")
	return strings.HasSuffix(tail, ":upload") ||
		strings.HasSuffix(tail, ":exec") ||
		strings.HasSuffix(tail, ":dumpStacks")
}

// responseCapture buffers a small JSON handler response without pulling
// net/http/httptest into production binaries.
type responseCapture struct {
	header http.Header
	code   int
	body   bytes.Buffer
}

func newResponseCapture() *responseCapture {
	return &responseCapture{header: make(http.Header)}
}

func (c *responseCapture) Header() http.Header { return c.header }

func (c *responseCapture) WriteHeader(code int) {
	if c.code == 0 {
		c.code = code
	}
}

func (c *responseCapture) Write(p []byte) (int, error) {
	if c.code == 0 {
		c.code = http.StatusOK
	}
	return c.body.Write(p)
}

// withIdempotency enforces 24-hour Idempotency-Key replay and conflict
// detection on mutating /v1 REST requests.
func (s *Server) withIdempotency(w http.ResponseWriter, r *http.Request, next http.HandlerFunc) {
	idemKey := strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerIdemKey))
	}
	if idemKey == "" || (r.Method != http.MethodPost && r.Method != http.MethodPatch && r.Method != http.MethodPut) {
		next(w, r)
		return
	}
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	r = r.WithContext(withAuthPrincipal(r.Context(), p))
	if r.Header.Get(headerIdemKey) == "" {
		r.Header.Set(headerIdemKey, idemKey)
	}

	rawBody, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		writeErr(w, api.BadRequest("read body: "+err.Error(), ""))
		return
	}
	if len(rawBody) > maxBody {
		writeErr(w, &api.Error{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: fmt.Sprintf("request body exceeds %d bytes", maxBody),
		})
		return
	}
	r.Body = io.NopCloser(bytes.NewReader(rawBody))
	sum := sha256.Sum256(rawBody)
	reqHash := hex.EncodeToString(sum[:])

	cluster := r.Header.Get(api.HeaderCluster)
	if cluster == "" {
		cluster = r.URL.Query().Get("cluster")
	}
	ws := resolveWorkspace(p, r.Header.Get(api.HeaderWorkspace))
	if ws == "" {
		ws = resolveWorkspace(p, r.URL.Query().Get("workspace"))
	}
	scope := p.QualifiedUser() + "|" + cluster + "|" + ws + "|" + r.Method + ":" + r.URL.Path

	now := time.Now().UTC()
	if existing, ok := s.idem.get(scope, idemKey, now); ok {
		if existing.requestHash != reqHash {
			writeErr(w, &api.Error{
				Status:  http.StatusConflict,
				Code:    "IDEMPOTENCY_CONFLICT",
				Message: "Idempotency-Key was already used with a different request payload",
				Hint:    "generate a fresh Idempotency-Key for a different request",
			})
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Idempotency-Replayed", "true")
		w.WriteHeader(existing.statusCode)
		_, _ = w.Write(existing.responseBody)
		return
	}

	rec := newResponseCapture()
	next(rec, r)
	for k, vals := range rec.Header() {
		for _, v := range vals {
			w.Header().Add(k, v)
		}
	}
	status := rec.code
	if status == 0 {
		status = http.StatusOK
	}
	respBytes := rec.body.Bytes()
	if status >= 200 && status < 300 {
		s.idem.save(scope, idemKey, idempotencyRecord{
			requestHash:  reqHash,
			statusCode:   status,
			responseBody: respBytes,
			expiresAt:    now.Add(idempotencyTTL),
		}, now)
	}
	w.WriteHeader(status)
	_, _ = w.Write(respBytes)
}
