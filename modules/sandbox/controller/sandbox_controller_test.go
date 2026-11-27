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

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/intstr"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	apischeme "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/sandbox/pkg/sandboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := apischeme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestSandboxPackHardeningAndDefaultSizeLimit(t *testing.T) {
	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxPoolSpec{Workspace: "acme", Image: "python:3.12"},
	}
	sbx := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "p-0001", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxSpec{Pool: "p", Workspace: "acme"},
	}
	pod := sandboxpack.PodWithPool(sbx, pool, nil, &workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"}, nil)

	if pod.Spec.SecurityContext == nil || pod.Spec.SecurityContext.SeccompProfile == nil ||
		pod.Spec.SecurityContext.SeccompProfile.Type != corev1.SeccompProfileTypeRuntimeDefault {
		t.Fatalf("missing RuntimeDefault seccomp profile: %+v", pod.Spec.SecurityContext)
	}
	sc := pod.Spec.Containers[0].SecurityContext
	if sc == nil || sc.AllowPrivilegeEscalation == nil || *sc.AllowPrivilegeEscalation {
		t.Fatalf("AllowPrivilegeEscalation must be false: %+v", sc)
	}
	if sc.Capabilities == nil || len(sc.Capabilities.Drop) != 1 || sc.Capabilities.Drop[0] != "ALL" {
		t.Fatalf("Capabilities.Drop must be ALL: %+v", sc.Capabilities)
	}
	for _, v := range pod.Spec.Volumes {
		if v.Name == "workdir" {
			if v.EmptyDir == nil || v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.String() != sandboxpack.DefaultWorkDirSizeLimit {
				t.Fatalf("default workdir SizeLimit = %v, want %s", v.EmptyDir.SizeLimit, sandboxpack.DefaultWorkDirSizeLimit)
			}
		}
	}
}

func TestSandboxClaimWaitPolicyReleasedEarlyReturnFinalizerAndExpiresAtPatch(t *testing.T) {
	scheme := testScheme(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "eval", Namespace: "acme", UID: types.UID("uid-pool")},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:         "acme",
			Image:             "python:3.12",
			WarmPoolSize:      1,
			MaxPoolSize:       1,
			InstanceType:      "2c4g",
			DefaultTTLSeconds: 600,
		},
	}
	// Existing sandbox is occupied so pool is at MaxPoolSize=1.
	busy := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "eval-0001",
			Namespace: "acme",
			Labels:    sandboxpack.PoolLabels("eval"),
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseClaimed, ClaimRef: "other"},
	}

	// 1. Immediate WaitPolicy fails immediately when pool is exhausted.
	immClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "imm", Namespace: "acme", CreationTimestamp: metav1.NewTime(now)},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "acme", WaitPolicy: "Immediate"},
	}
	// 2. WaitForWarm queues within timeout, then fails after ClaimQueueTimeout.
	waitClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "wait", Namespace: "acme", CreationTimestamp: metav1.NewTime(now.Add(-ClaimQueueTimeout - time.Second))},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "acme", WaitPolicy: "WaitForWarm"},
	}
	// 3. Released claim (via TTL, Spec.Released=false) must NOT re-bind.
	releasedClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "rel", Namespace: "acme", Finalizers: []string{wellknown.FinalizerSandbox}},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "acme", Released: false},
		Status:     sandboxv1alpha1.SandboxClaimStatus{Phase: sandboxpack.ClaimPhaseReleased},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(pool, busy, immClaim, waitClaim, releasedClaim).
		WithStatusSubresource(pool, busy, immClaim, waitClaim, releasedClaim).
		Build()
	r := &ClaimReconciler{Client: c, Now: func() time.Time { return now }}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(immClaim)}); err != nil {
		t.Fatal(err)
	}
	var gotImm sandboxv1alpha1.SandboxClaim
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(immClaim), &gotImm); err != nil {
		t.Fatal(err)
	}
	if gotImm.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("Immediate claim phase = %q, want Failed", gotImm.Status.Phase)
	}
	if !kubeutil.HasFinalizer(&gotImm, wellknown.FinalizerSandbox) {
		t.Fatal("SandboxClaim must carry sandbox finalizer")
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(waitClaim)}); err != nil {
		t.Fatal(err)
	}
	var gotWait sandboxv1alpha1.SandboxClaim
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(waitClaim), &gotWait); err != nil {
		t.Fatal(err)
	}
	if gotWait.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("timed-out WaitForWarm claim phase = %q, want Failed", gotWait.Status.Phase)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(releasedClaim)}); err != nil {
		t.Fatal(err)
	}
	var gotRel sandboxv1alpha1.SandboxClaim
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(releasedClaim), &gotRel); err != nil {
		t.Fatal(err)
	}
	if gotRel.Status.Phase != sandboxpack.ClaimPhaseReleased || gotRel.Status.SandboxName != "" {
		t.Fatalf("Released claim re-bound: phase=%q sandbox=%q", gotRel.Status.Phase, gotRel.Status.SandboxName)
	}

	// 4. Bound claim without ExpiresAt persists ExpiresAt onto the Sandbox (not a no-op patch).
	boundClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "other", Namespace: "acme", Finalizers: []string{wellknown.FinalizerSandbox}},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "acme"},
		Status:     sandboxv1alpha1.SandboxClaimStatus{Phase: sandboxpack.ClaimPhaseBound, SandboxName: "eval-0001"},
	}
	if err := c.Create(context.Background(), boundClaim); err != nil {
		t.Fatal(err)
	}
	boundClaim.Status = sandboxv1alpha1.SandboxClaimStatus{Phase: sandboxpack.ClaimPhaseBound, SandboxName: "eval-0001"}
	if err := c.Status().Update(context.Background(), boundClaim); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(boundClaim)}); err != nil {
		t.Fatal(err)
	}
	var gotSbx sandboxv1alpha1.Sandbox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(busy), &gotSbx); err != nil {
		t.Fatal(err)
	}
	if gotSbx.Status.ExpiresAt == nil {
		t.Fatal("ExpiresAt patch on Sandbox was a no-op; expected non-nil ExpiresAt")
	}

	// 5. Deleting a bound claim releases/deletes its sandbox and removes the finalizer.
	if err := c.Delete(context.Background(), boundClaim); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(boundClaim)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(busy), &gotSbx); !apierrors.IsNotFound(err) {
		t.Fatalf("bound sandbox should be deleted when claim is deleted, got err=%v", err)
	}
}

