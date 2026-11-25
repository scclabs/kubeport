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

// Package auth handles caller authentication for the API server.
//
// It turns a bearer credential into an *identity.Principal (an account, its
// tenant and its scopes) and from there into a Kubernetes Impersonation that
// the cluster's own RBAC evaluates. Nothing here decides whether a caller may
// use a workload kind: that is the cluster authorizer's job, and duplicating it
// here would be the first step toward a second, divergent policy.
//
// Two credentials resolve here: an API key from the operator's key file, and a
// short-lived session token minted by a password (or OIDC) login. Both become
// the same *identity.Principal, so nothing downstream knows which one a caller
// used.
package auth

import (
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

// ErrNoStore is what New returns when nothing is configured.
//
// It is an error rather than a nil-store fallback on purpose: an earlier
// version treated "no key store" as "every caller is an unrestricted
// anonymous principal", so a default chart install served the whole platform
// anonymously.
var ErrNoStore = errors.New("apiserver: no API key store configured; pass --keys-file or --allow-anonymous")

// Options configures API server authentication.
type Options struct {
	// KeysFile is the YAML key store.
	KeysFile string
	// AccountsFile holds password logins ("{user}@{tenant}"), each with a
	// bcrypt hash. Optional: an installation that only uses API keys needs
	// none, and one with accounts keeps its keys for automation.
	AccountsFile string
	// SessionTTL bounds how long a login lasts. Zero means DefaultSessionTTL.
	SessionTTL time.Duration
	// SessionSigningKey is an optional Ed25519 PKCS#8 private key PEM shared
	// across API server replicas so password/OIDC session tokens verify statelessly
	// on every replica without a database. Empty uses in-memory sessions.
	SessionSigningKey string
	// OIDC configures single sign-on. A nil OIDC leaves password login and API
	// keys working and answers the SSO endpoints with a hint.
	OIDC *OIDCOptions
	// TrustedJWKSURL validates short-lived Bearer JWTs minted by an upstream
	// control plane (such as kubeport-cloud).
	TrustedJWKSURL string
	// TrustedJWTIssuer requires incoming delegated JWTs to carry this iss claim.
	TrustedJWTIssuer string
	// TrustedJWTAudience optionally restricts accepted JWT aud claims.
	TrustedJWTAudience string
	// TrustedHTTPClient optionally overrides the HTTP client used to fetch TrustedJWKSURL.
	TrustedHTTPClient *http.Client
	// AllowAnonymous admits requests with no token. Only for a private
	// network or behind an authenticating ingress.
	AllowAnonymous bool
}

// DefaultSessionTTL is how long a console or CLI login stays valid.
//
// A working day plus slack: long enough that a session is not a nuisance,
// short enough that a stolen laptop is not a permanent credential.
const DefaultSessionTTL = 12 * time.Hour

// Store resolves bearer tokens to principals.
type Store struct {
	keys     *identity.Store
	accounts []Account
	sessions *sessions
	oidc     *oidcProvider
	jwt      *jwksVerifier
}

// New builds the authenticator, failing closed.
func New(opts *Options) (*Store, error) {
	if opts == nil {
		opts = &Options{}
	}
	ttl := opts.SessionTTL
	if ttl == 0 {
		ttl = DefaultSessionTTL
	}

	var accts []Account
	if opts.AccountsFile != "" {
		loaded, err := LoadAccounts(opts.AccountsFile)
		if err != nil {
			return nil, err
		}
		accts = loaded
	}

	sess, err := newSessions(ttl, []byte(opts.SessionSigningKey))
	if err != nil {
		return nil, err
	}
	st := &Store{
		accounts: accts,
		sessions: sess,
	}
	if opts.OIDC != nil {
		st.oidc = newOIDC(opts.OIDC)
	}
	if strings.TrimSpace(opts.TrustedJWKSURL) != "" {
		jv, err := newJWKSVerifier(TrustedJWTOptions{
			JWKSURL:    opts.TrustedJWKSURL,
			Issuer:     opts.TrustedJWTIssuer,
			Audience:   opts.TrustedJWTAudience,
			HTTPClient: opts.TrustedHTTPClient,
		})
		if err != nil {
			return nil, err
		}
		st.jwt = jv
	}

	switch {
	case opts.KeysFile != "":
		keys, err := identity.Load(opts.KeysFile)
		if err != nil {
			return nil, err
		}
		st.keys = keys
		return st, nil
	case opts.AllowAnonymous || len(accts) > 0 || st.oidc != nil || st.jwt != nil:
		// Accounts, OIDC, or a trusted JWKS verifier alone are a complete answer:
		// an API server without static API keys leaves identity to them.
		keys, _ := identity.NewStore(nil, opts.AllowAnonymous)
		st.keys = keys
		return st, nil
	default:
		return nil, ErrNoStore
	}
}

// Authenticate resolves the bearer token in r.
//
// Session tokens, delegated JWTs, and long-lived API keys are all bearer
// credentials on the wire; the prefix/format tells them apart safely.
func (s *Store) Authenticate(r *http.Request) (*identity.Principal, error) {
	if s == nil || s.keys == nil {
		// Only reachable in tests that construct a Store directly; New never
		// returns one without keys.
		return &identity.Principal{User: "anonymous"}, nil
	}
	token := Bearer(r)
	if strings.HasPrefix(token, SessionPrefix) {
		p, ok := s.sessions.lookup(token, time.Now())
		if !ok {
			return nil, identity.ErrUnauthenticated
		}
		return p, nil
	}
	if s.jwt != nil && strings.Count(token, ".") == 2 && !strings.HasPrefix(token, "kp_") {
		return s.jwt.Verify(r.Context(), token)
	}
	return s.keys.Authenticate(token)
}

// SessionPrefix marks a token this API server minted at login.
const SessionPrefix = "kp_sess_"

// OIDCStart returns the provider URL a browser should be sent to.
func (s *Store) OIDCStart() (string, error) {
	if s == nil || s.oidc == nil {
		return "", ErrOIDCUnavailable
	}
	return s.oidc.Start(time.Now())
}

// OIDCFinish validates a callback and issues the session.
func (s *Store) OIDCFinish(state, code string) (string, *identity.Principal, time.Time, error) {
	if s == nil || s.oidc == nil {
		return "", nil, time.Time{}, ErrOIDCUnavailable
	}
	claims, err := s.oidc.Finish(state, code, time.Now())
	if err != nil {
		return "", nil, time.Time{}, err
	}
	return s.SessionForOIDC(claims)
}

// OIDCEnabled reports whether SSO is configured, for the console to show the
// button and for /auth/login's response.
func (s *Store) OIDCEnabled() bool { return s != nil && s.oidc != nil }

// Methods is what a browser needs to render a sign-in form: which ways in
// exist, and nothing about who they would let through. It is deliberately
// answerable without a credential — a login page that first requires logging
// in is not a login page.
type Methods struct {
	// Password is true when an accounts file is loaded.
	Password bool `json:"password"`
	// OIDC is true when single sign-on is configured.
	OIDC bool `json:"oidc"`
}

// Methods describes the configured login routes.
func (s *Store) Methods() Methods {
	if s == nil {
		return Methods{}
	}
	return Methods{Password: len(s.accounts) > 0, OIDC: s.oidc != nil}
}

// Bearer extracts a bearer token from the Authorization header.
func Bearer(r *http.Request) string {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) > len(prefix) && auth[:len(prefix)] == prefix {
		return auth[len(prefix):]
	}
	return ""
}
