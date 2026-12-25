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
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	// DefaultWorkspaceAccountsNS holds Tier-2 tenant ServiceAccounts managed by
	// `workspace` (`kubectl ws access` / `pkg/access`).
	DefaultWorkspaceAccountsNS = "workspace-accounts"
	// DefaultWorkspaceManagersNS holds Tier-1 platform admin ServiceAccounts
	// managed by `kubectl ws platform`.
	DefaultWorkspaceManagersNS = "workspace-managers"

	defaultTokenReviewCacheTTL    = 15 * time.Second
	negativeTokenReviewCacheTTL   = 3 * time.Second
	defaultWorkspaceVerifyTimeout = 10 * time.Second
	maxTokenReviewCacheEntries    = 4096
	maxNegativeTokenEntries       = 2048

	labelManagedBy       = "app.kubernetes.io/managed-by"
	labelIdentityTier    = wellknown.WorkspaceIdentityTierLabel
	labelAccessNamespace = wellknown.WorkspaceAccessNamespaceLabel
	labelAccessRole      = wellknown.WorkspaceAccessRoleLabel
	labelWorkspaceName   = wellknown.LabelWorkspaceName
	annSubject           = wellknown.WorkspaceSubjectAnnotation
	annSuspended         = wellknown.WorkspaceSuspendedAnnotation
	annAccessFrozen      = wellknown.WorkspaceAccessFrozenAnnotation
	annExpiresAt         = wellknown.WorkspaceExpiresAtAnnotation
)

var gvrWorkspaces = schema.GroupVersionResource{
	Group:    "workspace.scclabs.dev",
	Version:  "v1alpha1",
	Resource: "workspaces",
}

// WorkspaceState summarizes the live governance state of a Workspace CR resolved
// from the local O(1) informer index.
type WorkspaceState struct {
	Namespace    string
	Suspended    bool
	HoldAndDrain bool
	Deleting     bool
}

// WorkspaceAuthOptions configures Kubernetes TokenReview authentication for
// bound ServiceAccount tokens minted by the workspace subproject.
type WorkspaceAuthOptions struct {
	Clientset         kubernetes.Interface
	Dynamic           dynamic.Interface
	AccountsNamespace string
	ManagersNamespace string
	Audiences         []string
	CacheTTL          time.Duration

	// LookupServiceAccount optionally resolves a ServiceAccount from the local
	// namespace-scoped informer cache, eliminating synchronous kube-apiserver
	// GET calls on the authentication hot path. When nil or not yet synced,
	// workspaceVerifier falls back to Clientset.
	LookupServiceAccount func(ns, name string) (sa *corev1.ServiceAccount, synced bool)
	// LookupWorkspaceByName and LookupWorkspaceByNamespace optionally resolve
	// Workspace suspension state in O(1) from the local informer index.
	LookupWorkspaceByName      func(name string) (state WorkspaceState, found, synced bool)
	LookupWorkspaceByNamespace func(ns string) (state WorkspaceState, found, synced bool)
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
	cs               kubernetes.Interface
	dyn              dynamic.Interface
	accountsNS       string
	managersNS       string
	audiences        []string
	cacheTTL         time.Duration
	nowFunc          func() time.Time
	lookupSA         func(ns, name string) (*corev1.ServiceAccount, bool)
	lookupWSByName   func(name string) (WorkspaceState, bool, bool)
	lookupWSByTarget func(ns string) (WorkspaceState, bool, bool)

	mu           sync.RWMutex
	cache        map[string]cachedTokenReview
	negCache     map[string]time.Time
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
		cs:               opts.Clientset,
		dyn:              opts.Dynamic,
		accountsNS:       accNS,
		managersNS:       mgrNS,
		audiences:        opts.Audiences,
		cacheTTL:         ttl,
		nowFunc:          time.Now,
		lookupSA:         opts.LookupServiceAccount,
		lookupWSByName:   opts.LookupWorkspaceByName,
		lookupWSByTarget: opts.LookupWorkspaceByNamespace,
		cache:            make(map[string]cachedTokenReview),
		negCache:         make(map[string]time.Time),
	}
}

type unverifiedSAClaims struct {
	Sub string `json:"sub"`
	Exp int64  `json:"exp"`
	K8s *struct {
		Namespace string `json:"namespace"`
	} `json:"kubernetes.io"`
}

