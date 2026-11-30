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

// Package server is the API server's wire layer: one REST-only HTTP gateway
// carrying the canonical /v1 Google AIP REST API, the /.well-known/jwks.json
// endpoint, log/exec/transfer streams, and the web console.
//
// External integrations talk strictly to this REST gateway; ConnectRPC/gRPC
// and raw Kubernetes API passthrough (/k8s/clusters/*) are intentionally not
// exposed.
package server

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/deprecation"
)

// Routes is every endpoint the API server exposes, as data.
//
// Each field is a function, never a method value computed later: the table is
// built once at start-up, so a handler that is nil is caught by the first
// request instead of by a route that silently reaches the wrong place.
type Routes struct {
	// Probes and public JWKS.
	Health http.HandlerFunc
	Ready  http.HandlerFunc
	JWKS   http.HandlerFunc

	// STS data-plane token issuance.
	STSToken http.HandlerFunc

	// The semantic API's own metadata and identity.
	Version      http.HandlerFunc
	Capabilities http.HandlerFunc
	OpenAPI      http.Handler
	Whoami       http.HandlerFunc
	AuthVerify   http.HandlerFunc

	// Single-cluster and namespace overview views.
	Overview          http.HandlerFunc
	NamespaceOverview http.HandlerFunc

	// Product-domain composition REST routes.
	Workspaces        http.HandlerFunc
	InstanceTypes     http.HandlerFunc
	StorageClasses    http.HandlerFunc
	Volumes           http.HandlerFunc
	DevBoxes          http.HandlerFunc
	ImageBuilds       http.HandlerFunc
	Models            http.HandlerFunc
	TrainTasks        http.HandlerFunc
	TrainTaskGroups   http.HandlerFunc
	Benchmarks        http.HandlerFunc
	InferenceServices http.HandlerFunc
	Usage             http.HandlerFunc

	// Deprecation annotates and counts the domain write endpoints that move to
	// native CRDs. Nil disables both /metrics and /v1/deprecations.
	Deprecation *deprecation.Registry
	// K8sProxy is the optional whitelisted native Kubernetes passthrough.
	// Nil keeps /v1/k8s/... at the structured 404, which is the default.
	K8sProxy http.HandlerFunc

	// ConsoleDir points at a built web/ bundle on disk; empty means the
	// embedded one, which is what a release image carries.
	ConsoleDir string
	// InspectorFile points at an inspector.html file on disk; when set, /docs
	// (and / fallback when ConsoleDir is empty) reads it live on every request
	// for zero-restart UI hot-reload during development.
	InspectorFile string
	// DisableConsole turns off the web console (including the embedded bundle)
	// so kp-apiserver can run as a headless REST API gateway.
	DisableConsole bool

	// MapError converts handler errors to *api.Error. Falls back to MapError
	// package default when nil.
	MapError func(error) *api.Error
}

// Server mounts a Routes table onto a mux and serves it.
type Server struct {
	routes    Routes
	log       *slog.Logger
	mux       *http.ServeMux
	http      *http.Server
	mountOnce sync.Once
}

// New builds the gateway. It does no I/O and starts nothing.
func New(routes Routes, log *slog.Logger) *Server { //nolint:gocritic // the table is built once per process and never mutated; copying it is the point
	if log == nil {
		log = slog.Default()
	}
	return &Server{routes: routes, log: log, mux: http.NewServeMux()}
}

// Handler is the complete API server surface as one http.Handler.
//
// Exported separately from Serve so a test, an embedder or a second listener
// can serve the identical table without a second copy of it.
func (s *Server) Handler() http.Handler {
	s.mount()
	return s.mux
}

// Serve answers requests on addr until the process stops.
//
// ReadHeaderTimeout is set and nothing else: a log follow is one response held
// open for hours, so a write deadline here would truncate streams. Stream
// cancellation comes from the client's request context, not a server write timeout.
func (s *Server) Serve(addr string) error {
	s.mount()
	s.http = &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    1 << 20,
	}
	if err := s.http.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Shutdown stops accepting and waits for in-flight requests until ctx ends.
