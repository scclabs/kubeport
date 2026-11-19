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
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// routes installs every hub endpoint:
//
//	/healthz, /readyz                    liveness and readiness
//	/api/v1/version                      hub build
//	/api/v1/kinds                        the addressable kind inventory
//	/api/v1/openapi.json                 the semantic API as OpenAPI 3.1
//	/api/v1/whoami                       the caller's server-side identity
//	/api/v1/auth/methods                 which sign-in routes exist (public)
//	/api/v1/auth/login, /auth/logout     password login -> session token
//	/api/v1/auth/oidc/start, /callback   SSO: redirect out, session back
//	/api/v1/clusters                     cluster inventory
//	/api/v1/clusters/join                registration values for a new cluster
//	/api/v1/clusters/enroll              one-time token exchange for an agent cert
//	/api/v1/clusters/{cluster}           one cluster, with its overview
//	/api/v1/clusters/{cluster}/inventory per-flavor startable capacity
//	/api/v1/inventory                    the same, across every cluster
//	/api/v1/workspaces/{ws}/overview     tenant ladder across clusters
//	/api/v1/apply                        server-side apply of a manifest
//	/api/v1/clusters/{c}/kinds/{k}[/{n}] per-cluster addressing without headers
//	/api/v1/{kind}[/{name}[:action]]     semantic CRUD, kubectl-shaped
//	/api/v1/{kind}/{name}/logs           log streaming
//	/k8s/clusters/{cluster}/{api-path}   native Kubernetes API proxy
//	/                                    embedded web console
//
// The semantic API deliberately mirrors kubectl's grammar — a noun, then a
// name, then an optional action — because that is the shape an agent already
// knows. The header-based routing (`X-Kubeport-Cluster`) exists so a script can
// set the target once instead of threading it through every path.
func (h *Hub) routes(mux *http.ServeMux) {
	r := chi.NewRouter()
	r.Use(middleware.RequestID, middleware.Recoverer, middleware.RealIP, h.accessLog)

	r.Get("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ok", "agents": h.pool.TunnelCount()})
	})
	r.Get("/readyz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"status": "ready"})
	})

	r.Route("/api/v1", func(r chi.Router) {
		r.Get("/version", h.version)
		r.Get("/kinds", h.listKinds)
		r.Get("/openapi.json", h.openapi)
		r.Get("/whoami", h.whoami)
		r.Get("/auth/methods", h.authMethods)
		r.Post("/auth/login", h.login)
		r.Post("/auth/logout", h.logout)
		r.Get("/auth/oidc/start", h.oidcStart)
		r.Get("/auth/oidc/callback", h.oidcCallback)
		r.Post("/apply", h.apply)

		r.Get("/clusters", h.listClusters)
		r.Post("/clusters/join", h.joinCluster)
		r.Post("/clusters/enroll", h.enrollAgent)
		r.Get("/clusters/{cluster}", h.getCluster)
		r.Get("/clusters/{cluster}/overview", h.clusterOverview)
		r.Get("/clusters/{cluster}/inventory", h.clusterInventory)
		r.Get("/inventory", h.fleetInventory)

		r.Get("/workspaces/{workspace}/overview", h.workspaceOverview)
		r.Get("/metering", h.metering)

		// Per-cluster addressing for callers that cannot set a header (a
		// browser form, a plain curl). It shares the header path's handler.
		r.HandleFunc("/clusters/{cluster}/kinds/{kind}", h.handleClusterKind)
		r.HandleFunc("/clusters/{cluster}/kinds/{kind}/*", h.handleClusterKind)

		r.HandleFunc("/{kind}", h.handleActiveClusterAPI)
		r.HandleFunc("/{kind}/*", h.handleActiveClusterAPI)
	})

	r.Handle("/k8s/clusters/*", http.HandlerFunc(h.proxyKubernetes))

	h.serveConsole(r)

	mux.Handle("/", r)
}

// version reports the hub build so `kpctl version` can compare client and
// server without a second call.
//
// It is deliberately unauthenticated: `kpctl version` compares client and
// server before anyone has logged in, and the build string reveals nothing
// about the tenants the hub serves.
func (h *Hub) version(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"version": Version,
		"agents":  h.pool.TunnelCount(),
	})
}

