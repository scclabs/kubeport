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
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/sandbox/pkg/sandboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Conditions the sandbox module owns.
const (
	condPoolReady     = "PoolReady"
	condPoolFull      = "PoolFull"
	condSandboxReady  = "SandboxReady"
	condClaimBound    = "Bound"
	condClaimExpiring = "ExpiresSoon"
)

// RequeuePool re-examines a pool periodically so warm capacity is restored
// after a node drain even when nothing else changed.
const RequeuePool = 30 * time.Second

// PoolReconciler keeps a SandboxPool at its declared capacity.
//
// The pool is a level-triggered controller over a set of Sandboxes it owns:
// it never records "how many to create next" anywhere except the objects
// themselves, so a lost status patch cannot double-create.
type PoolReconciler struct {
	client.Client
	// Now is injectable so the tests can age claims without sleeping.
	Now func() time.Time
}

// SetupWithManager registers the pool controller.
func (r *PoolReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Now == nil {
		r.Now = time.Now
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&sandboxv1alpha1.SandboxPool{}).
		Owns(&sandboxv1alpha1.Sandbox{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.poolsForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.poolsForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.poolsForInstanceType)).
		Named("sandboxpool").
		Complete(r)
}

func (r *PoolReconciler) poolsForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	var list sandboxv1alpha1.SandboxPoolList
	if err := r.List(ctx, &list, client.InNamespace(wellknown.WorkspaceNamespace(obj.GetName()))); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *PoolReconciler) poolsForResourcePool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list sandboxv1alpha1.SandboxPoolList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if list.Items[i].Spec.ResourcePool == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return reqs
}

func (r *PoolReconciler) poolsForInstanceType(ctx context.Context, obj client.Object) []reconcile.Request {
	var list sandboxv1alpha1.SandboxPoolList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		if list.Items[i].Spec.InstanceType == obj.GetName() {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
		}
	}
	return reqs
}