func (s *Server) Shutdown(ctx context.Context) error {
	if s.http == nil {
		return nil
	}
	return s.http.Shutdown(ctx)
}

// mount installs the router onto the mux exactly once.
func (s *Server) mount() {
	s.mountOnce.Do(func() {
		s.mux.Handle("/", s.router())
	})
}

// router is the REST-only route table:
//
//	/healthz, /readyz                          liveness and readiness
//	/.well-known/jwks.json                     Ed25519 OKP JWKS for STS verification
//	/v1/...                                    canonical Google AIP REST API
//	/                                          embedded web console
func (s *Server) router() http.Handler {
	rt := s.routes
	r := chi.NewRouter()
	// Avoid chi's unconditional RealIP middleware so spoofable X-Forwarded-For headers are ignored.
	r.Use(middleware.RequestID, middleware.Recoverer, s.securityHeaders)
	if rt.Deprecation != nil {
		// Before the access log so a deprecated write is counted even if the
		// handler panics further down the chain.
		r.Use(rt.Deprecation.Middleware)
	}
	r.Use(s.accessLog)

	r.Get("/healthz", rt.Health)
	r.Get("/readyz", rt.Ready)
	if rt.Deprecation != nil {
		// Aggregate counters only: no tenant, key or path detail.
		r.Get("/metrics", rt.Deprecation.ServeMetrics)
	}
	if rt.JWKS != nil {
		r.Get("/.well-known/jwks.json", rt.JWKS)
	}

	// Canonical Google AIP REST API (/v1).
	r.Route("/v1", func(r chi.Router) {
		r.Get("/version", rt.Version)
		if rt.Capabilities != nil {
			r.Get("/capabilities", rt.Capabilities)
		}
		r.Method(http.MethodGet, "/openapi.json", rt.OpenAPI)
		r.Get("/whoami", rt.Whoami)
		if rt.Deprecation != nil {
			r.Get("/deprecations", rt.Deprecation.ServeReport)
		}
		if rt.JWKS != nil {
			r.Get("/.well-known/jwks.json", rt.JWKS)
		}
		if rt.STSToken != nil {
			r.Post("/sts/token", rt.STSToken)
			r.Post("/iam:mintScopedToken", rt.STSToken)
		}
		if rt.AuthVerify != nil {
			r.Get("/auth/verify", rt.AuthVerify)
			r.Post("/auth/verify", rt.AuthVerify)
		}
		if rt.K8sProxy != nil {
			// Optional native Kubernetes passthrough (D1=B). The handler owns the
			// GVR/verb whitelist, namespace isolation and audit annotation.
			r.Handle("/k8s", rt.K8sProxy)
			r.Handle("/k8s/*", rt.K8sProxy)
		}
		r.Get("/overview", rt.Overview)

		if rt.Workspaces != nil {
			r.HandleFunc("/workspaces", rt.Workspaces)
			r.HandleFunc("/workspaces/{name}", rt.Workspaces)
		}
		if rt.InstanceTypes != nil {
			r.HandleFunc("/instancetypes", rt.InstanceTypes)
			r.HandleFunc("/instancetypes/{name}", rt.InstanceTypes)
		}
		if rt.StorageClasses != nil {
			r.HandleFunc("/storageclasses", rt.StorageClasses)
			r.HandleFunc("/storageclasses/{name}", rt.StorageClasses)
		}

		mountDomainNamespace := func(prefix string) {
			if rt.NamespaceOverview != nil {
				r.Get(prefix+"/overview", rt.NamespaceOverview)
			}
			if rt.InstanceTypes != nil {
				r.HandleFunc(prefix+"/instancetypes", rt.InstanceTypes)
				r.HandleFunc(prefix+"/instancetypes/{name}", rt.InstanceTypes)
			}
			if rt.StorageClasses != nil {
				r.HandleFunc(prefix+"/storageclasses", rt.StorageClasses)
				r.HandleFunc(prefix+"/storageclasses/{name}", rt.StorageClasses)
			}
			if rt.Volumes != nil {
				r.HandleFunc(prefix+"/volumes:file-session", rt.Volumes)
				r.HandleFunc(prefix+"/volumes", rt.Volumes)
				r.HandleFunc(prefix+"/volumes/*", rt.Volumes)
			}
			if rt.DevBoxes != nil {
				r.HandleFunc(prefix+"/devboxes", rt.DevBoxes)
				r.HandleFunc(prefix+"/devboxes/*", rt.DevBoxes)
			}
			if rt.ImageBuilds != nil {
				r.HandleFunc(prefix+"/imagebuilds", rt.ImageBuilds)
				r.HandleFunc(prefix+"/imagebuilds/*", rt.ImageBuilds)
			}
			if rt.Models != nil {
				r.HandleFunc(prefix+"/models:export", rt.Models)
				r.HandleFunc(prefix+"/models", rt.Models)
				r.HandleFunc(prefix+"/models/*", rt.Models)
			}
			if rt.TrainTasks != nil {
				r.HandleFunc(prefix+"/traintasks", rt.TrainTasks)
				r.HandleFunc(prefix+"/traintasks/*", rt.TrainTasks)
			}
			if rt.TrainTaskGroups != nil {
				r.HandleFunc(prefix+"/traintaskgroups", rt.TrainTaskGroups)
				r.HandleFunc(prefix+"/traintaskgroups/*", rt.TrainTaskGroups)
			}
			if rt.Benchmarks != nil {
				r.HandleFunc(prefix+"/benchmarks", rt.Benchmarks)
				r.HandleFunc(prefix+"/benchmarks/*", rt.Benchmarks)
			}
			if rt.InferenceServices != nil {
				r.HandleFunc(prefix+"/inferenceservices", rt.InferenceServices)
				r.HandleFunc(prefix+"/inferenceservices/*", rt.InferenceServices)
			}
			if rt.Usage != nil {
				r.HandleFunc(prefix+"/usage", rt.Usage)
			}
		}
		mountDomainNamespace("/namespaces/{namespace}")
		mountDomainNamespace("/workspaces/{workspace}")

		// Unknown /v1 paths fail with the gateway's structured error envelope.
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			api.WriteErr(w, api.NotFound("no such endpoint: "+req.URL.Path,
				"this gateway exposes only the domain API; see GET /v1/openapi.json"), s.mapError)
		})
	})

	// Legacy /api/v1 routes were removed; always return structured JSON 404
	// across every HTTP method even when the console is disabled.
	legacyRemoved := func(w http.ResponseWriter, req *http.Request) {
		api.WriteErr(w, api.NotFound("no such endpoint: "+req.URL.Path, "legacy /api/v1 routes were removed; use /v1/..."), s.mapError)
	}
	r.HandleFunc("/api", legacyRemoved)
	r.HandleFunc("/api/*", legacyRemoved)

	s.serveConsole(r)

	return r
}

