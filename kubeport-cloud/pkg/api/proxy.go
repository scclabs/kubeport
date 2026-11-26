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
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"

	k8syaml "k8s.io/apimachinery/pkg/util/yaml"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

const maxProxyInspectBodyBytes = 4 << 20

var clusterScopedCollectionPaths = map[string]struct{}{
	"workspaces":      {},
	"resourcepools":   {},
	"instancetypes":   {},
	"httpgateways":    {},
	"sshgateways":     {},
	"imageregistries": {},
	"clusterimages":   {},
	"sharedvolumes":   {},
	"publicdata":      {},
	"queues":          {},
	"usagepolicies":   {},
}

var adminOnlyManifestKinds = map[string]struct{}{
	"Workspace":     {},
	"ResourcePool":  {},
	"InstanceType":  {},
	"HTTPGateway":   {},
	"SSHGateway":    {},
	"ImageRegistry": {},
	"ClusterImage":  {},
	"SharedVolume":  {},
	"PublicData":    {},
	"UsagePolicy":   {},
	"ClusterQueue":  {},
	"Queue":         {},
}

var publicReadPaths = map[string]struct{}{
	"/v1/version":      {},
	"/v1/kinds":        {},
	"/v1/openapi.json": {},
	"/v1/schemas":      {},
	"/v1/whoami":       {},
	"/v1/auth/verify":  {},
}

func (s *Server) proxyHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		p, err := requireAuth(req.Context())
		if err != nil {
			apiErr := err.(*APIError)
			writeJSON(w, apiErr.GetStatus(), apiErr)
			return
		}
		if apiErr := authorizeProxyRequest(p, req); apiErr != nil {
			writeJSON(w, apiErr.GetStatus(), apiErr)
			return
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

		if !p.PlatformAdmin && resp.StatusCode == http.StatusOK && (req.Method == http.MethodGet || req.Method == http.MethodHead) {
			if handleTenantProxyResponse(w, req, p, resp) {
				return
			}
		}

		copyResponseHeaders(w.Header(), resp.Header)
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})
}

