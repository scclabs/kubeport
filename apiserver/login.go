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
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

// Password login for the console.
//
// This is deliberately not a session server: a successful login mints an
// Ed25519 console token (sts.SessionAudience) that the gateway verifies
// locally on every request. The token carries the user and a fingerprint of
// the current password verifier, and the registry stays the authority for
// role, namespace grant, and revocation, so deleting a user or resetting a
// password invalidates outstanding tokens without any server-side state.

type loginRequest struct {
	User     string `json:"user"`
	Password string `json:"password"`
}

// loginGuard throttles failed password attempts per client address and user,
// so bcrypt-free but still expensive PBKDF2 cannot be ground down remotely.
type loginGuard struct {
	mu      sync.Mutex
	window  time.Duration
	max     int
	entries map[string]loginAttempt
	now     func() time.Time
}

type loginAttempt struct {
	count int
	until time.Time
}

func newLoginGuard(window time.Duration, limit int) *loginGuard {
	if window <= 0 {
		window = time.Minute
	}
	if limit <= 0 {
		limit = 10
	}
	return &loginGuard{window: window, max: limit, entries: map[string]loginAttempt{}, now: time.Now}
}

// allow reports whether another attempt may run now.
func (g *loginGuard) allow(key string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.pruneLocked(now)
	e, ok := g.entries[key]
	if !ok {
		return true
	}
	if now.After(e.until) {
		delete(g.entries, key)
		return true
	}
	return e.count < g.max
}

// fail records one failed attempt for key.
func (g *loginGuard) fail(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	now := g.now()
	g.pruneLocked(now)
	e := g.entries[key]
	if now.After(e.until) {
		e = loginAttempt{until: now.Add(g.window)}
	}
	e.count++
	g.entries[key] = e
}

// success clears the counter for key.
func (g *loginGuard) success(key string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.entries, key)
}

func (g *loginGuard) pruneLocked(now time.Time) {
	for key, e := range g.entries {
		if now.After(e.until) {
			delete(g.entries, key)
		}
	}
}

// loginTimingHash is verified for unknown users so a missing account costs the
// same PBKDF2 work as a wrong password, closing the user-enumeration timing
// oracle.
var loginTimingHash, _ = identity.HashPassword("kubeport-login-timing-guard")

// login serves POST /v1/auth/login. It is unauthenticated by design: the body
// is the credential.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.usersReg == nil {
		writeErr(w, api.NotFound(
			"password login is not enabled on this gateway",
			"enable api.users in the Helm chart, or sign in with an API key",
		))
		return
	}
	var req loginRequest
	if !decodeUserBody(w, r, &req) {
		return
	}
	user := strings.TrimSpace(req.User)
	if user == "" || req.Password == "" {
		writeErr(w, api.BadRequest("username and password are required", ""))
		return
	}
	guardKey := loginGuardKey(r, user)
	if !s.loginGuard.allow(guardKey) {
		writeErr(w, api.TooManyRequests(
			"too many failed sign-in attempts for "+user,
			"wait a minute and try again",
		))
		return
	}

	// Refresh the managed key overlay before verifying credentials so a login
	// landing on a peer replica right after create/reset/delete never sees stale
	// state. Transient K8s errors fall back to the cached overlay.
	if _, err := s.usersReg.Reload(r.Context()); err != nil {
		s.log.Debug("apiserver: login registry refresh failed; using cached keys", "err", err.Error())
	}
	entry, found := s.keys.ManagedKeyByUser(user)
	encoded := entry.PasswordHash
	check := encoded
	if check == "" {
		check = loginTimingHash
	}
	passwordOK := identity.VerifyPassword(check, req.Password)
	if !found || encoded == "" || !passwordOK || keyExpired(&entry, time.Now()) {
		s.loginGuard.fail(guardKey)
		s.log.Warn("apiserver: audit", "event", "login", "caller", user, "status", http.StatusUnauthorized,
			"requestId", r.Header.Get("X-Request-Id"), "remote", r.RemoteAddr)
		// One message for unknown user, missing password, wrong password, and
		// expired grants: the caller learns nothing about which it was.
		writeErr(w, api.Unauthenticated("invalid username or password", ""))
		return
	}
	s.loginGuard.success(guardKey)

	// A fingerprint of the stored verifier binds the token to this password:
	// resetting it invalidates the session (see auth.sessionPrincipal).
	fingerprint := identity.PasswordFingerprint(encoded)
	token, err := s.sts.IssueSession(user, fingerprint, s.cfg.SessionTTL)
	if err != nil {
		writeErr(w, api.BadRequest("failed to issue a session token", err.Error()))
		return
	}
	s.log.Info("apiserver: audit", "event", "login", "caller", user, "status", http.StatusOK,
		"requestId", r.Header.Get("X-Request-Id"))
	writeJSON(w, http.StatusOK, map[string]any{
		"accessToken": token.AccessToken,
		"tokenType":   token.TokenType,
		"expiresAt":   token.ExpiresAt,
		"user":        viewOf(&entry),
		"session":     sts.SessionAudience,
	})
}

func keyExpired(key *identity.Key, now time.Time) bool {
	return key.ExpiresAt != nil && !now.Before(*key.ExpiresAt)
}

func loginGuardKey(r *http.Request, user string) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return host + "|" + user
}
