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
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/harbor"
	"github.com/scclabs/kubeport/pkg/domain"
)

// instanceTypes handles GET /v1/instancetypes[/{name}] and
// GET /v1/namespaces/{namespace}/instancetypes[/{name}].
func (s *Server) instanceTypes(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}

	var ns string
	if strings.Contains(r.URL.Path, "/namespaces/") {
		ns, ok = s.requireNamespace(w, r, p)
		if !ok {
			return
		}
	} else if !p.IsClusterAdmin() {
		writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" must query instance types within a permitted namespace", "use /v1/namespaces/{namespace}/instancetypes"))
		return
	}
	if !s.requireFeature(w, r, "instanceTypes") {
		return
	}

	parsedTypes, parsedPools, err := s.cache.InstanceTypesAndPools(r.Context())
	if err != nil {
		writeErr(w, err)
		return
	}

	restricted := false
	if ns != "" {
		if allowed, hasRestriction := s.cache.AllowedResourcePools(r.Context(), ns); hasRestriction {
			if len(allowed) == 0 {
				parsedPools = nil
				parsedTypes = nil
				restricted = true
			} else {
				parsedPools, parsedTypes, restricted = domain.ScopeToAllowedPools(allowed, parsedPools, parsedTypes)
			}
		}
	}

	name := strings.Trim(chi.URLParam(r, "name"), "/")
	if name != "" {
		for i := range parsedTypes {
			if parsedTypes[i].Name == name {
				writeJSON(w, http.StatusOK, domain.ProjectInstanceTypeView(&parsedTypes[i], parsedPools, restricted))
				return
			}
		}
		writeErr(w, api.NotFound("InstanceType "+name+" not found", "list available flavors with GET /v1/namespaces/{namespace}/instancetypes"))
		return
	}

	items := make([]domain.InstanceTypeView, 0, len(parsedTypes))
	for i := range parsedTypes {
		items = append(items, domain.ProjectInstanceTypeView(&parsedTypes[i], parsedPools, restricted))
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

// storageClasses handles GET /v1/storageclasses[/{name}] and
// GET /v1/namespaces/{namespace}/storageclasses[/{name}].
func (s *Server) storageClasses(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}

	var ns string
	if strings.Contains(r.URL.Path, "/namespaces/") {
		ns, ok = s.requireNamespace(w, r, p)
		if !ok {
			return
		}
	} else if !p.IsClusterAdmin() {
		writeErr(w, api.Forbidden(
			"caller "+p.QualifiedUser()+" must query storage classes within a permitted namespace",
			"use /v1/namespaces/{namespace}/storageclasses",
		))
		return
	}

	classes := s.cache.StorageClasses(r.Context())
	if ns != "" {
		if allowed, hasRestriction := s.cache.AllowedStoragePools(r.Context(), ns); hasRestriction {
			classes = domain.FilterStorageClassesByAllowedPools(allowed, classes)
		}
	}

	name := strings.Trim(chi.URLParam(r, "name"), "/")
	if name != "" {
		class, found := domain.FindStorageClass(classes, name)
		if !found {
			writeErr(w, api.NotFound("StorageClass "+name+" not found",
				"list available classes with GET /v1/namespaces/"+ns+"/storageclasses"))
			return
		}
		writeJSON(w, http.StatusOK, class)
		return
	}

	if classes == nil {
		classes = []domain.StorageClassView{}
	}
	writeJSON(w, http.StatusOK, domain.StorageClassListResponse{Items: classes, Total: len(classes)})
}

// publicImages handles GET /v1/images/public.
func (s *Server) publicImages(w http.ResponseWriter, r *http.Request) {
	if _, ok := s.caller(w, r); !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	if !s.requireHarbor(w) {
		return
	}
	q := r.URL.Query()
	items, err := s.harbor.ListPublicImages(r.Context(), harbor.PublicImageFilter{
		Category:  q.Get("category"),
		Framework: q.Get("framework"),
		CUDA:      q.Get("cuda"),
		Query:     q.Get("q"),
	})
	if err != nil {
		s.writeHarborErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items,
		"total": len(items),
	})
}

