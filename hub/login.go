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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"

	"github.com/scclabs/kubeport/hub/auth"
)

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
func (h *Hub) login(w http.ResponseWriter, r *http.Request) {
	if h.keys == nil {
		writeErr(w, &apiError{status: http.StatusServiceUnavailable, code: "NO_ACCOUNTS",
			message: "this hub has no accounts configured",
			hint:    "start kp-hub with --accounts-file, or authenticate with an API key"})
		return
	}
	var req loginRequest
	body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
	if err != nil {
		writeErr(w, badRequest("unreadable request body", "send {\"user\":\"alice@acme\",\"password\":\"...\"}"))
		return
	}
	if err := json.Unmarshal(body, &req); err != nil {
		writeErr(w, badRequest("request body is not JSON", "send {\"user\":\"alice@acme\",\"password\":\"...\"}"))
		return
	}

	token, p, expires, err := h.keys.Login(req.User, req.Password)
	switch {
	case errors.Is(err, auth.ErrAccountDisabled):
		writeErr(w, &apiError{status: http.StatusForbidden, code: "FORBIDDEN", message: err.Error(),
			hint: "ask an operator to re-enable the account"})
		return
	case errors.Is(err, auth.ErrBadCredentials):
		// Same answer for an unknown user and a wrong password: a login form
		// that distinguishes them enumerates accounts for free.
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "UNAUTHENTICATED",
			message: "invalid user or password", hint: "the login is {\"user\":\"<name>@<tenant>\"}"})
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
func (h *Hub) oidcStart(w http.ResponseWriter, r *http.Request) {
	loc, err := h.keys.OIDCStart()
	if err != nil {
		writeErr(w, &apiError{status: http.StatusNotFound, code: "OIDC_UNAVAILABLE",
			message: err.Error(), hint: "start kp-hub with --oidc-issuer and --oidc-client-id"})
		return
	}
	http.Redirect(w, r, loc, http.StatusFound)
}

// oidcCallback completes SSO and hands the console its session token.
//
// The token goes in the URL fragment, not the query: a fragment is never sent
// to a server, so it stays out of access logs and Referer headers.
func (h *Hub) oidcCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if e := q.Get("error"); e != "" {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "SSO_FAILED",
			message: "the identity provider refused the login: " + e,
			hint:    q.Get("error_description")})
		return
	}
	token, p, _, err := h.keys.OIDCFinish(q.Get("state"), q.Get("code"))
	if err != nil {
		writeErr(w, &apiError{status: http.StatusUnauthorized, code: "SSO_FAILED", message: err.Error()})
		return
	}
	dest := h.cfg.ConsoleURL
	if dest == "" {
		dest = "/"
	}
	h.log.Info("hub: single sign-on", "principal", p.QualifiedUser())
	http.Redirect(w, r, dest+"#/settings?token="+url.QueryEscape(token), http.StatusFound)
}

// logout ends the session the request carries.
//
// It answers 204 whether or not the token was live: a caller that logs out
// twice should not have to care, and the answer must not reveal whether a
// guessed token was real.
func (h *Hub) logout(w http.ResponseWriter, r *http.Request) {
	if h.keys != nil {
		h.keys.Logout(auth.Bearer(r))
	}
	w.WriteHeader(http.StatusNoContent)
}