// Reconcile sizes the pool.
func (r *PoolReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pool sandboxv1alpha1.SandboxPool
	if err := r.Get(ctx, req.NamespacedName, &pool); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := pool.DeepCopy()

	ns := pool.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&pool, pool.Spec.Workspace); err != nil {
		setPoolCondition(&pool, metav1.ConditionFalse, "InvalidWorkspace", err.Error())
		pool.Status.Phase = wellknown.PhaseFailed
		return ctrl.Result{}, r.writePoolStatus(ctx, &pool, base)
	}
	if !pool.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &pool)
	}

	if kubeutil.AddFinalizer(&pool, wellknown.FinalizerSandbox) {
		if err := r.Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add sandboxpool finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// An unknown flavor is a user error, not something to guess at: creating
	// an unconstrained sandbox would silently escape the tenant's quota.
	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: pool.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			setPoolCondition(&pool, metav1.ConditionFalse, "InstanceTypeNotFound",
				"instance type "+pool.Spec.InstanceType+" does not exist")
			pool.Status.Phase = wellknown.PhaseFailed
			return ctrl.Result{RequeueAfter: time.Minute}, r.writePoolStatus(ctx, &pool, base)
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype %s: %w", pool.Spec.InstanceType, err)
	}

	var wsPtr *workspacev1alpha1.Workspace
	if pool.Spec.Workspace != "" {
		var ws workspacev1alpha1.Workspace
		if wsErr := r.Get(ctx, client.ObjectKey{Name: pool.Spec.Workspace}, &ws); wsErr == nil {
			wsPtr = &ws
		} else if !apierrors.IsNotFound(wsErr) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", pool.Spec.Workspace, wsErr)
		}
	}
	if pool.Spec.ResourcePool != "" {
		var rp workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: pool.Spec.ResourcePool}, &rp); err != nil {
			if apierrors.IsNotFound(err) {
				setPoolCondition(&pool, metav1.ConditionFalse, "ResourcePoolNotFound",
					"resource pool "+pool.Spec.ResourcePool+" does not exist")
				pool.Status.Phase = wellknown.PhaseFailed
				return ctrl.Result{RequeueAfter: RequeuePool}, r.writePoolStatus(ctx, &pool, base)
			}
			return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", pool.Spec.ResourcePool, err)
		}
		if err := kubeutil.ValidatePoolAccess(wsPtr, &rp, wellknown.WorkloadSandbox); err != nil {
			setPoolCondition(&pool, metav1.ConditionFalse, "ResourcePoolDenied", err.Error())
			pool.Status.Phase = wellknown.PhaseFailed
			return ctrl.Result{RequeueAfter: RequeuePool}, r.writePoolStatus(ctx, &pool, base)
		}
	}

	wsSuspended := wsPtr != nil && wsPtr.Spec.Suspend
	if wsSuspended {
		if kubeutil.ApplyAnnotation(&pool, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended) {
			if err := r.Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("mark sandboxpool workspace-suspended: %w", err)
			}
			base = pool.DeepCopy()
		}
	} else if pool.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended {
		if kubeutil.RemoveAnnotation(&pool, wellknown.AnnotationDiagnosisCode) {
			if err := r.Patch(ctx, &pool, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("clear sandboxpool workspace-suspended annotation: %w", err)
			}
			base = pool.DeepCopy()
		}
	}

	list, err := sandboxesOf(ctx, r.Client, ns, pool.Name)
	if err != nil {
		return ctrl.Result{}, err
	}

	// Reap failed unclaimed sandboxes before sizing so crashed warm pods are
	// replaced cleanly with a short backoff.
	if reaped, err := r.reapFailedWarm(ctx, ns, list); err != nil {
		return ctrl.Result{}, err
	} else if reaped > 0 {
		return ctrl.Result{RequeueAfter: 5 * time.Second}, nil
	}

	templateHash := sandboxpack.TemplateHash(&pool)
	// Refresh idle warm sandboxes whose template hash drifted after a pool spec
	// update (e.g., new image, flavor, or runtime class). Claimed sandboxes are
	// never touched so in-flight sessions are preserved.
	if refreshed, err := r.refreshStaleWarm(ctx, ns, list, templateHash); err != nil {
		return ctrl.Result{}, err
	} else if refreshed > 0 {
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	active := activeSandboxes(list)
	warm, claimed := classify(&pool, active)

	// Target: warm pool full plus one slot per outstanding claim. Capping at
	// maxPoolSize is what makes a request queue rather than overrun the host.
	// When the owning Workspace is suspended, shrink warm targets to 0.
	target := int(pool.Spec.WarmPoolSize) + claimed
	if wsSuspended {
		target = claimed
	}
	if target > int(pool.Spec.MaxPoolSize) {
		target = int(pool.Spec.MaxPoolSize)
	}

	created := 0
	for len(active) < target {
		seq := nextSequence(&pool, list)
		sbx := &sandboxv1alpha1.Sandbox{ObjectMeta: metav1.ObjectMeta{
			Name:        sandboxpack.SandboxName(pool.Name, seq),
			Namespace:   ns,
			Labels:      sandboxpack.PoolLabels(pool.Name),
			Annotations: map[string]string{wellknown.AnnotationTemplateHash: templateHash},
		}}
		sbx.Spec = sandboxv1alpha1.SandboxSpec{Pool: pool.Name, Workspace: pool.Spec.Workspace}
		if err := controllerutil.SetControllerReference(&pool, sbx, r.Scheme()); err != nil {
			return ctrl.Result{}, fmt.Errorf("own sandbox: %w", err)
		}
		if err := r.Create(ctx, sbx); err != nil {
			if apierrors.IsAlreadyExists(err) {
				// A previous reconcile created it and the cache has not caught
				// up; record the name in list/active so the next iteration picks
				// a new sequence instead of spinning on the same name.
				list = append(list, *sbx)
				active = append(active, *sbx)
				created++
				continue
			}
			setPoolCondition(&pool, metav1.ConditionFalse, "SandboxCreateFailed", err.Error())
			return ctrl.Result{}, r.writePoolStatus(ctx, &pool, base)
		}
		list = append(list, *sbx)
		active = append(active, *sbx)
		created++
	}

	// Shrink from the highest sequence down: warm sandboxes are
	// indistinguishable, but keeping the oldest ones makes `kpctl` output and
	// dashboards stable while a pool is resizing.
	// Only active (non-terminating, non-releasing) sandboxes count toward excess
	// so terminating sandboxes never cause live warm capacity to be over-pruned.
	pruned := 0
	if excess := len(active) - target; excess > 0 {
		pruned, err = r.prune(ctx, &pool, ns, active, excess)
		if err != nil {
			return ctrl.Result{}, err
		}
	}

	warmCount := max(warm+created-pruned, 0)
	pool.Status.Warm = int32(warmCount)
	pool.Status.Claimed = int32(claimed)
	pool.Status.Total = pool.Status.Warm + pool.Status.Claimed
	if wsSuspended {
		pool.Status.Phase = wellknown.PhasePaused
	} else {
		pool.Status.Phase = phaseFor(pool.Status.Warm, pool.Status.Claimed)
	}
	pool.Status.ObservedGeneration = pool.Generation

	readyCond := metav1.ConditionTrue
	reason := "CapacityReady"
	msg := fmt.Sprintf("%d warm, %d claimed of %d max", pool.Status.Warm, pool.Status.Claimed, pool.Spec.MaxPoolSize)
	if pool.Status.Warm < pool.Spec.WarmPoolSize {
		reason = "Warming"
		msg = fmt.Sprintf("warming %d/%d idle sandboxes", pool.Status.Warm, pool.Spec.WarmPoolSize)
	}
	if pool.Status.Total >= pool.Spec.MaxPoolSize {
		reason = "AtCapacity"
		kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
			Type: condPoolFull, Status: metav1.ConditionTrue, Reason: "MaxPoolSizeReached",
			Message: msg, ObservedGeneration: pool.Generation,
		})
	} else {
		kubeutil.RemoveCondition(&pool.Status.Conditions, condPoolFull)
	}
	if unenforced := sandboxpack.UnenforcedAllowlist(pool.Spec.EgressAllowlist); unenforced > 0 {
		msg += fmt.Sprintf("; %d egress allowlist entries are DNS globs NetworkPolicy cannot enforce", unenforced)
	}
	setPoolCondition(&pool, readyCond, reason, msg)

	if err := r.writePoolStatus(ctx, &pool, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{RequeueAfter: RequeuePool}, nil
}

