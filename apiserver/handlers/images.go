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
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/harbor"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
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
	project := h.harborProjectForNamespace(r.Context(), ns)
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
	project := h.harborProjectForNamespace(r.Context(), ns)

	// chi matches on the raw (escaped) path, so decode the wildcard once:
	// browsers send encodeURIComponent("sha256:…") as "sha256%3A…" and nested
	// repositories as "alice%2Fdevbox". Decoded "." / ".." segments are still
	// rejected by harbor.ValidateRepository / ValidateReference.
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
		h.writeErr(w, api.BadRequest(err.Error(), "use a valid OCI tag or sha256:<64-hex> digest"))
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
		if !p.CanWriteNamespace(ns) {
			h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot delete image artifacts", ""))
			return
		}
		if err := h.deps.Harbor.DeleteArtifact(r.Context(), project, repo, ref); err != nil {
			h.writeHarborErr(w, err)
			return
		}
		if h.deps.Log != nil {
			h.deps.Log.Info("audit harbor artifact deleted",
				"user", p.QualifiedUser(),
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

// ImageRobots handles scoped external docker push/pull token management:
//   - GET    /v1/namespaces/{namespace}/image-robots
//   - POST   /v1/namespaces/{namespace}/image-robots
//   - DELETE /v1/namespaces/{namespace}/image-robots/{robotId}
func (h *Handler) ImageRobots(w http.ResponseWriter, r *http.Request) {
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
	project := h.harborProjectForNamespace(r.Context(), ns)
	robotIDParam := strings.TrimSpace(chi.URLParam(r, "robotId"))

	if robotIDParam != "" {
		if r.Method != http.MethodDelete {
			h.writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		if !p.CanWriteNamespace(ns) {
			h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot revoke image robots", ""))
			return
		}
		robotID, err := strconv.ParseInt(robotIDParam, 10, 64)
		if err != nil || robotID <= 0 {
			h.writeErr(w, api.BadRequest("robotId must be a positive integer", ""))
			return
		}
		if err := h.deps.Harbor.DeleteProjectRobot(r.Context(), project, robotID); err != nil {
			h.writeHarborErr(w, err)
			return
		}
		if h.deps.Log != nil {
			h.deps.Log.Info("audit harbor project robot revoked",
				"user", p.QualifiedUser(),
				"namespace", ns,
				"project", project,
				"robotId", robotID,
			)
		}
		h.writeJSON(w, http.StatusOK, map[string]any{
			"deleted": true,
			"project": project,
			"id":      robotID,
		})
		return
	}

	switch r.Method {
	case http.MethodGet:
		robots, err := h.deps.Harbor.ListProjectRobots(r.Context(), project)
		if err != nil {
			h.writeHarborErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, map[string]any{
			"project":   project,
			"registry":  h.deps.Harbor.RegistryHost(),
			"ociPrefix": h.deps.Harbor.OCIPrefix(project),
			"items":     robots,
			"total":     len(robots),
		})
	case http.MethodPost:
		if !p.CanWriteNamespace(ns) {
			h.writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot mint image push/pull tokens", ""))
			return
		}
		rawBody, err := api.ReadBody(r)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		var req domainv1.ImageRobotCreateRequest
		if err := api.UnmarshalBodyStrict(rawBody, &req); err != nil {
			h.writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
			return
		}
		created, err := h.deps.Harbor.CreateProjectRobot(r.Context(), project, harbor.CreateRobotOptions{
			Name:         req.Name,
			Description:  req.Description,
			Creator:      p.QualifiedUser(),
			Access:       harbor.RobotAccess(strings.TrimSpace(req.Access)),
			DurationDays: req.DurationDays,
		})
		if err != nil {
			if errors.Is(err, harbor.ErrNotFound) {
				h.writeErr(w, api.NotFound("harbor project "+project+" not found",
					"ensure the workspace Harbor project has been provisioned"))
				return
			}
			h.writeHarborErr(w, err)
			return
		}
		if h.deps.Log != nil {
			// Never log created.Secret or created.DockerLoginCommand.
			h.deps.Log.Info("audit harbor project robot minted",
				"user", p.QualifiedUser(),
				"namespace", ns,
				"project", project,
				"robotId", created.ID,
				"robotName", created.Name,
				"access", created.Access,
				"durationDays", created.DurationDays,
			)
		}
		h.writeJSON(w, http.StatusCreated, created)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) requireHarbor(w http.ResponseWriter) bool {
	if h.deps.Harbor == nil {
		h.writeErr(w, &api.Error{
			Status:  http.StatusServiceUnavailable,
			Code:    api.CodeCapabilityDisabled,
			Message: "harbor image catalog and token management is not configured on this gateway",
			Hint:    "configure --harbor-url (Helm api.harbor.url) with a dedicated non-admin platform System Robot",
		})
		return false
	}
	return true
}

func (h *Handler) harborProjectForNamespace(ctx context.Context, ns string) string {
	if h.deps.ResolveHarborProject != nil {
		if resolved := strings.TrimSpace(h.deps.ResolveHarborProject(ctx, ns)); resolved != "" {
			return resolved
		}
	}
	return h.deps.Harbor.ProjectName(ns)
}

func (h *Handler) writeHarborErr(w http.ResponseWriter, err error) {
	if errors.Is(err, harbor.ErrInvalidInput) {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	if errors.Is(err, harbor.ErrConflict) {
		h.writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    api.CodeConflict,
			Message: "a harbor robot token with that name already exists in this project",
			Hint:    "choose a different name or revoke the existing token first",
		})
		return
	}
	if errors.Is(err, harbor.ErrNotFound) {
		h.writeErr(w, api.NotFound("image repository, artifact, or robot not found", ""))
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