// imageQuota handles GET /v1/namespaces/{namespace}/image-quota.
func (s *Server) imageQuota(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	ns, ok := s.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !s.requireHarbor(w) {
		return
	}
	project := s.harborProjectForNamespace(r.Context(), ns)
	quota, err := s.harbor.GetProjectQuota(r.Context(), project)
	if err != nil {
		if errors.Is(err, harbor.ErrNotFound) {
			writeErr(w, api.NotFound("harbor project "+project+" not found",
				"ensure the workspace Harbor project has been provisioned"))
			return
		}
		s.writeHarborErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, quota)
}

// imageRepositories handles private Harbor repository and artifact listing/deletion.
func (s *Server) imageRepositories(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	ns, ok := s.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !s.requireHarbor(w) {
		return
	}
	project := s.harborProjectForNamespace(r.Context(), ns)

	rawTail := chi.URLParam(r, "*")
	decodedTail, err := url.PathUnescape(rawTail)
	if err != nil {
		writeErr(w, api.BadRequest("malformed percent-encoding in image repository path", ""))
		return
	}
	tail := strings.Trim(decodedTail, "/")

	if tail == "" {
		if r.Method != http.MethodGet {
			writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		page, pageSize := parsePageParams(r)
		repos, total, err := s.harbor.ListRepositories(r.Context(), project, page, pageSize, r.URL.Query().Get("q"))
		if err != nil {
			s.writeHarborErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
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
		writeErr(w, api.NotFound("no such image repository path: "+tail,
			"use /image-repositories/{repo}/artifacts[/{ref}]"))
		return
	}
	if err := harbor.ValidateRepository(repo); err != nil {
		writeErr(w, api.BadRequest(err.Error(), "use lowercase OCI repository segments such as alice/devbox"))
		return
	}

	if ref == "" {
		if r.Method != http.MethodGet {
			writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		page, pageSize := parsePageParams(r)
		arts, total, err := s.harbor.ListArtifacts(r.Context(), project, repo, page, pageSize, r.URL.Query().Get("q"))
		if err != nil {
			s.writeHarborErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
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
		writeErr(w, api.BadRequest(err.Error(), "use a valid OCI tag or sha256:<64-hex> digest"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		art, err := s.harbor.GetArtifact(r.Context(), project, repo, ref)
		if err != nil {
			s.writeHarborErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, art)
	case http.MethodDelete:
		if !p.CanWriteNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot delete image artifacts", ""))
			return
		}
		if err := s.harbor.DeleteArtifact(r.Context(), project, repo, ref); err != nil {
			s.writeHarborErr(w, err)
			return
		}
		if s.log != nil {
			s.log.Info("audit harbor artifact deleted",
				"user", p.QualifiedUser(),
				"namespace", ns,
				"project", project,
				"repository", repo,
				"reference", ref,
			)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted":    true,
			"project":    project,
			"repository": repo,
			"reference":  ref,
		})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// imageRobots handles scoped external docker push/pull token management.
func (s *Server) imageRobots(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	ns, ok := s.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !s.requireHarbor(w) {
		return
	}
	project := s.harborProjectForNamespace(r.Context(), ns)
	robotIDParam := strings.TrimSpace(chi.URLParam(r, "robotId"))

	if robotIDParam != "" {
		if r.Method != http.MethodDelete {
			writeErr(w, api.MethodNotAllowed(r.Method))
			return
		}
		if !p.CanWriteNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot revoke image robots", ""))
			return
		}
		robotID, err := strconv.ParseInt(robotIDParam, 10, 64)
		if err != nil || robotID <= 0 {
			writeErr(w, api.BadRequest("robotId must be a positive integer", ""))
			return
		}
		if err := s.harbor.DeleteProjectRobot(r.Context(), project, robotID); err != nil {
			s.writeHarborErr(w, err)
			return
		}
		if s.log != nil {
			s.log.Info("audit harbor project robot revoked",
				"user", p.QualifiedUser(),
				"namespace", ns,
				"project", project,
				"robotId", robotID,
			)
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"deleted": true,
			"project": project,
			"id":      robotID,
		})
		return
	}

	switch r.Method {
	case http.MethodGet:
		robots, err := s.harbor.ListProjectRobots(r.Context(), project)
		if err != nil {
			s.writeHarborErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{
			"project":   project,
			"registry":  s.harbor.RegistryHost(),
			"ociPrefix": s.harbor.OCIPrefix(project),
			"items":     robots,
			"total":     len(robots),
		})
	case http.MethodPost:
		if !p.CanWriteNamespace(ns) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" has read-only access in namespace "+ns+" and cannot mint image push/pull tokens", ""))
			return
		}
		rawBody, err := api.ReadBody(r)
		if err != nil {
			writeErr(w, err)
			return
		}
		var req domain.ImageRobotCreateRequest
		if err := api.UnmarshalBodyStrict(rawBody, &req); err != nil {
			writeErr(w, api.BadRequest("invalid JSON body: "+err.Error(), ""))
			return
		}
		created, err := s.harbor.CreateProjectRobot(r.Context(), project, harbor.CreateRobotOptions{
			Name:         req.Name,
			Description:  req.Description,
			Creator:      p.QualifiedUser(),
			Access:       harbor.RobotAccess(strings.TrimSpace(req.Access)),
			DurationDays: req.DurationDays,
		})
		if err != nil {
			if errors.Is(err, harbor.ErrNotFound) {
				writeErr(w, api.NotFound("harbor project "+project+" not found",
					"ensure the workspace Harbor project has been provisioned"))
				return
			}
			s.writeHarborErr(w, err)
			return
		}
		if s.log != nil {
			s.log.Info("audit harbor project robot minted",
				"user", p.QualifiedUser(),
				"namespace", ns,
				"project", project,
				"robotId", created.ID,
				"robotName", created.Name,
				"access", created.Access,
				"durationDays", created.DurationDays,
			)
		}
		writeJSON(w, http.StatusCreated, created)
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (s *Server) requireHarbor(w http.ResponseWriter) bool {
	if s.harbor == nil {
		writeErr(w, &api.Error{
			Status:  http.StatusServiceUnavailable,
			Code:    api.CodeCapabilityDisabled,
			Message: "harbor image catalog and token management is not configured on this gateway",
			Hint:    "configure --harbor-url (Helm api.harbor.url) with a dedicated non-admin platform System Robot",
		})
		return false
	}
	return true
}

func (s *Server) harborProjectForNamespace(ctx context.Context, ns string) string {
	if s.cache != nil {
		if resolved := strings.TrimSpace(s.cache.HarborProjectForNamespace(ctx, ns)); resolved != "" {
			return resolved
		}
	}
	return s.harbor.ProjectName(ns)
}

func (s *Server) writeHarborErr(w http.ResponseWriter, err error) {
	if errors.Is(err, harbor.ErrInvalidInput) {
		writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	if errors.Is(err, harbor.ErrConflict) {
		writeErr(w, &api.Error{
			Status:  http.StatusConflict,
			Code:    api.CodeConflict,
			Message: "a harbor robot token with that name already exists in this project",
			Hint:    "choose a different name or revoke the existing token first",
		})
		return
	}
	if errors.Is(err, harbor.ErrNotFound) {
		writeErr(w, api.NotFound("image repository, artifact, or robot not found", ""))
		return
	}
	var upErr *harbor.UpstreamError
	if errors.As(err, &upErr) {
		writeErr(w, &api.Error{
			Status:    http.StatusBadGateway,
			Code:      api.CodeClusterError,
			Message:   upErr.Error(),
			Retryable: upErr.Retryable(),
		})
		return
	}
	writeErr(w, &api.Error{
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
