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

// Package server is the hub's wire layer: one REST-only HTTP gateway carrying
// the canonical /v1 Google AIP REST API, the /api/v1 console/CLI REST API,
// the /.well-known/jwks.json endpoint, log/exec/transfer streams, and the web
// console.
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

	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/web/console"
)

// Routes is every endpoint the hub serves, as data.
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
	ListKinds    http.HandlerFunc
	OpenAPI      http.Handler
	Whoami       http.HandlerFunc
	AuthMethods  http.HandlerFunc
	Login        http.HandlerFunc
	Logout       http.HandlerFunc
	OIDCStart    http.HandlerFunc
	OIDCCallback http.HandlerFunc

	// Manifest apply and cluster enrollment.
	Apply            http.HandlerFunc
	ListClusters     http.HandlerFunc
	JoinCluster      http.HandlerFunc
	EnrollAgent      http.HandlerFunc
	GetCluster       http.HandlerFunc
	ClusterOverview  http.HandlerFunc
	ClusterInventory http.HandlerFunc
	FleetInventory   http.HandlerFunc

	// Tenant and volume views.
	WorkspaceOverview http.HandlerFunc
	ProxyVolumeFile   http.HandlerFunc
	Metering          http.HandlerFunc

	// Canonical Google AIP /v1 REST routes.
	V1MeteringRecords        http.HandlerFunc
	V1Tenants                http.HandlerFunc
	V1Tenant                 http.HandlerFunc
	V1TenantMeteringRecords  http.HandlerFunc
	V1Users                  http.HandlerFunc
	V1User                   http.HandlerFunc
	V1Pricing                http.HandlerFunc
	V1PricingItem            http.HandlerFunc
	V1WorkspaceMetering      http.HandlerFunc
	V1WorkspaceRoutingQueues http.HandlerFunc
	V1WorkspaceRoutingQueue  http.HandlerFunc
	V1WorkspaceWorkloads     http.HandlerFunc
	V1WorkspaceCollection    http.HandlerFunc
	V1Collection             http.HandlerFunc

	// The two addressing schemes under /api/v1.
	ClusterKind      http.HandlerFunc
	ActiveClusterAPI http.HandlerFunc

	// ConsoleDir points at a built web/ bundle on disk; empty means the
	// embedded one, which is what a release image carries.
	ConsoleDir string
	// DisableConsole turns off the web console (including the embedded bundle)
	// so kp-hub can run as a headless REST API gateway.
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

// Handler is the complete hub surface as one http.Handler.
//
// Exported separately from Serve so a test, an embedder or a second listener
// can serve the identical table without a second copy of it.
func (s *Server) Handler() http.Handler {
	s.mount()
	return s.mux
}

