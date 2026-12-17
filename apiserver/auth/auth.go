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
// It turns a bearer credential into an *identity.Principal used for auditing
// (annotation created-by), namespace isolation, and STS token issuance.
//
// Three credentials resolve here without any server-side session database:
//  1. Bound Kubernetes ServiceAccount JWTs issued by the `workspace` subproject
//     (`workspace-managers` Tier-1 platform admins and `workspace-accounts`
//     Tier-2 `kubectl ws access` / `pkg/access` tenant accounts),
//     verified via Kubernetes `TokenReview` + live ServiceAccount / Workspace state.
//  2. Static API keys (`kp_sk_...`) from `--keys-file` for headless automation
//     and scoped data-plane integrations (e.g. `metrics:read`).
//  3. Delegated Bearer JWTs verified against `--trusted-jwks-url` (e.g. OIDC PKCE).
package auth

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

// ErrNoStore is what New returns when no credential source is configured.
var ErrNoStore = errors.New("apiserver: no credential verifier configured; pass --keys-file, --trusted-jwks-url, workspace TokenReview client, or --allow-anonymous")

// Options configures API server authentication.
type Options struct {
	// KeysFile is the YAML key store.
	KeysFile string
	// Workspace configures Kubernetes TokenReview authentication for bound
	// ServiceAccount tokens managed by the workspace operator.
	Workspace *WorkspaceAuthOptions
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
}

// Store resolves bearer tokens to principals.
type Store struct {
	keys      *identity.Store
	workspace *workspaceVerifier
	jwt       *jwksVerifier
}

// New builds the authenticator, failing closed.
func New(opts *Options) (*Store, error) {
	if opts == nil {
		opts = &Options{}
	}

	st := &Store{
		workspace: newWorkspaceVerifier(opts.Workspace),
	}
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
	case opts.AllowAnonymous || st.jwt != nil || st.workspace != nil:
		keys, _ := identity.NewStore(nil, opts.AllowAnonymous)
		st.keys = keys
		return st, nil
	default:
		return nil, ErrNoStore
	}
}

// Authenticate resolves the bearer token in r.
//
// Workspace ServiceAccount JWTs, delegated OIDC/JWKS JWTs, and static API keys
// all travel as Authorization: Bearer credentials and are routed deterministically
// by token structure and subject namespace.
func (s *Store) Authenticate(r *http.Request) (*identity.Principal, error) {
	if s == nil || s.keys == nil {
		// Only reachable in tests that construct a Store directly; New never
		// returns one without keys.
		return identity.Anonymous(), nil
	}
	token := Bearer(r)
	if strings.Count(token, ".") == 2 && !strings.HasPrefix(token, identity.KeyPrefix) {
		if s.workspace != nil {
			if matched, p, err := s.workspace.VerifyIfMatches(r.Context(), token); matched {
				return p, err
			}
		}
		if s.jwt != nil {
			return s.jwt.Verify(r.Context(), token)
		}
		return nil, identity.ErrUnauthenticated
	}
	return s.keys.Authenticate(token)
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
