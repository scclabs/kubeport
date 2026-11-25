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
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
)

const (
	defaultLoginRateLimit  = 20
	defaultLoginRateWindow = time.Minute
	maxLoginLimiterBuckets = 4096
)

// loginRateLimiter is a bounded per-client-IP sliding-window rate limiter for
// password login endpoints to mitigate credential brute-force and bcrypt CPU DoS.
type loginRateLimiter struct {
	mu      sync.Mutex
	limit   int
	window  time.Duration
	buckets map[string][]time.Time
}

func newLoginRateLimiter(limit int, window time.Duration) *loginRateLimiter {
	return &loginRateLimiter{
		limit:   limit,
		window:  window,
		buckets: map[string][]time.Time{},
	}
}

func (l *loginRateLimiter) allow(key string, now time.Time) bool {
	if l == nil || l.limit <= 0 {
		return true
	}
	l.mu.Lock()
	defer l.mu.Unlock()

	cutoff := now.Add(-l.window)
	if len(l.buckets) >= maxLoginLimiterBuckets {
		for k, stamps := range l.buckets {
			if len(stamps) == 0 || !stamps[len(stamps)-1].After(cutoff) {
				delete(l.buckets, k)
			}
		}
		// If still full under a distributed flood, drop one bucket to keep memory bounded.
		if len(l.buckets) >= maxLoginLimiterBuckets {
			for k := range l.buckets {
				delete(l.buckets, k)
				break
			}
		}
	}

	stamps := l.buckets[key]
	kept := stamps[:0]
	for _, ts := range stamps {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= l.limit {
		l.buckets[key] = kept
		return false
	}
	l.buckets[key] = append(kept, now)
	return true
}

func clientIPKey(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil && host != "" {
		return host
	}
	if r.RemoteAddr != "" {
		return r.RemoteAddr
	}
	return "unknown"
}

// loginRequest is the body of POST /api/v1/auth/login.
type loginRequest struct {
	// User is the full login, "alice@acme".
	User string `json:"user"`
	// Password is the account's password.
	Password string `json:"password"`
}

// loginResponse is what a successful password login returns.
//
// The token is returned in the body rather than set as a cookie: the console
// is served from the same origin but keeps its credential in localStorage and
// sends it as a header, which means a cross-site request carries no ambient
// authority. A cookie here would undo that.
type loginResponse struct {
	Token     string `json:"token"`
	ExpiresAt string `json:"expiresAt"`
	Principal string `json:"principal"`
}

// login exchanges "user@tenant" plus a password for a session token.
func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	now := time.Now()
	if s.loginLim != nil && !s.loginLim.allow("ip:"+clientIPKey(r), now) {
		w.Header().Set("Retry-After", "60")
		writeErr(w, &api.Error{
			Status:    http.StatusTooManyRequests,
			Code:      "RATE_LIMITED",
			Message:   "too many login attempts; please try again later",
			Retryable: true,
		})
		return
	}
	if s.keys == nil {
		writeErr(w, &api.Error{Status: http.StatusServiceUnavailable, Code: "NO_ACCOUNTS",
			Message: "this API server has no accounts configured",
			Hint:    "start kp-apiserver with --accounts-file, or authenticate with an API key"})
		return
	}
	var req loginRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeErr(w, api.BadRequest("unreadable request body", "send {\"user\":\"alice\",\"password\":\"...\"}"))
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, api.BadRequest("request body is not JSON", "send {\"user\":\"alice\",\"password\":\"...\"}"))
		return
	}
	if userKey := strings.ToLower(strings.TrimSpace(req.User)); userKey != "" && s.loginLim != nil {
		if !s.loginLim.allow("user:"+userKey, now) {
			w.Header().Set("Retry-After", "60")
			writeErr(w, &api.Error{
				Status:    http.StatusTooManyRequests,
				Code:      "RATE_LIMITED",
				Message:   "too many login attempts for this account; please try again later",
				Retryable: true,
			})
			return
		}
	}

	token, p, expires, err := s.keys.Login(req.User, req.Password)
	switch {
	case errors.Is(err, auth.ErrAccountDisabled):
		writeErr(w, api.Forbidden(err.Error(), "ask an operator to re-enable the account"))
		return
	case errors.Is(err, auth.ErrBadCredentials):
		// Same answer for an unknown user and a wrong password: a login form
		// that distinguishes them enumerates accounts for free.
		writeErr(w, api.Unauthenticated("invalid user or password", "check your username and password"))
		return
	case err != nil:
		writeErr(w, err)
		return
	}

	writeJSON(w, http.StatusOK, loginResponse{
		Token:     token,
		ExpiresAt: expires.UTC().Format("2006-01-02T15:04:05Z07:00"),
		Principal: p.QualifiedUser(),
	})
}

// oidcStart redirects the browser to the identity provider.
func (s *Server) oidcStart(w http.ResponseWriter, r *http.Request) {
	loc, err := s.keys.OIDCStart()
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusNotFound, Code: "OIDC_UNAVAILABLE",
			Message: err.Error(), Hint: "start kp-apiserver with --oidc-issuer and --oidc-client-id"})
		return
	}
	http.Redirect(w, r, loc, http.StatusFound)
}

// oidcCallback completes SSO and hands the console its session token.
//
// The token goes in the URL fragment, not the query: a fragment is never sent
// to a server, so it stays out of access logs and Referer headers.
func (s *Server) oidcCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		writeErr(w, &api.Error{Status: http.StatusUnauthorized, Code: "SSO_FAILED",
			Message: "the identity provider refused the login: " + e,
			Hint:    q.Get("error_description")})
		return
	}
	token, p, _, err := s.keys.OIDCFinish(q.Get("state"), q.Get("code"))
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusUnauthorized, Code: "SSO_FAILED", Message: err.Error()})
		return
	}
	dest := s.cfg.ConsoleURL
	if dest == "" {
		dest = "/"
	}
	s.log.Info("apiserver: single sign-on", "principal", p.QualifiedUser())
	http.Redirect(w, r, dest+"#/settings?token="+url.QueryEscape(token), http.StatusFound)
}

// logout ends the session the request carries.
//
// It answers 204 whether or not the token was live: a caller that logs out
// twice should not have to care, and the answer must not reveal whether a
// guessed token was real.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if s.keys != nil {
		s.keys.Logout(auth.Bearer(r))
	}
	w.WriteHeader(http.StatusNoContent)
}
