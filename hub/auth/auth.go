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

// Package auth is the hub's caller authentication and authorization.
//
// It turns a bearer credential into an *identity.Principal (an account, its
// tenant and its scopes) and from there into a Kubernetes Impersonation that
// the spoke's own RBAC evaluates. Nothing here decides whether a caller may
// use a workload kind: that is the spoke's authorizer's job, and duplicating it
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
var ErrNoStore = errors.New("hub: no API key store configured; pass --keys-file or --allow-anonymous")

// Options is how the hub is asked to authenticate.
type Options struct {
	// KeysFile is the YAML key store.
	KeysFile string
	// AccountsFile holds password logins ("{user}@{tenant}"), each with a
	// bcrypt hash. Optional: an installation that only uses API keys needs
	// none, and one with accounts keeps its keys for automation.
	AccountsFile string
	// SessionTTL bounds how long a login lasts. Zero means DefaultSessionTTL.
	SessionTTL time.Duration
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
}

// New builds the authenticator, failing closed.
func New(opts Options) (*Store, error) {
	if opts.SessionTTL == 0 {
		opts.SessionTTL = DefaultSessionTTL
	}

	var accts []Account
	if opts.AccountsFile != "" {
		loaded, err := LoadAccounts(opts.AccountsFile)
		if err != nil {
			return nil, err
		}
		accts = loaded
	}

	switch {
	case opts.KeysFile != "":
		keys, err := identity.Load(opts.KeysFile)
		if err != nil {
			return nil, err
		}
		return &Store{keys: keys, accounts: accts, sessions: newSessions(opts.SessionTTL)}, nil
	case opts.AllowAnonymous || len(accts) > 0:
		// Accounts alone are a complete answer: a hub whose only callers are
		// humans needs no key file, and admitting an unauthenticated token
		// would defeat the point.
		keys, _ := identity.NewStore(nil, opts.AllowAnonymous)
		return &Store{keys: keys, accounts: accts, sessions: newSessions(opts.SessionTTL)}, nil
	default:
		return nil, ErrNoStore
	}
}

// Authenticate resolves the bearer token in r.
//
// A session token (issued by Login) and a long-lived API key are both bearer
// credentials on the wire; the prefix is what tells them apart, so a key can
// never be mistaken for a session or the reverse.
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
	return s.keys.Authenticate(token)
}

// SessionPrefix marks a token this hub minted at login.
const SessionPrefix = "kp_sess_"

// Bearer extracts a bearer token from the Authorization header.
func Bearer(r *http.Request) string {
	const prefix = "Bearer "
	auth := r.Header.Get("Authorization")
	if len(auth) > len(prefix) && auth[:len(prefix)] == prefix {
		return auth[len(prefix):]
	}
	return ""
}
