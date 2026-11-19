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
	"strings"

	"github.com/scclabs/kubeport/pkg/identity"
)

// proxyKubernetes forwards /k8s/clusters/{cluster}/... to the spoke APIServer.
//
// It is the escape hatch for anything the semantic API does not model — a CRD
// added by a downstream team, `kubectl get -o yaml` fidelity, exec — and it
// works identically in both connect modes because the transport, not the
// proxy, hides the difference. Every request is impersonated as the caller;
// the hub's own credentials never reach the spoke for a user request.
func (h *Hub) proxyKubernetes(w http.ResponseWriter, r *http.Request) {
	p, err := h.authenticate(r)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED", message: err.Error()})
		return
	}

	rest := strings.TrimPrefix(r.URL.Path, "/k8s/clusters/")
	cluster, tail, ok := strings.Cut(rest, "/")
	if !ok || cluster == "" {
		writeErr(w, badRequest("missing cluster name", "path is /k8s/clusters/{cluster}/{api-path}"))
		return
	}
	workspace := r.Header.Get(headerWorkspace)
	im, err := p.For(cluster, workspace)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN", message: err.Error()})
		return
	}

	rm, err := h.dial(r.Context(), cluster)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusServiceUnavailable, code: "CLUSTER_UNAVAILABLE",
			message: err.Error(), hint: "check `kpctl cluster list` and the cluster's ManagedCluster conditions"})
		return
	}

	target, err := url.Parse(rm.config.Host)
	if err != nil {
		writeErr(w, &apiError{status: http.StatusBadGateway, code: "BAD_CLUSTER_CONFIG",
			message: "cluster " + cluster + " has an invalid API server address: " + err.Error()})
		return
	}

	proxy := &httputil.ReverseProxy{
		Rewrite: func(pr *httputil.ProxyRequest) {
			req := pr.Out
			pr.SetURL(target)
			// SetURL copies target.Path; keep it and append the spoke path so
			// a kubeconfig whose server carries a prefix still resolves.
			req.URL.Path = strings.TrimRight(target.Path, "/") + "/" + tail
			req.URL.RawPath = ""
			// Impersonation is the only authorization the spoke sees; strip
			// every inbound copy first so a client cannot add its own groups.
			stripAuth(req)
			req.Header.Set(identity.ImpersonateUserHeader, wellKnownUID(p, workspace))
			for _, g := range im.Groups {
				req.Header.Add(identity.ImpersonateGroupHeader, g)
			}
		},
		Transport:     clusterTransport(rm),
		FlushInterval: -1, // stream logs and watches immediately
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			writeErr(w, &apiError{status: http.StatusBadGateway, code: "CLUSTER_UNAVAILABLE",
				message: "cluster " + cluster + " did not answer: " + err.Error(), retryable: true})
		},
	}
	proxy.ServeHTTP(w, r)
}

// stripAuth removes credentials the caller may have sent so only the impersonation
// identity decides what the spoke allows.
func stripAuth(r *http.Request) {
	r.Header.Del("Authorization")
	r.Header.Del(identity.ImpersonateUserHeader)
	r.Header.Del(identity.ImpersonateGroupHeader)
	// Impersonate-Extra-* is also honoured by the API server, and a caller
	// that could set one would be adding attributes to its own identity: a
	// webhook or RBAC rule keyed on that attribute would then see a value the
	// hub never derived.
	for name := range r.Header {
		if strings.HasPrefix(http.CanonicalHeaderKey(name), "Impersonate-Extra-") {
			r.Header.Del(name)
		}
	}
}
