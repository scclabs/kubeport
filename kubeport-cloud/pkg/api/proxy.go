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

package api

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

func (s *Server) proxyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p, err := requireAuth(req.Context())
		if err != nil {
			apiErr := err.(*APIError)
			writeJSON(w, apiErr.GetStatus(), apiErr)
			return
		}
		if ws := extractWorkspaceFromPath(req.URL.Path); ws != "" {
			if err := p.Authorize(ws); err != nil {
				writeJSON(w, http.StatusForbidden, &APIError{
					Status:  http.StatusForbidden,
					Code:    "PERMISSION_DENIED",
					Message: err.Error(),
				})
				return
			}
		}

		clusterName := strings.TrimSpace(req.Header.Get("X-Kubeport-Cluster"))
		if clusterName == "" {
			clusterName = strings.TrimSpace(req.URL.Query().Get("cluster"))
		}
		cl, err := s.resolveSingleCluster(req.Context(), clusterName)
		if err != nil {
			apiErr := err.(*APIError)
			writeJSON(w, apiErr.GetStatus(), apiErr)
			return
		}

		resp, err := s.Client.Forward(req.Context(), cl, p, req)
		if err != nil {
			writeJSON(w, http.StatusBadGateway, &APIError{
				Status:    http.StatusBadGateway,
				Code:      "CLUSTER_UNREACHABLE",
				Message:   fmt.Sprintf("forward to cluster %s failed: %v", cl.Name, err),
				Retryable: true,
			})
			return
		}
		defer func() { _ = resp.Body.Close() }()

		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
}

func (s *Server) resolveSingleCluster(ctx context.Context, requested string) (*store.ClusterRecord, error) {
	if requested = strings.TrimSpace(requested); requested != "" {
		cl, err := s.Store.GetCluster(ctx, requested)
		if err != nil {
			return nil, mapStoreError(err)
		}
		if !cl.Enabled {
			return nil, newAPIError(http.StatusServiceUnavailable, "CLUSTER_DISABLED", fmt.Sprintf("cluster %q is disabled", cl.Name), "")
		}
		return cl, nil
	}
	clusters, err := s.selectClusters(ctx, "")
	if err != nil {
		return nil, err
	}
	if len(clusters) == 0 {
		return nil, newAPIError(http.StatusServiceUnavailable, "NO_CLUSTER_REGISTERED", "no enabled cluster is registered in kubeport-cloud", "register a cluster via POST /v1/clusters")
	}
	if s.DefaultCluster != "" {
		for i := range clusters {
			if clusters[i].Name == s.DefaultCluster {
				return &clusters[i], nil
			}
		}
	}
	if len(clusters) == 1 {
		return &clusters[0], nil
	}
	names := make([]string, 0, len(clusters))
	for _, c := range clusters {
		names = append(names, c.Name)
	}
	return nil, newAPIError(
		http.StatusBadRequest,
		"CLUSTER_REQUIRED",
		fmt.Sprintf("multiple enabled clusters exist (%s); specify cluster", strings.Join(names, ", ")),
		"pass X-Kubeport-Cluster header or ?cluster=<name>",
	)
}

func extractWorkspaceFromPath(p string) string {
	const prefix = "/v1/workspaces/"
	if !strings.HasPrefix(p, prefix) {
		return ""
	}
	rest := strings.TrimPrefix(p, prefix)
	if idx := strings.IndexByte(rest, '/'); idx >= 0 {
		rest = rest[:idx]
	}
	if idx := strings.IndexByte(rest, ':'); idx >= 0 {
		rest = rest[:idx]
	}
	return strings.TrimSpace(rest)
}

func copyResponseHeaders(dst, src http.Header) {
	for k, vals := range src {
		if strings.EqualFold(k, "Connection") ||
			strings.EqualFold(k, "Keep-Alive") ||
			strings.EqualFold(k, "Transfer-Encoding") ||
			strings.EqualFold(k, "Access-Control-Allow-Origin") {
			continue
		}
		for _, v := range vals {
			dst.Add(k, v)
		}
	}
}
