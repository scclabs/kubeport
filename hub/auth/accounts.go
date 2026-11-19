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

package auth

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/pkg/identity"
)

// Account is one human login, "{user}@{tenant}".
//
// An account is not a key. A key is a machine credential an operator places in
// a config file; an account is what a person types a password into, and the
// bearer token it produces is a short-lived session rather than a secret
// written to disk.
type Account struct {
	// Name is the full login, "alice@acme".
	Name string `json:"name" yaml:"name"`
	// PasswordHash is a bcrypt hash. Plaintext is rejected at load time so an
	// operator who pastes a password learns it immediately.
	PasswordHash string `json:"passwordHash" yaml:"passwordHash"`
	// Groups and the scope lists mean exactly what they do on a key: the same
	// Principal is what the session carries and what the spoke impersonates.
	Groups     []string `json:"groups,omitempty" yaml:"groups,omitempty"`
	Workspaces []string `json:"workspaces,omitempty" yaml:"workspaces,omitempty"`
	Clusters   []string `json:"clusters,omitempty" yaml:"clusters,omitempty"`
	// Disabled locks an account without deleting it.
	Disabled bool `json:"disabled,omitempty" yaml:"disabled,omitempty"`
}

// ErrBadCredentials is returned for an unknown user and a wrong password
// alike, so a login form cannot be used to enumerate accounts.
var ErrBadCredentials = errors.New("auth: invalid user or password")

// ErrAccountDisabled is returned when a valid password belongs to a locked
// account.
var ErrAccountDisabled = errors.New("auth: account is disabled")

// LoadAccounts reads an account file: {accounts: [...]}
func LoadAccounts(path string) ([]Account, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, err
	}
	var doc struct {
		Accounts []Account `json:"accounts" yaml:"accounts"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	for i := range doc.Accounts {
		if err := doc.Accounts[i].validate(); err != nil {
			return nil, err
		}
	}
	return doc.Accounts, nil
}

// validate rejects an account whose hash cannot have come from bcrypt.
func (a *Account) validate() error {
	a.Name = strings.TrimSpace(a.Name)
	if a.Name == "" {
		return errors.New("auth: an account needs a name (user@tenant)")
	}
	hash := strings.TrimSpace(a.PasswordHash)
	if !strings.HasPrefix(hash, "$2") {
		return errors.New("auth: account " + a.Name +
			" passwordHash must be a bcrypt hash ($2a$/$2b$/$2y$), not a plaintext password")
	}
	// The cost is read back rather than trusted: a hash outside the usable
	// range either takes forever to verify or is too weak to store.
	if _, err := bcrypt.Cost([]byte(hash)); err != nil {
		return errors.New("auth: account " + a.Name + " has an unreadable bcrypt hash: " + err.Error())
	}
	a.PasswordHash = hash
	return nil
}

// principal builds the identity a login confers.
func (a *Account) principal() *identity.Principal {
	user, tenant, _ := strings.Cut(a.Name, "@")
	return &identity.Principal{
		User:       user,
		KeyID:      tenant,
		Groups:     a.Groups,
		Workspaces: a.Workspaces,
		Clusters:   a.Clusters,
	}
}

// HashPassword is the operator-side helper kpctl prints for an accounts file.
func HashPassword(password string) (string, error) { return identity.HashPassword(password) }

// sessions holds issued bearer tokens.
//
// In memory on purpose: a stolen hub disk must not contain live credentials,
// and a restart logging everyone out is the correct trade for a control plane.
// A multi-replica hub would need a shared store — that is the point at which
// this becomes a session table in the management cluster.
type sessions struct {
	mu  sync.Mutex
	ttl time.Duration
	// byToken maps the token's hash to the account and its session so a
	// logout or a lookup never sees a half-updated entry.
	byToken map[string]session
}

type session struct {
	name      string
	principal *identity.Principal
	expires   time.Time
}

func newSessions(ttl time.Duration) *sessions {
	return &sessions{ttl: ttl, byToken: map[string]session{}}
}

// issue mints a token for an account. The plaintext token exists only in the
// response; the store keeps its hash, exactly as the key store does.
func (s *sessions) issue(a *Account, now time.Time) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := "kp_sess_" + base64.RawURLEncoding.EncodeToString(raw)
	expires := now.Add(s.ttl)

	s.mu.Lock()
	// Sweep on issue rather than on a timer: sessions only accumulate when
	// someone logs in, so that is both when they grow and when to drop them.
	for tok, sess := range s.byToken {
		if now.After(sess.expires) {
			delete(s.byToken, tok)
		}
	}
	s.byToken[identity.HashToken(token)] = session{name: a.Name, principal: a.principal(), expires: expires}
	s.mu.Unlock()
	return token, expires, nil
}

// lookup resolves a session token.
func (s *sessions) lookup(token string, now time.Time) (*identity.Principal, bool) {
	if token == "" {
		return nil, false
	}
	key := identity.HashToken(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	sess, ok := s.byToken[key]
	if !ok {
		return nil, false
	}
	if now.After(sess.expires) {
		delete(s.byToken, key)
		return nil, false
	}
	return sess.principal, true
}

// setPrincipal replaces the principal a session resolves to.
//
// Login issues from an Account, whose name yields the principal; an SSO login
// has scopes that no Account name carries, so the caller stores the real one
// under the same token.
func (s *sessions) setPrincipal(token string, p *identity.Principal, expires time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := identity.HashToken(token)
	s.byToken[key] = session{name: p.QualifiedUser(), principal: p, expires: expires}
}

// revoke ends one session.
func (s *sessions) revoke(token string) bool {
	key := identity.HashToken(token)
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.byToken[key]
	delete(s.byToken, key)
	return ok
}

// Login authenticates a password and issues a session token.
//
// An unknown account still pays for one bcrypt comparison against a dummy
// hash, so response time does not reveal which names exist.
func (st *Store) Login(name, password string) (string, *identity.Principal, time.Time, error) {
	now := time.Now()
	acct := st.find(name)
	if acct == nil {
		// #nosec G101 -- a fixed bcrypt hash of a random string, not a secret.
		_ = bcrypt.CompareHashAndPassword([]byte(dummyHash), []byte(password))
		return "", nil, time.Time{}, ErrBadCredentials
	}
	if err := bcrypt.CompareHashAndPassword([]byte(acct.PasswordHash), []byte(password)); err != nil {
		return "", nil, time.Time{}, ErrBadCredentials
	}
	if acct.Disabled {
		return "", nil, time.Time{}, ErrAccountDisabled
	}
	token, expires, err := st.sessions.issue(acct, now)
	return token, acct.principal(), expires, err
}

// Logout ends the session the token belongs to.
func (st *Store) Logout(token string) bool {
	if st == nil || st.sessions == nil {
		return false
	}
	return st.sessions.revoke(token)
}

// find matches an account name case-insensitively on the tenant part too:
// "Alice@Acme" and "alice@acme" are the same person, and a login form that
// disagreed with the audit log would be worse than one that is lenient.
func (st *Store) find(name string) *Account {
	norm := strings.ToLower(strings.TrimSpace(name))
	for i := range st.accounts {
		if strings.EqualFold(st.accounts[i].Name, norm) {
			return &st.accounts[i]
		}
	}
	return nil
}

// dummyHash is a bcrypt hash of a random string, used only to spend the same
// time on an unknown account as on a known one.
const dummyHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"