func authorizeProxyRequest(p *auth.Principal, req *http.Request) *APIError {
	lowerRaw := strings.ToLower(req.URL.RawPath)
	if strings.Contains(lowerRaw, "%2e") || strings.Contains(lowerRaw, "%2f") || strings.Contains(req.URL.Path, "..") {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: "path must not contain traversal or encoded slash segments",
		}
	}
	trimmedPath := strings.TrimRight(req.URL.Path, "/")
	if trimmedPath == "" {
		trimmedPath = "/"
	}
	if cleaned := path.Clean(req.URL.Path); cleaned != trimmedPath {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: "non-canonical request path",
		}
	}

	pathWS := extractWorkspaceFromPath(req.URL.Path)
	hdrWS := strings.TrimSpace(req.Header.Get("X-Kubeport-Workspace"))
	queryWS := strings.TrimSpace(req.URL.Query().Get("workspace"))

	reqWS := ""
	for _, candidate := range []string{pathWS, queryWS, hdrWS} {
		if candidate == "" {
			continue
		}
		if reqWS != "" && reqWS != candidate {
			return &APIError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: fmt.Sprintf("conflicting workspace selectors %q and %q", reqWS, candidate),
			}
		}
		reqWS = candidate
	}
	if reqWS != "" {
		if err := p.Authorize(reqWS); err != nil {
			return &APIError{
				Status:  http.StatusForbidden,
				Code:    "PERMISSION_DENIED",
				Message: err.Error(),
			}
		}
	}
	if p.PlatformAdmin {
		return nil
	}

	readOnly := req.Method == http.MethodGet || req.Method == http.MethodHead
	if pathWS != "" {
		if !isWorkspaceSubresource(req.URL.Path) && !readOnly {
			return &APIError{
				Status:  http.StatusForbidden,
				Code:    "PERMISSION_DENIED",
				Message: "only platform administrators can modify workspaces",
			}
		}
		if isWorkspaceQueueSubresource(req.URL.Path) && !readOnly {
			return &APIError{
				Status:  http.StatusForbidden,
				Code:    "PERMISSION_DENIED",
				Message: "only platform administrators can modify workspace queues",
			}
		}
		return nil
	}

	cleanPath := strings.TrimSuffix(req.URL.Path, "/")
	switch {
	case cleanPath == "/v1/workspaces":
		if !readOnly {
			return &APIError{
				Status:  http.StatusForbidden,
				Code:    "PERMISSION_DENIED",
				Message: "only platform administrators can create or modify workspaces",
			}
		}
		return nil
	case cleanPath == "/v1/sts/token" || cleanPath == "/v1/iam:mintScopedToken":
		return authorizeSTSProxyBody(p, req, reqWS)
	case cleanPath == "/v1/apply":
		return authorizeApplyProxyBody(p, req, reqWS)
	case strings.HasPrefix(cleanPath, "/v1/volumes/"):
		if reqWS == "" {
			return &APIError{
				Status:  http.StatusBadRequest,
				Code:    "WORKSPACE_REQUIRED",
				Message: "workspace is required for volume access",
				Hint:    "pass X-Kubeport-Workspace or ?workspace=",
			}
		}
		return nil
	}

	if _, isPublic := publicReadPaths[cleanPath]; isPublic && readOnly {
		return nil
	}
	if strings.HasPrefix(cleanPath, "/v1/kinds/") && readOnly {
		return nil
	}
	if isClusterScopedCollectionPath(cleanPath) {
		if !readOnly {
			return &APIError{
				Status:  http.StatusForbidden,
				Code:    "PERMISSION_DENIED",
				Message: "only platform administrators can modify cluster-scoped resources",
			}
		}
		return nil
	}

	// Non-admin access to namespaced/metering endpoints outside /v1/workspaces/{ws}
	// must carry an explicit authorized workspace selector.
	if reqWS == "" {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for non-admin requests outside /v1/workspaces/{workspace}",
			Hint:    "pass /v1/workspaces/<ws>/..., ?workspace=<ws>, or X-Kubeport-Workspace",
		}
	}
	return nil
}

func readAndRestoreProxyBody(req *http.Request) ([]byte, *APIError) {
	if req.Body == nil || req.Body == http.NoBody {
		return nil, nil
	}
	raw, err := io.ReadAll(io.LimitReader(req.Body, maxProxyInspectBodyBytes+1))
	_ = req.Body.Close()
	if err != nil {
		return nil, &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: "read request body: " + err.Error(),
		}
	}
	if len(raw) > maxProxyInspectBodyBytes {
		return nil, &APIError{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: "request body exceeds maximum allowed size",
		}
	}
	req.Body = io.NopCloser(bytes.NewReader(raw))
	req.ContentLength = int64(len(raw))
	req.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
	return raw, nil
}

func authorizeSTSProxyBody(p *auth.Principal, req *http.Request, reqWS string) *APIError {
	raw, apiErr := readAndRestoreProxyBody(req)
	if apiErr != nil {
		return apiErr
	}
	var payload struct {
		Workspace string `json:"workspace"`
	}
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &payload); err != nil {
			return &APIError{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_ARGUMENT",
				Message: "invalid JSON body: " + err.Error(),
			}
		}
	}
	ws := strings.TrimSpace(payload.Workspace)
	if ws != "" && reqWS != "" && ws != reqWS {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("conflicting workspace %q and %q", ws, reqWS),
		}
	}
	if ws == "" {
		ws = reqWS
	}
	if ws == "" {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for STS token minting",
		}
	}
	if err := p.Authorize(ws); err != nil {
		return &APIError{
			Status:  http.StatusForbidden,
			Code:    "PERMISSION_DENIED",
			Message: err.Error(),
		}
	}
	return nil
}