func TestSandboxClaimSkipsStaleTemplateAndNonWarmSandboxes(t *testing.T) {
	scheme := testScheme(t)
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)

	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "eval", Namespace: "acme", UID: types.UID("uid-pool")},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:    "acme",
			Image:        "python:3.13",
			WarmPoolSize: 2,
			MaxPoolSize:  2,
			InstanceType: "2c4g",
		},
	}
	staleWarm := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "eval-0001",
			Namespace:   "acme",
			Labels:      sandboxpack.PoolLabels("eval"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: "stale-hash"},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseWarm},
	}
	unready := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "eval-0002",
			Namespace:   "acme",
			Labels:      sandboxpack.PoolLabels("eval"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: sandboxpack.TemplateHash(pool)},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: ""},
	}
	claim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "c1", Namespace: "acme", CreationTimestamp: metav1.NewTime(now)},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "acme", WaitPolicy: "Immediate"},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(pool, staleWarm, unready, claim).
		WithStatusSubresource(pool, staleWarm, unready, claim).
		Build()
	r := &ClaimReconciler{Client: c, Now: func() time.Time { return now }}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(claim)}); err != nil {
		t.Fatal(err)
	}
	var got sandboxv1alpha1.SandboxClaim
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(claim), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.SandboxName != "" {
		t.Fatalf("claim should not bind stale or non-Warm sandbox, bound %q", got.Status.SandboxName)
	}
}

func TestPoolReconcilerReapsFailedWarmAndAvoidsOverPruningTerminating(t *testing.T) {
	scheme := testScheme(t)
	now := metav1.NewTime(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))

	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "eval",
			Namespace:  "acme",
			UID:        types.UID("uid-pool"),
			Finalizers: []string{wellknown.FinalizerSandbox},
		},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:    "acme",
			Image:        "python:3.12",
			WarmPoolSize: 2,
			MaxPoolSize:  4,
			InstanceType: "2c4g",
		},
	}
	hash := sandboxpack.TemplateHash(pool)

	// Two healthy warm sandboxes + one terminating sandbox (total 3 in list, 2 active).
	// Pool must NOT over-prune the live warm sandboxes!
	live1 := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name: "eval-0001", Namespace: "acme",
			Labels:      sandboxpack.PoolLabels("eval"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: hash},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseWarm},
	}
	live2 := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name: "eval-0002", Namespace: "acme",
			Labels:      sandboxpack.PoolLabels("eval"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: hash},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseWarm},
	}
	terminating := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name: "eval-0003", Namespace: "acme",
			Labels:            sandboxpack.PoolLabels("eval"),
			DeletionTimestamp: &now,
			Finalizers:        []string{wellknown.FinalizerSandbox},
		},
		Spec: sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(it, pool, live1, live2, terminating).
		WithStatusSubresource(pool, live1, live2, terminating).
		Build()
	r := &PoolReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}); err != nil {
		t.Fatal(err)
	}
	// Both live warm sandboxes must still exist.
	for _, name := range []string{"eval-0001", "eval-0002"} {
		if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: name}, &sandboxv1alpha1.Sandbox{}); err != nil {
			t.Fatalf("live warm sandbox %s was over-pruned: %v", name, err)
		}
	}

	// Now mark eval-0002 Failed and verify PoolReconciler reaps it.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(live2), live2); err != nil {
		t.Fatal(err)
	}
	live2.Status.Phase = wellknown.PhaseFailed
	if err := c.Status().Update(context.Background(), live2); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(live2), &sandboxv1alpha1.Sandbox{}); !apierrors.IsNotFound(err) {
		t.Fatalf("failed warm sandbox eval-0002 should have been reaped, err=%v", err)
	}
}