// Serve answers requests on addr until the process stops.
//
// ReadHeaderTimeout is set and nothing else: a log follow or a watch is one
// response held open for hours, so a write deadline here would truncate the
// very streams this layer exists to proxy. Their liveness is the caller's
// context and the tunnel's heartbeat, not a server timeout.
func (s *Server) Serve(addr string) error {
	s.mount()
	s.http = &http.Server{
		Addr:              addr,
		Handler:           s.mux,
		ReadHeaderTimeout: 10 * time.Second,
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
//	/api/v1/...                                CLI / web console REST API
//	/                                          embedded web console
func (s *Server) router() http.Handler {
	rt := s.routes
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, middleware.RealIP, s.accessLog)

	r.Get("/healthz", rt.Health)
	r.Get("/readyz", rt.Ready)
	if rt.JWKS != nil {
		r.Get("/.well-known/jwks.json", rt.JWKS)
	}

	// Canonical Google AIP REST API (/v1).
	r.Route("/v1", func(r chi.Router) {
		r.Get("/version", rt.Version)
		r.Get("/kinds", rt.ListKinds)
		r.Method(http.MethodGet, "/openapi.json", rt.OpenAPI)
		r.Get("/whoami", rt.Whoami)
		if rt.JWKS != nil {
			r.Get("/.well-known/jwks.json", rt.JWKS)
		}
		if rt.STSToken != nil {
			r.Post("/sts/token", rt.STSToken)
			r.Post("/iam:mintScopedToken", rt.STSToken)
		}
		r.Get("/auth/methods", rt.AuthMethods)
		r.Post("/auth/login", rt.Login)
		r.Post("/auth/logout", rt.Logout)
		r.Get("/auth/oidc/start", rt.OIDCStart)
		r.Get("/auth/oidc/callback", rt.OIDCCallback)
		r.Post("/apply", rt.Apply)

		r.Get("/clusters", rt.ListClusters)
		r.Post("/clusters:join", rt.JoinCluster)
		r.Post("/clusters:enroll", rt.EnrollAgent)
		r.Get("/clusters/{cluster}", rt.GetCluster)
		r.Get("/clusters/{cluster}/overview", rt.ClusterOverview)
		r.Get("/clusters/{cluster}/inventory", rt.ClusterInventory)
		r.Get("/inventory", rt.FleetInventory)
		r.Get("/metering", rt.Metering)
		if rt.V1MeteringRecords != nil {
			r.Get("/metering/records", rt.V1MeteringRecords)
		}

		// Tenant, user, and spec pricing management (both standalone and fleet).
		if rt.V1Tenants != nil {
			r.HandleFunc("/tenants", rt.V1Tenants)
		}
		if rt.V1TenantMeteringRecords != nil {
			r.Get("/tenants/{tenant}/meteringRecords", rt.V1TenantMeteringRecords)
		}
		if rt.V1Tenant != nil {
			r.HandleFunc("/tenants/{tenant}", rt.V1Tenant)
		}
		if rt.V1Users != nil {
			r.HandleFunc("/users", rt.V1Users)
		}
		if rt.V1User != nil {
			r.HandleFunc("/users/{user}", rt.V1User)
		}
		if rt.V1Pricing != nil {
			r.HandleFunc("/pricing", rt.V1Pricing)
		}
		if rt.V1PricingItem != nil {
			r.HandleFunc("/pricing/{id}", rt.V1PricingItem)
		}

		// Workspace-scoped AIP collections and views.
		r.Get("/workspaces/{workspace}/overview", rt.WorkspaceOverview)
		if rt.V1WorkspaceMetering != nil {
			r.Get("/workspaces/{workspace}/metering", rt.V1WorkspaceMetering)
		}
		if rt.V1MeteringRecords != nil {
			r.Get("/workspaces/{workspace}/meteringRecords", rt.V1MeteringRecords)
		}
		if rt.V1WorkspaceRoutingQueues != nil {
			r.HandleFunc("/workspaces/{workspace}/routingQueues", rt.V1WorkspaceRoutingQueues)
		}
		if rt.V1WorkspaceRoutingQueue != nil {
			r.HandleFunc("/workspaces/{workspace}/routingQueues/{queue}", rt.V1WorkspaceRoutingQueue)
		}
		if rt.V1WorkspaceWorkloads != nil {
			r.Get("/workspaces/{workspace}/workloads", rt.V1WorkspaceWorkloads)
		}
		if rt.V1WorkspaceCollection != nil {
			r.HandleFunc("/workspaces/{workspace}/{collection}", rt.V1WorkspaceCollection)
			r.HandleFunc("/workspaces/{workspace}/{collection}/*", rt.V1WorkspaceCollection)
		}

		if rt.V1Collection != nil {
			r.HandleFunc("/{collection}", rt.V1Collection)
			r.HandleFunc("/{collection}/*", rt.V1Collection)
		}
	})

	// Legacy/CLI/console REST API (/api/v1) — strictly REST, no ConnectRPC.
	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/version", rt.Version)
		r.Get("/kinds", rt.ListKinds)
		r.Method(http.MethodGet, "/openapi.json", rt.OpenAPI)
		r.Get("/whoami", rt.Whoami)
		if rt.STSToken != nil {
			r.Post("/sts/token", rt.STSToken)
		}
		r.Get("/auth/methods", rt.AuthMethods)
		r.Post("/auth/login", rt.Login)
		r.Post("/auth/logout", rt.Logout)
		r.Get("/auth/oidc/start", rt.OIDCStart)
		r.Get("/auth/oidc/callback", rt.OIDCCallback)
		r.Post("/apply", rt.Apply)

		r.Get("/clusters", rt.ListClusters)
		r.Post("/clusters/join", rt.JoinCluster)
		r.Post("/clusters/enroll", rt.EnrollAgent)
		r.Get("/clusters/{cluster}", rt.GetCluster)
		r.Get("/clusters/{cluster}/overview", rt.ClusterOverview)
		r.Get("/clusters/{cluster}/inventory", rt.ClusterInventory)
		r.Get("/inventory", rt.FleetInventory)

		r.Get("/workspaces/{workspace}/overview", rt.WorkspaceOverview)

		// Volume file transfer. Named before /{kind} so "volumes" is not
		// mistaken for a kind, and spelled as a sub-path because the action
		// (ls, cat, put) changes the semantics of the same resource.
		r.HandleFunc("/volumes/{volume}/fs/{action}", rt.ProxyVolumeFile)
		r.Get("/metering", rt.Metering)
		if rt.V1Users != nil {
			r.HandleFunc("/users", rt.V1Users)
		}
		if rt.V1User != nil {
			r.HandleFunc("/users/{user}", rt.V1User)
		}
		if rt.V1Pricing != nil {
			r.HandleFunc("/pricing", rt.V1Pricing)
		}
		if rt.V1PricingItem != nil {
			r.HandleFunc("/pricing/{id}", rt.V1PricingItem)
		}

		// Per-cluster addressing for callers that cannot set a header (a
		// browser form, a plain curl). It shares the header path's handler.
		r.HandleFunc("/clusters/{cluster}/kinds/{kind}", rt.ClusterKind)
		r.HandleFunc("/clusters/{cluster}/kinds/{kind}/*", rt.ClusterKind)

		r.HandleFunc("/{kind}", rt.ActiveClusterAPI)
		r.HandleFunc("/{kind}/*", rt.ActiveClusterAPI)
	})

	s.serveConsole(r)

	return r
}

