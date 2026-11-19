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

package hub

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/rest"
)

// Version is the hub build, injected with -ldflags at release time.
var Version = "dev"

// accessLog records one line per request at debug level.
//
// It is a middleware rather than a wrapper so a panic in a handler still
// reaches chi's Recoverer and the request is logged either way.
func (h *Hub) accessLog(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(sw, r)
		h.log.Debug("hub: request",
			"method", r.Method, "path", r.URL.Path, "status", sw.status,
			"duration", time.Since(start).String(), "cluster", r.Header.Get(headerCluster),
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
func (h *Hub) serveConsole(r chi.Router) {
	if h.cfg.ConsoleDir == "" {
		return
	}
	index := filepath.Join(h.cfg.ConsoleDir, "index.html")
	fs := http.FileServer(http.Dir(h.cfg.ConsoleDir))

	r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
		p := req.URL.Path
		if strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/k8s/") {
			writeErr(w, &apiError{status: http.StatusNotFound, code: "NOT_FOUND", message: "no such endpoint: " + p})
			return
		}
		if filepath.Ext(p) != "" {
			if _, err := os.Stat(filepath.Join(h.cfg.ConsoleDir, filepath.Clean(p))); err != nil {
				http.NotFound(w, req)
				return
			}
			fs.ServeHTTP(w, req)
			return
		}
		if _, err := os.Stat(index); err != nil {
			writeErr(w, &apiError{status: http.StatusNotFound, code: "NO_CONSOLE",
				message: "the console is not built into this hub image"})
			return
		}
		http.ServeFile(w, req, index)
	})
}

// clusterTransport picks the RoundTripper for a cluster.
//
// A tunnel config already carries its own transport; a direct config builds
// one the first time it is used, which is also where the bearer token from the
// kubeconfig is applied.
func clusterTransport(rm *remote) http.RoundTripper {
	if rm.config.Transport != nil {
		return rm.config.Transport
	}
	tr, err := rest.TransportFor(rm.config)
	if err != nil {
		return &failingTransport{err: err}
	}
	return tr
}

type failingTransport struct{ err error }

func (f *failingTransport) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }
