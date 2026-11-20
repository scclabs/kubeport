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
	"fmt"
	"sort"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/sandbox/pkg/sandboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ClaimQueueTimeout bounds how long an unbound claim waits before it is
// reported Failed. A claim nothing can ever serve is worse than an error: an
// agent that blocks forever cannot retry or fall back.
const ClaimQueueTimeout = 3 * time.Minute

// RequeueClaim is how often a bound claim re-checks its sandbox. The TTL
// reaper rides on this interval, so it also bounds how late a release fires.
const RequeueClaim = 20 * time.Second

// ClaimReconciler binds SandboxClaims to sandboxes.
//
// Binding is a compare-and-set on the Sandbox: the claim writes its name into
// status.claimRef only if that field is empty, and reads it back to confirm it
// won. Two agents claiming at once therefore cannot both believe they hold the
// same sandbox — which matters more than speed, because the sandbox has no
// per-tenant boundary inside it.
type ClaimReconciler struct {
	client.Client
	Now func() time.Time
}

// SetupWithManager registers the claim controller.
func (r *ClaimReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Now == nil {
		r.Now = time.Now
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&sandboxv1alpha1.SandboxClaim{}).
		Owns(&sandboxv1alpha1.Sandbox{}).
		Named("sandboxclaim").
		Complete(r)
}

// Reconcile binds, renews or releases one claim.
func (r *ClaimReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var sc sandboxv1alpha1.SandboxClaim
	if err := r.Get(ctx, req.NamespacedName, &sc); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := sc.DeepCopy()
	now := r.Now()
	ns := wellknown.WorkspaceNamespace(sc.Spec.Workspace)

	if !sc.DeletionTimestamp.IsZero() {
		// Deleting a claim returns its sandbox to the pool rather than
		// destroying it: the pool then decides whether the capacity is still
		// wanted, which is the same decision it makes for any warm slot.
		if sc.Status.SandboxName != "" {
			if err := r.release(ctx, ns, sc.Status.SandboxName); err != nil {
				return ctrl.Result{}, err
			}
		}
		return ctrl.Result{}, nil
	}

	// Explicit release comes before TTL: the caller asked, so the sandbox is
	// recyclable immediately even if its deadline has not arrived.
	if sc.Spec.Released {
		if err := r.releaseSession(ctx, &sc, ns); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, r.writeClaimStatus(ctx, &sc, base)
	}

	var pool sandboxv1alpha1.SandboxPool
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sc.Spec.Pool}, &pool); err != nil {
		if apierrors.IsNotFound(err) {
			r.setClaimState(&sc, wellknown.PhaseFailed, "PoolNotFound", "sandbox pool "+sc.Spec.Pool+" does not exist in "+ns)
			return ctrl.Result{}, r.writeClaimStatus(ctx, &sc, base)
		}
		return ctrl.Result{}, fmt.Errorf("get sandboxpool %s: %w", sc.Spec.Pool, err)
	}

	// TTL is enforced here rather than on the sandbox so the claim is the
	// single source of truth for "who may still use this".
	if sandboxpack.Expired(sc.Status.ExpiresAt, now) {
		if err := r.releaseSession(ctx, &sc, ns); err != nil {
			return ctrl.Result{}, err
		}
		if err := r.writeClaimStatus(ctx, &sc, base); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{}, nil
	}

	if sc.Status.SandboxName == "" {
		bound, err := r.bind(ctx, &sc, &pool, ns, now)
		if err != nil {
			return ctrl.Result{}, err
		}
		if !bound {
			if age := now.Sub(sc.CreationTimestamp.Time); age > ClaimQueueTimeout && sc.Spec.WaitPolicy != "WaitForWarm" {
				r.setClaimState(&sc, wellknown.PhaseFailed, "PoolExhausted",
					fmt.Sprintf("no sandbox became available within %s", ClaimQueueTimeout))
				return ctrl.Result{}, r.writeClaimStatus(ctx, &sc, base)
			}
			r.setClaimState(&sc, wellknown.PhasePending, "AwaitingSandbox", "queued for a warm sandbox in pool "+sc.Spec.Pool)
			return ctrl.Result{RequeueAfter: time.Second}, r.writeClaimStatus(ctx, &sc, base)
		}
	}

	// Bound: project the sandbox's state onto the claim.
	var sbx sandboxv1alpha1.Sandbox
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sc.Status.SandboxName}, &sbx); err != nil {
		if apierrors.IsNotFound(err) {
			// The sandbox vanished (pool pruned, node drained). Rebinding is
			// the right answer: an agent would rather get a fresh sandbox than
			// a permanently broken claim.
			sc.Status.SandboxName = ""
			sc.Status.Phase = wellknown.PhasePending
			sc.Status.ExpiresAt = nil
			return ctrl.Result{RequeueAfter: time.Second}, r.writeClaimStatus(ctx, &sc, base)
		}
		return ctrl.Result{}, fmt.Errorf("get bound sandbox %s: %w", sc.Status.SandboxName, err)
	}

	sc.Status.ExecEndpoint = sandboxpack.ExecEndpoint(&sc)
	sc.Status.UploadEndpoint = sandboxpack.UploadEndpoint(&sc)
	if sc.Status.ExpiresAt == nil {
		if deadline, ok := sandboxpack.TTLLimit(&sc, &pool, now); ok {
			t := metav1.NewTime(deadline)
			sc.Status.ExpiresAt = &t
			sbx.Status.ExpiresAt = &t
			if sbx.Status.ClaimedAt == nil {
				at := metav1.NewTime(now)
				sbx.Status.ClaimedAt = &at
			}
			if err := r.Status().Patch(ctx, &sbx, client.MergeFrom(sbx.DeepCopy())); err != nil && !apierrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("patch sandbox expiry: %w", err)
			}
		}
	}

	switch sbx.Status.Phase {
	case wellknown.PhaseFailed:
		r.setClaimState(&sc, wellknown.PhaseFailed, "SandboxFailed", "the sandbox backing this claim failed")
		if err := r.release(ctx, ns, sbx.Name); err != nil {
			return ctrl.Result{}, err
		}
	case sandboxpack.PhaseWarm, sandboxpack.PhaseClaimed, wellknown.PhaseRunning:
		r.setClaimState(&sc, sandboxpack.ClaimPhaseBound, "SandboxBound", "sandbox "+sbx.Name+" is ready")
	default:
		// Starting: the sandbox is launching its first container. The claim
		// is already bound, so report Bound with a message rather than
		// inventing a Pending state it cannot leave on its own.
		r.setClaimState(&sc, sandboxpack.ClaimPhaseBound, "SandboxStarting", "sandbox "+sbx.Name+" is starting")
	}

	requeue := RequeueClaim
	if sc.Status.ExpiresAt != nil {
		if d := time.Until(sc.Status.ExpiresAt.Time); d > 0 && d < requeue {
			requeue = d
		}
	}
	return ctrl.Result{RequeueAfter: requeue}, r.writeClaimStatus(ctx, &sc, base)
}

