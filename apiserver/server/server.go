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

// Package server is the API server's wire layer: one stateless HTTP gateway
// carrying the management/catalog/troubleshooting REST API, whitelisted native
// Kubernetes passthrough (/v1/k8s/...), /.well-known/jwks.json, log/exec
// streams, and the embedded OpenAPI Inspector.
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
)

// Routes is every endpoint the API server exposes, as data.
type Routes struct {
	// Probes and public JWKS.
	Health http.HandlerFunc
	Ready  http.HandlerFunc
	JWKS   http.HandlerFunc

	// STS data-plane token issuance.
	STSToken http.HandlerFunc

	// Gateway metadata and identity.
	Version      http.HandlerFunc
	Capabilities http.HandlerFunc
	OpenAPI      http.Handler
	Whoami       http.HandlerFunc
	AuthVerify   http.HandlerFunc

	// Single-cluster and namespace overview views.
	Overview          http.HandlerFunc
	NamespaceOverview http.HandlerFunc

	// Read-only management catalogs, metering aggregation, and troubleshooting ops.
	InstanceTypes     http.HandlerFunc
	StorageClasses    http.HandlerFunc
	Usage             http.HandlerFunc
	Volumes           http.HandlerFunc
	DevBoxes          http.HandlerFunc
	ImageBuilds       http.HandlerFunc
	TrainTasks        http.HandlerFunc
	TrainTaskGroups   http.HandlerFunc
	Benchmarks        http.HandlerFunc
	InferenceServices http.HandlerFunc

	// K8sProxy is the whitelisted zero-translation Kubernetes passthrough
	// mounted at /v1/k8s/...
	K8sProxy http.HandlerFunc

	// ConsoleDir points at a built web/ bundle on disk; empty uses the
	// embedded OpenAPI Inspector.
	ConsoleDir string
	// InspectorFile points at an inspector.html file on disk for dev live-reload.
	InspectorFile string
	// DisableConsole turns off the web console so kp-apiserver runs headless.
	DisableConsole bool

	// MapError converts handler errors to *api.Error.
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
func New(routes Routes, log *slog.Logger) *Server { //nolint:gocritic // the table is built once per process and never mutated
	if log == nil {
		log = slog.Default()
	}
	return &Server{routes: routes, log: log, mux: http.NewServeMux()}
}

// Handler is the complete API server surface as one http.Handler.
func (s *Server) Handler() http.Handler {
	s.mount()
	return s.mux
}

// Serve answers requests on addr until the process stops.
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

func (s *Server) mount() {
	s.mountOnce.Do(func() {
		s.mux.Handle("/", s.router())
	})
}

func (s *Server) router() http.Handler {
	rt := s.routes
	r := chi.NewRouter()
	// Avoid chi's unconditional RealIP middleware so spoofable X-Forwarded-For headers are ignored.
	r.Use(middleware.RequestID, middleware.Recoverer, s.securityHeaders, s.accessLog)

	r.Get("/healthz", rt.Health)
	r.Get("/readyz", rt.Ready)
	if rt.JWKS != nil {
		r.Get("/.well-known/jwks.json", rt.JWKS)
	}

	// Canonical REST API (/v1).
	r.Route("/v1", func(r chi.Router) {
		r.Get("/version", rt.Version)
		if rt.Capabilities != nil {
			r.Get("/capabilities", rt.Capabilities)
		}
		r.Method(http.MethodGet, "/openapi.json", rt.OpenAPI)
		r.Get("/whoami", rt.Whoami)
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
			// Whitelisted native Kubernetes passthrough (zero field translation).
			r.Handle("/k8s", rt.K8sProxy)
			r.Handle("/k8s/*", rt.K8sProxy)
		}
		r.Get("/overview", rt.Overview)

		if rt.InstanceTypes != nil {
			r.HandleFunc("/instancetypes", rt.InstanceTypes)
			r.HandleFunc("/instancetypes/{name}", rt.InstanceTypes)
		}
		if rt.StorageClasses != nil {
			r.HandleFunc("/storageclasses", rt.StorageClasses)
			r.HandleFunc("/storageclasses/{name}", rt.StorageClasses)
		}

		mountNamespace := func(prefix string) {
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
			if rt.Usage != nil {
				r.HandleFunc(prefix+"/usage", rt.Usage)
			}
			if rt.Volumes != nil {
				r.HandleFunc(prefix+"/volumes:file-session", rt.Volumes)
				r.HandleFunc(prefix+"/volumes/*", rt.Volumes)
			}
			if rt.DevBoxes != nil {
				r.HandleFunc(prefix+"/devboxes/*", rt.DevBoxes)
			}
			if rt.ImageBuilds != nil {
				r.HandleFunc(prefix+"/imagebuilds/*", rt.ImageBuilds)
			}
			if rt.TrainTasks != nil {
				r.HandleFunc(prefix+"/traintasks/*", rt.TrainTasks)
			}
			if rt.TrainTaskGroups != nil {
				r.HandleFunc(prefix+"/traintaskgroups/*", rt.TrainTaskGroups)
			}
			if rt.Benchmarks != nil {
				r.HandleFunc(prefix+"/benchmarks/*", rt.Benchmarks)
			}
			if rt.InferenceServices != nil {
				r.HandleFunc(prefix+"/inferenceservices/*", rt.InferenceServices)
			}
		}
		mountNamespace("/namespaces/{namespace}")

		// Unknown /v1 paths fail with the gateway's structured error envelope.
		r.NotFound(func(w http.ResponseWriter, req *http.Request) {
			api.WriteErr(w, api.NotFound("no such endpoint: "+req.URL.Path,
				"see GET /v1/openapi.json or use /v1/k8s/... for native Kubernetes CRDs"), s.mapError)
		})
	})

	// Legacy /api/v1 routes were removed; always return structured JSON 404.
	legacyRemoved := func(w http.ResponseWriter, req *http.Request) {
		api.WriteErr(w, api.NotFound("no such endpoint: "+req.URL.Path, "legacy /api/v1 routes were removed; use /v1/..."), s.mapError)
	}
	r.HandleFunc("/api", legacyRemoved)
	r.HandleFunc("/api/*", legacyRemoved)

	s.serveConsole(r)

	return r
}

const consoleCSP = "default-src 'self'; script-src 'self' 'unsafe-inline'; style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data:; font-src 'self' data:; connect-src 'self'; object-src 'none'; base-uri 'self'; " +
	"form-action 'none'; frame-ancestors 'none'"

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

func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

func (s *Server) serveConsole(r chi.Router) {
	if s.routes.DisableConsole {
		return
	}
	r.Get("/docs", s.serveInspectorDoc)
	r.Get("/docs/", s.serveInspectorDoc)
	if s.routes.InspectorFile != "" {
		r.Get("/__dev/inspector-meta", s.serveInspectorDevMeta)
	}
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

func (s *Server) consoleSource() (fs.FS, bool) {
	if s.routes.ConsoleDir != "" {
		if _, err := os.Stat(filepath.Join(s.routes.ConsoleDir, "index.html")); err == nil {
			return os.DirFS(s.routes.ConsoleDir), true
		}
	}
	return nil, false
}

// MapError turns an error into the API server's error vocabulary.
var MapError = func(err error) *api.Error {
	var ae *api.Error
	if errors.As(err, &ae) {
		return ae
	}
	return &api.Error{Status: http.StatusInternalServerError, Code: "INTERNAL", Message: err.Error()}
}
