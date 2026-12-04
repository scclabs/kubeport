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
// It turns a bearer credential into an *identity.Principal (user + keyID)
// used for auditing (annotation createdBy), idempotency scoping, and STS token
// issuance. Upstream Kubernetes reads and writes run under kp-apiserver's own
// ServiceAccount rather than per-caller RBAC impersonation; fine-grained multi-user
// authorization can be enforced by an upstream identity provider issuing namespace-scoped JWTs.
//
// Three credentials resolve here: a static API key (kp_sk_...) from the
// operator's key file, a console session token minted by /v1/auth/login for a
// registry user, and a short-lived delegated Bearer JWT verified against a
// trusted JWKS endpoint. All become the same
// *identity.Principal, so nothing downstream knows which one a caller used.
package auth

import (
	"context"
	"crypto/subtle"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/apiserver/sts"
	"github.com/scclabs/kubeport/pkg/identity"
)

// ErrNoStore is what New returns when nothing is configured.
//
// It is an error rather than a nil-store fallback on purpose: an earlier
// version treated "no key store" as "every caller is an unrestricted
// anonymous principal", so a default chart install served the whole platform
// anonymously.
var ErrNoStore = errors.New("apiserver: no API key store or trusted JWKS configured; pass --keys-file, --trusted-jwks-url, or --allow-anonymous")

// Options configures API server authentication.
type Options struct {
	// KeysFile is the YAML key store.
	KeysFile string
	// TrustedJWKSURL validates short-lived Bearer JWTs minted by an upstream
	// identity provider or control plane.
	TrustedJWKSURL string
	// TrustedJWTIssuer requires incoming delegated JWTs to carry this iss claim.
	TrustedJWTIssuer string
	// TrustedJWTAudience optionally restricts accepted JWT aud claims.
	TrustedJWTAudience string
	// TrustedJWTAllowAdmin lets delegated JWTs carry namespaces ["*"].
	TrustedJWTAllowAdmin bool
	// TrustedJWTGroupsClaim names the IdP claim holding group membership
	// (default "groups"), used only when the JWT has no namespaces claim.
	TrustedJWTGroupsClaim string
	// TrustedJWTNamespacePrefix maps groups like "kp-ns-team-a" to namespace
	// "team-a". Empty disables group-derived namespaces.
	TrustedJWTNamespacePrefix string
	// TrustedJWTAdminGroup grants cluster admin to members of this IdP group.
	TrustedJWTAdminGroup string
	// TrustedHTTPClient optionally overrides the HTTP client used to fetch TrustedJWKSURL.
	TrustedHTTPClient *http.Client
	// AllowAnonymous admits requests with no token. Only for a private
	// network or behind an authenticating ingress.
	AllowAnonymous bool
	// SessionIssuer verifies console login tokens minted by
	// POST /v1/auth/login. When nil, password sessions are not accepted.
	SessionIssuer *sts.Issuer
}

// Store resolves bearer tokens to principals.
type Store struct {
	keys    *identity.Store
	jwt     *jwksVerifier
	session *sts.Issuer
}

// New builds the authenticator, failing closed.
func New(opts *Options) (*Store, error) {
	if opts == nil {
		opts = &Options{}
	}

	st := &Store{session: opts.SessionIssuer}
	if strings.TrimSpace(opts.TrustedJWKSURL) != "" {
		jv, err := newJWKSVerifier(&TrustedJWTOptions{
			JWKSURL:         opts.TrustedJWKSURL,
			Issuer:          opts.TrustedJWTIssuer,
			Audience:        opts.TrustedJWTAudience,
			AllowAdmin:      opts.TrustedJWTAllowAdmin,
			GroupsClaim:     opts.TrustedJWTGroupsClaim,
			NamespacePrefix: opts.TrustedJWTNamespacePrefix,
			AdminGroup:      opts.TrustedJWTAdminGroup,
			HTTPClient:      opts.TrustedHTTPClient,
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
	case opts.AllowAnonymous || st.jwt != nil:
		// A trusted JWKS verifier alone is a complete answer: an API server
		// without static API keys leaves identity to delegated JWTs.
		keys, _ := identity.NewStore(nil, opts.AllowAnonymous)
		st.keys = keys
		return st, nil
	default:
		return nil, ErrNoStore
	}
}

// Authenticate resolves the bearer token in r.
//
// Delegated JWTs and long-lived API keys are both bearer credentials on the
// wire; the format tells them apart safely.
func (s *Store) Authenticate(r *http.Request) (*identity.Principal, error) {
	if s == nil || s.keys == nil {
		// Only reachable in tests that construct a Store directly; New never
		// returns one without keys.
		return identity.Anonymous(), nil
	}
	token := Bearer(r)
	if strings.Count(token, ".") == 2 && !strings.HasPrefix(token, "kp_") {
		if s.session != nil {
			p, err := s.sessionPrincipal(token)
			if err == nil {
				return p, nil
			}
		}
		if s.jwt != nil {
			return s.jwt.Verify(r.Context(), token)
		}
		return nil, identity.ErrUnauthenticated
	}
	return s.keys.Authenticate(token)
}

// sessionPrincipal resolves a console session token against the live user
// registry. The token proves the password check happened; the registry remains
// the authority for role, namespace grant, and revocation.
func (s *Store) sessionPrincipal(token string) (*identity.Principal, error) {
	claims, err := s.session.VerifySession(token)
	if err != nil {
		return nil, err
	}
	key, ok := s.keys.ManagedKeyByUser(claims.Subject)
	if !ok {
		return nil, identity.ErrUnauthenticated
	}
	want := identity.PasswordFingerprint(key.PasswordHash)
	if want == "" || subtle.ConstantTimeCompare([]byte(want), []byte(claims.Fingerprint)) != 1 {
		return nil, identity.ErrUnauthenticated
	}
	p, ok := s.keys.PrincipalForManagedUser(claims.Subject)
	if !ok {
		return nil, identity.ErrKeyExpired
	}
	return p, nil
}

// SetManagedKeys replaces the API-managed key overlay (the users registry).
// Bootstrap keys from the mounted key file are unaffected.
func (s *Store) SetManagedKeys(keys []identity.Key) error {
	if s == nil || s.keys == nil {
		return nil
	}
	return s.keys.SetManagedKeys(keys)
}

// ManagedKeys returns the API-managed key overlay.
func (s *Store) ManagedKeys() []identity.Key {
	if s == nil || s.keys == nil {
		return nil
	}
	return s.keys.ManagedKeys()
}

// ManagedKeyByUser returns the live registry entry for user, including its
// password verifier. Bootstrap key-file entries never match.
func (s *Store) ManagedKeyByUser(user string) (identity.Key, bool) {
	if s == nil || s.keys == nil {
		return identity.Key{}, false
	}
	return s.keys.ManagedKeyByUser(user)
}

// WatchKeys polls the key file every interval (default 5s) until ctx ends and
// hot-swaps the key set when it changes, so issuing, rotating, expiring, or
// revoking an API key only requires editing the mounted Secret. Failed reloads
// keep the previous key set and are logged.
func (s *Store) WatchKeys(ctx context.Context, interval time.Duration, log *slog.Logger) {
	if s == nil || s.keys == nil {
		return
	}
	if interval <= 0 {
		interval = 5 * time.Second
	}
	if log == nil {
		log = slog.Default()
	}
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			changed, err := s.keys.Reload()
			switch {
			case err != nil:
				log.Warn("auth: key file reload failed; keeping previous keys", "err", err.Error())
			case changed:
				log.Info("auth: key file reloaded", "keys", s.keys.Len())
			}
		}
	}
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