// bind attaches the claim to a warm sandbox, creating one under maxPoolSize if
// no warm sandbox exists and the policy allows waiting.
//
// Returns false when nothing was available this pass.
func (r *ClaimReconciler) bind(ctx context.Context, sc *sandboxv1alpha1.SandboxClaim, pool *sandboxv1alpha1.SandboxPool, ns string, now time.Time) (bool, error) {
	list, err := sandboxesOf(ctx, r.Client, ns, pool.Name)
	if err != nil {
		return false, err
	}
	// Oldest first: sequence order is creation order, and draining a warm pool
	// least-recently-created first keeps the newest sandboxes warm.
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })

	// Claim a warm sandbox with a compare-and-set on status.claimRef.
	for i := range list {
		sbx := &list[i]
		if !sbx.DeletionTimestamp.IsZero() || sbx.Status.Phase == wellknown.PhaseFailed {
			continue
		}
		// An annotation is enough to disqualify a candidate: a sandbox another
		// claim spawned is unclaimed in status for one round trip, and its
		// phase is still empty, which is exactly the shape of a warm slot.
		if sbx.Status.ClaimRef != "" || sbx.Status.Phase == sandboxpack.PhaseClaimed ||
			sbx.Status.Phase == sandboxpack.PhaseReleasing ||
			sbx.Annotations[wellknown.AnnotationClaimRef] != "" {
			continue
		}
		if sbx.Status.Phase != sandboxpack.PhaseWarm && sbx.Status.Phase != "" {
			// Still starting; not yet a usable warm slot.
			continue
		}
		won, err := r.tryClaim(ctx, sc, sbx, now)
		if err != nil {
			return false, err
		}
		if won {
			return true, nil
		}
	}

	// No warm slot. Under maxPoolSize the claim may create one; at the cap it
	// queues, and the caller decides how long that is allowed to last.
	if len(list) >= int(pool.Spec.MaxPoolSize) {
		return false, nil
	}
	return r.spawn(ctx, sc, pool, ns, list, now)
}

