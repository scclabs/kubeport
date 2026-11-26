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
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// fileAgentPath is the cluster API path that reaches the file agent.
//
// The API server does not run a storage server and should not: a parallel
// filesystem is mounted inside the tenant's cluster, so the process that can
// read it lives there. The service proxy is how the API server reaches it —
// the request still arrives impersonated, and cluster RBAC decides whether
// the caller may reach the service.
// The agent runs in the caller's workspace namespace, not a shared system one:
// a SharedVolume is cluster-scoped but its claim is a namespaced PVC, and a
// pod can only mount what is in its own namespace. Putting the agent in the
// workspace's namespace is also what makes the isolation real — cluster RBAC
// decides whether the impersonated caller may reach that service at all.
func fileAgentPath(workspace, volume string) string {
	return "/api/v1/namespaces/" + wellknown.WorkspaceNamespace(workspace) + "/services/http:" +
		wellknown.FileAgentServiceName + ":" + strconv.Itoa(wellknown.FileAgentPort) + "/proxy/volumes/" +
		url.PathEscape(volume)
}

func validVolumeName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	isAlnum := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
	}
	if !isAlnum(name[0]) || !isAlnum(name[len(name)-1]) {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return !strings.Contains(name, "..")
}

// proxyVolumeFile serves /v1/volumes/{volume}/fs/{action} and
// /v1/workspaces/{workspace}/volumes/{volume}/fs/{action}.
//
//	GET  /v1/volumes/{v}/fs/ls?path=/      list one directory
//	GET  /v1/volumes/{v}/fs/cat?path=/f    stream one file or subtree as tar
//	PUT  /v1/volumes/{v}/fs/put?path=/d    extract a tar body into a directory
//
// All three are the same relay with a different method and query string; the
// agent decides what an action means, so file transfer is implemented once.
func (s *Server) proxyVolumeFile(w http.ResponseWriter, r *http.Request) {
	volume := chi.URLParam(r, "volume")
	if !validVolumeName(volume) {
		writeErr(w, api.BadRequest("invalid volume name "+volume, "volume must be a Kubernetes resource name without path segments"))
		return
	}
	action := chi.URLParam(r, "action")
	switch action {
	case "ls", "cat":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
	case "put":
		if r.Method != http.MethodPut && r.Method != http.MethodPost {
			writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
	default:
		writeErr(w, api.BadRequest("unknown file action "+action, "use ls, cat or put"))
		return
	}

	// The same resolution every other route uses: the caller is authenticated,
	// pinned to its sole workspace when it has one, and a cluster is picked
	// from the header or the local cluster. Sharing it here is what keeps
	// `kpctl storage ls` and `kpctl devbox list` from disagreeing about which
	// cluster is targeted.
	c, err := s.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if c.workspace == "" {
		writeErr(w, api.BadRequest("a volume is workspace-scoped: no workspace selected",
			"pass --workspace, set KP_WORKSPACE, or use a key scoped to one workspace"))
		return
	}
	if !validVolumeName(c.workspace) {
		writeErr(w, api.BadRequest("invalid workspace name "+c.workspace, "workspace must be a Kubernetes resource name without path segments"))
		return
	}
	im, err := c.principal.For(c.workspace)
	if err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}

	// If a SharedVolume CRD exists for this volume, enforce allowedWorkspaces and readOnly.
	if svKind, kErr := kinds.LookupKind("SharedVolume"); kErr == nil {
		if adminDyn, dErr := s.localDynClient(); dErr == nil {
			if sv, gErr := adminDyn.Resource(kinds.GVR(&svKind)).Get(r.Context(), volume, metav1.GetOptions{}); gErr == nil {
				if !canReadSharedVolume(sv, c.principal, c.workspace) {
					writeErr(w, api.Forbidden("shared volume "+volume+" is restricted to other workspaces", ""))
					return
				}
				if action == "put" {
					if ro, _, _ := unstructured.NestedBool(sv.Object, "spec", "readOnly"); ro {
						writeErr(w, api.Forbidden("shared volume "+volume+" is read-only", ""))
						return
					}
				}
			}
		}
	}

	rm, err := s.dial(r.Context(), c.cluster)
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusServiceUnavailable, Code: "CLUSTER_UNAVAILABLE",
			Message: err.Error(), Hint: "check `kpctl cluster list`"})
		return
	}
	target, err := url.Parse(rm.config.Host)
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: "BAD_CLUSTER_CONFIG",
			Message: "cluster " + c.cluster + " has an invalid API server address: " + err.Error()})
		return
	}

	impersonateUser := wellKnownUID(c.principal, c.workspace)
	impersonateGroups := impersonationGroups(c.principal, im)

	// The agent owns body limits. The API server cannot buffer a multi-terabyte
	// upload to enforce one, so it enforces nothing and the agent decides after
	// it has read the header and before it writes a byte.
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			req := pr.Out
			pr.SetURL(target)
			req.URL.Path = strings.TrimRight(target.Path, "/") + fileAgentPath(c.workspace, volume) + "/" + action
			req.URL.RawPath = ""
			stripAuth(req)
			req.Header.Set(identity.ImpersonateUserHeader, url.PathEscape(impersonateUser))
			for _, g := range impersonateGroups {
				req.Header.Add(identity.ImpersonateGroupHeader, url.PathEscape(g))
			}
		},
		Transport: s.clusterTransport(rm),
		// Stream, do not buffer: a 100 TiB download must not become the API
		// server's heap.
		FlushInterval: 0,
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: "FILE_AGENT_UNAVAILABLE",
				Message: "cluster " + c.cluster + " did not answer the file agent: " + err.Error(), Retryable: true,
				Hint: "the kp-fileagent deployment may be absent from that cluster"})
		},
	}
	proxy.ServeHTTP(w, r)
}

// stripAuth removes caller credentials and any client-supplied Kubernetes
// impersonation headers before forwarding a request to the upstream API server.
func stripAuth(req *http.Request) {
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	for k := range req.Header {
		if strings.HasPrefix(strings.ToLower(k), "impersonate-") {
			req.Header.Del(k)
		}
	}
}
