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
	"encoding/json"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/go-chi/chi/v5"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/pkg/identity"
)

const (
	// UserRolePlatformAdmin grants cluster-wide administrative authority.
	UserRolePlatformAdmin = "platform_admin"
	// UserRoleUser is a workspace-scoped platform user.
	UserRoleUser = "user"
)

// UserRecord is one API-server-managed user account. PasswordHash is strictly
// omitted from JSON responses.
type UserRecord struct {
	ID           string    `json:"id"`
	Username     string    `json:"username"`
	DisplayName  string    `json:"displayName,omitempty"`
	Email        string    `json:"email,omitempty"`
	Role         string    `json:"role"`
	Workspaces   []string  `json:"workspaces,omitempty"`
	Clusters     []string  `json:"clusters,omitempty"`
	Groups       []string  `json:"groups,omitempty"`
	Disabled     bool      `json:"disabled,omitempty"`
	PasswordHash string    `json:"-"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// UserFilter narrows managed user listings.
type UserFilter struct {
	Workspace string
	Role      string
}

type userStore struct {
	mu        sync.RWMutex
	items     map[string]*UserRecord
	k8s       kubernetes.Interface
	namespace string
	log       *slog.Logger
	lastSync  time.Time
}

func newUserStore() *userStore {
	return &userStore{items: map[string]*UserRecord{}}
}

func cloneUser(u *UserRecord) UserRecord {
	cp := *u
	cp.Workspaces = append([]string(nil), u.Workspaces...)
	cp.Clusters = append([]string(nil), u.Clusters...)
	cp.Groups = append([]string(nil), u.Groups...)
	return cp
}

func (s *userStore) list(filter *UserFilter) []UserRecord {
	if s == nil {
		return nil
	}
	s.syncFromSecretIfStale(false)
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]UserRecord, 0, len(s.items))
	for _, rec := range s.items {
		if filter != nil {
			if filter.Role != "" && rec.Role != filter.Role {
				continue
			}
			if filter.Workspace != "" && !slices.Contains(rec.Workspaces, filter.Workspace) {
				continue
			}
		}
		out = append(out, cloneUser(rec))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

func (s *userStore) get(id string) (*UserRecord, bool) {
	if s == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(id))
	s.mu.RLock()
	rec, ok := s.items[key]
	s.mu.RUnlock()
	if !ok && s.k8s != nil {
		s.syncFromSecretIfStale(true)
		s.mu.RLock()
		rec, ok = s.items[key]
		s.mu.RUnlock()
	}
	if !ok {
		return nil, false
	}
	cp := cloneUser(rec)
	return &cp, true
}

func (s *userStore) snapshotLocked() map[string]*UserRecord {
	snap := make(map[string]*UserRecord, len(s.items))
	for k, v := range s.items {
		cp := cloneUser(v)
		snap[k] = &cp
	}
	return snap
}

func (s *userStore) upsert(rec *UserRecord) UserRecord {
	s.mu.Lock()
	now := time.Now().UTC()
	cp := cloneUser(rec)
	cp.ID = strings.ToLower(strings.TrimSpace(cp.ID))
	cp.Username = strings.ToLower(strings.TrimSpace(cp.Username))
	if existing, ok := s.items[cp.ID]; ok {
		cp.CreatedAt = existing.CreatedAt
	} else if cp.CreatedAt.IsZero() {
		cp.CreatedAt = now
	}
	cp.UpdatedAt = now
	stored := cp
	s.items[cp.ID] = &stored
	s.lastSync = now
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.persistSnapshot(snap)
	return cloneUser(&cp)
}

func (s *userStore) delete(id string) {
	s.mu.Lock()
	delete(s.items, strings.ToLower(strings.TrimSpace(id)))
	s.lastSync = time.Now().UTC()
	snap := s.snapshotLocked()
	s.mu.Unlock()

	s.persistSnapshot(snap)
}

// lookupAccount adapts the in-memory user store to apiserver/auth's AccountLookup
// hook so users created via /v1/users can authenticate immediately via login.
func (s *userStore) lookupAccount(name string) (*auth.Account, bool) {
	u, ok := s.get(name)
	if !ok || u == nil || u.PasswordHash == "" {
		return nil, false
	}
	return &auth.Account{
		Name:         u.Username,
		PasswordHash: u.PasswordHash,
		Groups:       deriveUserGroups(u.Role, u.Groups),
		Workspaces:   u.Workspaces,
		Clusters:     u.Clusters,
		Disabled:     u.Disabled,
	}, true
}

func (s *userStore) hasAny() bool {
	if s == nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.items) > 0
}

// v1Users serves GET and POST on /v1/users and /api/v1/users.
//
// Authorization matrix (two-tier unified Workspace model):
//   - Platform Admin: manages users across all workspaces and roles
//     (platform_admin, user).
//   - Regular User: forbidden (403).
func (s *Server) v1Users(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		if !p.IsPlatformAdmin() && !s.callerIsAnyWorkspaceAdmin(r.Context(), p) {
			writeErr(w, api.Forbidden("only platform administrators or workspace admins can list users",
				"use a platform-admin or workspace-admin credential"))
			return
		}
		s.listUsers(w, r, p.IsPlatformAdmin())
	case http.MethodPost:
		if !p.IsPlatformAdmin() {
			writeErr(w, api.Forbidden("only platform administrators can manage users",
				"use a platform-admin credential"))
			return
		}
		s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			s.upsertUser(rw, req, "")
		})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// v1User serves GET/PATCH/DELETE on /v1/users/{user} and action verbs
// (:enable, :disable, :resetPassword).
func (s *Server) v1User(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	if !p.IsPlatformAdmin() {
		writeErr(w, api.Forbidden("only platform administrators can manage users",
			"use a platform-admin credential"))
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
		rec, ok := s.users.get(userID)
		if !ok {
			writeErr(w, api.NotFound("user "+userID+" not found", ""))
			return
		}
		writeJSON(w, http.StatusOK, rec)

	case (r.Method == http.MethodPatch || r.Method == http.MethodPut) && action == "":
		s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			s.upsertUser(rw, req, userID)
		})

	case r.Method == http.MethodDelete && action == "":
		rec, ok := s.users.get(userID)
		if !ok {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "user": userID, "reason": "NotFound"})
			return
		}
		s.users.delete(rec.ID)
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "user": rec.Username})

	case r.Method == http.MethodPost && (action == "enable" || action == "disable" || action == "resetPassword"):
		s.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			s.actUser(rw, req, userID, action)
		})

	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request, fullDetails bool) {
	q := r.URL.Query()
	items := s.users.list(&UserFilter{
		Workspace: strings.TrimSpace(q.Get("workspace")),
		Role:      strings.TrimSpace(q.Get("role")),
	})
	if !fullDetails {
		for i := range items {
			items[i].Workspaces = nil
			items[i].Clusters = nil
			items[i].Groups = nil
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (s *Server) upsertUser(w http.ResponseWriter, r *http.Request, pathUser string) {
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
		writeErr(w, api.BadRequest("username is required", `{"username":"alice","role":"user","workspaces":["team-a"],"password":"..."}`))
		return
	}

	existing, found := s.users.get(username)
	isCreate := !found

	var rec UserRecord
	if found {
		rec = *existing
	} else {
		rec = UserRecord{
			ID:       username,
			Username: username,
			Role:     UserRoleUser,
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
		if role != UserRolePlatformAdmin && role != UserRoleUser {
			writeErr(w, api.BadRequest("unsupported role "+req.Role, "supported roles: platform_admin, user"))
			return
		}
		rec.Role = role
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
	rec.Groups = deriveUserGroups(rec.Role, rec.Groups)

	stored := s.users.upsert(&rec)
	status := http.StatusOK
	if isCreate {
		status = http.StatusCreated
	}
	writeJSON(w, status, stored)
}

func (s *Server) actUser(w http.ResponseWriter, r *http.Request, userID, action string) {
	rec, ok := s.users.get(userID)
	if !ok {
		writeErr(w, api.NotFound("user "+userID+" not found", ""))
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

	updated := s.users.upsert(rec)
	writeJSON(w, http.StatusOK, updated)
}

// deriveUserGroups builds the canonical authorization group list from role
// while preserving any non-role custom groups.
func deriveUserGroups(role string, existing []string) []string {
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
		if g == identity.GroupPlatformAdmin {
			continue
		}
		add(g)
	}
	if role == UserRolePlatformAdmin {
		add(identity.GroupPlatformAdmin)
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
