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

// Package api exposes kubeport-cloud's Huma v2 + chi/v5 OpenAPI 3.1 REST server
// alongside the JWKS endpoint, multi-cluster proxy, and optional Web Console host.
package api

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"path"
	"strings"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humachi"
	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/aigateway"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/pricing"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

//go:embed docs.html
var docsHTML []byte

func init() {
	huma.NewError = func(status int, msg string, errs ...error) huma.StatusError {
		code := statusCodeName(status)
		hint := ""
		if len(errs) > 0 && errs[0] != nil {
			var apiErr *APIError
			if errors.As(errs[0], &apiErr) {
				if apiErr.Status > 0 {
					status = apiErr.Status
				}
				return apiErr
			}
			var clusterErr *clusterclient.APIError
			if errors.As(errs[0], &clusterErr) {
				if clusterErr.Status > 0 {
					status = clusterErr.Status
				}
				return &APIError{
					Status:    status,
					Code:      clusterErr.Code,
					Message:   clusterErr.Message,
					Hint:      clusterErr.Hint,
					Retryable: clusterErr.Retryable,
				}
			}
			hint = errs[0].Error()
			if msg == "" {
				msg = hint
				hint = ""
			}
		}
		return &APIError{
			Status:    status,
			Code:      code,
			Message:   msg,
			Hint:      hint,
			Retryable: status >= 500 || status == http.StatusTooManyRequests,
		}
	}
}

// APIError is kubeport-cloud's unified error envelope matching kpctl / kp-apiserver.
type APIError struct {
	Status    int    `json:"-"`
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Retryable bool   `json:"retryable,omitempty"`
}

func (e *APIError) Error() string { return e.Message }
func (e *APIError) GetStatus() int {
	if e.Status <= 0 {
		return http.StatusInternalServerError
	}
	return e.Status
}

func newAPIError(status int, code, msg, hint string) error {
	if code == "" {
		code = statusCodeName(status)
	}
	return &APIError{
		Status:    status,
		Code:      code,
		Message:   msg,
		Hint:      hint,
		Retryable: status >= 500 || status == http.StatusTooManyRequests,
	}
}

func statusCodeName(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "INVALID_ARGUMENT"
	case http.StatusUnauthorized:
		return "UNAUTHENTICATED"
	case http.StatusForbidden:
		return "PERMISSION_DENIED"
	case http.StatusNotFound:
		return "NOT_FOUND"
	case http.StatusConflict:
		return "CONFLICT"
	case http.StatusTooManyRequests:
		return "RATE_LIMITED"
	case http.StatusServiceUnavailable:
		return "SERVICE_UNAVAILABLE"
	default:
		if status >= 500 {
			return "INTERNAL_ERROR"
		}
		return "BAD_REQUEST"
	}
}

// Server serves kubeport-cloud's commercial API, JWKS endpoint, multi-cluster proxy, and UI.
type Server struct {
	Store          store.Store
	Sessions       *auth.SessionStore
	Signer         *auth.Signer
	Client         *clusterclient.Client
	Market         *pricing.MarketClient
	AIGateway      *aigateway.Gateway
	DefaultCluster string
	Version        string
	ConsoleFS      fs.FS
}

type principalCtxKey struct{}

