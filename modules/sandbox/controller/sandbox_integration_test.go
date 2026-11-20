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

//go:build integration

package controller_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	nodev1 "k8s.io/api/node/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/sandbox/controller"
	"github.com/scclabs/kubeport/modules/sandbox/pkg/sandboxpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// TestPoolWarmsAndClaimBinds is the sandbox acceptance criterion against a real
// API server: a pool fills its warm slots, a claim takes one in a single
// reconcile without touching warm capacity by hand, and releasing it returns
// the slot to the pool.
//
// The parts worth testing here rather than in the pure package are the ones
// that need a server to be true: the status subresource writes the claim's
// binding through, and the pool's refill is driven by its own watch on the
// sandboxes it owns. A fake client accepts both without either actually
// happening.
func TestPoolWarmsAndClaimBinds(t *testing.T) {
	env := testenv.Start(t)
	testenv.Manager(t, env, controller.Register)
	ctx := context.Background()

	ns := wellknown.WorkspaceNamespace("tenant-a")
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create tenant namespace: %v", err)
	}
	// The pool defaults to gvisor isolation, and pod admission refuses an
	// unknown RuntimeClass before a scheduler ever sees the pod. A real
	// cluster gets the handler from its node install; envtest has no nodes, so
	// the class object itself is what the test supplies.
	if err := env.Client.Create(ctx, &nodev1.RuntimeClass{
		ObjectMeta: metav1.ObjectMeta{Name: "gvisor"},
		Handler:    "runsc",
	}); err != nil {
		t.Fatalf("create runtimeclass gvisor: %v", err)
	}

	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	if err := env.Client.Create(ctx, it); err != nil {
		t.Fatalf("create instancetype: %v", err)
	}

	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "eval"},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:    "tenant-a",
			Image:        "busybox:1.36",
			WarmPoolSize: 2,
			MaxPoolSize:  4,
			InstanceType: "2c4g",
		},
	}
	if err := env.Client.Create(ctx, pool); err != nil {
		t.Fatalf("create pool: %v", err)
	}

	testenv.WaitFor(ctx, t, 30*time.Second, func(ctx context.Context) (bool, error) {
		var got sandboxv1alpha1.SandboxPool
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(pool), &got); err != nil {
			return false, err
		}
		return got.Status.Warm == 2 && got.Status.Total == 2, nil
	})

	claim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "run-1"},
		Spec: sandboxv1alpha1.SandboxClaimSpec{
			Pool:       "eval",
			Workspace:  "tenant-a",
			TTLSeconds: 60,
			WaitPolicy: "WaitForWarm",
		},
	}
	if err := env.Client.Create(ctx, claim); err != nil {
		t.Fatalf("create claim: %v", err)
	}

	var bound sandboxv1alpha1.SandboxClaim
	testenv.WaitFor(ctx, t, 30*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(claim), &bound); err != nil {
			return false, err
		}
		return bound.Status.Phase == sandboxpack.ClaimPhaseBound && bound.Status.SandboxName != "", nil
	})

	// The binding is visible from both ends: the claim names the sandbox, and
	// the sandbox names the claim. A one-sided write would let two claims end
	// up on one sandbox.
	var sbx sandboxv1alpha1.Sandbox
	if err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: bound.Status.SandboxName}, &sbx); err != nil {
		var list sandboxv1alpha1.SandboxList
		_ = env.Client.List(ctx, &list, client.InNamespace(ns))
		t.Fatalf("get bound sandbox %s (pool holds %s): %v", bound.Status.SandboxName, sandboxNames(list.Items), err)
	}
	// Conditions are reported with every mismatch: the phase alone says
	// "Failed" and nothing about why, and the reason is a status field the
	// user would read in the console.
	if sbx.Status.ClaimRef != "run-1" {
		t.Fatalf("sandbox %s claimRef = %q, want run-1 (%s)", sbx.Name, sbx.Status.ClaimRef, conditions(sbx.Status.Conditions))
	}
	// envtest has no kubelet, so the pod is created and never becomes ready:
	// Starting is where a bound sandbox sits here, and Claimed is the same
	// sandbox once a real cluster's kubelet reports the pod ready. Warm is the
	// one phase that must not appear — it would advertise a bound sandbox as
	// free capacity for the next claim.
	switch sbx.Status.Phase {
	case wellknown.PhaseStarting, sandboxpack.PhaseClaimed:
	case sandboxpack.PhaseWarm:
		t.Fatalf("sandbox %s is bound to %s but reports Warm (%s)", sbx.Name, bound.Name, conditions(sbx.Status.Conditions))
	default:
		t.Fatalf("sandbox %s phase = %q, want starting or claimed (%s)", sbx.Name, sbx.Status.Phase, conditions(sbx.Status.Conditions))
	}

	// Releasing returns the slot rather than destroying the pool: the claim
	// reads Released, and the pool refills back to its warm size.
	bound.Spec.Released = true
	if err := env.Client.Update(ctx, &bound); err != nil {
		t.Fatalf("release claim: %v", err)
	}
	testenv.WaitFor(ctx, t, 30*time.Second, func(ctx context.Context) (bool, error) {
		var got sandboxv1alpha1.SandboxClaim
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(claim), &got); err != nil {
			return false, err
		}
		return got.Status.Phase == sandboxpack.ClaimPhaseReleased && got.Status.SandboxName == "", nil
	})
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		var got sandboxv1alpha1.SandboxPool
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(pool), &got); err != nil {
			return false, err
		}
		return got.Status.Warm == 2 && got.Status.Claimed == 0, nil
	})
}

