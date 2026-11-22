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

// Package identity turns an inbound kp-hub request into the Kubernetes
// identity the spoke should evaluate RBAC against.
//
// The hub is a relay, never an identity provider: it authenticates the caller
// with an API key, then impersonates a *narrow* identity at the spoke whose
// username encodes the caller and whose groups encode the tenant. That split
// is what lets one hub service account reach every cluster while each tenant's
// RBAC still applies — the hub cannot widen a caller's rights because the
// spoke's authorizer, not the hub, decides.
package identity

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"net/http"
	"net/url"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

// Well-known group names the hub always impersonates.
const (
	// GroupRelay marks the hub as the requester so a spoke can write an
	// audit rule that is stricter than the default.
	GroupRelay = "kubeport:relay"
	// GroupAnonymous is assigned when keys are configured but none matched.
	GroupAnonymous = "system:unauthenticated"
)

// reservedGroupsPrefix is the prefix Kubernetes itself uses for the groups it
// assigns: system:masters (cluster-admin by virtue of a built-in binding),
// system:authenticated, system:serviceaccounts, system:nodes. A principal's
// Groups come from an operator-written key file or an OIDC claim, and both are
// external input; relaying one of these verbatim would hand the caller a
// built-in cluster-admin binding that no tenant RBAC ever intended, so they are
// dropped before impersonation.
const reservedGroupsPrefix = "system:"

// relayableGroups keeps the caller's own groups and drops the ones Kubernetes
// reserves.
//
// This is the producer-side fix rather than an RBAC one: the spoke's
// ClusterRole must grant impersonate on groups for the tenant group the hub
// derives, so narrowing the agent's grant would break every tenant. The
// escalation is closed where the group list is built instead.
func relayableGroups(in []string) []string {
	out := make([]string, 0, len(in))
	for _, g := range in {
		if strings.HasPrefix(g, reservedGroupsPrefix) {
			continue
		}
		out = append(out, g)
	}
	return out
}

// Principal is one authenticated caller.
type Principal struct {
	// User is the identity a human sees, e.g. "alice@corp". It never reaches
	// the spoke verbatim: For() prefixes it with the key id so two tenants'
	// identically-named humans cannot collide in one audit log.
	User string `json:"user" yaml:"user"`
	// KeyID is the control-plane grouping a user belongs to, e.g. "acme".
	// It is what makes the impersonated username unique across tenants.
	KeyID string `json:"keyID,omitempty" yaml:"keyID,omitempty"`
	// Tenant optionally binds this credential to one organizational Tenant
	// (single-cluster Tenant CRD or fleet TenantRecord).
	Tenant string `json:"tenant,omitempty" yaml:"tenant,omitempty"`
	// Groups are extra groups the caller belongs to, in addition to the
	// tenant group the hub derives from the workspace it targets.
	Groups []string `json:"groups,omitempty" yaml:"groups,omitempty"`
	// Workspaces restricts which tenants the key may act for. Empty means
	// every tenant: an admin key.
	Workspaces []string `json:"workspaces,omitempty" yaml:"workspaces,omitempty"`
	// Clusters restricts which ManagedClusters the key may reach. Empty
	// means every registered cluster.
	Clusters []string `json:"clusters,omitempty" yaml:"clusters,omitempty"`
}

const (
	// GroupPlatformAdmin marks a cluster-wide platform administrator.
	GroupPlatformAdmin = "kp:platform-admin"
	// GroupTenantAdminPrefix prefixes per-tenant delegated admin groups.
	GroupTenantAdminPrefix = "kp:tenant-admin:"
	// GroupTenantAdmin is the shorthand group combined with Principal.Tenant.
	GroupTenantAdmin = "kp:tenant-admin"
)

// AdminTenants returns the deduplicated list of Tenant names this principal is
// delegated to administer via `kp:tenant-admin:<tenant>` (or `kp:tenant-admin`
// paired with Principal.Tenant).
func (p *Principal) AdminTenants() []string {
	if p == nil {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	add := func(t string) {
		t = strings.TrimSpace(t)
		if t == "" || seen[t] {
			return
		}
		seen[t] = true
		out = append(out, t)
	}
	for _, g := range p.Groups {
		if strings.HasPrefix(g, GroupTenantAdminPrefix) {
			add(strings.TrimPrefix(g, GroupTenantAdminPrefix))
		} else if g == GroupTenantAdmin && p.Tenant != "" {
			add(p.Tenant)
		}
	}
	return out
}

// IsTenantAdmin reports whether the principal is delegated admin rights for tenant.
func (p *Principal) IsTenantAdmin(tenant string) bool {
	if p == nil || tenant == "" {
		return false
	}
	for _, t := range p.AdminTenants() {
		if t == tenant {
			return true
		}
	}
	return false
}

// IsPlatformAdmin reports whether the principal holds unrestricted platform-level
// administrative authority (explicitly via kp:platform-admin, or an unscoped
// administrative key with no tenant/workspace/cluster restriction).
func (p *Principal) IsPlatformAdmin() bool {
	if p == nil {
		return false
	}
	for _, g := range p.Groups {
		if g == GroupPlatformAdmin {
			return true
		}
	}
	if p.Tenant != "" || len(p.AdminTenants()) > 0 {
		return false
	}
	return len(p.Workspaces) == 0 && len(p.Clusters) == 0
}

// Key is one stored API key. Only a hashed form is ever compared; the plain
// key exists only in the client's hands.
type Key struct {
	Principal
	// Hash is the SHA-256 of the secret, hex encoded.
	Hash string `json:"hash" yaml:"hash"`
}

// Store validates bearer tokens.
type Store struct {
	keys []Key
	// Anonymous allows requests without a token, which is only safe for a
	// hub on a private network.
	Anonymous bool
}

// ErrUnauthenticated is returned when no key matches.
var ErrUnauthenticated = errors.New("identity: invalid or missing API key")

// ErrForbidden is returned when a key may not act for a tenant or cluster.
var ErrForbidden = errors.New("identity: credential is not authorized for this target")

// NewStore validates the key list once at startup.
//
// A malformed hash is a configuration error and fails loudly rather than
// silently disabling a key: an operator who pastes a plaintext key would
// otherwise believe authentication was on when nothing could ever match.
func NewStore(keys []Key, anonymous bool) (*Store, error) {
	for i := range keys {
		h := strings.ToLower(strings.TrimSpace(keys[i].Hash))
		if len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
			return nil, errors.New("identity: key for " + keys[i].User + " must carry a 64-character SHA-256 hash")
		}
		keys[i].Hash = h
	}
	return &Store{keys: keys, Anonymous: anonymous}, nil
}

