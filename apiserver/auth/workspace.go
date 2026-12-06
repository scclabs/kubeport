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
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/pkg/identity"
)

const (
	// DefaultWorkspaceAccountsNS holds Tier-2 tenant ServiceAccounts reconciled
	// by the workspace operator (NamespaceAccess / `kubectl ws access`).
	DefaultWorkspaceAccountsNS = "workspace-accounts"
	// DefaultWorkspaceManagersNS holds Tier-1 platform admin ServiceAccounts
	// managed by `kubectl ws platform`.
	DefaultWorkspaceManagersNS = "workspace-managers"

	defaultTokenReviewCacheTTL    = 5 * time.Second
	defaultWorkspaceVerifyTimeout = 10 * time.Second
	maxTokenReviewCacheEntries    = 1024

	labelManagedBy       = "app.kubernetes.io/managed-by"
	labelIdentityTier    = "workspace.scclabs.dev/identity-tier"
	labelOwnerKind       = "workspace.scclabs.dev/owner-kind"
	labelAccessNamespace = "workspace.scclabs.dev/access-namespace"
	labelAccessRole      = "workspace.scclabs.dev/access-role"
	labelWorkspaceName   = "workspace.scclabs.dev/name"
	annSubject           = "workspace.scclabs.dev/subject"
	annSuspended         = "workspace.scclabs.dev/suspended"
)

var (
	gvrWorkspaces = schema.GroupVersionResource{
		Group:    "workspace.scclabs.dev",
		Version:  "v1alpha1",
		Resource: "workspaces",
	}
	gvrNamespaceAccesses = schema.GroupVersionResource{
		Group:    "workspace.scclabs.dev",
		Version:  "v1alpha1",
		Resource: "namespaceaccesses",
	}
)

// WorkspaceAuthOptions configures Kubernetes TokenReview authentication for
// bound ServiceAccount tokens minted by the workspace subproject.
type WorkspaceAuthOptions struct {
	// Clientset executes TokenReviews and live ServiceAccount lookups.
	Clientset kubernetes.Interface
	// Dynamic optionally cross-checks NamespaceAccess / Workspace CRs for
	// zero-lag suspension and workspace namespace resolution.
	Dynamic dynamic.Interface
	// AccountsNamespace is the Tier-2 ServiceAccount namespace (default "workspace-accounts").
	AccountsNamespace string
	// ManagersNamespace is the Tier-1 ServiceAccount namespace (default "workspace-managers").
	ManagersNamespace string
	// Audiences optionally constrains TokenReview audiences.
	Audiences []string
	// CacheTTL bounds positive TokenReview signature caching (default 5s).
	CacheTTL time.Duration
}

type cachedTokenReview struct {
	username  string
	uid       string
	expiresAt time.Time
	jwtExp    int64
}

type reviewResult struct {
	username string
	uid      string
}

type workspaceVerifier struct {
	cs         kubernetes.Interface
	dyn        dynamic.Interface
	accountsNS string
	managersNS string
	audiences  []string
	cacheTTL   time.Duration
	nowFunc    func() time.Time

	mu           sync.RWMutex
	cache        map[string]cachedTokenReview
	reviewFlight callGroup[reviewResult]
	verifyFlight callGroup[*identity.Principal]
}

func newWorkspaceVerifier(opts *WorkspaceAuthOptions) *workspaceVerifier {
	if opts == nil || opts.Clientset == nil {
		return nil
	}
	accNS := strings.TrimSpace(opts.AccountsNamespace)
	if accNS == "" {
		accNS = DefaultWorkspaceAccountsNS
	}
	mgrNS := strings.TrimSpace(opts.ManagersNamespace)
	if mgrNS == "" {
		mgrNS = DefaultWorkspaceManagersNS
	}
	ttl := opts.CacheTTL
	if ttl <= 0 {
		ttl = defaultTokenReviewCacheTTL
	}
	return &workspaceVerifier{
		cs:         opts.Clientset,
		dyn:        opts.Dynamic,
		accountsNS: accNS,
		managersNS: mgrNS,
		audiences:  opts.Audiences,
		cacheTTL:   ttl,
		nowFunc:    time.Now,
		cache:      make(map[string]cachedTokenReview),
	}
}

