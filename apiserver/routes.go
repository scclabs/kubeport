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

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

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

// requireCluster checks the caller's key may reach the named cluster.
func (s *Server) requireCluster(w http.ResponseWriter, p *identity.Principal, cluster string) bool {
	if err := p.Authorize(cluster, ""); err != nil {
		writeErr(w, api.Forbidden(err.Error(), "this API key is scoped to other clusters"))
		return false
	}
	return true
}

// whoami reports who the API server thinks the caller is.
func (s *Server) whoami(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	wsRoles := s.callerWorkspaceRoles(r.Context(), p)
	out := map[string]any{
		"user":           p.User,
		"keyID":          p.KeyID,
		"principal":      p.QualifiedUser(),
		"platformAdmin":  p.IsPlatformAdmin(),
		"groups":         orEmpty(p.Groups),
		"workspaces":     orEmpty(p.Workspaces),
		"workspaceRoles": wsRoles,
		"clusters":       orEmpty(p.Clusters),
	}
	writeJSON(w, http.StatusOK, out)
}

// orEmpty keeps a JSON list a list.
func orEmpty(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// handleClusterKind routes /clusters/{cluster}/kinds/{kind}[/{name}] by folding
// the path segments into the headers the shared handler already reads.
func (s *Server) handleClusterKind(w http.ResponseWriter, r *http.Request) {
	r.Header.Set(api.HeaderCluster, chi.URLParam(r, "cluster"))
	tail := chi.URLParam(r, "*")
	if v := r.URL.Query().Get("workspace"); v != "" && r.Header.Get(api.HeaderWorkspace) == "" {
		r.Header.Set(api.HeaderWorkspace, v)
	}
	s.serveKindByPath(w, r, chi.URLParam(r, "kind"), tail)
}

// handleActiveClusterAPI routes /{kind}[/{name}] against the local cluster.
func (s *Server) handleActiveClusterAPI(w http.ResponseWriter, r *http.Request) {
	tail := chi.URLParam(r, "*")
	s.serveKindByPath(w, r, chi.URLParam(r, "kind"), tail)
}

// serveKindByPath resolves the kind, splits an optional action off the name and
// hands off to serveKind.
func (s *Server) serveKindByPath(w http.ResponseWriter, r *http.Request, kindName, tail string) {
	found, err := kinds.LookupKind(kindName)
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), "GET /api/v1/kinds lists every addressable kind"))
		return
	}
	c, err := s.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	tail = strings.Trim(tail, "/")
	if name, action, ok := strings.Cut(tail, "/"); ok && action == "logs" {
		tail = name + ":logs"
	}
	s.serveKind(w, r, c, &found, tail)
}

// listClusters returns the local cluster when authorized.
func (s *Server) listClusters(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	items := s.authorizedClusters(r.Context(), p)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) getCluster(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !s.requireCluster(w, p, name) {
		return
	}
	if _, err := s.localRemote(name); err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.localClusterItem(r.Context()))
}

// clusterOverview summarizes the local cluster for the console's landing card.
func (s *Server) clusterOverview(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !s.requireCluster(w, p, name) {
		return
	}
	if _, err := s.localRemote(name); err != nil {
		writeErr(w, err)
		return
	}
	item := s.localClusterItem(r.Context())
	out := map[string]any{"cluster": item}
	ws := resolveWorkspace(p, r.Header.Get(api.HeaderWorkspace))
	podNS := metav1.NamespaceAll
	if ws != "" {
		podNS = ws
	}
	if len(p.Workspaces) == 0 || ws != "" {
		if sc, err := s.scope(r.Context(), p, name, ws); err == nil {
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
	}
	writeJSON(w, http.StatusOK, out)
}

// workspaceOverview counts the workspace's namespaced objects on this cluster.
func (s *Server) workspaceOverview(w http.ResponseWriter, r *http.Request) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	out, err := s.workspaceSummaryOf(r.Context(), p, chi.URLParam(r, "workspace"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// ListItem describes the cluster served by this gateway.
type ListItem struct {
	Name                string   `json:"name"`
	DisplayName         string   `json:"displayName"`
	Region              string   `json:"region"`
	ConnectMode         string   `json:"connectMode"`
	Phase               string   `json:"phase"`
	KubernetesVersion   string   `json:"kubernetesVersion,omitempty"`
	EnabledCapabilities []string `json:"enabledCapabilities,omitempty"`
	Ready               bool     `json:"ready"`
}

func writeJSON(w http.ResponseWriter, status int, v any) { api.WriteJSON(w, status, v) }

func writeErr(w http.ResponseWriter, err error) { api.WriteErr(w, err, FromAPI) }
