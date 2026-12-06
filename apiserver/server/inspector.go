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

package server

import (
	"bytes"
	_ "embed"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/scclabs/kubeport/apiserver/api"
)

//go:embed inspector.html
var embeddedInspectorHTML []byte

var inspectorBootID = strconv.FormatInt(time.Now().UnixNano(), 36)

func (s *Server) serveInspectorDoc(w http.ResponseWriter, _ *http.Request) {
	if s.routes.InspectorFile != "" {
		w.Header().Set("Cache-Control", "no-store")
		raw, err := os.ReadFile(s.routes.InspectorFile) // #nosec G304 -- operator-supplied dev flag
		if err != nil {
			s.log.Error("apiserver: read inspector file", "file", s.routes.InspectorFile, "err", err)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("failed to read --inspector-file"))
			return
		}
		raw = bytes.Replace(raw, []byte(`data-dev-reload="0"`), []byte(`data-dev-reload="1"`), 1)
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(embeddedInspectorHTML)
}

func (s *Server) serveInspectorDevMeta(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	info, err := os.Stat(s.routes.InspectorFile)
	if err != nil {
		s.log.Debug("apiserver: stat inspector file", "file", s.routes.InspectorFile, "err", err)
		api.WriteJSON(w, http.StatusOK, map[string]any{
			"bootId": inspectorBootID,
			"mtime":  int64(0),
			"file":   filepath.Base(s.routes.InspectorFile),
			"error":  "unavailable",
		})
		return
	}
	api.WriteJSON(w, http.StatusOK, map[string]any{
		"bootId": inspectorBootID,
		"mtime":  info.ModTime().UnixNano(),
		"file":   filepath.Base(s.routes.InspectorFile),
	})
}
