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
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// health answers the liveness probe.
func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"cluster": s.cfg.ClusterName,
	})
}

// ready answers the readiness probe.
//
// Readiness is process-level on purpose: the API server is a stateless gateway,
// and an instance whose upstream Kubernetes API server is temporarily busy is
// still running. Making a cluster blip fail readiness would pull every replica
// out of service at once.
func (s *Server) ready(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

// version reports the API server build so `kpctl version` can compare client
// and server without a second call.
func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": Version,
		"brand":   s.brandName(),
		"cluster": s.cfg.ClusterName,
	})
}

// listKinds publishes the kind table.
func (s *Server) listKinds(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	items := kindItems()
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// caller authenticates the request and answers 401 itself.
func (s *Server) caller(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), "run `"+s.cliBinary()+" auth login`"))
		return nil, false
	}
	return p, true
}

// whoami reports who the API server thinks the caller is.
func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	out := map[string]any{
		"user":      p.User,
		"keyID":     p.KeyID,
		"principal": p.QualifiedUser(),
	}
	writeJSON(w, http.StatusOK, out)
}

// serveKindByPath resolves the kind, splits an optional action off the name and
// hands off to serveKind.
func (s *Server) serveKindByPath(w http.ResponseWriter, r *http.Request, kindName, tail string) {
	found, err := kinds.LookupKind(kindName)
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), "GET /v1/kinds lists every addressable kind"))
		return
	}
	c, err := s.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	tail = strings.Trim(tail, "/")
	if name, action, ok := strings.Cut(tail, "/"); ok && (action == "logs" || action == "instances") {
		tail = name + ":" + action
	}
	s.serveKind(w, r, c, &found, tail)
}

// overview summarizes the local cluster and pod status for the console landing card.
func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	item := s.localClusterItem(r.Context())
	out := map[string]any{"cluster": item}
	ws := strings.TrimSpace(r.Header.Get(api.HeaderWorkspace))
	if ws == "" {
		ws = strings.TrimSpace(r.URL.Query().Get("workspace"))
	}
	podNS := metav1.NamespaceAll
	if ws != "" {
		// A workspace filter that names no workspace would count zero pods and
		// report them as this cluster's reality.
		if err := s.requireWorkspaceExists(r.Context(), s.cfg.ClusterName, ws); err != nil {
			writeErr(w, err)
			return
		}
		podNS = wellknown.WorkspaceNamespace(ws)
	}
	if sc, err := s.scope(r.Context(), s.cfg.ClusterName); err == nil {
		if ns, err := listPodsFor(r.Context(), sc.cfg, podNS); err == nil {
			running := 0
			for i := range ns {
				if ns[i].DeletionTimestamp == nil && ns[i].Status.Phase == "Running" {
					running++
				}
			}
			out["pods"] = map[string]any{"running": running, "total": len(ns)}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

// workspaceOverview counts the workspace's namespaced objects on this cluster.
func (s *Server) workspaceOverview(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	ws := chi.URLParam(r, "workspace")
	if err := s.requireWorkspaceExists(r.Context(), s.cfg.ClusterName, ws); err != nil {
		writeErr(w, err)
		return
	}
	out := s.workspaceSummaryOf(r.Context(), ws)
	writeJSON(w, http.StatusOK, out)
}

// ListItem describes the cluster served by this gateway.
type ListItem struct {
	Name              string `json:"name"`
	DisplayName       string `json:"displayName"`
	Region            string `json:"region"`
	Phase             string `json:"phase"`
	KubernetesVersion string `json:"kubernetesVersion,omitempty"`
	Ready             bool   `json:"ready"`
}

func writeJSON(w http.ResponseWriter, status int, v any) { api.WriteJSON(w, status, v) }

func writeErr(w http.ResponseWriter, err error) { api.WriteErr(w, err, FromAPI) }