// activeSandboxes returns the subset of list that is neither terminating nor
// releasing.
func activeSandboxes(list []sandboxv1alpha1.Sandbox) []sandboxv1alpha1.Sandbox {
	out := make([]sandboxv1alpha1.Sandbox, 0, len(list))
	for i := range list {
		sbx := &list[i]
		if !sbx.DeletionTimestamp.IsZero() || sbx.Status.Phase == sandboxpack.PhaseReleasing {
			continue
		}
		out = append(out, *sbx)
	}
	return out
}

// classify splits the pool's sandboxes into warm and claimed.
//
// A sandbox whose claim vanished still counts as claimed until its own
// reconciler notices; counting it warm would let the pool over-provision and
// then hand out an object another reconciler is about to release.
func classify(pool *sandboxv1alpha1.SandboxPool, list []sandboxv1alpha1.Sandbox) (warm, claimed int) {
	for i := range list {
		sbx := &list[i]
		if !sbx.DeletionTimestamp.IsZero() || sbx.Status.Phase == sandboxpack.PhaseReleasing {
			continue
		}
		// The annotation counts as a claim even when status.claimRef has not
		// landed yet: a sandbox spawned for a claim is created with the
		// annotation and bound by a status patch one round trip later, and
		// counting it warm in that window is what makes the pool prune it.
		if sbx.Status.ClaimRef == "" && sbx.Annotations[wellknown.AnnotationClaimRef] == "" &&
			sbx.Status.Phase != sandboxpack.PhaseClaimed {
			if sbx.Status.Phase != wellknown.PhaseFailed {
				warm++
			}
			continue
		}
		claimed++
	}
	_ = pool
	return warm, claimed
}