// Handler returns the complete HTTP router for kubeport-cloud.
func (s *Server) Handler() http.Handler {
	if s.Version == "" {
		s.Version = "dev"
	}
	if s.Market == nil {
		s.Market = pricing.NewMarketClient("")
	}

	r := chi.NewRouter()
	r.Use(s.corsAndHeaders)
	r.Use(s.authMiddleware)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "service": "kubeport-cloud"})
	})
	r.Get("/readyz", func(w http.ResponseWriter, req *http.Request) {
		if _, err := s.Store.ListClusters(req.Context()); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, &APIError{
				Status:    http.StatusServiceUnavailable,
				Code:      "NOT_READY",
				Message:   err.Error(),
				Retryable: true,
			})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
	})
	r.Get("/.well-known/jwks.json", func(w http.ResponseWriter, _ *http.Request) {
		if s.Signer == nil {
			writeJSON(w, http.StatusServiceUnavailable, &APIError{
				Status:  http.StatusServiceUnavailable,
				Code:    "JWKS_UNAVAILABLE",
				Message: "JWT signer is not configured",
			})
			return
		}
		w.Header().Set("Cache-Control", "public, max-age=300")
		writeJSON(w, http.StatusOK, s.Signer.JWKS())
	})
	r.Get("/docs", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(docsHTML)
	})
	r.Get("/openapi.json", func(w http.ResponseWriter, req *http.Request) {
		http.Redirect(w, req, "/v1/openapi.json", http.StatusFound)
	})

	cfg := huma.DefaultConfig("kubeport-cloud API", s.Version)
	cfg.OpenAPIPath = "/v1/openapi"
	cfg.SchemasPath = "/v1/schemas"
	cfg.DocsPath = ""
	cfg.CreateHooks = nil
	cfg.Components.SecuritySchemes = map[string]*huma.SecurityScheme{
		"bearerAuth": {
			Type:        "http",
			Scheme:      "bearer",
			Description: "kubeport-cloud session token (kp_sess_...) or API key (kp_sk_...)",
		},
	}

	if s.AIGateway == nil {
		s.AIGateway = aigateway.New(s.Store)
	}

	humaAPI := humachi.New(r, cfg)
	s.registerCoreRoutes(humaAPI)
	s.registerBillingRoutes(humaAPI)
	s.registerAIGatewayRoutes(humaAPI)

	r.Mount("/ai/v1", s.AIGateway.Handler())
	r.Handle("/v1/*", s.proxyHandler())
	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		if strings.HasPrefix(req.URL.Path, "/v1/") || req.URL.Path == "/v1" {
			s.proxyHandler().ServeHTTP(w, req)
			return
		}
		if s.ConsoleFS != nil {
			s.serveConsole(w, req)
			return
		}
		writeJSON(w, http.StatusNotFound, &APIError{
			Status:  http.StatusNotFound,
			Code:    "NOT_FOUND",
			Message: "route not found",
			Hint:    "see GET /docs or GET /v1/openapi.json for available endpoints",
		})
	})

	// Normalize /api/v1/* -> /v1/* and /api/ai/v1/* -> /ai/v1/* so both CLI/SDK and Web Console
	// exercise the exact same handlers.
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.URL.Path == "/api/v1" || strings.HasPrefix(req.URL.Path, "/api/v1/") {
			cloned := req.Clone(req.Context())
			cloned.URL.Path = strings.TrimPrefix(req.URL.Path, "/api")
			if cloned.URL.RawPath != "" {
				cloned.URL.RawPath = strings.TrimPrefix(cloned.URL.RawPath, "/api")
			}
			req = cloned
		} else if req.URL.Path == "/api/ai/v1" || strings.HasPrefix(req.URL.Path, "/api/ai/v1/") {
			cloned := req.Clone(req.Context())
			cloned.URL.Path = strings.TrimPrefix(req.URL.Path, "/api")
			if cloned.URL.RawPath != "" {
				cloned.URL.RawPath = strings.TrimPrefix(cloned.URL.RawPath, "/api")
			}
			req = cloned
		} else if req.URL.Path == "/api/healthz" || req.URL.Path == "/api/readyz" {
			cloned := req.Clone(req.Context())
			cloned.URL.Path = strings.TrimPrefix(req.URL.Path, "/api")
			req = cloned
		}
		r.ServeHTTP(w, req)
	})
}

func (s *Server) corsAndHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		if origin := req.Header.Get("Origin"); origin != "" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Kubeport-Cluster, X-Kubeport-Workspace, X-Api-Key")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		}
		if req.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, req)
	})
}

func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		tok := extractBearerOrCookie(req)
		if tok != "" {
			if p := s.resolveToken(req.Context(), tok); p != nil {
				req = req.WithContext(context.WithValue(req.Context(), principalCtxKey{}, p))
			}
		}
		next.ServeHTTP(w, req)
	})
}

func extractBearerOrCookie(req *http.Request) string {
	if authz := strings.TrimSpace(req.Header.Get("Authorization")); authz != "" {
		if len(authz) > 7 && strings.EqualFold(authz[:7], "Bearer ") {
			return strings.TrimSpace(authz[7:])
		}
	}
	if c, err := req.Cookie("kp_session"); err == nil && strings.TrimSpace(c.Value) != "" {
		return strings.TrimSpace(c.Value)
	}
	return ""
}