func decodeUnverifiedSAClaims(token string) (unverifiedSAClaims, bool) {
	if len(token) > maxJWTTokenBytes {
		return unverifiedSAClaims{}, false
	}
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

// MatchesToken reports whether token claims to be a workspace ServiceAccount token.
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

// VerifyIfMatches verifies token if it targets a workspace ServiceAccount namespace.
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
	v.mu.RLock()
	negExp, negHit := v.negCache[hash]
	v.mu.RUnlock()
	if negHit && now.Before(negExp) {
		return nil, identity.ErrUnauthenticated
	}
	return v.verifyFlight.Do(hash, func() (*identity.Principal, error) {
		verifyCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultWorkspaceVerifyTimeout)
		defer cancel()
		return v.verifyUncoalesced(verifyCtx, token, hash, unverified.Exp, now)
	})
}

func (v *workspaceVerifier) getServiceAccount(ctx context.Context, ns, name string) (*corev1.ServiceAccount, error) {
	if v.lookupSA != nil {
		if sa, synced := v.lookupSA(ns, name); synced {
			if sa == nil {
				return nil, identity.ErrUnauthenticated
			}
			return sa, nil
		}
	}
	return v.cs.CoreV1().ServiceAccounts(ns).Get(ctx, name, metav1.GetOptions{})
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

	sa, err := v.getServiceAccount(ctx, saNS, saName)
	if err != nil || sa == nil || sa.DeletionTimestamp != nil {
		return nil, identity.ErrUnauthenticated
	}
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
	if strings.EqualFold(strings.TrimSpace(sa.Annotations[annAccessFrozen]), "true") {
		return nil, identity.ErrUnauthenticated
	}
	if expRaw := strings.TrimSpace(sa.Annotations[annExpiresAt]); expRaw != "" {
		exp, parseErr := time.Parse(time.RFC3339, expRaw)
		if parseErr != nil {
			return nil, identity.ErrUnauthenticated
		}
		if !now.Before(exp) {
			return nil, identity.ErrKeyExpired
		}
	}

	subject := sanitizeImpersonatedIdentifier(resolveSubjectName(sa.Name, sa.Annotations[annSubject], sa.Labels))

	if saNS == v.managersNS {
		if sa.Labels[labelIdentityTier] != "platform" {
			return nil, identity.ErrUnauthenticated
		}
		return &identity.Principal{
			User:       subject,
			KeyID:      "workspace-platform",
			AuthSource: "sa",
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

	ns, holdSuspended, err := v.resolveTenantNamespace(ctx, sa.Labels)
	if err != nil || ns == "" || identity.IsSystemNamespace(ns) {
		return nil, identity.ErrUnauthenticated
	}
	if holdSuspended {
		role = identity.RoleWorkspaceViewer
	}

	return &identity.Principal{
		User:       subject,
		KeyID:      "workspace",
		AuthSource: "sa",
		Role:       role,
		Namespaces: []string{ns},
	}, nil
}

func (v *workspaceVerifier) reviewTokenHash(ctx context.Context, token, hash string, jwtExp int64, now time.Time) (username, uid string, err error) {
	v.mu.RLock()
	cached, hit := v.cache[hash]
	negExp, negHit := v.negCache[hash]
	v.mu.RUnlock()
	if hit && now.Before(cached.expiresAt) && (cached.jwtExp == 0 || now.Unix() < cached.jwtExp) {
		return cached.username, cached.uid, nil
	}
	if negHit && now.Before(negExp) {
		return "", "", identity.ErrUnauthenticated
	}

	res, err := v.reviewFlight.Do(hash, func() (reviewResult, error) {
		v.mu.RLock()
		c2, hit2 := v.cache[hash]
		n2, neg2 := v.negCache[hash]
		v.mu.RUnlock()
		if hit2 && now.Before(c2.expiresAt) && (c2.jwtExp == 0 || now.Unix() < c2.jwtExp) {
			return reviewResult{username: c2.username, uid: c2.uid}, nil
		}
		if neg2 && now.Before(n2) {
			return reviewResult{}, identity.ErrUnauthenticated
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
			v.recordNegativeReview(hash, now)
			return reviewResult{}, identity.ErrUnauthenticated
		}

		v.mu.Lock()
		delete(v.negCache, hash)
		if len(v.cache) >= maxTokenReviewCacheEntries {
			evicted := 0
			for k, entry := range v.cache {
				if !now.Before(entry.expiresAt) {
					delete(v.cache, k)
					evicted++
				}
			}
			// Sample-evict a small batch rather than wiping all 4,096 tokens at once.
			if evicted == 0 {
				for k := range v.cache {
					delete(v.cache, k)
					evicted++
					if evicted >= 64 {
						break
					}
				}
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

func (v *workspaceVerifier) recordNegativeReview(hash string, now time.Time) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.negCache) >= maxNegativeTokenEntries {
		evicted := 0
		for k, exp := range v.negCache {
			if !now.Before(exp) {
				delete(v.negCache, k)
				evicted++
			}
		}
		if evicted == 0 {
			for k := range v.negCache {
				delete(v.negCache, k)
				evicted++
				if evicted >= 64 {
					break
				}
			}
		}
	}
	v.negCache[hash] = now.Add(negativeTokenReviewCacheTTL)
}

func (v *workspaceVerifier) evictToken(token string) {
	hash := identity.HashToken(token)
	v.mu.Lock()
	delete(v.cache, hash)
	v.mu.Unlock()
}

func extractWorkspaceState(ws *unstructured.Unstructured) WorkspaceState {
	wsNS := ws.GetName()
	if statusNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace"); strings.TrimSpace(statusNS) != "" {
		wsNS = strings.TrimSpace(statusNS)
	} else if specNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace"); strings.TrimSpace(specNS) != "" {
		wsNS = strings.TrimSpace(specNS)
	}
	suspended, _, _ := unstructured.NestedBool(ws.Object, "spec", "suspend")
	policy, _, _ := unstructured.NestedString(ws.Object, "spec", "suspendPolicy")
	return WorkspaceState{
		Namespace:    wsNS,
		Suspended:    suspended,
		HoldAndDrain: suspended && strings.EqualFold(strings.TrimSpace(policy), "HoldAndDrain"),
		Deleting:     ws.GetDeletionTimestamp() != nil,
	}
}

func (v *workspaceVerifier) resolveTenantNamespace(ctx context.Context, labels map[string]string) (ns string, holdSuspended bool, err error) {
	accessNS := strings.TrimSpace(labels[labelAccessNamespace])
	wsName := strings.TrimSpace(labels[labelWorkspaceName])

	if wsName != "" {
		var st WorkspaceState
		var ok bool
		if v.lookupWSByName != nil {
			if cached, found, synced := v.lookupWSByName(wsName); synced {
				if !found || cached.Deleting {
					return "", false, identity.ErrUnauthenticated
				}
				st, ok = cached, true
			}
		}
		if !ok && v.dyn != nil {
			ws, getErr := v.dyn.Resource(gvrWorkspaces).Get(ctx, wsName, metav1.GetOptions{})
			if getErr != nil || ws == nil || ws.GetDeletionTimestamp() != nil {
				return "", false, identity.ErrUnauthenticated
			}
			st, ok = extractWorkspaceState(ws), true
		}
		if ok {
			if st.HoldAndDrain {
				return "", false, identity.ErrUnauthenticated
			}
			if accessNS != "" && accessNS != st.Namespace {
				return "", false, identity.ErrUnauthenticated
			}
			return st.Namespace, st.Suspended, nil
		}
	}

	if accessNS != "" {
		// Even when workspace.scclabs.dev/name is absent (e.g. wsn-<ns>-* accounts),
		// verify whether a Workspace CR governs accessNS so Hold/HoldAndDrain
		// suspension cannot be bypassed.
		if v.lookupWSByTarget != nil {
			if cached, found, synced := v.lookupWSByTarget(accessNS); synced && found {
				if cached.Deleting || cached.HoldAndDrain {
					return "", false, identity.ErrUnauthenticated
				}
				return accessNS, cached.Suspended, nil
			}
		} else if v.dyn != nil {
			if ws, getErr := v.dyn.Resource(gvrWorkspaces).Get(ctx, accessNS, metav1.GetOptions{}); getErr == nil && ws != nil {
				st := extractWorkspaceState(ws)
				if st.Deleting || st.HoldAndDrain {
					return "", false, identity.ErrUnauthenticated
				}
				if st.Namespace == accessNS {
					return accessNS, st.Suspended, nil
				}
			} else if getErr != nil && !apierrors.IsNotFound(getErr) {
				return "", false, identity.ErrUnauthenticated
			}
		}
		return accessNS, false, nil
	}
	if wsName != "" {
		return wsName, false, nil
	}
	return "", false, identity.ErrUnauthenticated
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
	case "runner", "edit":
		return identity.RoleWorkspaceMember, true
	case "view":
		return identity.RoleWorkspaceViewer, true
	default:
		return "", false
	}
}