func TestSandboxReconcilerEmptyWorkspaceAndEqualEgress(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "eval", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxPoolSpec{Workspace: "acme", Image: "python:3.12", InstanceType: "2c4g", MaxPoolSize: 2},
	}
	// Sandbox omits Spec.Workspace; reconciler should find pool in sbx.Namespace instead of deleting sbx.
	sbx := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "eval-0001", Namespace: "acme", UID: types.UID("uid-sbx"), Finalizers: []string{wellknown.FinalizerSandbox}},
		Spec:       sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: ""},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, pool, sbx).WithStatusSubresource(sbx).Build()
	r := &SandboxReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(sbx)}); err != nil {
		t.Fatalf("Reconcile sandbox with empty Spec.Workspace: %v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: sandboxpack.PodName(sbx)}, &corev1.Pod{}); err != nil {
		t.Fatalf("sandbox pod not created when Spec.Workspace was empty: %v", err)
	}

	// equalEgress must detect port differences.
	tcp := corev1.ProtocolTCP
	p80 := intstr.FromInt32(80)
	p443 := intstr.FromInt32(443)
	a := &networkingv1.NetworkPolicySpec{
		Egress: []networkingv1.NetworkPolicyEgressRule{{Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &p80}}}},
	}
	b := &networkingv1.NetworkPolicySpec{
		Egress: []networkingv1.NetworkPolicyEgressRule{{Ports: []networkingv1.NetworkPolicyPort{{Protocol: &tcp, Port: &p443}}}},
	}
	if equalEgress(a, b) {
		t.Fatal("equalEgress ignored port differences")
	}
}

func TestSandboxPoolResourcePoolValidationNumericPruneAndClaimAdoption(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}

	// 1. Missing ResourcePool -> SandboxPool marks Failed (ResourcePoolNotFound) instead of spawning sandboxes.
	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-sbx", Namespace: "acme", Finalizers: []string{wellknown.FinalizerSandbox}},
		Spec:       sandboxv1alpha1.SandboxPoolSpec{Workspace: "acme", Image: "python:3.12", InstanceType: "2c4g", ResourcePool: "missing", WarmPoolSize: 1, MaxPoolSize: 2},
	}
	// 2. Claim with mismatched workspace fails InvalidWorkspace without touching target namespace.
	spoofClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "spoof", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "victim"},
	}
	// 3. Existing pool-0009 (Ready) & pool-0010 (Ready) -> numeric prune removes pool-0010, NOT pool-0009!
	resizePool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "eval", Namespace: "acme", Finalizers: []string{wellknown.FinalizerSandbox}},
		Spec:       sandboxv1alpha1.SandboxPoolSpec{Workspace: "acme", Image: "python:3.12", InstanceType: "2c4g", WarmPoolSize: 1, MaxPoolSize: 2},
	}
	hash := sandboxpack.TemplateHash(resizePool)
	s9 := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name: "eval-0009", Namespace: "acme", Labels: sandboxpack.PoolLabels("eval"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: hash},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseWarm},
	}
	s10 := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name: "eval-0010", Namespace: "acme", Labels: sandboxpack.PoolLabels("eval"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: hash},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseWarm},
	}
	// 4. Sandbox already carrying ClaimRef=recover-claim must be adopted by recoverClaim.
	sAdopt := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Name: "eval-0002", Namespace: "acme", Labels: sandboxpack.PoolLabels("eval")},
		Spec:       sandboxv1alpha1.SandboxSpec{Pool: "eval", Workspace: "acme"},
		Status:     sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseClaimed, ClaimRef: "recover-claim"},
	}
	recoverClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "recover-claim", Namespace: "acme", Finalizers: []string{wellknown.FinalizerSandbox}},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Pool: "eval", Workspace: "acme"},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(it, pool, spoofClaim, resizePool, s9, s10, sAdopt, recoverClaim).
		WithStatusSubresource(pool, spoofClaim, resizePool, s9, s10, sAdopt, recoverClaim).
		Build()
	pr := &PoolReconciler{Client: c}
	cr := &ClaimReconciler{Client: c, Now: func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }}

	if _, err := pr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pool)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(pool), pool)
	if pool.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("missing ResourcePool pool phase = %q, want Failed", pool.Status.Phase)
	}

	if _, err := cr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spoofClaim)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(spoofClaim), spoofClaim)
	if spoofClaim.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("spoofClaim phase = %q, want Failed", spoofClaim.Status.Phase)
	}

	if _, err := pr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(resizePool)}); err != nil {
		t.Fatal(err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(s10), &sandboxv1alpha1.Sandbox{}); !apierrors.IsNotFound(err) {
		t.Fatalf("numeric prune should have deleted eval-0010, got err=%v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(s9), &sandboxv1alpha1.Sandbox{}); err != nil {
		t.Fatalf("numeric prune must keep eval-0009, got err=%v", err)
	}

	if _, err := cr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(recoverClaim)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(recoverClaim), recoverClaim)
	if recoverClaim.Status.SandboxName != "eval-0002" {
		t.Fatalf("recoverClaim failed to adopt eval-0002: %q", recoverClaim.Status.SandboxName)
	}
}

