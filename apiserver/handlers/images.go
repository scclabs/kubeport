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

package handlers

import (
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/harbor"
)

// PublicImages handles GET /v1/images/public.
func (h *Handler) PublicImages(w http.ResponseWriter, r *http.Request) {
	if _, ok := h.caller(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		h.writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	if !h.requireHarbor(w) {
		return
	}
	q := r.URL.Query()
	items, err := h.deps.Harbor.ListPublicImages(r.Context(), harbor.PublicImageFilter{
		Category:  q.Get("category"),
		Framework: q.Get("framework"),
		CUDA:      q.Get("cuda"),
		Query:     q.Get("q"),
	})
	if err != nil {
		h.writeHarborErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": len(items),
	})
}

// ImageQuota handles GET /v1/namespaces/{namespace}/image-quota.
func (h *Handler) ImageQuota(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		h.writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireHarbor(w) {
		return
	}
	project := h.deps.Harbor.ProjectName(ns)
	quota, err := h.deps.Harbor.GetProjectQuota(r.Context(), project)
	if err != nil {
		if errors.Is(err, harbor.ErrNotFound) {
			h.writeErr(w, api.NotFound("harbor project "+project+" not found",
				"ensure the workspace Harbor project has been provisioned"))
			return
		}
		h.writeHarborErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, quota)
}

// ImageRepositories handles:
//   - GET    /v1/namespaces/{namespace}/image-repositories
//   - GET    /v1/namespaces/{namespace}/image-repositories/{repo...}/artifacts
//   - GET    /v1/namespaces/{namespace}/image-repositories/{repo...}/artifacts/{ref}
//   - DELETE /v1/namespaces/{namespace}/image-repositories/{repo...}/artifacts/{ref}
func (h *Handler) ImageRepositories(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireHarbor(w) {
		return
	}
	project := h.deps.Harbor.ProjectName(ns)
	// chi matches on the raw (escaped) path, so decode the wildcard once:
	// browsers send encodeURIComponent("sha256:…") as "sha256%3A…" and
	// nested repositories as "alice%2Fdevbox". Decoded "." / ".." segments
	// are still rejected by harbor.ValidateRepository/ValidateReference.
	rawTail := chi.URLParam(r, "*")
	decodedTail, err := url.PathUnescape(rawTail)
	if err != nil {
		h.writeErr(w, api.BadRequest("malformed percent-encoding in image repository path", ""))
		return
	}
	tail := strings.Trim(decodedTail, "/")

	if tail == "" {
		if r.Method != http.MethodGet {
			h.writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		page, pageSize := parsePageParams(r)
		repos, total, err := h.deps.Harbor.ListRepositories(r.Context(), project, page, pageSize, r.URL.Query().Get("q"))
		if err != nil {
			h.writeHarborErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{
			"project":  project,
			"items":    repos,
			"total":    total,
			"page":     page,
			"pageSize": pageSize,
		})
		return
	}

	repo, ref, ok := splitRepoAndArtifactRef(tail)
	if !ok {
		h.writeErr(w, api.NotFound("no such image repository path: "+tail,
			"use /image-repositories/{repo}/artifacts[/{ref}]"))
		return
	}
	if err := harbor.ValidateRepository(repo); err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), "use lowercase OCI repository segments such as alice/devbox"))
		return
	}

	if ref == "" {
		if r.Method != http.MethodGet {
			h.writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		page, pageSize := parsePageParams(r)
		arts, total, err := h.deps.Harbor.ListArtifacts(r.Context(), project, repo, page, pageSize, r.URL.Query().Get("q"))
		if err != nil {
			h.writeHarborErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{
			"project":    project,
			"repository": repo,
			"items":      arts,
			"total":      total,
			"page":       page,
			"pageSize":   pageSize,
		})
		return
	}
	if err := harbor.ValidateReference(ref); err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), "pass a valid OCI tag or sha256:<64-hex> digest"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		art, err := h.deps.Harbor.GetArtifact(r.Context(), project, repo, ref)
		if err != nil {
			h.writeHarborErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, art)
	case http.MethodDelete:
		if err := h.deps.Harbor.DeleteArtifact(r.Context(), project, repo, ref); err != nil {
			h.writeHarborErr(w, err)
			return
		}
		if h.deps.Log != nil {
			h.deps.Log.Info("harbor: artifact deleted",
				"principal", p.QualifiedUser(),
				"namespace", ns,
				"project", project,
				"repository", repo,
				"reference", ref,
			)
		}
		h.writeJSON(w, http.StatusOK, map[string]any{
			"deleted":    true,
			"project":    project,
			"repository": repo,
			"reference":  ref,
		})
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) requireHarbor(w http.ResponseWriter) bool {
	if h.deps.Harbor == nil {
		h.writeErr(w, &api.Error{
			Status:  http.StatusServiceUnavailable,
			Code:    api.CodeCapabilityDisabled,
			Message: "Harbor image registry integration is not configured on this gateway",
			Hint:    "configure --harbor-url on kp-apiserver to enable image catalog endpoints",
		})
		return false
	}
	return true
}

func (h *Handler) writeHarborErr(w http.ResponseWriter, err error) {
	if errors.Is(err, harbor.ErrInvalidInput) {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	if errors.Is(err, harbor.ErrNotFound) {
		h.writeErr(w, api.NotFound("image repository or artifact not found", ""))
		return
	}
	var upErr *harbor.UpstreamError
	if errors.As(err, &upErr) {
		h.writeErr(w, &api.Error{
			Status:    http.StatusBadGateway,
			Code:      api.CodeClusterError,
			Message:   upErr.Error(),
			Retryable: upErr.Retryable(),
		})
		return
	}
	h.writeErr(w, &api.Error{
		Status:    http.StatusBadGateway,
		Code:      api.CodeClusterError,
		Message:   err.Error(),
		Retryable: true,
	})
}

func splitRepoAndArtifactRef(tail string) (repo, ref string, ok bool) {
	if r, found := strings.CutSuffix(tail, "/artifacts"); found && r != "" {
		return r, "", true
	}
	if r, rest, found := strings.Cut(tail, "/artifacts/"); found && r != "" && rest != "" {
		return r, rest, true
	}
	return "", "", false
}

func parsePageParams(r *http.Request) (page, pageSize int) {
	page = 1
	pageSize = 20
	if v, err := strconv.Atoi(r.URL.Query().Get("page")); err == nil && v > 0 {
		page = v
	}
	if v, err := strconv.Atoi(r.URL.Query().Get("pageSize")); err == nil && v > 0 {
		pageSize = v
	}
	if pageSize > harbor.MaxPageSize {
		pageSize = harbor.MaxPageSize
	}
	return page, pageSize
}