// unverifiedSAClaims extracts only the ServiceAccount namespace hint and exp
// from a 3-part JWT before running TokenReview so non-K8s OIDC tokens never hit
// kube-apiserver. Cryptographic verification always goes through TokenReview.
type unverifiedSAClaims struct {
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
	K8s *struct {
		Namespace string `json:"namespace"`
	} `json:"kubernetes.io"`
}

func decodeUnverifiedSAClaims(token string) (unverifiedSAClaims, bool) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return unverifiedSAClaims{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return unverifiedSAClaims{}, false
	}
	var c unverifiedSAClaims
	if err := json.Unmarshal(raw, &c); err != nil {
		return unverifiedSAClaims{}, false
	}
	return c, true
}

func (v *workspaceVerifier) matchesClaims(c unverifiedSAClaims) bool {
	if ns, name, ok := parseServiceAccountSubject(c.Sub); ok && name != "" {
		return ns == v.accountsNS || ns == v.managersNS
	}
	if c.K8s != nil {
		return c.K8s.Namespace == v.accountsNS || c.K8s.Namespace == v.managersNS
	}
	return false
}

// MatchesToken reports whether token claims to be a Kubernetes ServiceAccount
// token in one of the dedicated workspace identity namespaces.
func (v *workspaceVerifier) MatchesToken(token string) bool {
	if v == nil {
		return false
	}
	c, ok := decodeUnverifiedSAClaims(token)
	if !ok {
		return false
	}
	return v.matchesClaims(c)
}

// VerifyIfMatches decodes token once and verifies it if it targets one of the
// workspace ServiceAccount namespaces. Concurrent in-flight calls for the same
// token coalesce via singleflight.
func (v *workspaceVerifier) VerifyIfMatches(ctx context.Context, token string) (bool, *identity.Principal, error) {
	if v == nil || v.cs == nil {
		return false, nil, nil
	}
	unverified, ok := decodeUnverifiedSAClaims(token)
	if !ok || !v.matchesClaims(unverified) {
		return false, nil, nil
	}
	p, err := v.verifyClaims(ctx, token, unverified)
	return true, p, err
}

func (v *workspaceVerifier) Verify(ctx context.Context, token string) (*identity.Principal, error) {
	if v == nil || v.cs == nil {
		return nil, identity.ErrUnauthenticated
	}
	unverified, ok := decodeUnverifiedSAClaims(token)
	if !ok {
		return nil, identity.ErrUnauthenticated
	}
	return v.verifyClaims(ctx, token, unverified)
}

func (v *workspaceVerifier) verifyClaims(ctx context.Context, token string, unverified unverifiedSAClaims) (*identity.Principal, error) {
	now := v.nowFunc()
	if unverified.Exp > 0 && now.Unix() >= unverified.Exp {
		return nil, identity.ErrKeyExpired
	}
	hash := identity.HashToken(token)
	return v.verifyFlight.Do(hash, func() (*identity.Principal, error) {
		verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultWorkspaceVerifyTimeout)
		defer cancel()
		return v.verifyUncoalesced(verifyCtx, token, hash, unverified.Exp, now)
	})
}

