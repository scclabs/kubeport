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
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/auth"
	"github.com/scclabs/kubeport/hub/store"
	"github.com/scclabs/kubeport/pkg/identity"
)

// v1Users serves GET and POST on /v1/users and /api/v1/users.
//
// Authorization matrix:
//   - Platform Admin (Super Admin): manages users across all tenants and roles
//     (platform_admin, tenant_admin, user).
//   - Tenant Admin: lists, creates, updates, and deletes users strictly within
//     their administered tenant(s); cannot create or promote platform_admin
//     accounts or touch users in other tenants.
//   - Regular User: forbidden (403).
func (h *Hub) v1Users(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if !p.IsPlatformAdmin() && len(p.AdminTenants()) == 0 {
		writeErr(w, api.Forbidden("only platform or tenant administrators can manage users",
			"use a platform-admin or tenant-admin credential"))
		return
	}

	switch r.Method {
	case http.MethodGet:
		h.listUsers(w, r, p)
	case http.MethodPost:
		h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			h.upsertUser(rw, req, p, "")
		})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// v1User serves GET/PATCH/DELETE on /v1/users/{user} and action verbs
// (:enable, :disable, :resetPassword).
func (h *Hub) v1User(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if !p.IsPlatformAdmin() && len(p.AdminTenants()) == 0 {
		writeErr(w, api.Forbidden("only platform or tenant administrators can manage users",
			"use a platform-admin or tenant-admin credential"))
		return
	}

	rawParam := chi.URLParam(r, "user")
	userID, action := rawParam, ""
	if idx := strings.LastIndex(rawParam, ":"); idx >= 0 {
		userID, action = rawParam[:idx], rawParam[idx+1:]
	}
	userID = strings.ToLower(strings.TrimSpace(userID))
	if userID == "" {
		writeErr(w, api.BadRequest("user identifier is required", ""))
		return
	}

	switch {
	case r.Method == http.MethodGet && action == "":
		rec, err := h.store.GetUser(r.Context(), userID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, api.NotFound("user "+userID+" not found", ""))
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		if !canAdministerUser(p, rec) {
			writeErr(w, api.Forbidden("tenant admin can only inspect users belonging to their own tenant", ""))
			return
		}
		writeJSON(w, http.StatusOK, rec)

	case (r.Method == http.MethodPatch || r.Method == http.MethodPut) && action == "":
		h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			h.upsertUser(rw, req, p, userID)
		})

	case r.Method == http.MethodDelete && action == "":
		rec, err := h.store.GetUser(r.Context(), userID)
		if errors.Is(err, store.ErrNotFound) {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "user": userID, "reason": "NotFound"})
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		if !canAdministerUser(p, rec) {
			writeErr(w, api.Forbidden("tenant admin cannot delete users outside their own tenant or platform admins", ""))
			return
		}
		if err := h.store.DeleteUser(r.Context(), rec.ID); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "user": rec.Username})

	case r.Method == http.MethodPost && (action == "enable" || action == "disable" || action == "resetPassword"):
		h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			h.actUser(rw, req, p, userID, action)
		})

	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Hub) listUsers(w http.ResponseWriter, r *http.Request, p *identity.Principal) {
	q := r.URL.Query()
	tenantFilter := strings.TrimSpace(q.Get("tenant_id"))
	if tenantFilter == "" {
		tenantFilter = strings.TrimSpace(q.Get("tenant"))
	}
	if !p.IsPlatformAdmin() && tenantFilter != "" && !p.IsTenantAdmin(tenantFilter) {
		writeErr(w, api.Forbidden("tenant admin can only list users in their own tenant", ""))
		return
	}
	items, err := h.store.ListUsers(r.Context(), &store.UserFilter{
		TenantID: tenantFilter,
		Role:     strings.TrimSpace(q.Get("role")),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	if !p.IsPlatformAdmin() {
		filtered := make([]store.UserRecord, 0, len(items))
		for i := range items {
			if canAdministerUser(p, &items[i]) {
				filtered = append(filtered, items[i])
			}
		}
		items = filtered
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (h *Hub) upsertUser(w http.ResponseWriter, r *http.Request, p *identity.Principal, pathUser string) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Username    string    `json:"username"`
		DisplayName *string   `json:"displayName"`
		Email       *string   `json:"email"`
		Role        string    `json:"role"`
		TenantID    *string   `json:"tenantId"`
		Tenant      *string   `json:"tenant"`
		Workspaces  *[]string `json:"workspaces"`
		Clusters    *[]string `json:"clusters"`
		Groups      *[]string `json:"groups"`
		Password    string    `json:"password"`
		Disabled    *bool     `json:"disabled"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("invalid user payload: "+err.Error(), ""))
		return
	}

	username := strings.ToLower(strings.TrimSpace(pathUser))
	if username == "" {
		username = strings.ToLower(strings.TrimSpace(req.Username))
	}
	if username == "" {
		writeErr(w, api.BadRequest("username is required", `{"username":"alice@acme","role":"user","tenantId":"acme","password":"..."}`))
		return
	}

	existing, getErr := h.store.GetUser(r.Context(), username)
	isCreate := errors.Is(getErr, store.ErrNotFound)
	if getErr != nil && !isCreate {
		writeErr(w, getErr)
		return
	}
	if !isCreate && !canAdministerUser(p, existing) {
		writeErr(w, api.Forbidden("tenant admin cannot modify users outside their own tenant or platform admins", ""))
		return
	}

	var rec store.UserRecord
	if !isCreate {
		rec = *existing
	} else {
		rec = store.UserRecord{
			ID:       username,
			Username: username,
			Role:     store.UserRoleUser,
		}
	}

	if req.DisplayName != nil {
		rec.DisplayName = strings.TrimSpace(*req.DisplayName)
	}
	if req.Email != nil {
		rec.Email = strings.TrimSpace(*req.Email)
	}
	if req.Role != "" {
		role := strings.ToLower(strings.TrimSpace(req.Role))
		if role != store.UserRolePlatformAdmin && role != store.UserRoleTenantAdmin && role != store.UserRoleUser {
			writeErr(w, api.BadRequest("unsupported role "+req.Role, "supported roles: platform_admin, tenant_admin, user"))
			return
		}
		rec.Role = role
	}

	reqTenant := ""
	hasTenantField := false
	if req.TenantID != nil {
		reqTenant = strings.TrimSpace(*req.TenantID)
		hasTenantField = true
	} else if req.Tenant != nil {
		reqTenant = strings.TrimSpace(*req.Tenant)
		hasTenantField = true
	}
	if hasTenantField {
		rec.TenantID = reqTenant
	}

	if req.Workspaces != nil {
		rec.Workspaces = normalizeStringList(*req.Workspaces)
	}
	if req.Clusters != nil {
		rec.Clusters = normalizeStringList(*req.Clusters)
	}
	if req.Groups != nil {
		rec.Groups = normalizeStringList(*req.Groups)
	}
	if req.Disabled != nil {
		rec.Disabled = *req.Disabled
	}

	// Enforce RBAC boundaries for Tenant Admin callers.
	if !p.IsPlatformAdmin() {
		if rec.Role == store.UserRolePlatformAdmin {
			writeErr(w, api.Forbidden("tenant admins cannot create or assign platform_admin users",
				"contact a platform administrator to manage super admins"))
			return
		}
		adminTenants := p.AdminTenants()
		if rec.TenantID == "" {
			if len(adminTenants) == 1 {
				rec.TenantID = adminTenants[0]
			} else {
				writeErr(w, api.BadRequest("tenantId is required when administering multiple tenants",
					"set tenantId to one of your administered tenants"))
				return
			}
		} else if !p.IsTenantAdmin(rec.TenantID) {
			writeErr(w, api.Forbidden("cannot assign user to tenant "+rec.TenantID,
				"tenant admins can only manage users within their own tenant"))
			return
		}
	}

	// Tenant Admins must be attached to a tenant so kp:tenant-admin:<tenant> resolves cleanly.
	if rec.Role == store.UserRoleTenantAdmin && rec.TenantID == "" {
		writeErr(w, api.BadRequest("tenant_admin role requires tenantId",
			`{"username":"lead@acme","role":"tenant_admin","tenantId":"acme"}`))
		return
	}

	// Normalize login format: if caller omitted "@<tenant>" and tenantId is set, keep username as given
	// (identity.Principal splits on "@" if present and stores Tenant separately).
	if req.Password != "" {
		hash, err := identity.HashPassword(req.Password)
		if err != nil {
			writeErr(w, api.BadRequest(err.Error(), "password must be at least 8 characters"))
			return
		}
		rec.PasswordHash = hash
	} else if isCreate && rec.PasswordHash == "" {
		writeErr(w, api.BadRequest("password is required when creating a user",
			"provide a password of at least 8 characters"))
		return
	}

	// Recompute role-derived groups cleanly so role changes take effect without stale admin groups.
	rec.Groups = deriveUserGroups(rec.Role, rec.TenantID, rec.Groups)

	if err := h.store.UpsertUser(r.Context(), &rec); err != nil {
		writeErr(w, err)
		return
	}
	stored, err := h.store.GetUser(r.Context(), rec.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	status := http.StatusOK
	if isCreate {
		status = http.StatusCreated
	}
	writeJSON(w, status, stored)
}

func (h *Hub) actUser(w http.ResponseWriter, r *http.Request, p *identity.Principal, userID, action string) {
	rec, err := h.store.GetUser(r.Context(), userID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, api.NotFound("user "+userID+" not found", ""))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if !canAdministerUser(p, rec) {
		writeErr(w, api.Forbidden("tenant admin cannot modify users outside their own tenant or platform admins", ""))
		return
	}

	switch action {
	case "enable":
		rec.Disabled = false
	case "disable":
		rec.Disabled = true
	case "resetPassword":
		raw, err := readBody(w, r)
		if err != nil {
			writeErr(w, err)
			return
		}
		var body struct {
			Password string `json:"password"`
		}
		if err := json.Unmarshal(raw, &body); err != nil {
			writeErr(w, api.BadRequest("invalid payload: "+err.Error(), `{"password":"new-strong-password"}`))
			return
		}
		hash, err := identity.HashPassword(body.Password)
		if err != nil {
			writeErr(w, api.BadRequest(err.Error(), "password must be at least 8 characters"))
			return
		}
		rec.PasswordHash = hash
	}

	if err := h.store.UpsertUser(r.Context(), rec); err != nil {
		writeErr(w, err)
		return
	}
	updated, err := h.store.GetUser(r.Context(), rec.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

// canAdministerUser reports whether caller p is authorized to view or mutate u.
func canAdministerUser(p *identity.Principal, u *store.UserRecord) bool {
	if p == nil || u == nil {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	if u.Role == store.UserRolePlatformAdmin {
		return false
	}
	return u.TenantID != "" && p.IsTenantAdmin(u.TenantID)
}

// deriveUserGroups builds the canonical authorization group list from role and
// tenant while preserving any non-role custom groups.
func deriveUserGroups(role, tenantID string, existing []string) []string {
	out := make([]string, 0, len(existing)+1)
	seen := map[string]bool{}
	add := func(g string) {
		g = strings.TrimSpace(g)
		if g == "" || seen[g] {
			return
		}
		seen[g] = true
		out = append(out, g)
	}
	for _, g := range existing {
		if g == identity.GroupPlatformAdmin || g == identity.GroupTenantAdmin || strings.HasPrefix(g, identity.GroupTenantAdminPrefix) {
			continue
		}
		add(g)
	}
	switch role {
	case store.UserRolePlatformAdmin:
		add(identity.GroupPlatformAdmin)
	case store.UserRoleTenantAdmin:
		if tenantID != "" {
			add(identity.GroupTenantAdminPrefix + tenantID)
		}
	}
	return out
}

func normalizeStringList(in []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}

// lookupManagedAccount adapts the Hub user store to hub/auth's AccountLookup
// hook so users created via /v1/users can authenticate immediately via login.
func lookupManagedAccount(st store.Store) func(name string) (*auth.Account, bool) {
	return func(name string) (*auth.Account, bool) {
		if st == nil {
			return nil, false
		}
		u, err := st.GetUser(context.Background(), name)
		if err != nil || u == nil || u.PasswordHash == "" {
			return nil, false
		}
		return &auth.Account{
			Name:         u.Username,
			PasswordHash: u.PasswordHash,
			Tenant:       u.TenantID,
			Groups:       deriveUserGroups(u.Role, u.TenantID, u.Groups),
			Workspaces:   u.Workspaces,
			Clusters:     u.Clusters,
			Disabled:     u.Disabled,
		}, true
	}
}

func hasManagedAccounts(st store.Store) func() bool {
	return func() bool {
		if st == nil {
			return false
		}
		users, err := st.ListUsers(context.Background(), nil)
		return err == nil && len(users) > 0
	}
}
