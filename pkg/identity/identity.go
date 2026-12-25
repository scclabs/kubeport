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

// Package identity resolves inbound kp-apiserver credentials (workspace
// ServiceAccount JWTs, cluster API keys, delegated JWTs, or anonymous dev mode)
// into a caller Principal for logging, namespace authorization, STS subject
// attribution, and metadata annotations.
package identity

import (
	"bytes"
	"crypto/rand"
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

// KeyPrefix marks kubeport static API keys so the gateway never mistakes them
// for Bearer JWTs.
const KeyPrefix = "kp_sk_"

// NewKeySecret mints a random static API key for `kp-apiserver keygen`. The
// plaintext is shown once; only HashToken(secret) is ever stored in keys.yaml.
func NewKeySecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return KeyPrefix + hex.EncodeToString(buf), nil
}

// Role is the caller's platform role. Namespaces still bound where a caller
// may act; the role decides what it may do there.
//
//   - cluster-admin: every namespace, cluster-scoped resources, workspace platform administration.
//   - workspace-admin: its namespaces, including admin-writable namespaced
//     kinds (FileServer, SSHGateway, MetricsTenant, MetricsView,
//     ModelSyncJob) but not cluster-scoped resources.
//   - workspace-member: its namespaces, read plus writes to ordinary workload
//     kinds; admin-writable namespaced kinds stay off-limits (maps to workspace
//     access role "runner" or "edit").
//   - workspace-viewer: read-only inside its namespaces (maps to workspace
//     access role "view"); writes and :exec are forbidden.
type Role string

const (
	RoleClusterAdmin    Role = "cluster-admin"
	RoleWorkspaceAdmin  Role = "workspace-admin"
	RoleWorkspaceMember Role = "workspace-member"
	RoleWorkspaceViewer Role = "workspace-viewer"
)

// ParseRole validates a role string; an empty value defers to EffectiveRole.
func ParseRole(raw string) (Role, error) {
	switch Role(strings.TrimSpace(raw)) {
	case "":
		return "", nil
	case RoleClusterAdmin, RoleWorkspaceAdmin, RoleWorkspaceMember, RoleWorkspaceViewer:
		return Role(strings.TrimSpace(raw)), nil
	default:
		return "", fmt.Errorf("role %q must be one of %s, %s, %s, %s",
			raw, RoleClusterAdmin, RoleWorkspaceAdmin, RoleWorkspaceMember, RoleWorkspaceViewer)
	}
}

// IsSystemNamespace reports whether ns is a control-plane or identity namespace
// permanently off-limits to non-cluster-admin principals, even if a prefix
// wildcard grant (such as "kube*" or "workspace-*") would otherwise match it.
func IsSystemNamespace(ns string) bool {
	switch strings.TrimSpace(ns) {
	case "kube-system", "kube-public", "kube-node-lease",
		"kubeport-system", "workspace-accounts", "workspace-managers":
		return true
	default:
		return false
	}
}

// IsValidNamespaceName reports whether ns is a strict RFC-1123 DNS label
// (lowercase alphanumeric or '-', 1..63 bytes, starting and ending with
// alphanumeric, containing no wildcards).
func IsValidNamespaceName(ns string) bool {
	if ns == "" || len(ns) > 63 {
		return false
	}
	isAlnum := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
	}
	if !isAlnum(ns[0]) || !isAlnum(ns[len(ns)-1]) {
		return false
	}
	for i := range len(ns) {
		b := ns[i]
		if !isAlnum(b) && b != '-' {
			return false
		}
	}
	return true
}

func hasControlChars(s string) bool {
	for i := range len(s) {
		b := s[i]
		if b < 0x20 || b == 0x7f {
			return true
		}
	}
	return false
}

// Principal is one authenticated caller.
type Principal struct {
	// User is the caller identifier, e.g. "alice" or "alice@corp".
	User string `json:"user" yaml:"user"`
	// KeyID is an optional key tenant/group tag qualified onto User in
	// QualifiedUser() when User does not already carry "@".
	KeyID string `json:"keyID,omitempty" yaml:"keyID,omitempty"`
	// AuthSource identifies the credential channel ("sa", "jwt", "key", "anon")
	// so internal rate-limit and client-pool keys never collide across channels.
	AuthSource string `json:"-" yaml:"-"`
	// Role is the caller's platform role; empty derives from Namespaces
	// (["*"] -> cluster-admin, anything else -> workspace-member).
	Role Role `json:"role,omitempty" yaml:"role,omitempty"`
	// Namespaces lists the Kubernetes namespaces the caller may access. It is
	// required: ["*"] (alone) makes the caller a cluster admin, any other list
	// scopes it to those namespaces ("team-*" matches a name prefix). A missing
	// or empty list grants nothing (fail-closed); key files reject it outright.
	Namespaces []string `json:"namespaces,omitempty" yaml:"namespaces,omitempty"`
	// Scopes optionally restricts a credential to specific data-plane
	// capabilities (for example ["metrics:read"]). Empty means a normal
	// control-plane caller; non-empty credentials are rejected by control-plane
	// routes and may only query identity/metadata endpoints.
	Scopes []string `json:"scopes,omitempty" yaml:"scopes,omitempty"`
	// RateLimit optionally overrides the gateway's per-caller request budget.
	RateLimit *RateLimit `json:"rateLimit,omitempty" yaml:"rateLimit,omitempty"`
}