// TestPoolRefusesUnknownFlavor pins the failure the console cannot see: a pool
// asking for a flavor that does not exist must say Failed by name instead of
// warming unconstrained sandboxes that escape the tenant's quota.
func TestPoolRefusesUnknownFlavor(t *testing.T) {
	env := testenv.Start(t)
	testenv.Manager(t, env, controller.Register)
	ctx := context.Background()

	ns := wellknown.WorkspaceNamespace("tenant-b")
	if err := env.Client.Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}); err != nil {
		t.Fatalf("create tenant namespace: %v", err)
	}
	pool := &sandboxv1alpha1.SandboxPool{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "broken"},
		Spec: sandboxv1alpha1.SandboxPoolSpec{
			Workspace:    "tenant-b",
			Image:        "busybox:1.36",
			WarmPoolSize: 1,
			MaxPoolSize:  1,
			InstanceType: "does-not-exist",
		},
	}
	if err := env.Client.Create(ctx, pool); err != nil {
		t.Fatalf("create pool: %v", err)
	}
	testenv.WaitFor(ctx, t, 30*time.Second, func(ctx context.Context) (bool, error) {
		var got sandboxv1alpha1.SandboxPool
		if err := env.Client.Get(ctx, client.ObjectKeyFromObject(pool), &got); err != nil {
			return false, err
		}
		if got.Status.Phase != wellknown.PhaseFailed {
			return false, nil
		}
		for _, c := range got.Status.Conditions {
			if c.Reason == "InstanceTypeNotFound" {
				return true, nil
			}
		}
		return false, nil
	})

	// Nothing was created: a failed pool has no warm sandboxes to escape
	// quota with.
	var list sandboxv1alpha1.SandboxList
	if err := env.Client.List(ctx, &list, client.InNamespace(ns)); err != nil {
		t.Fatalf("list sandboxes: %v", err)
	}
	if len(list.Items) != 0 {
		t.Fatalf("failed pool created %d sandboxes, want 0", len(list.Items))
	}
}

// sandboxNames renders a list as name(phase) pairs for a failure message.
func sandboxNames(items []sandboxv1alpha1.Sandbox) string {
	parts := make([]string, 0, len(items))
	for i := range items {
		parts = append(parts, fmt.Sprintf("%s(%q)", items[i].Name, items[i].Status.Phase))
	}
	if len(parts) == 0 {
		return "nothing"
	}
	return strings.Join(parts, ", ")
}

// conditions renders status conditions as reason: message pairs.
func conditions(conds []metav1.Condition) string {
	parts := make([]string, 0, len(conds))
	for _, c := range conds {
		parts = append(parts, fmt.Sprintf("%s=%s: %s", c.Type, c.Reason, c.Message))
	}
	if len(parts) == 0 {
		return "no conditions"
	}
	return strings.Join(parts, "; ")
}
