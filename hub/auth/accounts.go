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
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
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
	// Tenant optionally scopes this account to one organizational Tenant.
	Tenant string `json:"tenant,omitempty" yaml:"tenant,omitempty"`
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
	user, keyID, _ := strings.Cut(a.Name, "@")
	return &identity.Principal{
		User:       user,
		KeyID:      keyID,
		Tenant:     a.Tenant,
		Groups:     a.Groups,
		Workspaces: a.Workspaces,
		Clusters:   a.Clusters,
	}
}

// HashPassword is the operator-side helper kpctl prints for an accounts file.
func HashPassword(password string) (string, error) { return identity.HashPassword(password) }

// sessions holds issued bearer tokens.
//
// When an Ed25519 signing key is configured (e.g. shared across stateless
// replicas via KP_HUB_STS_SIGNING_KEY), issued tokens are self-contained and
// Ed25519-signed so any replica verifies them without a database. Without a
// signing key, sessions fall back to an in-memory map suitable for single-
// replica local runs and unit tests.
type sessions struct {
	mu  sync.Mutex
	ttl time.Duration

	// priv/pub enable stateless multi-replica session verification.
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey

	// byToken maps the token's hash to the session in in-memory mode.
	byToken map[string]session
	// revoked records logged-out signed tokens (token hash -> expiry) until they expire.
	revoked map[string]time.Time
}

type session struct {
	name      string
	principal *identity.Principal
	expires   time.Time
}

// signedSessionClaims is the compact signed payload embedded in a stateless
// kp_sess_ token.
type signedSessionClaims struct {
	User       string   `json:"u"`
	KeyID      string   `json:"k,omitempty"`
	Tenant     string   `json:"t,omitempty"`
	Groups     []string `json:"g,omitempty"`
	Workspaces []string `json:"w,omitempty"`
	Clusters   []string `json:"c,omitempty"`
	Nonce      string   `json:"n"`
	ExpiresNS  int64    `json:"exp"`
}

func newSessions(ttl time.Duration, signingKeyPEM []byte) (*sessions, error) {
	s := &sessions{
		ttl:     ttl,
		byToken: map[string]session{},
		revoked: map[string]time.Time{},
	}
	if strings.TrimSpace(string(signingKeyPEM)) != "" {
		priv, pub, err := parseEd25519PrivateKey(signingKeyPEM)
		if err != nil {
			return nil, err
		}
		s.priv = priv
		s.pub = pub
	}
	return s, nil
}

func parseEd25519PrivateKey(pemBytes []byte) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, nil, errors.New("auth: invalid PEM in session signing key")
	}
	key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("auth: parse PKCS#8 session signing key: %w", err)
	}
	priv, ok := key.(ed25519.PrivateKey)
	if !ok {
		return nil, nil, fmt.Errorf("auth: session signing key must be Ed25519, got %T", key)
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, nil, errors.New("auth: derive Ed25519 public key for sessions")
	}
	return priv, pub, nil
}

// issue mints a token for an account.
func (s *sessions) issue(a *Account, now time.Time) (string, time.Time, error) {
	return s.issuePrincipal(a.principal(), now)
}

// issuePrincipal mints a token carrying p.
func (s *sessions) issuePrincipal(p *identity.Principal, now time.Time) (string, time.Time, error) {
	expires := now.Add(s.ttl)
	if s.priv != nil {
		nonce := make([]byte, 12)
		if _, err := rand.Read(nonce); err != nil {
			return "", time.Time{}, err
		}
		claims := signedSessionClaims{
			User:       p.User,
			KeyID:      p.KeyID,
			Tenant:     p.Tenant,
			Groups:     p.Groups,
			Workspaces: p.Workspaces,
			Clusters:   p.Clusters,
			Nonce:      base64.RawURLEncoding.EncodeToString(nonce),
			ExpiresNS:  expires.UTC().UnixNano(),
		}
		payload, err := json.Marshal(claims)
		if err != nil {
			return "", time.Time{}, err
		}
		sig := ed25519.Sign(s.priv, payload)
		token := SessionPrefix +
			base64.RawURLEncoding.EncodeToString(payload) + "." +
			base64.RawURLEncoding.EncodeToString(sig)
		return token, expires, nil
	}

	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := SessionPrefix + base64.RawURLEncoding.EncodeToString(raw)

	s.mu.Lock()
	// Sweep on issue rather than on a timer: sessions only accumulate when
	// someone logs in, so that is both when they grow and when to drop them.
	for tok, sess := range s.byToken {
		if now.After(sess.expires) {
			delete(s.byToken, tok)
		}
	}
	s.byToken[identity.HashToken(token)] = session{name: p.QualifiedUser(), principal: p, expires: expires}
	s.mu.Unlock()
	return token, expires, nil
}

// verifySigned parses and verifies a stateless Ed25519-signed session token.
func (s *sessions) verifySigned(token string, now time.Time) (*identity.Principal, time.Time, bool) {
	if s.pub == nil || !strings.HasPrefix(token, SessionPrefix) {
		return nil, time.Time{}, false
	}
	body := strings.TrimPrefix(token, SessionPrefix)
	payloadB64, sigB64, ok := strings.Cut(body, ".")
	if !ok || payloadB64 == "" || sigB64 == "" {
		return nil, time.Time{}, false
	}
	payload, err := base64.RawURLEncoding.DecodeString(payloadB64)
	if err != nil {
		return nil, time.Time{}, false
	}
	sig, err := base64.RawURLEncoding.DecodeString(sigB64)
	if err != nil || len(sig) != ed25519.SignatureSize {
		return nil, time.Time{}, false
	}
	if !ed25519.Verify(s.pub, payload, sig) {
		return nil, time.Time{}, false
	}
	var claims signedSessionClaims
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, time.Time{}, false
	}
	expires := time.Unix(0, claims.ExpiresNS).UTC()
	if now.After(expires) {
		return nil, time.Time{}, false
	}
	return &identity.Principal{
		User:       claims.User,
		KeyID:      claims.KeyID,
		Tenant:     claims.Tenant,
		Groups:     claims.Groups,
		Workspaces: claims.Workspaces,
		Clusters:   claims.Clusters,
	}, expires, true
}

// lookup resolves a session token.
func (s *sessions) lookup(token string, now time.Time) (*identity.Principal, bool) {
	if token == "" {
		return nil, false
	}
	key := identity.HashToken(token)
	if s.pub != nil {
		p, _, ok := s.verifySigned(token, now)
		if !ok {
			return nil, false
		}
		s.mu.Lock()
		if exp, revoked := s.revoked[key]; revoked {
			if now.After(exp) {
				delete(s.revoked, key)
			} else {
				s.mu.Unlock()
				return nil, false
			}
		}
		s.mu.Unlock()
		return p, true
	}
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

// revoke ends one session.
func (s *sessions) revoke(token string) bool {
	if token == "" {
		return false
	}
	key := identity.HashToken(token)
	if s.pub != nil {
		now := time.Now()
		_, exp, ok := s.verifySigned(token, now)
		if !ok {
			return false
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		for k, e := range s.revoked {
			if now.After(e) {
				delete(s.revoked, k)
			}
		}
		if _, already := s.revoked[key]; already {
			return false
		}
		s.revoked[key] = exp
		return true
	}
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
// Dynamic managed accounts in the Hub store take precedence over static file
// entries so password resets, role edits, and disabling take effect immediately.
func (st *Store) find(name string) *Account {
	norm := strings.ToLower(strings.TrimSpace(name))
	if st.accountLookup != nil {
		if acct, ok := st.accountLookup(norm); ok && acct != nil {
			return acct
		}
	}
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