// consoleCSP confines the embedded console to same-origin resources. The page
// is a single self-contained document with inline script and style, so inline
// is allowed, but connect-src 'self' keeps a stolen Bearer token from being
// exfiltrated to a third party by an injected element.
const consoleCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; " +
	"form-action 'none'; frame-ancestors 'none'"

// securityHeaders applies baseline HTTP defense-in-depth headers to API and
// embedded console responses.
func (s *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		if strings.HasPrefix(r.URL.Path, "/v1/") || strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		if isConsoleDocumentPath(r.URL.Path) {
			h.Set("Content-Security-Policy", consoleCSP)
		}
		next.ServeHTTP(w, r)
	})
}

// isConsoleDocumentPath reports whether the request targets a console page
// (rather than the REST API or a static asset) so CSP headers land on documents.
func isConsoleDocumentPath(p string) bool {
	switch {
	case p == "/" || p == "/docs" || p == "/docs/":
		return true
	case strings.HasPrefix(p, "/v1/"), strings.HasPrefix(p, "/api/"),
		strings.HasPrefix(p, "/k8s/"), strings.HasPrefix(p, "/__dev/"),
		strings.HasPrefix(p, "/.well-known/"),
		p == "/healthz", p == "/readyz":
		return false
	}
	return filepath.Ext(p) == ""
}