func (v *workspaceVerifier) verifyUncoalesced(ctx context.Context, token, hash string, jwtExp int64, now time.Time) (*identity.Principal, error) {
	username, userUID, err := v.reviewTokenHash(ctx, token, hash, jwtExp, now)
	if err != nil {
		return nil, err
	}
	saNS, saName, ok := parseServiceAccountSubject(username)
	if !ok || (saNS != v.accountsNS && saNS != v.managersNS) {
		return nil, identity.ErrUnauthenticated
	}

	sa, err := v.cs.CoreV1().ServiceAccounts(saNS).Get(ctx, saName, metav1.GetOptions{})
	if err != nil || sa == nil || sa.DeletionTimestamp != nil {
		return nil, identity.ErrUnauthenticated
	}
	// Bound ServiceAccount tokens embed the SA UID; checking it against the live
	// SA ensures NamespaceAccess revokeNonce UID rotation invalidates tokens
	// immediately even within the short TokenReview cache window.
	if userUID != "" && string(sa.UID) != "" && userUID != string(sa.UID) {
		v.evictToken(token)
		return nil, identity.ErrUnauthenticated
	}
	if sa.Labels[labelManagedBy] != "workspace" {
		return nil, identity.ErrUnauthenticated
	}
	if strings.EqualFold(strings.TrimSpace(sa.Annotations[annSuspended]), "true") {
		return nil, identity.ErrUnauthenticated
	}

	subject := resolveSubjectName(sa.Name, sa.Annotations[annSubject], sa.Labels)

	if saNS == v.managersNS {
		if sa.Labels[labelIdentityTier] != "platform" {
			return nil, identity.ErrUnauthenticated
		}
		return &identity.Principal{
			User:       subject,
			KeyID:      "workspace-platform",
			Role:       identity.RoleClusterAdmin,
			Namespaces: []string{"*"},
		}, nil
	}

	if sa.Labels[labelIdentityTier] != "tenant" {
		return nil, identity.ErrUnauthenticated
	}
	role, ok := mapWorkspaceAccessRole(sa.Labels[labelAccessRole])
	if !ok {
		return nil, identity.ErrUnauthenticated
	}

	ns, err := v.resolveTenantNamespace(ctx, sa.Labels, subject, sa.Labels[labelAccessRole])
	if err != nil || ns == "" {
		return nil, identity.ErrUnauthenticated
	}

	return &identity.Principal{
		User:       subject,
		KeyID:      "workspace",
		Role:       role,
		Namespaces: []string{ns},
	}, nil
}

func (v *workspaceVerifier) reviewTokenHash(ctx context.Context, token, hash string, jwtExp int64, now time.Time) (username, uid string, err error) {
	v.mu.RLock()
	cached, hit := v.cache[hash]
	v.mu.RUnlock()
	if hit && now.Before(cached.expiresAt) && (cached.jwtExp == 0 || now.Unix() < cached.jwtExp) {
		return cached.username, cached.uid, nil
	}

	res, err := v.reviewFlight.Do(hash, func() (reviewResult, error) {
		v.mu.RLock()
		c2, hit2 := v.cache[hash]
		v.mu.RUnlock()
		if hit2 && now.Before(c2.expiresAt) && (c2.jwtExp == 0 || now.Unix() < c2.jwtExp) {
			return reviewResult{username: c2.username, uid: c2.uid}, nil
		}

		reviewCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultWorkspaceVerifyTimeout)
		defer cancel()
		tr, tErr := v.cs.AuthenticationV1().TokenReviews().Create(reviewCtx, &authenticationv1.TokenReview{
			Spec: authenticationv1.TokenReviewSpec{
				Token:     token,
				Audiences: v.audiences,
			},
		}, metav1.CreateOptions{})
		if tErr != nil {
			return reviewResult{}, fmt.Errorf("%w: tokenreview failed", identity.ErrUnauthenticated)
		}
		if !tr.Status.Authenticated || strings.TrimSpace(tr.Status.User.Username) == "" {
			return reviewResult{}, identity.ErrUnauthenticated
		}

		v.mu.Lock()
		if len(v.cache) >= maxTokenReviewCacheEntries {
			for k, entry := range v.cache {
				if !now.Before(entry.expiresAt) {
					delete(v.cache, k)
				}
			}
			if len(v.cache) >= maxTokenReviewCacheEntries {
				clear(v.cache)
			}
		}
		v.cache[hash] = cachedTokenReview{
			username:  tr.Status.User.Username,
			uid:       tr.Status.User.UID,
			expiresAt: now.Add(v.cacheTTL),
			jwtExp:    jwtExp,
		}
		v.mu.Unlock()
		return reviewResult{username: tr.Status.User.Username, uid: tr.Status.User.UID}, nil
	})
	if err != nil {
		return "", "", err
	}
	return res.username, res.uid, nil
}

func (v *workspaceVerifier) evictToken(token string) {
	hash := identity.HashToken(token)
	v.mu.Lock()
	delete(v.cache, hash)
	v.mu.Unlock()
}