// tryClaim is the compare-and-set. It returns true only if this claim won.
func (r *ClaimReconciler) tryClaim(ctx context.Context, sc *sandboxv1alpha1.SandboxClaim, sbx *sandboxv1alpha1.Sandbox, now time.Time) (bool, error) {
	base := sbx.DeepCopy()
	sbx.Status.ClaimRef = sc.Name
	sbx.Status.Phase = sandboxpack.PhaseClaimed
	t := metav1.NewTime(now)
	sbx.Status.ClaimedAt = &t
	if deadline, ok := sandboxpack.TTLLimit(sc, &sandboxv1alpha1.SandboxPool{ObjectMeta: metav1.ObjectMeta{Name: sbx.Spec.Pool}}, now); ok && sc.Spec.TTLSeconds > 0 {
		d := metav1.NewTime(deadline)
		sbx.Status.ExpiresAt = &d
	}
	if err := r.Status().Patch(ctx, sbx, client.MergeFrom(base)); err != nil {
		if apierrors.IsConflict(err) {
			return false, nil
		}
		return false, fmt.Errorf("patch sandbox %s claimRef: %w", sbx.Name, err)
	}

	// Read back: a merge patch on status is not an atomic compare-and-set, so
	// whoever wrote last wins. Only that writer may proceed.
	var check sandboxv1alpha1.Sandbox
	if err := r.Get(ctx, client.ObjectKeyFromObject(sbx), &check); err != nil {
		return false, client.IgnoreNotFound(err)
	}
	if check.Status.ClaimRef != sc.Name {
		return false, nil
	}

	sc.Status.SandboxName = sbx.Name
	sc.Status.Phase = sandboxpack.ClaimPhaseBound
	// The deadline lives on the claim even when the pool sets it, so the
	// reaper needs no second read.
	if sc.Status.ExpiresAt == nil && check.Status.ExpiresAt != nil {
		sc.Status.ExpiresAt = check.Status.ExpiresAt
	}
	return true, nil
}

// spawn creates a new sandbox for the claim and binds it directly.
//
// Creating at claim time rather than asking the pool to do it keeps ownership
// clear: the sandbox is owned by the pool (so the pool reaps it) but is never
// warm, so no other claim can observe it as available.
func (r *ClaimReconciler) spawn(ctx context.Context, sc *sandboxv1alpha1.SandboxClaim, pool *sandboxv1alpha1.SandboxPool, ns string, list []sandboxv1alpha1.Sandbox, now time.Time) (bool, error) {
	sbx := &sandboxv1alpha1.Sandbox{ObjectMeta: metav1.ObjectMeta{
		Name:      sandboxpack.SandboxName(pool.Name, nextSequence(pool, list)),
		Namespace: ns,
		Labels:    sandboxpack.PoolLabels(pool.Name),
		// The claim is announced in metadata at creation, not only in the
		// status patch below: the pool reconciles on its own schedule and a
		// sandbox it reads as unclaimed is capacity it will prune.
		Annotations: map[string]string{wellknown.AnnotationClaimRef: sc.Name},
	}}
	sbx.Spec = sandboxv1alpha1.SandboxSpec{Pool: pool.Name, Workspace: sc.Spec.Workspace}
	// Owned by the pool, not the claim: the pool is what reaps sandboxes it
	// no longer needs, and a claim may be deleted while its sandbox is still
	// being torn down.
	if err := controllerutil.SetControllerReference(pool, sbx, r.Scheme()); err != nil {
		return false, fmt.Errorf("own sandbox: %w", err)
	}
	if err := r.Create(ctx, sbx); err != nil {
		if apierrors.IsAlreadyExists(err) {
			return false, nil
		}
		return false, fmt.Errorf("create sandbox %s/%s: %w", ns, sbx.Name, err)
	}

	// Status is a subresource, so anything staged on the object before Create
	// is dropped by the API server. Writing the binding only in memory made
	// the sandbox born unclaimed: warm as far as the pool's count was
	// concerned, so its very next pass pruned the sandbox out from under the
	// claim that had just spawned it. The binding goes through the status
	// subresource instead, exactly as tryClaim writes it on a warm sandbox.
	base := sbx.DeepCopy()
	sbx.Status.ClaimRef = sc.Name
	sbx.Status.Phase = sandboxpack.PhaseClaimed
	t := metav1.NewTime(now)
	sbx.Status.ClaimedAt = &t
	if deadline, ok := sandboxpack.TTLLimit(sc, pool, now); ok {
		d := metav1.NewTime(deadline)
		sbx.Status.ExpiresAt = &d
		sc.Status.ExpiresAt = &d
	}
	if err := r.Status().Patch(ctx, sbx, client.MergeFrom(base)); err != nil {
		// The sandbox exists but carries no owner: deleting it is the pool's
		// job, and it will, because an unclaimed sandbox is capacity the pool
		// did not ask for. The claim retries and spawns another.
		return false, fmt.Errorf("bind spawned sandbox %s: %w", sbx.Name, err)
	}
	sc.Status.SandboxName = sbx.Name
	sc.Status.Phase = sandboxpack.ClaimPhaseBound
	return true, nil
}

