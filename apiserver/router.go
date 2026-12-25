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
	"fmt"
	"io/fs"
	"mime"
	"net/http"
	"net/url"
	"path"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/contracts"
)

const requestReadTimeout = 30 * time.Second

// Handler returns the complete kp-apiserver HTTP mux, constructed once per Server.
func (s *Server) Handler() http.Handler {
	s.mountOnce.Do(func() {
		s.httpRouter = s.buildRouter()
	})
	return s.httpRouter
}

func (s *Server) buildRouter() http.Handler {
	r := chi.NewRouter()
	// Avoid chi's RealIP middleware so spoofable X-Forwarded-For headers are never trusted.
	r.Use(middleware.RequestID, s.recoverer, s.requestDeadlines, s.securityHeaders, s.accessLog, s.guard.Middleware)

	r.Get("/healthz", s.health)
	r.Get("/readyz", s.ready)
	r.Get("/.well-known/jwks.json", s.jwks)
	r.Get("/metrics", s.adminMetrics)

	// Canonical REST API (/v1).
	r.Route("/v1", func(r chi.Router) {
		r.Get("/version", s.version)
		r.Get("/capabilities", s.capabilities)
		r.Get("/openapi.json", s.serveOpenAPI)
		r.Get("/whoami", s.whoami)
		r.Get("/auth/config", s.authConfig)
		r.Get("/.well-known/jwks.json", s.jwks)
		r.Post("/sts/token", s.stsToken)

		if s.k8sProxy != nil {
			r.Handle("/k8s", s.k8sProxy)
			r.Handle("/k8s/*", s.k8sProxy)
		}
		r.Get("/overview", s.overview)

		instanceTypesHandler := func(w http.ResponseWriter, req *http.Request) {
			rawParam := req.URL.Query().Get("raw")
			wantRaw := rawParam == "true" || rawParam == "1"
			if (req.Method == http.MethodGet || req.Method == http.MethodHead) && !wantRaw {
				s.instanceTypes(w, req)
				return
			}
			if s.aggregated != nil {
				s.aggregated(w, req)
				return
			}
			s.instanceTypes(w, req)
		}
		r.HandleFunc("/instancetypes", instanceTypesHandler)
		r.HandleFunc("/instancetypes/{name}", instanceTypesHandler)
		if s.aggregated != nil {
			r.HandleFunc("/instancetypes/{name}/*", s.aggregated)
		}

		r.HandleFunc("/storageclasses", s.storageClasses)
		r.HandleFunc("/storageclasses/{name}", s.storageClasses)
		r.HandleFunc("/images/public", s.publicImages)

		// Namespace-scoped catalog, Harbor, overview, and file-session routes.
		const nsPrefix = "/namespaces/{namespace}"
		r.Get(nsPrefix+"/overview", s.namespaceOverview)
		r.HandleFunc(nsPrefix+"/instancetypes", s.instanceTypes)
		r.HandleFunc(nsPrefix+"/instancetypes/{name}", s.instanceTypes)
		r.HandleFunc(nsPrefix+"/storageclasses", s.storageClasses)
		r.HandleFunc(nsPrefix+"/storageclasses/{name}", s.storageClasses)
		r.HandleFunc(nsPrefix+"/image-quota", s.imageQuota)
		r.HandleFunc(nsPrefix+"/image-repositories", s.imageRepositories)
		r.HandleFunc(nsPrefix+"/image-repositories/*", s.imageRepositories)
		r.HandleFunc(nsPrefix+"/image-robots", s.imageRobots)
		r.HandleFunc(nsPrefix+"/image-robots/{robotId}", s.imageRobots)
		r.HandleFunc(nsPrefix+"/volumes:file-session", s.volumeFileSession)

		// Policy-driven zero-translation CRD & PVC aggregation + troubleshooting actions.
		policies := contracts.Resources()
		for i := range policies {
			policy := &policies[i]
			if policy.Resource == "instancetypes" {
				continue
			}
			if s.aggregated != nil {
				r.HandleFunc("/"+policy.Resource, s.aggregated)
				if !policy.Namespaced {
					r.HandleFunc("/"+policy.Resource+"/*", s.aggregated)
				}
			}
			if !policy.Namespaced {
				continue
			}

			var ops http.HandlerFunc
			if len(policy.Actions) > 0 {
				ops = s.resourceActionOps(policy)
			}

			nsBase := nsPrefix + "/" + policy.Resource
			if s.aggregated != nil {
				r.HandleFunc(nsBase, s.aggregated)
			}
			switch {
			case ops != nil && s.aggregated != nil:
				r.HandleFunc(nsBase+"/*", func(w http.ResponseWriter, req *http.Request) {
					if isActionTail(chi.URLParam(req, "*")) {
						ops(w, req)
						return
					}
					s.aggregated(w, req)
				})
			case ops != nil:
				r.HandleFunc(nsBase+"/*", ops)
			case s.aggregated != nil:
				r.HandleFunc(nsBase+"/*", s.aggregated)
			}
		}

		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			writeErr(w, api.NotFound("no such endpoint: "+req.URL.Path,
				"see GET /v1/openapi.json for aggregated CRD and management endpoints"))
		})
	})

	legacyRemoved := func(w http.ResponseWriter, req *http.Request) {
		writeErr(w, api.NotFound("no such endpoint: "+req.URL.Path, "legacy /api/v1 routes were removed; use /v1/..."))
	}
	r.HandleFunc("/api", legacyRemoved)
	r.HandleFunc("/api/*", legacyRemoved)

	if !s.cfg.DisableConsole {
		r.Get("/docs", s.serveConsoleIndex)
		r.Get("/docs/", s.serveConsoleIndex)
		r.Get("/*", s.serveConsoleFallback)
	} else {
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			writeErr(w, api.NotFound("no such endpoint: "+req.URL.Path, ""))
		})
	}

	return r
}

