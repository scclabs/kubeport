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

// Role is the caller's platform role. Namespaces still bound where a caller
// may act; the role decides what it may do there.
//
//   - cluster-admin: every namespace, cluster-scoped resources, user management.
//   - workspace-admin: its namespaces, including admin-writable namespaced
//     kinds (FileServer, SSHGateway, TokenRateLimitPolicy) but not cluster-scoped
//     resources or user management.
//   - workspace-member: its namespaces, read plus writes to ordinary workload
//     kinds; admin-writable namespaced kinds stay off-limits.
type Role string

const (
	RoleClusterAdmin    Role = "cluster-admin"
	RoleWorkspaceAdmin  Role = "workspace-admin"
	RoleWorkspaceMember Role = "workspace-member"
)

// ParseRole validates a role string; an empty value defers to DefaultRole.
func ParseRole(raw string) (Role, error) {
	switch Role(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case RoleClusterAdmin, RoleWorkspaceAdmin, RoleWorkspaceMember:
		return Role(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("role %q must be one of %s, %s, %s", raw, RoleClusterAdmin, RoleWorkspaceAdmin, RoleWorkspaceMember)
	}
}

// Principal is one authenticated caller.
type Principal struct {
	// User is the caller identifier, e.g. "alice@corp".
	User string `json:"user" yaml:"user"`
	// KeyID is an optional key tenant/group tag qualified onto User in
	// QualifiedUser() when User does not already carry "@".
	KeyID string `json:"keyID,omitempty" yaml:"keyID,omitempty"`
	// Role is the caller's platform role; empty derives from Namespaces
	// (["*"] → cluster-admin, anything else → workspace-member).
	Role Role `json:"role,omitempty" yaml:"role,omitempty"`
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
	// PasswordHash is the encoded console password verifier (PBKDF2-HMAC-
	// SHA-256). Absent means the user signs in with the API key only.
	PasswordHash string `json:"passwordHash,omitempty" yaml:"passwordHash,omitempty"`
	// ExpiresAt optionally retires the key at a fixed instant (RFC 3339).
	ExpiresAt *time.Time `json:"expiresAt,omitempty" yaml:"expiresAt,omitempty"`
	// CreatedAt records when the user registry minted the key (optional).
	CreatedAt *time.Time `json:"createdAt,omitempty" yaml:"createdAt,omitempty"`
}

// Store validates cluster-level bearer API keys. It is safe for concurrent
// use; Reload swaps the key set atomically when the backing file changes.
type Store struct {
	mu        sync.RWMutex
	keys      []Key
	managed   []Key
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

// NormalizePrincipal validates and canonicalizes the principal fields a user
// registry writes: user, namespace grant, role and scopes.
func NormalizePrincipal(p *Principal) error {
	user := strings.TrimSpace(p.User)
	if user == "" {
		return errors.New("identity: user is required")
	}
	ns, err := NormalizeNamespaces(p.Namespaces)
	if err != nil {
		return errors.New("identity: user " + user + ": " + err.Error())
	}
	role, err := ParseRole(string(p.Role))
	if err != nil {
		return errors.New("identity: user " + user + ": " + err.Error())
	}
	if err := validateRoleScope(role, ns); err != nil {
		return errors.New("identity: user " + user + ": " + err.Error())
	}
	scopes, err := NormalizeScopes(p.Scopes)
	if err != nil {
		return errors.New("identity: user " + user + ": " + err.Error())
	}
	p.User, p.Namespaces, p.Role, p.Scopes = user, ns, role, scopes
	if p.KeyID != "" {
		p.KeyID = strings.TrimSpace(p.KeyID)
	}
	return nil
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
		if err := NormalizePrincipal(&keys[i].Principal); err != nil {
			return err
		}
		if keys[i].PasswordHash != "" {
			if _, _, _, err := parsePasswordHash(keys[i].PasswordHash); err != nil {
				return errors.New("identity: key for " + user + " has a malformed passwordHash")
			}
		}
		keys[i].Hash = h
	}
	return nil
}

// validateRoleScope keeps a role consistent with its namespace grant: only a
// cluster admin may hold the wildcard, and every other role must stay inside
// named/prefix namespaces. An empty role is derived later from the grant.
func validateRoleScope(role Role, namespaces []string) error {
	universal := slices.Contains(namespaces, "*")
	switch role {
	case "":
		return nil
	case RoleClusterAdmin:
		if !universal {
			return errors.New(`role "cluster-admin" requires namespaces ["*"]`)
		}
		return nil
	case RoleWorkspaceAdmin, RoleWorkspaceMember:
		if universal {
			return fmt.Errorf(`role %q must list tenant namespaces, not "*"`, role)
		}
		return nil
	default:
		return fmt.Errorf("unknown role %q", role)
	}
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
	return len(s.keys) + len(s.managed)
}

// SetManagedKeys replaces the API-managed key overlay, typically the users
// ConfigMap. Bootstrap keys from the mounted key file are untouched, so a bad
// registry update can never lock the cluster admin out.
func (s *Store) SetManagedKeys(keys []Key) error {
	cp := slices.Clone(keys)
	if err := normalizeKeys(cp); err != nil {
		return err
	}
	s.mu.Lock()
	s.managed = cp
	s.mu.Unlock()
	return nil
}

// ManagedKeys returns a copy of the API-managed key overlay.
func (s *Store) ManagedKeys() []Key {
	if s == nil {
		return nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	return slices.Clone(s.managed)
}

// SetNow overrides the clock used for expiresAt checks (tests only).
func (s *Store) SetNow(now func() time.Time) { s.nowFunc = now }

// ManagedKeyByUser returns a copy of the registry entry for user. Bootstrap
// keys from the key file are not part of the registry and never match.
func (s *Store) ManagedKeyByUser(user string) (Key, bool) {
	if s == nil {
		return Key{}, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.managed {
		if s.managed[i].User == user {
			return s.managed[i], true
		}
	}
	return Key{}, false
}

// PrincipalForManagedUser resolves a console session user against the live
// registry, so a deleted user or an expired grant stops authenticating even
// while old session tokens are still within their TTL.
func (s *Store) PrincipalForManagedUser(user string) (*Principal, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	for i := range s.managed {
		if s.managed[i].User != user {
			continue
		}
		if exp := s.managed[i].ExpiresAt; exp != nil && !s.nowFunc().Before(*exp) {
			return nil, false
		}
		p := s.managed[i].Principal
		return &p, true
	}
	return nil, false
}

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
			return s.principalForLocked(&s.keys[i])
		}
	}
	for i := range s.managed {
		if subtle.ConstantTimeCompare([]byte(s.managed[i].Hash), []byte(sum)) == 1 {
			return s.principalForLocked(&s.managed[i])
		}
	}
	return nil, ErrUnauthenticated
}