// releaseSession marks the bound sandbox releasing and empties the claim's
// binding, so the next reconcile finds it Released.
func (r *ClaimReconciler) releaseSession(ctx context.Context, sc *sandboxv1alpha1.SandboxClaim, ns string) error {
	if sc.Status.SandboxName != "" {
		if err := r.release(ctx, ns, sc.Status.SandboxName); err != nil {
			return err
		}
	}
	reason := "Released"
	msg := "released by request"
	if sandboxpack.Expired(sc.Status.ExpiresAt, r.Now()) {
		reason = "TTLExpired"
		msg = "released because the claim TTL elapsed"
	}
	sc.Status.SandboxName = ""
	sc.Status.ExecEndpoint = ""
	sc.Status.UploadEndpoint = ""
	sc.Status.ExpiresAt = nil
	sc.Status.Phase = sandboxpack.ClaimPhaseReleased
	kubeutil.SetCondition(&sc.Status.Conditions, &metav1.Condition{
		Type: condClaimBound, Status: metav1.ConditionFalse, Reason: reason,
		Message: msg, ObservedGeneration: sc.Generation,
	})
	return nil
}

// release returns a sandbox to the pool.
//
// The pod is deleted first. That is what actually reclaims the memory a
// tenant was billed for; leaving it running while the sandbox reads Released
// would make the number in the console a lie.
func (r *ClaimReconciler) release(ctx context.Context, ns, sandbox string) error {
	var sbx sandboxv1alpha1.Sandbox
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sandbox}, &sbx); err != nil {
		return client.IgnoreNotFound(err)
	}
	base := sbx.DeepCopy()
	sbx.Status.Phase = sandboxpack.PhaseReleasing
	sbx.Status.ClaimRef = ""
	sbx.Status.ClaimedAt = nil
	sbx.Status.ExpiresAt = nil
	if err := r.Status().Patch(ctx, &sbx, client.MergeFrom(base)); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("mark sandbox %s releasing: %w", sandbox, err)
	}
	// Delete the sandbox object itself; its pod is then garbage-collected.
	// A released sandbox is not reusable — its filesystem and network state
	// belong to the previous tenant — so the pool creates a fresh one.
	if err := r.Delete(ctx, &sbx); err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete released sandbox %s: %w", sandbox, err)
	}
	return nil
}

func (r *ClaimReconciler) setClaimState(sc *sandboxv1alpha1.SandboxClaim, phase, reason, msg string) {
	sc.Status.Phase = phase
	status := metav1.ConditionFalse
	if phase == sandboxpack.ClaimPhaseBound {
		status = metav1.ConditionTrue
	}
	kubeutil.SetCondition(&sc.Status.Conditions, &metav1.Condition{
		Type: condClaimBound, Status: status, Reason: reason, Message: msg, ObservedGeneration: sc.Generation,
	})
}

func (r *ClaimReconciler) writeClaimStatus(ctx context.Context, sc, base *sandboxv1alpha1.SandboxClaim) error {
	sc.Status.ObservedGeneration = sc.Generation
	if err := r.Status().Patch(ctx, sc, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sandboxclaim status: %w", err)
	}
	return nil
}