// RateLimit is a per-caller request budget enforced in kp-apiserver memory.
// Zero fields fall back to the gateway-wide defaults.
type RateLimit struct {
	QPS        float64 `json:"qps,omitempty" yaml:"qps,omitempty"`
	Burst      int     `json:"burst,omitempty" yaml:"burst,omitempty"`
	MaxStreams int     `json:"maxStreams,omitempty" yaml:"maxStreams,omitempty"`
}

// Key is one stored static API key. Only a hashed form is ever compared; the
// plain key exists only in the client's hands.
type Key struct {
	Principal `yaml:",inline"`
	Hash      string     `json:"hash" yaml:"hash"`
	ExpiresAt *time.Time `json:"expiresAt,omitempty" yaml:"expiresAt,omitempty"`
}

// Store validates cluster-level bearer API keys. It is safe for concurrent
// use; Reload swaps the key set atomically when the backing file changes.
type Store struct {
	mu                sync.RWMutex
	keys              []Key
	digests           [][32]byte
	byDigest          map[[32]byte]int
	anonymous         bool
	disallowAnonymous bool

	path    string
	digest  [32]byte
	nowFunc func() time.Time
}

// ErrUnauthenticated is returned when no credential matches.
var ErrUnauthenticated = errors.New("identity: invalid or missing credential")

// ErrKeyExpired is returned when a matching key is past its expiresAt.
var ErrKeyExpired = fmt.Errorf("%w: API key expired", ErrUnauthenticated)

// NewStore validates the key list once at startup.
func NewStore(keys []Key, anonymous bool) (*Store, error) {
	cloned := slices.Clone(keys)
	if err := normalizeKeys(cloned); err != nil {
		return nil, err
	}
	digests, byDigest := buildDigestIndex(cloned)
	return &Store{
		keys:      cloned,
		digests:   digests,
		byDigest:  byDigest,
		anonymous: anonymous,
		nowFunc:   time.Now,
	}, nil
}

// DisallowAnonymous prevents an `anonymous: true` flag inside keys.yaml from
// enabling anonymous cluster-admin access when `--allow-anonymous=false` was
// explicitly set on the gateway command line.
func (s *Store) DisallowAnonymous() {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.disallowAnonymous = true
	s.mu.Unlock()
}

func buildDigestIndex(keys []Key) (hashes [][32]byte, idxMap map[[32]byte]int) {
	if len(keys) == 0 {
		return nil, nil
	}
	digests := make([][32]byte, len(keys))
	idx := make(map[[32]byte]int, len(keys))
	for i := range keys {
		b, err := hex.DecodeString(keys[i].Hash)
		if err != nil || len(b) != sha256.Size {
			continue
		}
		copy(digests[i][:], b)
		if _, exists := idx[digests[i]]; !exists {
			idx[digests[i]] = i
		}
	}
	return digests, idx
}

// NormalizePrincipal validates and canonicalizes user, namespace grant, role,
// and scopes.
func NormalizePrincipal(p *Principal) error {
	user := strings.TrimSpace(p.User)
	if user == "" {
		return errors.New("identity: user is required")
	}
	if hasControlChars(user) {
		return errors.New("identity: user must not contain control characters")
	}
	keyID := strings.TrimSpace(p.KeyID)
	if hasControlChars(keyID) {
		return errors.New("identity: keyID must not contain control characters")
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
	p.User, p.KeyID, p.Namespaces, p.Role, p.Scopes = user, keyID, ns, role, scopes
	if p.RateLimit != nil {
		rl := *p.RateLimit
		p.RateLimit = &rl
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
		keys[i].AuthSource = "key"
		keys[i].Hash = h
	}
	return nil
}

func validateRoleScope(role Role, namespaces []string) error {
	universal := slices.Contains(namespaces, "*")
	if !universal {
		for _, ns := range namespaces {
			if IsSystemNamespace(ns) {
				return fmt.Errorf("non-admin credential must not target protected system namespace %q", ns)
			}
		}
	}
	switch role {
	case "":
		return nil
	case RoleClusterAdmin:
		if !universal {
			return errors.New(`role "cluster-admin" requires namespaces ["*"]`)
		}
		return nil
	case RoleWorkspaceAdmin, RoleWorkspaceMember, RoleWorkspaceViewer:
		if universal {
			return fmt.Errorf(`role %q must list tenant namespaces, not "*"`, role)
		}
		return nil
	default:
		return fmt.Errorf("unknown role %q", role)
	}
}

// NormalizeScopes trims and deduplicates optional credential scopes.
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
		if strings.ContainsAny(v, " \t\r\n,") || hasControlChars(v) {
			return nil, fmt.Errorf("scope %q must not contain whitespace, commas, or control characters", v)
		}
		if !slices.Contains(out, v) {
			out = append(out, v)
		}
	}
	return out, nil
}

