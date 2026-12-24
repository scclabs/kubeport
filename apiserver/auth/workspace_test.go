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
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	dynamicfake "k8s.io/client-go/dynamic/fake"
	k8sfake "k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"

	"github.com/scclabs/kubeport/pkg/identity"
)

func makeSAToken(t *testing.T, saNS, saName string, exp int64) string {
	t.Helper()
	hdr, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	pay, _ := json.Marshal(map[string]any{
		"sub": "system:serviceaccount:" + saNS + ":" + saName,
		"exp": exp,
		"kubernetes.io": map[string]any{
			"namespace": saNS,
			"serviceaccount": map[string]any{
				"name": saName,
			},
		},
	})
	return base64.RawURLEncoding.EncodeToString(hdr) + "." +
		base64.RawURLEncoding.EncodeToString(pay) + ".fakesig"
}

func TestWorkspaceTokenReviewAuthentication(t *testing.T) {
	now := time.Now().Add(time.Hour).Unix()

	platformSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsm-ops",
			Namespace: "workspace-managers",
			UID:       types.UID("uid-platform-1"),
			Labels: map[string]string{
				labelManagedBy:    "workspace",
				labelIdentityTier: "platform",
			},
			Annotations: map[string]string{
				annSubject: "ops",
			},
		},
	}
	adminSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsa-team-a-alice",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-alice-1"),
			Labels: map[string]string{
				labelManagedBy:       "workspace",
				labelIdentityTier:    "tenant",
				labelAccessNamespace: "team-a",
				labelAccessRole:      "admin",
			},
			Annotations: map[string]string{
				annSubject: "alice",
			},
		},
	}
	runnerSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsa-team-a-bob",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-bob-1"),
			Labels: map[string]string{
				labelManagedBy:       "workspace",
				labelIdentityTier:    "tenant",
				labelAccessNamespace: "team-a",
				labelAccessRole:      "runner",
			},
			Annotations: map[string]string{
				annSubject: "bob",
			},
		},
	}
	viewSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsa-team-a-eve",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-eve-1"),
			Labels: map[string]string{
				labelManagedBy:       "workspace",
				labelIdentityTier:    "tenant",
				labelAccessNamespace: "team-a",
				labelAccessRole:      "view",
			},
			Annotations: map[string]string{
				annSubject: "eve",
			},
		},
	}
	imperativeSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsa-ml-lab-carol",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-carol-1"),
			Labels: map[string]string{
				labelManagedBy:     "workspace",
				labelIdentityTier:  "tenant",
				labelWorkspaceName: "ml-lab",
				labelAccessRole:    "runner",
			},
			Annotations: map[string]string{
				annSubject: "carol",
			},
		},
	}
	unmanagedSA := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "rogue",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-rogue"),
		},
	}

	cs := k8sfake.NewSimpleClientset(platformSA, adminSA, runnerSA, viewSA, imperativeSA, unmanagedSA)
	tokPlatform := makeSAToken(t, "workspace-managers", "wsm-ops", now)
	tokAdmin := makeSAToken(t, "workspace-accounts", "wsa-team-a-alice", now)
	tokRunner := makeSAToken(t, "workspace-accounts", "wsa-team-a-bob", now)
	tokViewer := makeSAToken(t, "workspace-accounts", "wsa-team-a-eve", now)
	tokImperative := makeSAToken(t, "workspace-accounts", "wsa-ml-lab-carol", now)
	tokRogue := makeSAToken(t, "workspace-accounts", "rogue", now)
	tokKubeSystem := makeSAToken(t, "kube-system", "default", now)

	tokenMap := map[string]authenticationv1.UserInfo{
		tokPlatform:   {Username: "system:serviceaccount:workspace-managers:wsm-ops", UID: "uid-platform-1"},
		tokAdmin:      {Username: "system:serviceaccount:workspace-accounts:wsa-team-a-alice", UID: "uid-alice-1"},
		tokRunner:     {Username: "system:serviceaccount:workspace-accounts:wsa-team-a-bob", UID: "uid-bob-1"},
		tokViewer:     {Username: "system:serviceaccount:workspace-accounts:wsa-team-a-eve", UID: "uid-eve-1"},
		tokImperative: {Username: "system:serviceaccount:workspace-accounts:wsa-ml-lab-carol", UID: "uid-carol-1"},
		tokRogue:      {Username: "system:serviceaccount:workspace-accounts:rogue", UID: "uid-rogue"},
	}

	var reviewCalls atomic.Int32
	cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		reviewCalls.Add(1)
		tr := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
		if info, ok := tokenMap[tr.Spec.Token]; ok {
			tr.Status = authenticationv1.TokenReviewStatus{
				Authenticated: true,
				User:          info,
			}
		} else {
			tr.Status = authenticationv1.TokenReviewStatus{Authenticated: false}
		}
		return true, tr, nil
	})

	scheme := runtime.NewScheme()
	wsObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata":   map[string]any{"name": "ml-lab"},
			"spec":       map[string]any{"namespace": "ns-ml-lab"},
			"status":     map[string]any{"namespace": "ns-ml-lab"},
		},
	}
	dyn := dynamicfake.NewSimpleDynamicClient(scheme, wsObj)

	st, err := New(&Options{
		Workspace: &WorkspaceAuthOptions{
			Clientset: cs,
			Dynamic:   dyn,
			CacheTTL:  time.Minute,
		},
	})
	if err != nil {
		t.Fatalf("New workspace auth store: %v", err)
	}

	authReq := func(tok string) (*identity.Principal, error) {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		return st.Authenticate(req)
	}

	// Empty request fails closed (401).
	if _, err := authReq(""); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("empty token err = %v, want ErrUnauthenticated", err)
	}

	// Tier-1 platform manager -> cluster-admin.
	pPlatform, err := authReq(tokPlatform)
	if err != nil || !pPlatform.IsClusterAdmin() || pPlatform.User != "ops" {
		t.Fatalf("platform principal = %+v, err = %v", pPlatform, err)
	}

	// Tier-2 native SA admin -> workspace-admin on team-a.
	pAdmin, err := authReq(tokAdmin)
	if err != nil || !pAdmin.IsWorkspaceAdmin("team-a") || pAdmin.IsClusterAdmin() || pAdmin.User != "alice" {
		t.Fatalf("admin principal = %+v, err = %v", pAdmin, err)
	}

	// Tier-2 native SA runner -> workspace-member on team-a; second call hits TokenReview cache.
	before := reviewCalls.Load()
	pRunner, err := authReq(tokRunner)
	if err != nil || pRunner.EffectiveRole() != identity.RoleWorkspaceMember || !pRunner.CanWriteNamespace("team-a") {
		t.Fatalf("runner principal = %+v, err = %v", pRunner, err)
	}
	if _, err := authReq(tokRunner); err != nil {
		t.Fatalf("cached runner auth failed: %v", err)
	}
	if got := reviewCalls.Load() - before; got != 1 {
		t.Fatalf("TokenReview calls = %d, want 1 (cached)", got)
	}

	// Rotating SA UID (`kubectl ws access revoke`) invalidates cached token immediately!
	rotatedBob := runnerSA.DeepCopy()
	rotatedBob.UID = types.UID("uid-bob-rotated-2")
	if _, err := cs.CoreV1().ServiceAccounts("workspace-accounts").Update(t.Context(), rotatedBob, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := authReq(tokRunner); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("expected revoked UID token to fail, got err = %v", err)
	}

	// Tier-2 native SA view -> workspace-viewer (read-only).
	pViewer, err := authReq(tokViewer)
	if err != nil || pViewer.EffectiveRole() != identity.RoleWorkspaceViewer || pViewer.CanWriteNamespace("team-a") || !pViewer.AllowsNamespace("team-a") {
		t.Fatalf("viewer principal = %+v, err = %v", pViewer, err)
	}

	// Workspace-owned account resolves status.namespace from Workspace CR and respects Workspace suspend.
	pImp, err := authReq(tokImperative)
	if err != nil || !pImp.AllowsNamespace("ns-ml-lab") || pImp.User != "carol" {
		t.Fatalf("imperative workspace principal = %+v, err = %v", pImp, err)
	}

	// Suspending the SA via workspace.scclabs.dev/suspended blocks token immediately.
	suspendedAlice := adminSA.DeepCopy()
	suspendedAlice.Annotations[annSuspended] = "true"
	if _, err := cs.CoreV1().ServiceAccounts("workspace-accounts").Update(t.Context(), suspendedAlice, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := authReq(tokAdmin); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("suspended SA should fail, got err = %v", err)
	}

	// Freezing access via workspace.scclabs.dev/access-frozen or expiring via expires-at blocks token immediately.
	frozenEve := viewSA.DeepCopy()
	frozenEve.Annotations[annAccessFrozen] = "true"
	if _, err := cs.CoreV1().ServiceAccounts("workspace-accounts").Update(t.Context(), frozenEve, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := authReq(tokViewer); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("access-frozen SA should fail, got err = %v", err)
	}
	expiredEve := viewSA.DeepCopy()
	expiredEve.Annotations[annExpiresAt] = time.Now().Add(-time.Minute).UTC().Format(time.RFC3339)
	if _, err := cs.CoreV1().ServiceAccounts("workspace-accounts").Update(t.Context(), expiredEve, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := authReq(tokViewer); !errors.Is(err, identity.ErrKeyExpired) {
		t.Fatalf("expired SA should return ErrKeyExpired, got err = %v", err)
	}

	// Suspending the owning Workspace CR with Hold (default) downgrades tenant
	// access to read-only so running workloads can still be triaged/inspected.
	wsSuspended := wsObj.DeepCopy()
	_ = unstructured.SetNestedField(wsSuspended.Object, true, "spec", "suspend")
	if _, err := dyn.Resource(gvrWorkspaces).Update(t.Context(), wsSuspended, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	pHold, err := authReq(tokImperative)
	if err != nil {
		t.Fatalf("Hold-suspended Workspace should allow read-only triage, got err = %v", err)
	}
	if pHold.EffectiveRole() != identity.RoleWorkspaceViewer || pHold.CanWriteNamespace("ns-ml-lab") || !pHold.AllowsNamespace("ns-ml-lab") {
		t.Fatalf("Hold-suspended Workspace must downgrade caller to workspace-viewer, got %+v", pHold)
	}

	// Upgrading suspendPolicy to HoldAndDrain rejects tenant tokens completely.
	wsDrained := wsSuspended.DeepCopy()
	_ = unstructured.SetNestedField(wsDrained.Object, "HoldAndDrain", "spec", "suspendPolicy")
	if _, err := dyn.Resource(gvrWorkspaces).Update(t.Context(), wsDrained, metav1.UpdateOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := authReq(tokImperative); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("HoldAndDrain-suspended Workspace should reject token, got err = %v", err)
	}

	// Unmanaged SA in workspace-accounts and SA in kube-system must fail closed.
	if _, err := authReq(tokRogue); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("unmanaged SA err = %v, want ErrUnauthenticated", err)
	}
	callsBeforeKubeSys := reviewCalls.Load()
	if _, err := authReq(tokKubeSystem); !errors.Is(err, identity.ErrUnauthenticated) {
		t.Fatalf("kube-system SA err = %v, want ErrUnauthenticated", err)
	}
	if reviewCalls.Load() != callsBeforeKubeSys {
		t.Fatal("non-workspace SA namespace must never trigger a TokenReview")
	}
}