// accessLog records one line per request at debug level.
//
// It is a middleware rather than a wrapper so a panic in a handler still
// reaches chi's Recoverer and the request is logged either way.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The embedded inspector polls /__dev/inspector-meta every second while
		// hot reload is on; logging it would drown out real requests.
		if strings.HasPrefix(r.URL.Path, "/__dev/") {
			next.ServeHTTP(w, r)
			return
		}
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.log.Debug("apiserver: request",
			"method", r.Method, "path", r.URL.Path, "status", sw.status,
			"duration", time.Since(start).String(), "cluster", r.Header.Get(api.HeaderCluster),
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

// Flush forwards flushes so log streaming through the API server stays incremental.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying ResponseWriter for http.ResponseController.
func (w *statusWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (s *Server) mapError(err error) *api.Error {
	if s.routes.MapError != nil {
		return s.routes.MapError(err)
	}
	return MapError(err)
}

// serveConsole hosts the built web/ bundle.
//
// Unknown paths fall back to index.html because the console is a single-page
// app: a deep link such as /devboxes must render client-side rather than 404.
// Asset requests that miss do 404, so a missing file is obvious in the browser
// instead of silently returning HTML.
func (s *Server) serveConsole(r chi.Router) {
	if s.routes.DisableConsole {
		return
	}
	r.Get("/docs", s.serveInspectorDoc)
	r.Get("/docs/", s.serveInspectorDoc)
	if s.routes.InspectorFile != "" {
		r.Get("/__dev/inspector-meta", s.serveInspectorDevMeta)
	}
	// An explicit --console-dir wins so a developer can override assets without
	// re-linking the binary. Otherwise fall back to the built-in zero-build
	// Cluster & OpenAPI Inspector.
	files, indexExists := s.consoleSource()

	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/k8s/") {
			api.WriteErr(w, api.NotFound("no such endpoint: "+p, ""), s.mapError)
			return
		}
		if strings.HasPrefix(p, "/__dev/") {
			http.NotFound(w, req)
			return
		}
		if files != nil && indexExists {
			// An asset request that misses must 404 rather than fall through to
			// index.html: returning HTML for a missing .js file turns a build
			// mistake into a blank page with no error in the console.
			if filepath.Ext(p) != "" {
				if _, err := fs.Stat(files, strings.TrimPrefix(filepath.Clean(p), "/")); err != nil {
					http.NotFound(w, req)
					return
				}
				http.FileServer(http.FS(files)).ServeHTTP(w, req)
				return
			}
			req.URL.Path = "/"
			http.FileServer(http.FS(files)).ServeHTTP(w, req)
			return
		}
		if filepath.Ext(p) != "" && p != "/index.html" {
			http.NotFound(w, req)
			return
		}
		s.serveInspectorDoc(w, req)
	})
}

// consoleSource picks the UI directory when configured via --console-dir.
func (s *Server) consoleSource() (fs.FS, bool) {
	if s.routes.ConsoleDir != "" {
		if _, err := os.Stat(filepath.Join(s.routes.ConsoleDir, "index.html")); err == nil {
			return os.DirFS(s.routes.ConsoleDir), true
		}
	}
	return nil, false
}

// MapError turns an error into the API server's error vocabulary.
//
// It is a variable so package apiserver can install its converter without this
// package importing a handler implementation, and so a test can install a
// deterministic one. The default covers the only two responses this package
// writes itself — both already api.Error — and passes anything else through
// unchanged.
var MapError = func(err error) *api.Error {
	var ae *api.Error
	if errors.As(err, &ae) {
		return ae
	}
	return &api.Error{Status: http.StatusInternalServerError, Code: "INTERNAL", Message: err.Error()}
}