func authorizeApplyProxyBody(p *auth.Principal, req *http.Request, reqWS string) *APIError {
	raw, apiErr := readAndRestoreProxyBody(req)
	if apiErr != nil {
		return apiErr
	}
	manifestBytes := raw
	var wrapper struct {
		Manifest string `json:"manifest"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil && strings.TrimSpace(wrapper.Manifest) != "" {
		manifestBytes = []byte(wrapper.Manifest)
	}
	jsonBytes, err := k8syaml.ToJSON(manifestBytes)
	if err != nil {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: "invalid manifest YAML/JSON: " + err.Error(),
		}
	}
	var obj struct {
		Kind     string `json:"kind"`
		Metadata struct {
			Namespace string `json:"namespace"`
		} `json:"metadata"`
		Spec map[string]any `json:"spec"`
	}
	if err := json.Unmarshal(jsonBytes, &obj); err != nil {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: "decode manifest: " + err.Error(),
		}
	}
	if _, forbiddenKind := adminOnlyManifestKinds[strings.TrimSpace(obj.Kind)]; forbiddenKind {
		return &APIError{
			Status:  http.StatusForbidden,
			Code:    "PERMISSION_DENIED",
			Message: fmt.Sprintf("only platform administrators can apply admin-only kind %q", obj.Kind),
		}
	}
	ns := strings.TrimSpace(obj.Metadata.Namespace)
	if ns != "" && reqWS != "" && ns != reqWS {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("manifest metadata.namespace %q does not match workspace %q", ns, reqWS),
		}
	}
	effWS := ns
	if effWS == "" {
		effWS = reqWS
	}
	if specWS, _ := obj.Spec["workspace"].(string); strings.TrimSpace(specWS) != "" && effWS != "" && strings.TrimSpace(specWS) != effWS {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "INVALID_ARGUMENT",
			Message: fmt.Sprintf("spec.workspace %q does not match workspace %q", specWS, effWS),
		}
	}
	if effWS == "" {
		return &APIError{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace or metadata.namespace is required for non-admin apply",
		}
	}
	if err := p.Authorize(effWS); err != nil {
		return &APIError{
			Status:  http.StatusForbidden,
			Code:    "PERMISSION_DENIED",
			Message: err.Error(),
		}
	}
	return nil
}

func interceptableTenantPath(reqPath string) (collection string, isSingleItem bool) {
	clean := strings.TrimSuffix(reqPath, "/")
	for _, base := range []string{"/v1/workspaces", "/v1/resourcepools", "/v1/sharedvolumes", "/v1/httpgateways", "/v1/sshgateways"} {
		if clean == base {
			return base, false
		}
		if base != "/v1/workspaces" && strings.HasPrefix(clean, base+"/") && !strings.Contains(strings.TrimPrefix(clean, base+"/"), "/") {
			return base, true
		}
	}
	return "", false
}

func handleTenantProxyResponse(w http.ResponseWriter, req *http.Request, p *auth.Principal, resp *http.Response) bool {
	collectionPath, isSingleItem := interceptableTenantPath(req.URL.Path)
	if collectionPath == "" {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return false
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		copyResponseHeaders(w.Header(), resp.Header)
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(resp.StatusCode)
		if req.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
		return true
	}
	if isSingleItem {
		if !itemVisibleToPrincipal(p, collectionPath, payload) {
			writeJSON(w, http.StatusForbidden, &APIError{
				Status:  http.StatusForbidden,
				Code:    "PERMISSION_DENIED",
				Message: "resource is restricted to other workspaces",
			})
			return true
		}
		copyResponseHeaders(w.Header(), resp.Header)
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(resp.StatusCode)
		if req.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
		return true
	}
	rawItems, ok := payload["items"].([]any)
	if !ok {
		copyResponseHeaders(w.Header(), resp.Header)
		w.Header().Set("Content-Length", strconv.Itoa(len(raw)))
		w.WriteHeader(resp.StatusCode)
		if req.Method != http.MethodHead {
			_, _ = w.Write(raw)
		}
		return true
	}
	filtered := make([]any, 0, len(rawItems))
	for _, it := range rawItems {
		item, ok := it.(map[string]any)
		if !ok {
			continue
		}
		if itemVisibleToPrincipal(p, collectionPath, item) {
			filtered = append(filtered, item)
		}
	}
	payload["items"] = filtered
	if _, hasTotal := payload["total"]; hasTotal {
		payload["total"] = len(filtered)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		encoded = raw
	}
	copyResponseHeaders(w.Header(), resp.Header)
	w.Header().Set("Content-Length", strconv.Itoa(len(encoded)))
	w.WriteHeader(resp.StatusCode)
	if req.Method != http.MethodHead {
		_, _ = w.Write(encoded)
	}
	return true
}

func itemVisibleToPrincipal(p *auth.Principal, collectionPath string, item map[string]any) bool {
	if collectionPath == "/v1/workspaces" {
		return p.Authorize(itemName(item)) == nil
	}
	spec, _ := item["spec"].(map[string]any)
	if spec == nil {
		return true
	}
	switch collectionPath {
	case "/v1/resourcepools":
		return anyAllowedWorkspace(p, stringSliceField(spec, "reservedForWorkspaces"))
	case "/v1/sharedvolumes":
		return anyAllowedWorkspace(p, stringSliceField(spec, "allowedWorkspaces"))
	case "/v1/httpgateways", "/v1/sshgateways":
		if mode, _ := spec["tenancyMode"].(string); strings.EqualFold(mode, "Dedicated") {
			ws, _ := spec["workspace"].(string)
			return ws != "" && p.Authorize(ws) == nil
		}
		return anyAllowedWorkspace(p, stringSliceField(spec, "allowedWorkspaces"))
	default:
		return true
	}
}

func itemName(item map[string]any) string {
	if n, _ := item["name"].(string); n != "" {
		return n
	}
	if meta, ok := item["metadata"].(map[string]any); ok {
		if n, _ := meta["name"].(string); n != "" {
			return n
		}
	}
	return ""
}

func stringSliceField(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, v := range raw {
		if s, ok := v.(string); ok && s != "" {
			out = append(out, s)
		}
	}
	return out
}

func anyAllowedWorkspace(p *auth.Principal, allowed []string) bool {
	if len(allowed) == 0 {
		return true
	}
	for _, ws := range allowed {
		if slices.Contains(p.Workspaces, ws) {
			return true
		}
	}
	return false
}

func isWorkspaceSubresource(p string) bool {
	const prefix = "/v1/workspaces/"
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	rest := strings.TrimPrefix(p, prefix)
	return strings.Contains(rest, "/")
}

func isWorkspaceQueueSubresource(p string) bool {
	const prefix = "/v1/workspaces/"
	if !strings.HasPrefix(p, prefix) {
		return false
	}
	rest := strings.TrimPrefix(p, prefix)
	idx := strings.IndexByte(rest, '/')
	if idx < 0 {
		return false
	}
	sub := strings.TrimPrefix(rest[idx:], "/")
	return sub == "queues" || strings.HasPrefix(sub, "queues/") || strings.HasPrefix(sub, "queues:")
}

func isClusterScopedCollectionPath(p string) bool {
	if !strings.HasPrefix(p, "/v1/") {
		return false
	}
	rest := strings.TrimPrefix(p, "/v1/")
	seg := rest
	if idx := strings.IndexByte(seg, '/'); idx >= 0 {
		seg = seg[:idx]
	}
	if idx := strings.IndexByte(seg, ':'); idx >= 0 {
		seg = seg[:idx]
	}
	_, ok := clusterScopedCollectionPaths[seg]
	return ok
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