func (s *Server) resolveToken(ctx context.Context, tok string) *auth.Principal {
	if strings.HasPrefix(tok, auth.SessionPrefix) && s.Sessions != nil {
		username, ok := s.Sessions.Lookup(tok)
		if !ok {
			return nil
		}
		u, err := s.Store.GetUser(ctx, username)
		if err != nil || u.Disabled {
			return nil
		}
		return auth.PrincipalFromUser(u)
	}
	if strings.HasPrefix(tok, auth.KeyPrefix) {
		k, err := s.Store.LookupAPIKeyByHash(ctx, auth.HashToken(tok))
		if err != nil || k.Revoked {
			return nil
		}
		u, err := s.Store.GetUser(ctx, k.Username)
		if err != nil || u.Disabled {
			return nil
		}
		p := auth.PrincipalFromUser(u)
		if k.Role != "" {
			p.Role = k.Role
			p.Groups = auth.DeriveGroups(k.Role, u.Groups)
			p.PlatformAdmin = strings.EqualFold(k.Role, "platform_admin")
		}
		if len(k.Workspaces) > 0 {
			p.Workspaces = append([]string(nil), k.Workspaces...)
		}
		return p
	}
	return nil
}

func principalFrom(ctx context.Context) *auth.Principal {
	p, _ := ctx.Value(principalCtxKey{}).(*auth.Principal)
	return p
}

func requireAuth(ctx context.Context) (*auth.Principal, error) {
	p := principalFrom(ctx)
	if p == nil {
		return nil, newAPIError(http.StatusUnauthorized, "UNAUTHENTICATED", "authentication required", "login via POST /v1/auth/login or supply an API key")
	}
	return p, nil
}

func requireAdmin(ctx context.Context) (*auth.Principal, error) {
	p, err := requireAuth(ctx)
	if err != nil {
		return nil, err
	}
	if !p.PlatformAdmin {
		return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", "platform_admin role is required", "")
	}
	return p, nil
}

func requireWorkspace(ctx context.Context, ws string) (*auth.Principal, error) {
	p, err := requireAuth(ctx)
	if err != nil {
		return nil, err
	}
	if err := p.Authorize(ws); err != nil {
		return nil, newAPIError(http.StatusForbidden, "PERMISSION_DENIED", err.Error(), "")
	}
	return p, nil
}

func mapStoreError(err error) error {
	if err == nil {
		return nil
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr
	}
	var clusterErr *clusterclient.APIError
	if errors.As(err, &clusterErr) {
		return newAPIError(clusterErr.Status, clusterErr.Code, clusterErr.Message, clusterErr.Hint)
	}
	switch {
	case errors.Is(err, store.ErrNotFound):
		return newAPIError(http.StatusNotFound, "NOT_FOUND", err.Error(), "")
	case errors.Is(err, store.ErrConflict):
		return newAPIError(http.StatusConflict, "CONFLICT", err.Error(), "")
	default:
		msg := err.Error()
		if strings.Contains(msg, "insufficient balance") || strings.Contains(msg, "limit") {
			return newAPIError(http.StatusPaymentRequired, "INSUFFICIENT_BALANCE", msg, "credit the workspace wallet and retry")
		}
		if strings.Contains(msg, "invalid") || strings.Contains(msg, "positive") || strings.Contains(msg, "required") {
			return newAPIError(http.StatusBadRequest, "INVALID_ARGUMENT", msg, "")
		}
		return newAPIError(http.StatusInternalServerError, "INTERNAL_ERROR", msg, "")
	}
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func (s *Server) serveConsole(w http.ResponseWriter, req *http.Request) {
	clean := strings.TrimPrefix(path.Clean("/"+req.URL.Path), "/")
	if clean == "" {
		clean = "index.html"
	}
	if info, err := fs.Stat(s.ConsoleFS, clean); err == nil && !info.IsDir() {
		http.FileServer(http.FS(s.ConsoleFS)).ServeHTTP(w, req)
		return
	}
	raw, err := fs.ReadFile(s.ConsoleFS, "index.html")
	if err != nil {
		writeJSON(w, http.StatusNotFound, &APIError{
			Status:  http.StatusNotFound,
			Code:    "CONSOLE_UNAVAILABLE",
			Message: "web console bundle index.html not found",
		})
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
}