// reapFailedWarm deletes unclaimed sandboxes in PhaseFailed so the pool can
// replace them with healthy warm slots.
func (r *PoolReconciler) reapFailedWarm(ctx context.Context, ns string, list []sandboxv1alpha1.Sandbox) (int, error) {
	reaped := 0
	for i := range list {
		sbx := &list[i]
		if !sbx.DeletionTimestamp.IsZero() || sbx.Status.Phase != wellknown.PhaseFailed {
			continue
		}
		if sbx.Status.ClaimRef != "" || sbx.Annotations[wellknown.AnnotationClaimRef] != "" {
			continue
		}
		live := &sandboxv1alpha1.Sandbox{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sbx.Name}, live); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return reaped, fmt.Errorf("re-read failed sandbox %s: %w", sbx.Name, err)
		}
		if live.Status.ClaimRef != "" || live.Annotations[wellknown.AnnotationClaimRef] != "" || live.Status.Phase != wellknown.PhaseFailed {
			continue
		}
		if err := r.Delete(ctx, live); err != nil && !apierrors.IsNotFound(err) {
			return reaped, fmt.Errorf("reap failed sandbox %s: %w", sbx.Name, err)
		}
		reaped++
	}
	return reaped, nil
}

// nextSequence returns the first unused suffix, so a pruned number is reused
// instead of the counter drifting upward forever.
func nextSequence(pool *sandboxv1alpha1.SandboxPool, list []sandboxv1alpha1.Sandbox) int32 {
	used := make(map[int32]struct{}, len(list))
	var highest int32
	for i := range list {
		seq := sandboxpack.ParseSequence(list[i].Name, pool.Name)
		used[seq] = struct{}{}
		if seq > highest {
			highest = seq
		}
	}
	for seq := int32(1); seq <= highest; seq++ {
		if _, ok := used[seq]; !ok {
			return seq
		}
	}
	return highest + 1
}

// prune deletes up to n unclaimed sandboxes, evicting unready slots before
// ready PhaseWarm ones and ordering by highest numeric sequence down.
func (r *PoolReconciler) prune(ctx context.Context, pool *sandboxv1alpha1.SandboxPool, ns string, list []sandboxv1alpha1.Sandbox, n int) (int, error) {
	sorted := make([]sandboxv1alpha1.Sandbox, len(list))
	copy(sorted, list)
	sort.Slice(sorted, func(i, j int) bool {
		iWarm := sorted[i].Status.Phase == sandboxpack.PhaseWarm
		jWarm := sorted[j].Status.Phase == sandboxpack.PhaseWarm
		if iWarm != jWarm {
			return !iWarm
		}
		si := sandboxpack.ParseSequence(sorted[i].Name, pool.Name)
		sj := sandboxpack.ParseSequence(sorted[j].Name, pool.Name)
		if si != sj {
			return si > sj
		}
		return sorted[i].Name > sorted[j].Name
	})
	deleted := 0
	for i := 0; i < len(sorted) && deleted < n; i++ {
		name := sorted[i].Name
		if !sorted[i].DeletionTimestamp.IsZero() {
			continue
		}
		live := &sandboxv1alpha1.Sandbox{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, live); err != nil {
			if apierrors.IsNotFound(err) {
				deleted++
				continue
			}
			return deleted, fmt.Errorf("re-read sandbox %s: %w", name, err)
		}
		if live.Status.ClaimRef != "" || live.Status.Phase == sandboxpack.PhaseClaimed ||
			live.Annotations[wellknown.AnnotationClaimRef] != "" {
			continue
		}
		if err := r.Delete(ctx, live); err != nil && !apierrors.IsNotFound(err) {
			return deleted, fmt.Errorf("prune sandbox %s: %w", name, err)
		}
		deleted++
	}
	return deleted, nil
}