func (s *Server) adminMetrics(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if !p.IsClusterAdmin() {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" cannot scrape cluster metrics", "requires cluster-admin role or dedicated --metrics-addr"))
		return
	}
	s.serveMetrics(w, r)
}

func (s *Server) recoverer(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				if err, ok := rec.(error); ok && errors.Is(err, http.ErrAbortHandler) {
					panic(rec)
				}
				s.metrics.panicsRecovered.Add(1)
				s.log.Error("apiserver: panic recovered",
					"requestId", middleware.GetReqID(r.Context()),
					"method", r.Method,
					"path", r.URL.Path,
					"panic", fmt.Sprint(rec),
					"stack", string(debug.Stack()),
				)
				writeErr(w, &api.Error{
					Status:    http.StatusInternalServerError,
					Code:      api.CodeClusterError,
					Message:   "internal server error",
					Retryable: true,
				})
			}
		}()
		next.ServeHTTP(w, r)
	})
}

func (s *Server) requestDeadlines(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !isStreamRequest(r) {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now().Add(requestReadTimeout))
		}
		next.ServeHTTP(w, r)
	})
}

const strictConsoleCSP = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; " +
	"form-action 'none'; frame-ancestors 'none'"

func (s *Server) consoleCSP() string {
	issuer := strings.TrimSpace(s.cfg.OIDCIssuer)
	if issuer == "" {
		return strictConsoleCSP
	}
	u, err := url.Parse(issuer)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return strictConsoleCSP
	}
	return strings.Replace(strictConsoleCSP, "connect-src 'self';", "connect-src 'self' "+u.Scheme+"://"+u.Host+";", 1)
}

func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		if reqID := middleware.GetReqID(r.Context()); reqID != "" {
			h.Set("X-Request-Id", reqID)
		}
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		if strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func (s *Server) setConsoleHTMLHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", s.consoleCSP())
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
}

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		dur := time.Since(start)
		s.metrics.observeRequest(sw.status, dur)
		s.log.Debug("apiserver: request",
			"method", r.Method,
			"path", r.URL.Path,
			"status", sw.status,
			"duration", dur.String(),
		)
	})
}

type statusWriter struct {
	http.ResponseWriter
	status int
	wrote  bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.wrote {
		w.status = code
		w.wrote = true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(p []byte) (int, error) {
	w.wrote = true
	return w.ResponseWriter.Write(p)
}

func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

var consoleContentTypes = map[string]string{
	".css":   "text/css; charset=utf-8",
	".html":  "text/html; charset=utf-8",
	".ico":   "image/x-icon",
	".js":    "text/javascript; charset=utf-8",
	".json":  "application/json",
	".map":   "application/json",
	".mjs":   "text/javascript; charset=utf-8",
	".svg":   "image/svg+xml",
	".txt":   "text/plain; charset=utf-8",
	".woff":  "font/woff",
	".woff2": "font/woff2",
}

const placeholderConsoleHTML = `<!doctype html><html lang="en"><head><meta charset="utf-8"/><title>kubeport</title></head>` +
	`<body><main id="app"><h1>kubeport</h1><p>Console bundle not built yet; run <code>make web-build</code> or inspect <a href="/v1/openapi.json">/v1/openapi.json</a>.</p></main></body></html>`

func (s *Server) serveConsoleIndex(w http.ResponseWriter, r *http.Request) {
	if s.serveNamedConsoleFile(w, "index.html") {
		return
	}
	s.setConsoleHTMLHeaders(w)
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(placeholderConsoleHTML))
	_ = r
}

func (s *Server) serveConsoleFallback(w http.ResponseWriter, req *http.Request) {
	p := req.URL.Path
	if strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/k8s/") {
		writeErr(w, api.NotFound("no such endpoint: "+p, ""))
		return
	}
	cleanName := strings.TrimPrefix(path.Clean("/"+p), "/")
	if cleanName == "" || !strings.Contains(path.Base(cleanName), ".") {
		s.serveConsoleIndex(w, req)
		return
	}
	if s.serveNamedConsoleFile(w, cleanName) {
		return
	}
	if cleanName == "index.html" {
		s.serveConsoleIndex(w, req)
		return
	}
	http.NotFound(w, req)
}

func (s *Server) serveNamedConsoleFile(w http.ResponseWriter, name string) bool {
	cfs := s.consoleFS()
	if cfs == nil {
		return false
	}
	raw, err := fs.ReadFile(cfs, name)
	if err != nil {
		return false
	}
	ext := strings.ToLower(filepath.Ext(name))
	ct := consoleContentTypes[ext]
	if ct == "" {
		ct = mime.TypeByExtension(ext)
	}
	if ct == "" {
		ct = http.DetectContentType(raw)
	}
	if strings.HasPrefix(ct, "text/html") {
		s.setConsoleHTMLHeaders(w)
	}
	switch {
	case name == "index.html" || ext == ".html":
		w.Header().Set("Cache-Control", "no-cache")
	case strings.HasPrefix(name, "assets/"):
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	default:
		w.Header().Set("Cache-Control", "public, max-age=3600")
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(raw)
	return true
}

func isActionTail(tail string) bool {
	trimmed := strings.Trim(tail, "/")
	if trimmed == "" {
		return false
	}
	if name, act, ok := strings.Cut(trimmed, "/"); ok {
		return name != "" && (act == "logs" || act == "exec" || act == "diagnose")
	}
	return strings.Contains(trimmed, ":")
}
