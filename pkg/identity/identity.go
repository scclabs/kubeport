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
	// Namespaces constrains which Kubernetes namespaces the caller may access.
	// When omitted (nil) and Workspaces is also omitted, access is cluster-wide.
	// Include "*" for explicit wildcard access, or "team-*" for a name prefix.
	// An explicit non-nil empty list denies all namespaced access (fail-closed).
	Namespaces []string `json:"namespaces,omitempty" yaml:"namespaces,omitempty"`
	// Workspaces is a legacy alias merged into AllowedNamespaces().
	Workspaces []string `json:"workspaces,omitempty" yaml:"workspaces,omitempty"`
	// ExcludeNamespaces carves namespaces out of an otherwise broader grant and
	// always wins over Namespaces. Entries are exact names or "prefix-*"
	// patterns. The same patterns also hide cluster-scoped objects whose name
	// (or Workspace spec/status namespace) matches, so an internal platform key
	// with namespaces ["*"] and excludeNamespaces ["ext-*"] can neither see nor
	// modify Workspaces, namespaces, or pools allocated to external tenants.
	ExcludeNamespaces []string `json:"excludeNamespaces,omitempty" yaml:"excludeNamespaces,omitempty"`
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
	for i := range keys {
		h := strings.ToLower(strings.TrimSpace(keys[i].Hash))
		if len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
			return errors.New("identity: key for " + keys[i].User + " must carry a 64-character SHA-256 hash")
		}
		keys[i].Hash = h
	}
	return nil
}

type keyFile struct {
	Anonymous bool  `json:"anonymous" yaml:"anonymous"`
	Keys      []Key `json:"keys" yaml:"keys"`
}

func parseKeyFile(raw []byte) (*keyFile, error) {
	var doc keyFile
	if err := yaml.Unmarshal(raw, &doc); err != nil {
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
		return &Principal{User: "anonymous"}, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if token == "" {
		if s.anonymous {
			return &Principal{User: "anonymous"}, nil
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

// AllowedNamespaces returns the deduplicated list of namespace patterns
// configured on p (merging Namespaces and legacy Workspaces).
func (p *Principal) AllowedNamespaces() []string {
	if p == nil {
		return nil
	}
	var out []string
	seen := map[string]struct{}{}
	for _, list := range [][]string{p.Namespaces, p.Workspaces} {
		for _, raw := range list {
			v := strings.TrimSpace(raw)
			if v == "" {
				continue
			}
			if _, ok := seen[v]; ok {
				continue
			}
			seen[v] = struct{}{}
			out = append(out, v)
		}
	}
	return out
}

// AllowsNamespace reports whether p is permitted to access namespace ns.
// Cluster-scoped principals (with nil Namespaces and nil Workspaces) are allowed;
// restricted principals fail closed unless ns matches a listed name/pattern.
// ExcludeNamespaces always wins. ns == "*" asks whether p may access every
// namespace, which any exclusion makes false.
func (p *Principal) AllowsNamespace(ns string) bool {
	if ns == "" {
		return true
	}
	if p == nil {
		return false
	}
	if ns == "*" {
		if p.HasExclusions() {
			return false
		}
	} else if p.ExcludesNamespace(ns) {
		return false
	}
	if p.Namespaces == nil && p.Workspaces == nil {
		return true
	}
	allowed := p.AllowedNamespaces()
	if len(allowed) == 0 {
		// Explicit non-nil empty list denies all namespace access (fail closed).
		return false
	}
	if ns == "*" {
		return slices.Contains(allowed, "*")
	}
	for _, pat := range allowed {
		if MatchPattern(pat, ns) {
			return true
		}
	}
	return false
}

// IsClusterAdmin reports whether p holds cluster-wide wildcard permissions.
// A cluster admin with ExcludeNamespaces still lists and writes cluster-scoped
// resources, but callers must hide or reject objects matching the exclusions
// (see ExcludesNamespace); IsUnrestricted reports the exclusion-free case.
func (p *Principal) IsClusterAdmin() bool {
	if p == nil {
		return false
	}
	if p.Namespaces == nil && p.Workspaces == nil {
		return true
	}
	return slices.Contains(p.AllowedNamespaces(), "*")
}

// IsUnrestricted reports whether p is a cluster admin with no exclusions.
func (p *Principal) IsUnrestricted() bool {
	return p.IsClusterAdmin() && !p.HasExclusions()
}

// HasExclusions reports whether p carries any ExcludeNamespaces pattern.
func (p *Principal) HasExclusions() bool {
	if p == nil {
		return false
	}
	for _, v := range p.ExcludeNamespaces {
		if strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// ExcludesNamespace reports whether name matches one of p's exclusions. It is
// applied to namespace names and to cluster-scoped object names alike.
func (p *Principal) ExcludesNamespace(name string) bool {
	if p == nil || name == "" {
		return false
	}
	for _, pat := range p.ExcludeNamespaces {
		if MatchPattern(strings.TrimSpace(pat), name) {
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
