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
	"net/http"
	"net/http/httptest"
	"sync"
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
)

func TestWorkspaceVerifySingleflightCoalescesConcurrentTokenReviews(t *testing.T) {
	now := time.Now().Add(time.Hour).Unix()
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsn-team-a-bob",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-bob-sf"),
			Labels: map[string]string{
				labelManagedBy:       "workspace",
				labelIdentityTier:    "tenant",
				labelOwnerKind:       "NamespaceAccess",
				labelAccessNamespace: "team-a",
				labelAccessRole:      "runner",
			},
			Annotations: map[string]string{annSubject: "bob"},
		},
	}
	cs := k8sfake.NewClientset(sa)
	tok := makeSAToken(t, "workspace-accounts", "wsn-team-a-bob", now)

	var reviewCalls atomic.Int32
	gate := make(chan struct{})
	cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		reviewCalls.Add(1)
		<-gate
		tr := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
		tr.Status = authenticationv1.TokenReviewStatus{
			Authenticated: true,
			User: authenticationv1.UserInfo{
				Username: "system:serviceaccount:workspace-accounts:wsn-team-a-bob",
				UID:      "uid-bob-sf",
			},
		}
		return true, tr, nil
	})

	naObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "NamespaceAccess",
			"metadata":   map[string]any{"name": "team-a"},
			"spec": map[string]any{
				"subjects": []any{map[string]any{"name": "bob", "role": "runner"}},
			},
		},
	}
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), naObj)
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

	const workers = 16
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Go(func() {
			req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
			req.Header.Set("Authorization", "Bearer "+tok)
			_, authErr := st.Authenticate(req)
			errs <- authErr
		})
	}
	// Let callers reach the singleflight barrier, then release the reactor once.
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)

	for authErr := range errs {
		if authErr != nil {
			t.Fatalf("concurrent Verify failed: %v", authErr)
		}
	}
	if got := reviewCalls.Load(); got != 1 {
		t.Fatalf("expected 1 coalesced TokenReview call across %d workers, got %d", workers, got)
	}
}

func BenchmarkWorkspaceVerify_Cached(b *testing.B) {
	now := time.Now().Add(time.Hour).Unix()
	sa := &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "wsn-team-a-bob",
			Namespace: "workspace-accounts",
			UID:       types.UID("uid-bob-bench"),
			Labels: map[string]string{
				labelManagedBy:       "workspace",
				labelIdentityTier:    "tenant",
				labelOwnerKind:       "NamespaceAccess",
				labelAccessNamespace: "team-a",
				labelAccessRole:      "runner",
			},
			Annotations: map[string]string{annSubject: "bob"},
		},
	}
	cs := k8sfake.NewClientset(sa)
	tok := makeSAToken(&testing.T{}, "workspace-accounts", "wsn-team-a-bob", now)
	cs.PrependReactor("create", "tokenreviews", func(action k8stesting.Action) (bool, runtime.Object, error) {
		tr := action.(k8stesting.CreateAction).GetObject().(*authenticationv1.TokenReview)
		tr.Status = authenticationv1.TokenReviewStatus{
			Authenticated: true,
			User: authenticationv1.UserInfo{
				Username: "system:serviceaccount:workspace-accounts:wsn-team-a-bob",
				UID:      "uid-bob-bench",
			},
		}
		return true, tr, nil
	})
	naObj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "NamespaceAccess",
			"metadata":   map[string]any{"name": "team-a"},
			"spec": map[string]any{
				"subjects": []any{map[string]any{"name": "bob", "role": "runner"}},
			},
		},
	}
	dyn := dynamicfake.NewSimpleDynamicClient(runtime.NewScheme(), naObj)
	st, err := New(&Options{
		Workspace: &WorkspaceAuthOptions{
			Clientset: cs,
			Dynamic:   dyn,
			CacheTTL:  time.Minute,
		},
	})
	if err != nil {
		b.Fatal(err)
	}
	req := httptest.NewRequestWithContext(b.Context(), http.MethodGet, "/v1/whoami", http.NoBody)
	req.Header.Set("Authorization", "Bearer "+tok)
	if _, err := st.Authenticate(req); err != nil {
		b.Fatal(err)
	}

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := st.Authenticate(req); err != nil {
			b.Fatal(err)
		}
	}
}