func TestWorkspaceVerifyDetachesCancelledCallerContext(t *testing.T) {
	now := time.Now().Add(time.Hour).Unix()
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsa-team-a-bob",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-bob-detach"),
			Labels: map[string]string{
				labelManagedBy:       "workspace",
				labelIdentityTier:    "tenant",
				labelAccessNamespace: "team-a",
				labelAccessRole:      "runner",
			},
			Annotations: map[string]string{annSubject: "bob"},
		},
	}
	cs := k8sfake.NewClientset(sa)
	tok := makeSAToken(t, "workspace-accounts", "wsa-team-a-bob", now)

	entered := make(chan struct{})
	release := make(chan struct{})
	cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		select {
		case <-entered:
		default:
			close(entered)
		}
		<-release
		tr := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
		tr.Status = authenticationv1.TokenReviewStatus{
			Authenticated: true,
			User: authenticationv1.UserInfo{
				Username: "system:serviceaccount:workspace-accounts:wsa-team-a-bob",
				UID:      "uid-bob-detach",
			},
		}
		return true, tr, nil
	})

	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme())
	st, err := New(&Options{
		Workspace: &WorkspaceAuthOptions{
			Clientset: cs,
			Dynamic:   dyn,
			CacheTTL:  time.Minute,
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx1, cancel1 := context.WithCancel(t.Context())
	defer cancel1()
	errCh1 := make(chan error, 1)
	go func() {
		req := httptest.NewRequestWithContext(ctx1, http.MethodGet, "/v1/whoami", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		_, err := st.Authenticate(req)
		errCh1 <- err
	}()

	<-entered
	errCh2 := make(chan error, 1)
	go func() {
		req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+tok)
		_, err := st.Authenticate(req)
		errCh2 <- err
	}()
	time.Sleep(20 * time.Millisecond)

	cancel1()
	close(release)

	if err := <-errCh2; err != nil {
		t.Fatalf("coalesced caller 2 failed after caller 1 cancelled: %v", err)
	}
	<-errCh1
}