// accessLog records one line per request at debug level.
//
// It is a middleware rather than a wrapper so a panic in a handler still
// reaches chi's Recoverer and the request is logged either way.
func (s *Server) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		s.log.Debug("hub: request",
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

// Flush forwards flushes so log streaming through the hub stays incremental.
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
// app: a deep link such as /clusters/beijing/devboxes must render client-side
// rather than 404. Asset requests that miss do 404, so a missing file is
// obvious in the browser instead of silently returning HTML.
func (s *Server) serveConsole(r chi.Router) {
	if s.routes.DisableConsole {
		return
	}
	// An explicit --console-dir wins so a developer can iterate on the built
	// bundle without re-linking the binary. Otherwise use the embedded copy,
	// which is what a release image carries.
	files, indexExists := s.consoleSource()
	if files == nil {
		return
	}

	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if strings.HasPrefix(p, "/v1/") || strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/k8s/") {
			api.WriteErr(w, api.NotFound("no such endpoint: "+p, ""), s.mapError)
			return
		}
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
		if !indexExists {
			api.WriteErr(w, &api.Error{Status: http.StatusNotFound, Code: "NO_CONSOLE",
				Message: "the console is not built into this hub image",
				Hint:    "build web/ with `npm run build` and the binary with `-tags console`"}, s.mapError)
			return
		}
		req.URL.Path = "/"
		http.FileServer(http.FS(files)).ServeHTTP(w, req)
	})
}

// consoleSource picks the console to serve: a directory when configured, else
// the embedded bundle.
func (s *Server) consoleSource() (fs.FS, bool) {
	if s.routes.ConsoleDir != "" {
		if _, err := os.Stat(filepath.Join(s.routes.ConsoleDir, "index.html")); err == nil {
			return os.DirFS(s.routes.ConsoleDir), true
		}
	}
	if embedded := console.FS(); embedded != nil {
		return embedded, true
	}
	return nil, false
}

// MapError turns an error into the hub's error vocabulary.
//
// It is a variable so package hub can install its converter without this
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