// NormalizeNamespaces validates a credential's namespace grant and returns it
// trimmed and deduplicated.
func NormalizeNamespaces(list []string) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, raw := range list {
		v := strings.TrimSpace(raw)
		if v == "" {
			return nil, errors.New("namespaces must not contain empty entries")
		}
		if hasControlChars(v) {
			return nil, errors.New("namespaces must not contain control characters")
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
	if err := yaml.UnmarshalStrict(raw, &doc); err != nil {
		return nil, err
	}
	if err := normalizeKeys(doc.Keys); err != nil {
		return nil, err
	}
	return &doc, nil
}

// Load reads a key file: {anonymous: bool, keys: [...]}.
func Load(path string) (*Store, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, err
	}
	doc, err := parseKeyFile(raw)
	if err != nil {
		return nil, err
	}
	digests, byDigest := buildDigestIndex(doc.Keys)
	return &Store{
		keys:      doc.Keys,
		digests:   digests,
		byDigest:  byDigest,
		anonymous: doc.Anonymous,
		path:      path,
		digest:    sha256.Sum256(raw),
		nowFunc:   time.Now,
	}, nil
}

// Reload re-reads the key file Load was given and atomically swaps the key set.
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
	digests, byDigest := buildDigestIndex(doc.Keys)
	s.mu.Lock()
	s.keys, s.digests, s.byDigest, s.anonymous, s.digest = doc.Keys, digests, byDigest, doc.Anonymous, sum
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
func (s *Store) SetNow(now func() time.Time) {
	s.mu.Lock()
	s.nowFunc = now
	s.mu.Unlock()
}

// Authenticate resolves a bearer token to a principal in O(1).
func (s *Store) Authenticate(token string) (*Principal, error) {
	if s == nil {
		return Anonymous(), nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if token == "" {
		if s.anonymous && !s.disallowAnonymous {
			return Anonymous(), nil
		}
		return nil, ErrUnauthenticated
	}
	sum := sha256.Sum256([]byte(token))
	if idx, ok := s.byDigest[sum]; ok {
		if subtle.ConstantTimeCompare(s.digests[idx][:], sum[:]) == 1 {
			return s.principalForLocked(&s.keys[idx])
		}
	}
	return nil, ErrUnauthenticated
}

func (s *Store) principalForLocked(key *Key) (*Principal, error) {
	if exp := key.ExpiresAt; exp != nil && !s.nowFunc().Before(*exp) {
		return nil, ErrKeyExpired
	}
	p := key.Principal
	return &p, nil
}

// Anonymous returns the principal used in --allow-anonymous dev mode.
func Anonymous() *Principal {
	return &Principal{User: "anonymous", AuthSource: "anon", Namespaces: []string{"*"}}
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

// SubjectKey returns a collision-free identifier partitioned by credential
// source, keyID, and user for rate-limiting and impersonation pools.
func (p *Principal) SubjectKey() string {
	if p == nil || p.User == "" {
		return "anon::anonymous"
	}
	src := p.AuthSource
	if src == "" {
		src = "ext"
	}
	return src + ":" + p.KeyID + ":" + p.User
}

// AllowsNamespace reports whether p is permitted to access namespace ns.
// Scope-restricted principals and non-admin access to protected control-plane
// namespaces always fail closed.
func (p *Principal) AllowsNamespace(ns string) bool {
	if p == nil || ns == "" || p.HasRestrictedScopes() {
		return false
	}
	if p.IsClusterAdmin() {
		return true
	}
	if ns == "*" || IsSystemNamespace(ns) {
		return false
	}
	for _, pat := range p.Namespaces {
		if MatchPattern(pat, ns) {
			return true
		}
	}
	return false
}

// IsClusterAdmin reports whether p holds unrestricted cluster-wide wildcard
// permissions. Scope-restricted credentials are never cluster admins.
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
	if p.IsClusterAdmin() {
		return RoleClusterAdmin
	}
	return RoleWorkspaceMember
}

// IsWorkspaceAdmin reports whether p may administer namespace ns.
func (p *Principal) IsWorkspaceAdmin(ns string) bool {
	if p == nil || p.HasRestrictedScopes() {
		return false
	}
	if p.IsClusterAdmin() {
		return true
	}
	return p.EffectiveRole() == RoleWorkspaceAdmin && p.AllowsNamespace(ns)
}

// CanWriteNamespace reports whether p may mutate tenant-writable resources or
// execute commands inside namespace ns.
func (p *Principal) CanWriteNamespace(ns string) bool {
	if p == nil || p.HasRestrictedScopes() {
		return false
	}
	if p.IsClusterAdmin() {
		return true
	}
	if p.EffectiveRole() == RoleWorkspaceViewer {
		return false
	}
	return p.AllowsNamespace(ns)
}

// CanManageUsers reports whether p holds cluster-admin access administration scope.
func (p *Principal) CanManageUsers() bool {
	return p.IsClusterAdmin()
}

// HasRestrictedScopes reports whether p is pinned to explicit data-plane scopes.
func (p *Principal) HasRestrictedScopes() bool {
	return p != nil && len(p.Scopes) > 0
}

// AllowsScope reports whether p is permitted to exercise the given scope.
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