// refreshStaleWarm deletes idle warm sandboxes whose template hash annotation
// is non-empty and differs from wantHash, so pool spec updates roll through the
// warm pool without disturbing claimed sandboxes.
func (r *PoolReconciler) refreshStaleWarm(ctx context.Context, ns string, list []sandboxv1alpha1.Sandbox, wantHash string) (int, error) {
	refreshed := 0
	for i := range list {
		sbx := &list[i]
		if !sbx.DeletionTimestamp.IsZero() {
			continue
		}
		if sbx.Status.ClaimRef != "" || sbx.Status.Phase == sandboxpack.PhaseClaimed ||
			sbx.Annotations[wellknown.AnnotationClaimRef] != "" {
			continue
		}
		gotHash := sbx.Annotations[wellknown.AnnotationTemplateHash]
		if gotHash == "" || gotHash == wantHash {
			continue
		}
		live := &sandboxv1alpha1.Sandbox{}
		if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sbx.Name}, live); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return refreshed, fmt.Errorf("re-read sandbox %s: %w", sbx.Name, err)
		}
		if live.Status.ClaimRef != "" || live.Status.Phase == sandboxpack.PhaseClaimed ||
			live.Annotations[wellknown.AnnotationClaimRef] != "" {
			continue
		}
		if err := r.Delete(ctx, live); err != nil && !apierrors.IsNotFound(err) {
			return refreshed, fmt.Errorf("refresh stale warm sandbox %s: %w", sbx.Name, err)
		}
		refreshed++
	}
	return refreshed, nil
}

// finalize leaves the owned sandboxes to garbage collection: they all carry a
// controller reference to the pool, so removing the finalizer here is enough.
func (r *PoolReconciler) finalize(ctx context.Context, pool *sandboxv1alpha1.SandboxPool) error {
	if !kubeutil.HasFinalizer(pool, wellknown.FinalizerSandbox) {
		return nil
	}
	base := pool.DeepCopy()
	kubeutil.RemoveFinalizer(pool, wellknown.FinalizerSandbox)
	if err := r.Patch(ctx, pool, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("remove sandbox pool finalizer: %w", err)
	}
	return nil
}

// sandboxesOf lists the pool's sandboxes in its namespace.
func sandboxesOf(ctx context.Context, c client.Client, ns, pool string) ([]sandboxv1alpha1.Sandbox, error) {
	var list sandboxv1alpha1.SandboxList
	if err := c.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels(sandboxpack.PoolLabels(pool))); err != nil {
		return nil, fmt.Errorf("list sandboxes in %s: %w", ns, err)
	}
	return list.Items, nil
}

func phaseFor(warm, claimed int32) string {
	switch {
	case claimed > 0:
		return wellknown.PhaseRunning
	case warm > 0:
		return wellknown.PhaseRunning
	default:
		return wellknown.PhaseStarting
	}
}

func setPoolCondition(pool *sandboxv1alpha1.SandboxPool, status metav1.ConditionStatus, reason, msg string) {
	kubeutil.SetCondition(&pool.Status.Conditions, &metav1.Condition{
		Type: condPoolReady, Status: status, Reason: reason, Message: msg, ObservedGeneration: pool.Generation,
	})
}

func (r *PoolReconciler) writePoolStatus(ctx context.Context, pool, base *sandboxv1alpha1.SandboxPool) error {
	pool.Status.ObservedGeneration = pool.Generation
	if err := r.Status().Patch(ctx, pool, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sandboxpool status: %w", err)
	}
	return nil
}