func (v *workspaceVerifier) resolveTenantNamespace(ctx context.Context, labels map[string]string, subject, rawRole string) (string, error) {
	if labels[labelOwnerKind] == "NamespaceAccess" || strings.TrimSpace(labels[labelAccessNamespace]) != "" {
		ns := strings.TrimSpace(labels[labelAccessNamespace])
		if ns == "" {
			return "", identity.ErrUnauthenticated
		}
		if v.dyn != nil {
			na, err := v.dyn.Resource(gvrNamespaceAccesses).Get(ctx, ns, metav1.GetOptions{})
			if err != nil || na == nil || na.GetDeletionTimestamp() != nil {
				return "", identity.ErrUnauthenticated
			}
			if !namespaceAccessAllowsSubject(na, subject, rawRole) {
				return "", identity.ErrUnauthenticated
			}
		}
		return ns, nil
	}

	wsName := strings.TrimSpace(labels[labelWorkspaceName])
	if wsName == "" {
		return "", identity.ErrUnauthenticated
	}
	if v.dyn == nil {
		return wsName, nil
	}
	ws, err := v.dyn.Resource(gvrWorkspaces).Get(ctx, wsName, metav1.GetOptions{})
	if err != nil || ws == nil || ws.GetDeletionTimestamp() != nil {
		return "", identity.ErrUnauthenticated
	}
	if suspended, _, _ := unstructured.NestedBool(ws.Object, "spec", "suspend"); suspended {
		return "", identity.ErrUnauthenticated
	}
	if statusNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace"); strings.TrimSpace(statusNS) != "" {
		return strings.TrimSpace(statusNS), nil
	}
	if specNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace"); strings.TrimSpace(specNS) != "" {
		return strings.TrimSpace(specNS), nil
	}
	return wsName, nil
}

func namespaceAccessAllowsSubject(na *unstructured.Unstructured, subject, wantRole string) bool {
	subjects, found, err := unstructured.NestedSlice(na.Object, "spec", "subjects")
	if err != nil || !found {
		return false
	}
	for _, raw := range subjects {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := item["name"].(string)
		if strings.TrimSpace(name) != subject {
			continue
		}
		if suspended, _ := item["suspended"].(bool); suspended {
			return false
		}
		role, _ := item["role"].(string)
		if strings.TrimSpace(role) == "" {
			role = "runner"
		}
		return role == strings.TrimSpace(wantRole)
	}
	return false
}

func parseServiceAccountSubject(sub string) (ns, name string, ok bool) {
	const prefix = "system:serviceaccount:"
	if !strings.HasPrefix(sub, prefix) {
		return "", "", false
	}
	rest := strings.TrimPrefix(sub, prefix)
	ns, name, ok = strings.Cut(rest, ":")
	if !ok || strings.TrimSpace(ns) == "" || strings.TrimSpace(name) == "" || strings.Contains(name, ":") {
		return "", "", false
	}
	return ns, name, true
}

func resolveSubjectName(saName, annSub string, labels map[string]string) string {
	if s := strings.TrimSpace(annSub); s != "" {
		return s
	}
	if strings.HasPrefix(saName, "wsm-") {
		return strings.TrimPrefix(saName, "wsm-")
	}
	if ns := strings.TrimSpace(labels[labelAccessNamespace]); ns != "" {
		prefix := "wsn-" + ns + "-"
		if strings.HasPrefix(saName, prefix) {
			return strings.TrimPrefix(saName, prefix)
		}
	}
	if ws := strings.TrimSpace(labels[labelWorkspaceName]); ws != "" {
		prefix := "wsa-" + ws + "-"
		if strings.HasPrefix(saName, prefix) {
			return strings.TrimPrefix(saName, prefix)
		}
	}
	return saName
}

func mapWorkspaceAccessRole(raw string) (identity.Role, bool) {
	switch strings.TrimSpace(raw) {
	case "admin":
		return identity.RoleWorkspaceAdmin, true
	case "runner":
		return identity.RoleWorkspaceMember, true
	case "view":
		return identity.RoleWorkspaceViewer, true
	default:
		return "", false
	}
}
