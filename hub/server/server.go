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

// Package server is the hub's wire layer: one HTTP gateway that carries the
// semantic REST API, the ConnectRPC surface, the Kubernetes API passthrough,
// the log/exec/transfer stream proxies and the web console.
//
// It owns no state and decides nothing. Every handler mounted here is
// implemented in package hub, which is where the caller is authenticated, the
// scope resolved and the spoke's API called. What lives here is the question
// only this layer can answer: which URL reaches which handler, and what every
// request passes through on the way — an access log, a panic recoverer, a real
// client address, and the console's single-page fallback.
//
// # Why a separate package
//
// The route table is the contract clients compile against: kpctl, the console
// and any agent-generated script all speak these paths. It changes for reasons
// that have nothing to do with a handler's logic — a new protocol version, a
// prefix, a proxy path — so it is reviewed against the table alone. The
// dependency runs one way: hub imports server to hand it its Routes, and
// server never imports a handler's implementation.
//
// # Two protocols, one door
//
// REST and ConnectRPC are mounted under the same /api/v1 prefix on purpose, so
// one ingress rule, one auth proxy and one audit log cover both. They are not
// two APIs: an RPC method calls the same projection the REST handler does
// (hub/queries.go), so a new query cannot be answered one way over HTTP and
// another over Connect.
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
	// Probes.
	Health http.HandlerFunc
	Ready  http.HandlerFunc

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

	// The second wire format, and the two addressing schemes under /api/v1.
	RPC              http.Handler
	ClusterKind      http.HandlerFunc
	ActiveClusterAPI http.HandlerFunc

	// Native Kubernetes API passthrough.
	ProxyKubernetes http.HandlerFunc

	// ConsoleDir points at a built web/ bundle on disk; empty means the
	// embedded one, which is what a release image carries.
	ConsoleDir string
}

// Server mounts a Routes table onto a mux and serves it.
type Server struct {
	routes  Routes
	log     *slog.Logger
	mux     *http.ServeMux
	http    *http.Server
	mounted bool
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
//
// It is idempotent because Handler and Serve both need the routes and a caller
// may use either; registering a chi router twice on one ServeMux panics, and a
// panic at start-up for a calling convention nobody documents is a bad trade
// for two lines here.
func (s *Server) mount() {
	if s.mounted {
		return
	}
	s.mounted = true
	s.mux.Handle("/", s.router())
}

// router is the route table.
//
//	/healthz, /readyz                    liveness and readiness
//	/api/v1/version                      hub build
//	/api/v1/kinds                        the addressable kind inventory
//	/api/v1/openapi.json                 the semantic API as OpenAPI 3.1
//	/api/v1/whoami                       the caller's server-side identity
//	/api/v1/auth/methods                 which sign-in routes exist (public)
//	/api/v1/auth/login, /auth/logout     password login -> session token
//	/api/v1/auth/oidc/start, /callback   SSO: redirect out, session back
//	/api/v1/rpc/...                      ConnectRPC over the same handlers (auth shared)
//	/api/v1/clusters                     cluster inventory
//	/api/v1/clusters/join                registration values for a new cluster
//	/api/v1/clusters/enroll              one-time token exchange for an agent cert
//	/api/v1/clusters/{cluster}           one cluster, with its overview
//	/api/v1/clusters/{cluster}/inventory per-flavor startable capacity
//	/api/v1/inventory                    the same, across every cluster
//	/api/v1/workspaces/{ws}/overview     tenant ladder across clusters
//	/api/v1/volumes/{v}/fs/{action}      list, stream or unpack volume files
//	/api/v1/apply                        server-side apply of a manifest
//	/api/v1/clusters/{c}/kinds/{k}[/{n}] per-cluster addressing without headers
//	/api/v1/{kind}[/{name}[:action]]     semantic CRUD, kubectl-shaped
//	/api/v1/{kind}/{name}/logs           log streaming
//	/k8s/clusters/{cluster}/{api-path}   native Kubernetes API proxy
//	/                                    embedded web console
//
// The semantic API deliberately mirrors kubectl's grammar — a noun, then a
// name, then an optional action — because that is the shape an agent already
// knows. The header-based routing (X-Kubeport-Cluster) exists so a script can
// set the target once instead of threading it through every path.
func (s *Server) router() http.Handler {
	rt := s.routes
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, middleware.RealIP, s.accessLog)

	r.Get("/healthz", rt.Health)
	r.Get("/readyz", rt.Ready)

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/version", rt.Version)
		r.Get("/kinds", rt.ListKinds)
		r.Method(http.MethodGet, "/openapi.json", rt.OpenAPI)
		r.Get("/whoami", rt.Whoami)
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

		// The agent-facing ConnectRPC surface. Mounted before /{kind} so the
		// static prefix wins over the kind wildcard; both the bare prefix and
		// its subtree are registered so a discovery request to /api/v1/rpc
		// does not fall through to the semantic API and 404 as an unknown kind.
		// Patterns inside this Route group are relative to /api/v1.
		r.Handle("/rpc", rt.RPC)
		r.Handle("/rpc/*", rt.RPC)

		// Per-cluster addressing for callers that cannot set a header (a
		// browser form, a plain curl). It shares the header path's handler.
		r.HandleFunc("/clusters/{cluster}/kinds/{kind}", rt.ClusterKind)
		r.HandleFunc("/clusters/{cluster}/kinds/{kind}/*", rt.ClusterKind)

		r.HandleFunc("/{kind}", rt.ActiveClusterAPI)
		r.HandleFunc("/{kind}/*", rt.ActiveClusterAPI)
	})

	r.Handle("/k8s/clusters/*", rt.ProxyKubernetes)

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

// serveConsole hosts the built web/ bundle.
//
// Unknown paths fall back to index.html because the console is a single-page
// app: a deep link such as /clusters/beijing/devboxes must render client-side
// rather than 404. Asset requests that miss do 404, so a missing file is
// obvious in the browser instead of silently returning HTML.
func (s *Server) serveConsole(r chi.Router) {
	// An explicit --console-dir wins so a developer can iterate on the built
	// bundle without re-linking the binary. Otherwise use the embedded copy,
	// which is what a release image carries.
	files, indexExists := s.consoleSource()
	if files == nil {
		return
	}

	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/k8s/") {
			api.WriteErr(w, api.NotFound("no such endpoint: "+p, ""), MapError)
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
				Hint:    "build web/ with `npm run build` and the binary with `-tags console`"}, MapError)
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
