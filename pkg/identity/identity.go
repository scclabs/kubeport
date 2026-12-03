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

// Package identity resolves inbound kp-apiserver credentials (cluster API keys,
// delegated JWTs, or anonymous dev mode) into a caller Principal for logging,
// namespace authorization, STS subject attribution, and metadata annotations.
package identity

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"sigs.k8s.io/yaml"
)

// Principal is one authenticated caller.
type Principal struct {
	// User is the caller identifier, e.g. "alice@corp".
	User string `json:"user" yaml:"user"`
	// KeyID is an optional key tenant/group tag qualified onto User in
	// QualifiedUser() when User does not already carry "@".
	KeyID string `json:"keyID,omitempty" yaml:"keyID,omitempty"`
	// Namespaces lists the Kubernetes namespaces the caller may access. It is
	// required: ["*"] (alone) makes the caller a cluster admin, any other list
	// scopes it to those namespaces ("team-*" matches a name prefix). A missing
	// or empty list grants nothing (fail-closed); key files reject it outright.
	Namespaces []string `json:"namespaces,omitempty" yaml:"namespaces,omitempty"`
	// Scopes optionally restricts a credential to specific data-plane/edge
	// capabilities (for example ["metrics:read"]). Empty means a normal
	// control-plane caller; non-empty credentials are rejected by control-plane
	// routes and only admitted via /v1/auth/verify when the requested scope
	// matches.
	Scopes []string `json:"scopes,omitempty" yaml:"scopes,omitempty"`
	// RateLimit optionally overrides the gateway's per-caller request budget.
	RateLimit *RateLimit `json:"rateLimit,omitempty" yaml:"rateLimit,omitempty"`
}

// RateLimit is a per-caller request budget enforced in kp-apiserver memory.
// Zero fields fall back to the gateway-wide defaults.
type RateLimit struct {
	// QPS is the sustained request rate (token bucket refill per second).
	QPS float64 `json:"qps,omitempty" yaml:"qps,omitempty"`
	// Burst is the token bucket size.
	Burst int `json:"burst,omitempty" yaml:"burst,omitempty"`
	// MaxStreams caps concurrent long-lived watch/logs/exec streams.
	MaxStreams int `json:"maxStreams,omitempty" yaml:"maxStreams,omitempty"`
}

// Key is one stored API key. Only a hashed form is ever compared; the plain
// key exists only in the client's hands.
type Key struct {
	Principal `yaml:",inline"`
	// Hash is the SHA-256 of the secret, hex encoded.
	Hash string `json:"hash" yaml:"hash"`
	// ExpiresAt optionally retires the key at a fixed instant (RFC 3339).
	ExpiresAt *time.Time `json:"expiresAt,omitempty" yaml:"expiresAt,omitempty"`
}

// Store validates cluster-level bearer API keys. It is safe for concurrent
// use; Reload swaps the key set atomically when the backing file changes.
type Store struct {
	mu        sync.RWMutex
	keys      []Key
	anonymous bool

	path    string
	digest  [32]byte
	nowFunc func() time.Time
}

// ErrUnauthenticated is returned when no key matches.
var ErrUnauthenticated = errors.New("identity: invalid or missing API key")

// ErrKeyExpired is returned when a matching key is past its expiresAt.
var ErrKeyExpired = fmt.Errorf("%w: API key expired", ErrUnauthenticated)

// NewStore validates the key list once at startup.
//
// A malformed hash is a configuration error and fails loudly rather than
// silently disabling a key: an operator who pastes a plaintext key would
// otherwise believe authentication was on when nothing could ever match.
func NewStore(keys []Key, anonymous bool) (*Store, error) {
	if err := normalizeKeys(keys); err != nil {
		return nil, err
	}
	return &Store{keys: keys, anonymous: anonymous, nowFunc: time.Now}, nil
}

