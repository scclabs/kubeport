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
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/pkg/identity"
)

// fileAgentPath is the spoke API path that reaches the file agent.
//
// The hub does not run a storage server and should not: a parallel filesystem
// is mounted inside the tenant's cluster, so the process that can read it lives
// there. The service proxy is how the hub reaches it without a second tunnel —
// the request still arrives impersonated, and the spoke's RBAC decides whether
// the caller may reach the service.
// The agent runs in the caller's tenant namespace, not a shared system one:
// a SharedVolume is cluster-scoped but its claim is a namespaced PVC, and a
// pod can only mount what is in its own namespace. Putting the agent in the
// tenant's namespace is also what makes the isolation real — the spoke's RBAC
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

// proxyVolumeFile serves /api/v1/volumes/{volume}/fs/{action}.
//
//	GET  /api/v1/volumes/{v}/fs/ls?path=/      list one directory
//	GET  /api/v1/volumes/{v}/fs/cat?path=/f    stream one file or subtree as tar
//	PUT  /api/v1/volumes/{v}/fs/put?path=/d    extract a tar body into a directory
//
// All three are the same relay with a different method and query string; the
// agent decides what an action means, so file transfer is implemented once.
func (h *Hub) proxyVolumeFile(w http.ResponseWriter, r *http.Request) {
	volume := chi.URLParam(r, "volume")
	if !validVolumeName(volume) {
		writeErr(w, api.BadRequest("invalid volume name "+volume, "volume must be a Kubernetes resource name without path segments"))
		return
	}
	action := chi.URLParam(r, "action")
	switch action {
	case "ls", "cat", "put":
	default:
		writeErr(w, api.BadRequest("unknown file action "+action, "use ls, cat or put"))
		return
	}

	// The same resolution every other route uses: the caller is authenticated,
	// pinned to its sole workspace when it has one, and a cluster is picked
	// from the header or the one Ready cluster. Sharing it here is what keeps
	// `kpctl storage ls` and `kpctl devbox list` from disagreeing about which
	// cluster "the cluster" is.
	c, err := h.resolveCall(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if c.workspace == "" {
		writeErr(w, api.BadRequest("a volume is tenant-scoped: no workspace selected",
			"pass --workspace, set KP_WORKSPACE, or use a key scoped to one workspace"))
		return
	}
	im, err := c.principal.For(c.cluster, c.workspace)
	if err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}

	rm, err := h.dial(r.Context(), c.cluster)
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

	// The agent owns body limits. The hub cannot buffer a multi-terabyte upload
	// to enforce one, so it enforces nothing and the agent decides after it has
	// read the header and before it writes a byte.
	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			req := pr.Out
			pr.SetURL(target)
			req.URL.Path = strings.TrimRight(target.Path, "/") + fileAgentPath(c.workspace, volume) + "/" + action
			req.URL.RawPath = ""
			stripAuth(req)
			req.Header.Set(identity.ImpersonateUserHeader, sanitizeIdentity(im.User))
			for _, g := range im.Groups {
				req.Header.Add(identity.ImpersonateGroupHeader, g)
			}
		},
		Transport: clusterTransport(rm),
		// Stream, do not buffer: a 100 TiB download must not become the hub's
		// heap. Five minutes between flushes is short enough for a progress
		// bar and long enough not to cost a syscall per chunk.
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
// impersonation headers before forwarding a request over the spoke transport.
func stripAuth(req *http.Request) {
	req.Header.Del("Authorization")
	req.Header.Del("Cookie")
	for k := range req.Header {
		if strings.HasPrefix(strings.ToLower(k), "impersonate-") {
			req.Header.Del(k)
		}
	}
}
