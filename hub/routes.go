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
	"encoding/json"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
)

// routes installs every hub endpoint:
//
//	/healthz, /readyz              liveness and readiness
//	/api/v1/clusters               cross-cluster inventory
//	/api/v1/clusters/{cluster}     single cluster detail
//	/api/v1/workspaces/{ws}/overview  tenant ladder
//	/k8s/clusters/{cluster}/*      native Kubernetes API proxy
//	/                             embedded web console
func (h *Hub) routes(mux *http.ServeMux) {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, middleware.RealIP)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ready"})
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/clusters", h.listClusters)
		r.Get("/clusters/{cluster}", h.getCluster)
	})

	r.Handle("/k8s/clusters/*", http.HandlerFunc(h.proxyKubernetes))

	if h.cfg.ConsoleDir != "" {
		fs := http.FileServer(http.Dir(h.cfg.ConsoleDir))
		r.Get("/*", func(w http.ResponseWriter, req *http.Request) {
			if strings.HasPrefix(req.URL.Path, "/api/") || strings.HasPrefix(req.URL.Path, "/k8s/") {
				http.NotFound(w, req)
				return
			}
			fs.ServeHTTP(w, req)
		})
	}

	mux.Handle("/", r)
}

// ListItem is the cross-cluster inventory projection the console renders.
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

func (h *Hub) listClusters(w http.ResponseWriter, r *http.Request) {
	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(r.Context(), &list); err != nil {
		writeError(w, http.StatusInternalServerError, "LIST_FAILED", err.Error())
		return
	}
	items := make([]ListItem, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, toListItem(&list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (h *Hub) getCluster(w http.ResponseWriter, r *http.Request) {
	name := chi.URLParam(r, "cluster")
	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &mc); err != nil {
		writeError(w, http.StatusNotFound, "CLUSTER_NOT_FOUND", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, toListItem(&mc))
}

func (h *Hub) proxyKubernetes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/k8s/clusters/")
	cluster, _, ok := strings.Cut(rest, "/")
	if !ok || cluster == "" {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "missing cluster name")
		return
	}
	proxy, err := h.ProxyTarget(cluster)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "CLUSTER_UNAVAILABLE", err.Error())
		return
	}
	r.URL.Path = "/" + strings.TrimPrefix(r.URL.Path, "/k8s/clusters/"+cluster)
	proxy.ServeHTTP(w, r)
}

func toListItem(mc *clusterv1alpha1.ManagedCluster) ListItem {
	return ListItem{
		Name:                mc.Name,
		DisplayName:         mc.Spec.DisplayName,
		Region:              mc.Spec.Region,
		ConnectMode:         string(mc.Spec.ConnectMode),
		Phase:               string(mc.Status.Phase),
		KubernetesVersion:   mc.Status.KubernetesVersion,
		EnabledCapabilities: mc.Spec.EnabledCapabilities,
		Ready:               mc.Status.Phase == clusterv1alpha1.ClusterReady,
	}
}

// APIError is the structured error every hub endpoint returns so kpctl and AI
// agents can react without parsing prose.
type APIError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Retryable bool   `json:"retryable"`
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, APIError{Code: code, Message: message, Retryable: status >= 500})
}