// listKinds publishes the kind table.
//
// An agent that cannot introspect kinds invents fields, so this endpoint is part
// of the product, not a debug aid: it is what `kpctl schema` renders and what a
// model reads before it writes a manifest.
//
// Authentication is required even though the table is the same for everyone:
// it is the platform's schema, and a hub that answers it anonymously tells an
// unauthenticated caller what a kubeport install is.
func (h *Hub) listKinds(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.caller(w, r); !ok {
		return
	}
	items := make([]map[string]any, 0, len(kinds.Kinds))
	for _, k := range kinds.Kinds {
		items = append(items, map[string]any{
			"name":          k.Name,
			"kind":          k.Kind,
			"group":         k.Group,
			"version":       k.Version,
			"plural":        k.Plural,
			"namespaced":    k.Namespaced,
			"clusterScoped": k.ClusterScoped,
			"apiResource":   k.APIResource(),
			"aliases":       k.Aliases,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// caller authenticates the request and answers 401 itself.
//
// Read endpoints used to be registered with no handler-level check, so a hub
// with a key store still answered /clusters and /inventory to anyone. Every
// endpoint that reads platform state now goes through here or resolveCall.
func (h *Hub) caller(w http.ResponseWriter, r *http.Request) (*identity.Principal, bool) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED",
			message: err.Error(),
			hint:    "run `kpctl auth login`, or set KP_API_KEY"})
		return nil, false
	}
	return p, true
}

// requireCluster checks the caller's key may reach one named cluster.
func (h *Hub) requireCluster(w http.ResponseWriter, p *identity.Principal, cluster string) bool {
	if err := p.Authorize(cluster, ""); err != nil {
		writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN",
			message: err.Error(),
			hint:    "this API key is scoped to other clusters"})
		return false
	}
	return true
}

// whoami reports who the hub thinks the caller is.
//
// kpctl cannot derive its own member name from an API key — the key is opaque —
// so anything that must be attributed to the caller (a registered SSH key, an
// audit trail) asks the hub rather than guessing. It returns the same principal
// every other request is authorized against, which is what makes the answer
// trustworthy.
func (h *Hub) whoami(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED", message: err.Error()})
		return
	}
	// Empty lists are rendered as [] rather than null: a console that checks
	// `.length` and a script that iterates both expect a list, and "no scope
	// restriction" (empty) reads as "nothing" when it serializes to null.
	out := map[string]any{
		"user":       p.User,
		"keyID":      p.KeyID,
		"principal":  p.QualifiedUser(),
		"groups":     orEmpty(p.Groups),
		"workspaces": orEmpty(p.Workspaces),
		"clusters":   orEmpty(p.Clusters),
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
func (h *Hub) handleClusterKind(w http.ResponseWriter, r *http.Request) {
	r.Header.Set(headerCluster, chi.URLParam(r, "cluster"))
	tail := chi.URLParam(r, "*")
	if v := r.URL.Query().Get("workspace"); v != "" && r.Header.Get(headerWorkspace) == "" {
		r.Header.Set(headerWorkspace, v)
	}
	h.serveKindByPath(w, r, chi.URLParam(r, "kind"), tail)
}

// handleActiveClusterAPI routes /{kind}[/{name}] against the caller's cluster.
//
// The cluster comes from the header or the caller's sole Ready cluster; that
// resolution happens in resolveCall so the error a caller sees names the fix
// (pass --cluster) rather than a generic 404.
func (h *Hub) handleActiveClusterAPI(w http.ResponseWriter, r *http.Request) {
	tail := chi.URLParam(r, "*")
	h.serveKindByPath(w, r, chi.URLParam(r, "kind"), tail)
}

// serveKindByPath resolves the kind, splits an optional action off the name and
// hands off to serveKind.
func (h *Hub) serveKindByPath(w http.ResponseWriter, r *http.Request, kindName, tail string) {
	found, err := kinds.LookupKind(kindName)
	if err != nil {
		writeErr(w, badRequest(err.Error(), "GET /api/v1/kinds lists every addressable kind"))
		return
	}
	c, err := h.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}

	tail = strings.Trim(tail, "/")
	// /{kind}/{name}/logs is the conventional spelling; the colon form is
	// accepted too because it reads better on a command line.
	if name, action, ok := strings.Cut(tail, "/"); ok && action == "logs" {
		tail = name + ":logs"
	}
	h.serveKind(w, r, c, &found, tail)
}