func TestClaimWithCustomRuntimeSkipsWarmReuseAndSpawnExhaustionFails(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{ObjectMeta: metav1.ObjectMeta{Name: "cpu-s"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"}}
	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Name: "p", Namespace: "acme"},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:    "acme",
			ResourcePool: "rp",
			InstanceType: "cpu-s",
			Image:        "python:3.12",
			WarmPoolSize: 1,
			MaxPoolSize:  4,
		},
	}
	warm := &sandboxv1alpha1.Sandbox{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "p-0001",
			Namespace:   "acme",
			Labels:      sandboxpack.PoolLabels("p"),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: sandboxpack.TemplateHash(pool)},
		},
		Spec:   sandboxv1alpha1.SandboxSpec{Pool: "p", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxStatus{Phase: sandboxpack.PhaseWarm},
	}
	cmdClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "cmd-claim", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Workspace: "acme", Pool: "p", Command: []string{"python3", "-m", "http.server"}},
	}
	envClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "env-claim", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Workspace: "acme", Pool: "p", Env: map[string]string{"FOO": "bar"}},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(it, pool, warm, cmdClaim, envClaim).
		WithStatusSubresource(pool, warm, cmdClaim, envClaim).
		Build()
	cr := &ClaimReconciler{Client: c, Now: func() time.Time { return time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC) }}

	if _, err := cr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(cmdClaim)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(cmdClaim), cmdClaim)
	if cmdClaim.Status.SandboxName == "p-0001" || cmdClaim.Status.SandboxName == "" {
		t.Fatalf("custom Command claim must spawn new sandbox instead of reusing warm p-0001, got %q", cmdClaim.Status.SandboxName)
	}

	if _, err := cr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(envClaim)}); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(envClaim), envClaim)
	if envClaim.Status.SandboxName == "p-0001" || envClaim.Status.SandboxName == "" {
		t.Fatalf("custom Env claim must spawn new sandbox instead of reusing warm p-0001, got %q", envClaim.Status.SandboxName)
	}

	// Verify spawn returns an error rather than claiming a nonexistent object when all Create attempts collide.
	exhaustClaim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "exhaust-claim", Namespace: "acme"},
		Spec:       sandboxv1alpha1.SandboxClaimSpec{Workspace: "acme", Pool: "p"},
	}
	collideClient := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(it, pool, exhaustClaim).
		WithStatusSubresource(pool, exhaustClaim).
		WithInterceptorFuncs(interceptor.Funcs{
			Create: func(ctx context.Context, cl client.WithWatch, obj client.Object, opts ...client.CreateOption) error {
				if _, ok := obj.(*sandboxv1alpha1.Sandbox); ok {
					return apierrors.NewAlreadyExists(schema.GroupResource{Group: "sandbox.scclabs.dev", Resource: "sandboxes"}, obj.GetName())
				}
				return cl.Create(ctx, obj, opts...)
			},
		}).
		Build()
	crCollide := &ClaimReconciler{Client: collideClient, Now: cr.Now}
	if _, err := crCollide.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(exhaustClaim)}); err == nil {
		t.Fatal("expected error when spawn exhausts maxSeqAttempts on AlreadyExists")
	}
}