// Load reads a key file: {anonymous: bool, keys: [...]}
func Load(path string) (*Store, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, err
	}
	var doc struct {
		Anonymous bool  `json:"anonymous" yaml:"anonymous"`
		Keys      []Key `json:"keys" yaml:"keys"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return NewStore(doc.Keys, doc.Anonymous)
}

// Authenticate resolves a bearer token to a principal.
func (s *Store) Authenticate(token string) (*Principal, error) {
	if s == nil {
		return &Principal{User: "anonymous"}, nil
	}
	if token == "" {
		if s.Anonymous {
			return &Principal{User: "anonymous", Groups: []string{GroupAnonymous}}, nil
		}
		return nil, ErrUnauthenticated
	}
	sum := HashToken(token)
	for i := range s.keys {
		// Constant-time comparison keeps a timing oracle out of the key check.
		if subtle.ConstantTimeCompare([]byte(s.keys[i].Hash), []byte(sum)) == 1 {
			p := s.keys[i].Principal
			return &p, nil
		}
	}
	return nil, ErrUnauthenticated
}

// Authorize checks that the principal may act for the given cluster and
// workspace. Either may be empty when the request does not name one.
func (p *Principal) Authorize(cluster, workspace string) error {
	if cluster != "" && !allows(p.Clusters, cluster) {
		return ErrForbidden
	}
	if workspace != "" && !allows(p.Workspaces, workspace) {
		return ErrForbidden
	}
	return nil
}

func allows(list []string, value string) bool {
	if len(list) == 0 {
		return true
	}
	for _, item := range list {
		if item == value || item == "*" {
			return true
		}
	}
	return false
}

// HashToken returns the hex SHA-256 of a secret, the only form ever stored.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// Impersonation is the Kubernetes identity the hub presents to the spoke.
type Impersonation struct {
	User   string
	Groups []string
}

// Headers renders the identity as Kubernetes impersonation headers.
//
// User and group are encoded with the API server's own escaping so a caller
// cannot smuggle a comma or newline into the header and add a group.
func (i Impersonation) Headers() http.Header {
	h := http.Header{}
	h.Set(ImpersonateUserHeader, url.PathEscape(i.User))
	for _, g := range i.Groups {
		h.Add(ImpersonateGroupHeader, url.PathEscape(g))
	}
	return h
}

// Kubernetes impersonation header names. They are redeclared rather than
// imported so pkg/identity stays usable outside a Kubernetes client process.
const (
	ImpersonateUserHeader  = "Impersonate-User"
	ImpersonateGroupHeader = "Impersonate-Group"
)

// QualifiedUser is the caller's own login, "{user}@{tenant}".
//
// It is the name a WorkspaceMember carries, so it is what attributes a
// registered SSH key or an audit record to a person. It is derived exactly as
// For derives the impersonated user, so the two can never disagree.
func (p *Principal) QualifiedUser() string {
	user := p.User
	if user == "" {
		user = "anonymous"
	}
	if p.KeyID != "" && !strings.Contains(user, "@") {
		user += "@" + p.KeyID
	}
	return user
}

// For builds the spoke-side identity for a caller acting on a workspace.
//
// The tenant group is derived here, server-side, from the workspace the
// caller asked for — never from a caller-supplied group list. A key that is
// scoped to specific workspaces is re-checked at the same moment.
func (p *Principal) For(cluster, workspace string) (Impersonation, error) {
	if err := p.Authorize(cluster, workspace); err != nil {
		return Impersonation{}, err
	}
	// "{user}@{tenant}" is the workspace member's own login, which is the name
	// the tenant RoleBinding binds. Appending the key id here would make every
	// scoped request fail authorization at the spoke.
	user := p.QualifiedUser()
	groups := []string{GroupRelay}
	groups = append(groups, relayableGroups(p.Groups)...)
	for _, t := range p.AdminTenants() {
		g := GroupTenantAdminPrefix + t
		present := false
		for _, existing := range groups {
			if existing == g {
				present = true
				break
			}
		}
		if !present {
			groups = append(groups, g)
		}
	}
	if workspace != "" {
		groups = append(groups, "kp:workspace:"+workspace)
	}
	return Impersonation{User: user, Groups: groups}, nil
}
