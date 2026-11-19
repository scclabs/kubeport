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
// The design also calls for OIDC and `user@tenant` account login. Those plug in
// as additional authenticators behind Store.Authenticate; an API key is the
// today's supported credential.
package auth

import (
	"errors"
	"net/http"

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
	// AllowAnonymous admits requests with no token. Only for a private
	// network or behind an authenticating ingress.
	AllowAnonymous bool
}

// Store resolves bearer tokens to principals.
type Store struct {
	keys *identity.Store
}

// New builds the authenticator, failing closed.
func New(opts Options) (*Store, error) {
	switch {
	case opts.KeysFile != "":
		keys, err := identity.Load(opts.KeysFile)
		if err != nil {
			return nil, err
		}
		return &Store{keys: keys}, nil
	case opts.AllowAnonymous:
		keys, _ := identity.NewStore(nil, true)
		return &Store{keys: keys}, nil
	default:
		return nil, ErrNoStore
	}
}

// Authenticate resolves the bearer token in r.
func (s *Store) Authenticate(r *http.Request) (*identity.Principal, error) {
	if s == nil || s.keys == nil {
		// Only reachable in tests that construct a Store directly; New never
		// returns one without keys.
		return &identity.Principal{User: "anonymous"}, nil
	}
	return s.keys.Authenticate(Bearer(r))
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