// listClusters is the cross-cluster inventory.
func (h *Hub) listClusters(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(r.Context(), &list); err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	// A key scoped to some clusters must not discover the others: the fleet
	// inventory is itself information about the platform.
	items := make([]ListItem, 0, len(list.Items))
	for i := range list.Items {
		if p.Authorize(list.Items[i].Name, "") != nil {
			continue
		}
		items = append(items, h.toListItem(&list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (h *Hub) getCluster(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !h.requireCluster(w, p, name) {
		return
	}
	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &mc); err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, h.toListItem(&mc))
}

// clusterOverview summarizes one cluster for the console's landing card.
func (h *Hub) clusterOverview(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	name := chi.URLParam(r, "cluster")
	if !h.requireCluster(w, p, name) {
		return
	}
	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &mc); err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	out := map[string]any{"cluster": h.toListItem(&mc)}
	if rm, err := h.dial(r.Context(), name); err == nil {
		if ns, err := listPodsFor(r.Context(), rm.config, metav1.NamespaceAll); err == nil {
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

// workspaceOverview answers "what does this tenant have, everywhere" — the
// question a developer asks before starting work, which no single cluster can
// answer.
func (h *Hub) workspaceOverview(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED", message: err.Error()})
		return
	}
	ws := chi.URLParam(r, "workspace")
	if err := p.Authorize("", ws); err != nil {
		writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN", message: err.Error()})
		return
	}

	var list clusterv1alpha1.ManagedClusterList
	if err := h.client.List(r.Context(), &list); err != nil {
		writeErr(w, fromAPI(err))
		return
	}
	ns := wellknown.WorkspaceNamespace(ws)

	type clusterView struct {
		Cluster string         `json:"cluster"`
		Ready   bool           `json:"ready"`
		Objects map[string]any `json:"objects,omitempty"`
		Error   string         `json:"error,omitempty"`
	}
	views := make([]clusterView, 0, len(list.Items))
	for i := range list.Items {
		mc := &list.Items[i]
		view := clusterView{Cluster: mc.Name, Ready: h.pool.HasTunnel(mc.Name) || mc.Status.Phase == clusterv1alpha1.ClusterReady}
		if !view.Ready {
			views = append(views, view)
			continue
		}
		sc, err := h.scope(r.Context(), p, mc.Name, ws)
		if err != nil {
			view.Error = err.Error()
			views = append(views, view)
			continue
		}
		counts := map[string]any{}
		for i := range kinds.Kinds {
			k := &kinds.Kinds[i]
			if !k.Namespaced {
				continue
			}
			res := sc.dyn.Resource(kinds.GVR(k)).Namespace(ns)
			if list, err := res.List(r.Context(), metav1.ListOptions{Limit: 500}); err == nil {
				counts[k.Plural] = len(list.Items)
			}
		}
		view.Objects = counts
		views = append(views, view)
	}
	writeJSON(w, http.StatusOK, map[string]any{"workspace": ws, "namespace": ns, "clusters": views})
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
	// AgentConnected is live state, not reported state: a Tunnel cluster is
	// Ready only while an agent is attached, and the console needs to show a
	// dropped agent before the next health probe notices.
	AgentConnected bool `json:"agentConnected,omitempty"`
}

func (h *Hub) toListItem(mc *clusterv1alpha1.ManagedCluster) ListItem {
	return ListItem{
		Name:                mc.Name,
		DisplayName:         mc.Spec.DisplayName,
		Region:              mc.Spec.Region,
		ConnectMode:         string(mc.Spec.ConnectMode),
		Phase:               string(mc.Status.Phase),
		KubernetesVersion:   mc.Status.KubernetesVersion,
		EnabledCapabilities: mc.Spec.EnabledCapabilities,
		Ready:               mc.Status.Phase == clusterv1alpha1.ClusterReady,
		AgentConnected:      h.pool.HasTunnel(mc.Name),
	}
}

// writeJSON writes one JSON document with the hub's content type.
func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeErr renders an apiError, or wraps anything else as a cluster error.
func writeErr(w http.ResponseWriter, err error) {
	var ae *apiError
	if !errors.As(err, &ae) {
		ae = fromAPI(err)
	}
	out := APIError{Code: ae.code, Message: ae.message, Hint: ae.hint, Retryable: ae.retryable}
	writeJSON(w, ae.status, out)
}

// APIError is the structured error every hub endpoint returns so kpctl and AI
// agents can react without parsing prose. Its field names are the same
// `{"code","message","hint","retryable"}` shape kpctl emits in agent mode, so
// one decoder handles both hops.
type APIError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Retryable bool   `json:"retryable"`
}