func normalizeKeys(keys []Key) error {
	seen := make(map[string]string, len(keys))
	for i := range keys {
		user := strings.TrimSpace(keys[i].User)
		if user == "" {
			return fmt.Errorf("identity: key #%d must set user", i+1)
		}
		h := strings.ToLower(strings.TrimSpace(keys[i].Hash))
		if len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
			return errors.New("identity: key for " + user + " must carry a 64-character SHA-256 hash")
		}
		if prev, dup := seen[h]; dup {
			return errors.New("identity: keys for " + prev + " and " + user + " share the same hash")
		}
		seen[h] = user
		ns, err := NormalizeNamespaces(keys[i].Namespaces)
		if err != nil {
			return errors.New("identity: key for " + user + ": " + err.Error())
		}
		scopes, err := NormalizeScopes(keys[i].Scopes)
		if err != nil {
			return errors.New("identity: key for " + user + ": " + err.Error())
		}
		keys[i].User, keys[i].Hash, keys[i].Namespaces, keys[i].Scopes = user, h, ns, scopes
	}
	return nil
}

// NormalizeScopes trims and deduplicates optional credential scopes. An empty
// slice is allowed and denotes an unrestricted control-plane credential.
func NormalizeScopes(list []string) ([]string, error) {
	if len(list) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(list))
	for _, raw := range list {
		v := strings.TrimSpace(raw)
		if v == "" {
			return nil, errors.New("scopes must not contain empty entries")
		}
		if strings.ContainsAny(v, " \t\r\n,") {
			return nil, fmt.Errorf("scope %q must not contain whitespace or commas", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// NormalizeNamespaces validates a credential's namespace grant and returns it
// trimmed and deduplicated. The grant must be non-empty; "*" (cluster admin)
// must stand alone so an admin key is always spelled out explicitly.
func NormalizeNamespaces(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		v := strings.TrimSpace(raw)
		if v == "" {
			return nil, errors.New("namespaces must not contain empty entries")
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	switch {
	case len(out) == 0:
		return nil, errors.New(`namespaces is required (use ["*"] for a cluster-admin key)`)
	case len(out) > 1 && slices.Contains(out, "*"):
		return nil, errors.New(`namespaces "*" grants every namespace and must not be combined with other entries`)
	}
	return out, nil
}

type keyFile struct {
	Anonymous bool  `json:"anonymous" yaml:"anonymous"`
	Keys      []Key `json:"keys" yaml:"keys"`
}

func parseKeyFile(raw []byte) (*keyFile, error) {
	var doc keyFile
	// Strict decoding: a misspelled field (namespace:, expireAt:) must fail the
	// load instead of silently widening or never expiring a key.
	if err := yaml.UnmarshalStrict(raw, &doc); err != nil {
		return nil, err
	}
	if err := normalizeKeys(doc.Keys); err != nil {
		return nil, err
	}
	return &doc, nil
}

// Load reads a key file: {anonymous: bool, keys: [...]}. The returned store
// remembers path so Reload can pick up later edits (e.g. a rotated Secret).
func Load(path string) (*Store, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, err
	}
	doc, err := parseKeyFile(raw)
	if err != nil {
		return nil, err
	}
	return &Store{
		keys:      doc.Keys,
		anonymous: doc.Anonymous,
		path:      path,
		digest:    sha256.Sum256(raw),
		nowFunc:   time.Now,
	}, nil
}

// Reload re-reads the key file Load was given and atomically swaps the key
// set when its content changed. A read or parse failure keeps the previous
// keys in force and returns the error, so a half-written Secret never locks
// every caller out. Stores built with NewStore have no file and never change.
func (s *Store) Reload() (changed bool, err error) {
	if s == nil || s.path == "" {
		return false, nil
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return false, err
	}
	sum := sha256.Sum256(raw)
	s.mu.RLock()
	same := bytes.Equal(sum[:], s.digest[:])
	s.mu.RUnlock()
	if same {
		return false, nil
	}
	doc, err := parseKeyFile(raw)
	if err != nil {
		return false, err
	}
	s.mu.Lock()
	s.keys, s.anonymous, s.digest = doc.Keys, doc.Anonymous, sum
	s.mu.Unlock()
	return true, nil
}

// Len reports how many keys are loaded.
func (s *Store) Len() int {
	if s == nil {
		return 0
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.keys)
}

// SetNow overrides the clock used for expiresAt checks (tests only).
func (s *Store) SetNow(now func() time.Time) { s.nowFunc = now }

// Authenticate resolves a bearer token to a principal.
func (s *Store) Authenticate(token string) (*Principal, error) {
	if s == nil {
		return Anonymous(), nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if token == "" {
		if s.anonymous {
			return Anonymous(), nil
		}
		return nil, ErrUnauthenticated
	}
	sum := HashToken(token)
	for i := range s.keys {
		// Constant-time comparison keeps a timing oracle out of the key check.
		if subtle.ConstantTimeCompare([]byte(s.keys[i].Hash), []byte(sum)) == 1 {
			if exp := s.keys[i].ExpiresAt; exp != nil && !s.nowFunc().Before(*exp) {
				return nil, ErrKeyExpired
			}
			p := s.keys[i].Principal
			return &p, nil
		}
	}
	return nil, ErrUnauthenticated
}

// Anonymous returns the principal used in --allow-anonymous dev mode: a
// cluster admin, since anonymous mode is only for private networks.
func Anonymous() *Principal {
	return &Principal{User: "anonymous", Namespaces: []string{"*"}}
}

// HashToken returns the hex SHA-256 of a secret, the only form ever stored.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// QualifiedUser renders the caller's formatted identifier, "{user}@{keyID}".
func (p *Principal) QualifiedUser() string {
	if p == nil || p.User == "" {
		return "anonymous"
	}
	user := p.User
	if p.KeyID != "" && !strings.Contains(user, "@") {
		user += "@" + p.KeyID
	}
	return user
}

// AllowsNamespace reports whether p is permitted to access namespace ns.
// Callers fail closed unless ns matches a listed name/pattern; an empty ns is
// never allowed. ns == "*" asks whether p may access every namespace, which
// only an unrestricted cluster admin may.
func (p *Principal) AllowsNamespace(ns string) bool {
	if p == nil || ns == "" {
		return false
	}
	if ns == "*" {
		return slices.Contains(p.Namespaces, "*")
	}
	for _, pat := range p.Namespaces {
		if MatchPattern(pat, ns) {
			return true
		}
	}
	return false
}

// IsClusterAdmin reports whether p holds unrestricted cluster-wide wildcard
// permissions. Scope-restricted credentials (for example metrics:read) are
// never cluster admins.
func (p *Principal) IsClusterAdmin() bool {
	return p != nil && !p.HasRestrictedScopes() && slices.Contains(p.Namespaces, "*")
}

// HasRestrictedScopes reports whether p is pinned to explicit data-plane scopes
// rather than general control-plane API access.
func (p *Principal) HasRestrictedScopes() bool {
	return p != nil && len(p.Scopes) > 0
}

// AllowsScope reports whether p is permitted to exercise the given scope
// (for example "metrics:read"). Unrestricted control-plane principals allow any
// non-empty scope; scope-restricted principals match against p.Scopes.
func (p *Principal) AllowsScope(scope string) bool {
	if p == nil {
		return false
	}
	scope = strings.TrimSpace(scope)
	if scope == "" {
		return false
	}
	if len(p.Scopes) == 0 {
		return true
	}
	for _, pat := range p.Scopes {
		if MatchPattern(pat, scope) {
			return true
		}
	}
	return false
}

// MatchPattern matches name against an exact value, "*" (everything), or a
// "prefix*" pattern.
func MatchPattern(pattern, name string) bool {
	switch {
	case pattern == "":
		return false
	case pattern == "*":
		return true
	case strings.HasSuffix(pattern, "*"):
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	default:
		return pattern == name
	}
}
