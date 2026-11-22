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
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// version reports the hub build so `kpctl version` can compare client and
// server without a second call.
//
// It is deliberately unauthenticated: `kpctl version` compares client and
// server before anyone has logged in, and the build string reveals nothing
// about the tenants the hub serves.
func (h *Hub) version(w http.ResponseWriter, _ *http.Request) {
	out := map[string]any{
		"version": Version,
		"brand":   h.brandName(),
		"mode":    string(h.effectiveMode()),
		"agents":  h.pool.TunnelCount(),
	}
	if h.isStandalone() {
		out["cluster"] = h.cfg.ClusterName
	}
	writeJSON(w, http.StatusOK, out)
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
	items := kindItems()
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
		writeErr(w, api.Unauthenticated(err.Error(), "run `"+h.cliBinary()+" auth login`"))
		return nil, false
	}
	return p, true
}

// requireCluster checks the caller's key may reach one named cluster.
func (h *Hub) requireCluster(w http.ResponseWriter, p *identity.Principal, cluster string) bool {
	if err := p.Authorize(cluster, ""); err != nil {
		writeErr(w, api.Forbidden(err.Error(), "this API key is scoped to other clusters"))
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
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	// Empty lists are rendered as [] rather than null: a console that checks
	// `.length` and a script that iterates both expect a list, and "no scope
	// restriction" (empty) reads as "nothing" when it serializes to null.
	out := map[string]any{
		"user":          p.User,
		"keyID":         p.KeyID,
		"principal":     p.QualifiedUser(),
		"tenant":        p.Tenant,
		"adminTenants":  orEmpty(p.AdminTenants()),
		"platformAdmin": p.IsPlatformAdmin(),
		"groups":        orEmpty(p.Groups),
		"workspaces":    orEmpty(p.Workspaces),
		"clusters":      orEmpty(p.Clusters),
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
	r.Header.Set(api.HeaderCluster, chi.URLParam(r, "cluster"))
	tail := chi.URLParam(r, "*")
	if v := r.URL.Query().Get("workspace"); v != "" && r.Header.Get(api.HeaderWorkspace) == "" {
		r.Header.Set(api.HeaderWorkspace, v)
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
		writeErr(w, api.BadRequest(err.Error(), "GET /api/v1/kinds lists every addressable kind"))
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
	items, err := h.authorizedClusters(r.Context(), p)
	if err != nil {
		writeErr(w, err)
		return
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
	if h.isStandalone() {
		if _, err := h.localRemote(name); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, h.localClusterItem(r.Context()))
		return
	}
	var mc clusterv1alpha1.ManagedCluster
	if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &mc); err != nil {
		writeErr(w, FromAPI(err))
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
	var item ListItem
	if h.isStandalone() {
		if _, err := h.localRemote(name); err != nil {
			writeErr(w, err)
			return
		}
		item = h.localClusterItem(r.Context())
	} else {
		var mc clusterv1alpha1.ManagedCluster
		if err := h.client.Get(r.Context(), client.ObjectKey{Name: name}, &mc); err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		item = h.toListItem(&mc)
	}
	out := map[string]any{"cluster": item}
	ws := resolveWorkspace(p, r.Header.Get(api.HeaderWorkspace))
	podNS := metav1.NamespaceAll
	if ws != "" {
		podNS = ws
	}
	if len(p.Workspaces) == 0 || ws != "" {
		if sc, err := h.scope(r.Context(), p, name, ws); err == nil {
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

// workspaceOverview answers "what does this tenant have, everywhere" — the
// question a developer asks before starting work, which no single cluster can
// answer.
func (h *Hub) workspaceOverview(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, api.Unauthenticated(err.Error(), ""))
		return
	}
	out, err := h.workspaceSummaryOf(r.Context(), p, chi.URLParam(r, "workspace"))
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, out)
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
	// AgentSilent separates "connected" from "connected and alive": true when
	// the agent is attached but has not pushed a heartbeat recently. A dropped
	// tunnel cannot produce this state, so a caller that sees it is looking at
	// a live connection whose agent has wedged.
	AgentSilent bool `json:"agentSilent,omitempty"`
	// AgentVersion, LastHeartbeatAt and HeartbeatCount are what the agent last
	// pushed. The count resets on reconnect, so a caller comparing two reads
	// can tell a reconnecting agent from a stalled one.
	AgentVersion    string       `json:"agentVersion,omitempty"`
	LastHeartbeatAt *metav1.Time `json:"lastHeartbeatAt,omitempty"`
	HeartbeatCount  int64        `json:"heartbeatCount,omitempty"`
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
		// Silence is judged against the live transport, not the stored
		// timestamp, so a listing asked between two status writes still knows
		// whether the agent spoke 20 seconds ago or 20 minutes ago.
		AgentSilent:     h.pool.IsSilent(mc.Name, agentSilenceAfter),
		AgentVersion:    mc.Status.AgentVersion,
		LastHeartbeatAt: mc.Status.LastHeartbeatAt,
		HeartbeatCount:  mc.Status.HeartbeatCount,
	}
}

// writeJSON and writeErr are the hub/api writers under this package's names,
// so a handler reads the same as it always did.
func writeJSON(w http.ResponseWriter, status int, v any) { api.WriteJSON(w, status, v) }

func writeErr(w http.ResponseWriter, err error) { api.WriteErr(w, err, FromAPI) }

// fromAPI is passed to api.WriteErr so a Kubernetes status error becomes the
// hub's vocabulary; it is FromAPI in kindapi.go, exported for hub/server.