// principalForLocked applies expiry and returns a copy of the key's principal.
func (s *Store) principalForLocked(key *Key) (*Principal, error) {
	if exp := key.ExpiresAt; exp != nil && !s.nowFunc().Before(*exp) {
		return nil, ErrKeyExpired
	}
	p := key.Principal
	return &p, nil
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

// EffectiveRole returns the explicit role, or the role implied by the
// namespace grant for keys written before roles existed.
func (p *Principal) EffectiveRole() Role {
	if p == nil {
		return RoleWorkspaceMember
	}
	if p.Role != "" {
		return p.Role
	}
	if slices.Contains(p.Namespaces, "*") {
		return RoleClusterAdmin
	}
	return RoleWorkspaceMember
}

// IsWorkspaceAdmin reports whether p may administer namespace ns, including
// its admin-writable namespaced kinds. A cluster admin administers every
// namespace; a workspace admin only those in its grant.
func (p *Principal) IsWorkspaceAdmin(ns string) bool {
	if p == nil || p.HasRestrictedScopes() {
		return false
	}
	if p.IsClusterAdmin() {
		return true
	}
	return p.EffectiveRole() == RoleWorkspaceAdmin && p.AllowsNamespace(ns)
}

// CanManageUsers reports whether p may read and mutate the API-key registry.
// Only a cluster admin can create or revoke other callers' credentials.
func (p *Principal) CanManageUsers() bool {
	return p.IsClusterAdmin()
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
