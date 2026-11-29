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
)

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":  "ok",
		"cluster": s.cfg.ClusterName,
	})
}

func (s *Server) ready(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
}

func (s *Server) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": Version,
		"brand":   s.brandName(),
		"cluster": s.cfg.ClusterName,
	})
}

func (s *Server) listKinds(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	s.syncDiscovery(r.Context(), false)
	items := kindItems(s.kinds)
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) caller(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, err := s.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), "run `"+s.cliBinary()+" auth login`"))
		return nil, false
	}
	return p, true
}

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
	if ns := p.AllowedNamespaces(); len(ns) > 0 {
		out["namespaces"] = ns
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) serveKindByPath(w http.ResponseWriter, r *http.Request, kindName, tail string) {
	found, err := s.lookupKind(r.Context(), kindName)
	if err != nil {
		writeErr(w, err)
		return
	}
	c, err := s.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	tail = strings.Trim(tail, "/")
	if name, action, ok := strings.Cut(tail, "/"); ok && (action == "logs" || action == "exec") {
		tail = name + ":" + action
	}
	s.serveKind(w, r, c, &found, tail)
}

func (s *Server) overview(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	s.syncDiscovery(r.Context(), false)

	item := s.localClusterItem(r.Context())
	allKinds := s.kinds.All()
	out := map[string]any{
		"cluster":        item,
		"kindCount":      len(allKinds),
		"crdGroups":      discoveredGroupSummary(allKinds),
		"apiGroupCounts": discoveredGroupSummary(allKinds),
	}
	if nsCount, err := listNamespacesCount(r.Context(), s); err == nil {
		out["namespaceCount"] = nsCount
	}

	ns := resolveRequestedNamespace(r)
	if ns != "" && !p.AllowsNamespace(ns) {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
		return
	}
	podNS := metav1.NamespaceAll
	if ns != "" {
		if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
			writeErr(w, err)
			return
		}
		podNS = ns
	}
	if p.AllowsNamespace("*") || podNS != metav1.NamespaceAll {
		if sc, err := s.scope(r.Context(), s.cfg.ClusterName); err == nil {
			if pods, err := listPodsFor(r.Context(), sc.cfg, podNS); err == nil {
				running := 0
				for i := range pods {
					if pods[i].DeletionTimestamp == nil && pods[i].Status.Phase == "Running" {
						running++
					}
				}
				out["pods"] = map[string]any{"running": running, "total": len(pods)}
			}
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) namespaceOverview(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	ns := strings.TrimSpace(chi.URLParam(r, "namespace"))
	if ns == "" {
		ns = strings.TrimSpace(chi.URLParam(r, "workspace"))
	}
	if ns == "" {
		writeErr(w, api.BadRequest("namespace is required", "use /v1/namespaces/{namespace}/overview"))
		return
	}
	if !p.AllowsNamespace(ns) {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+ns, ""))
		return
	}
	if err := s.requireNamespaceExists(r.Context(), s.cfg.ClusterName, ns); err != nil {
		writeErr(w, err)
		return
	}
	s.syncDiscovery(r.Context(), false)
	out := s.namespaceSummaryOf(r.Context(), ns)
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
