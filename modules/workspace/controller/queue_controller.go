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
	"maps"
	"slices"
	"strings"

	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/capacity"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// QueueReconciler projects a Queue onto Kueue.
//
// Queue is the platform-shaped, tenant-facing object; Kueue is the scheduler.
// Projecting rather than exposing Kueue directly keeps the CLI schema stable
// when the scheduler changes and lets the queue carry platform concepts
// (workspace, pool, billing) that Kueue has no field for.
type QueueReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

// condProjected reports whether the Kueue pair exists.
const (
	condProjected  = "KueueProjected"
	finalizerQueue = "workspace.scclabs.dev/queue-cleanup"
)

// SetupWithManager registers the queue controller.
func (r *QueueReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.Queue{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.queuesForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.queuesForPool)).
		Watches(&workspacev1alpha1.ComputeCohort{}, handler.EnqueueRequestsFromMapFunc(r.queuesForCohort)).
		Named("queue").
		Complete(r)
}

func (r *QueueReconciler) queuesForPool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list workspacev1alpha1.QueueList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	name := obj.GetName()
	reqs := make([]reconcile.Request, 0)
	for i := range list.Items {
		q := &list.Items[i]
		if q.Spec.ResourcePool == name || slices.Contains(q.Spec.FallbackPools, name) || len(q.Spec.Flavors) > 0 {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(q)})
		}
	}
	return reqs
}

func (r *QueueReconciler) queuesForCohort(ctx context.Context, obj client.Object) []reconcile.Request {
	var list workspacev1alpha1.QueueList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	name := obj.GetName()
	reqs := make([]reconcile.Request, 0)
	for i := range list.Items {
		q := &list.Items[i]
		if q.Spec.Cohort == name || (q.Spec.Cohort == "" && (name == wellknown.DefaultComputeCohort || len(q.Spec.Flavors) > 0)) {
			reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(q)})
		}
	}
	return reqs
}

func (r *QueueReconciler) queuesForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := wellknown.WorkspaceNamespace(obj.GetName())
	var list workspacev1alpha1.QueueList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile keeps the ClusterQueue / LocalQueue pair in step with the Queue.
func (r *QueueReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var q workspacev1alpha1.Queue
	if err := r.Get(ctx, req.NamespacedName, &q); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := q.DeepCopy()

	if !q.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.cleanup(ctx, &q)
	}

	if q.Spec.Workspace != "" && wellknown.WorkspaceNamespace(q.Spec.Workspace) != q.Namespace {
		q.Status.State = "Invalid"
		kubeutil.SetCondition(&q.Status.Conditions, &metav1.Condition{
			Type:               condProjected,
			Status:             metav1.ConditionFalse,
			Reason:             "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", q.Spec.Workspace, q.Namespace),
			ObservedGeneration: q.Generation,
		})
		q.Status.ObservedGeneration = q.Generation
		return ctrl.Result{}, r.writeStatus(ctx, &q, base)
	}

	kv, kerr := tenancy.ResolveVersions(r.RESTMapper)
	if kerr != nil {
		// Kueue is optional: the platform chart may be installed with the
		// built-in scheduler instead. Record it and stop retrying rather than
		// erroring on every resync.
		q.Status.State = "Suspended"
		kubeutil.SetCondition(&q.Status.Conditions, &metav1.Condition{
			Type:               condProjected,
			Status:             metav1.ConditionFalse,
			Reason:             "KueueNotInstalled",
			Message:            kerr.Error() + "; queues are recorded but not projected",
			ObservedGeneration: q.Generation,
		})
		q.Status.ObservedGeneration = q.Generation
		return ctrl.Result{}, r.writeStatus(ctx, &q, base)
	}

	if kubeutil.AddFinalizer(&q, finalizerQueue) {
		if err := r.Patch(ctx, &q, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add queue finalizer: %w", err)
		}
		base = q.DeepCopy()
	}

	var cohorts workspacev1alpha1.ComputeCohortList
	if err := r.List(ctx, &cohorts); err != nil && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
		return ctrl.Result{}, fmt.Errorf("list computecohorts: %w", err)
	}
	cohortExists := func(name string) bool {
		for i := range cohorts.Items {
			if cohorts.Items[i].Name == name {
				return true
			}
		}
		return false
	}

	var rawCohort, cohortLabel, cohort string
	var suspended bool
	var wsPtr *workspacev1alpha1.Workspace
	wsName := q.Spec.Workspace
	if wsName == "" {
		wsName = q.Namespace
	}
	if wsName != "" {
		var ws workspacev1alpha1.Workspace
		if err := r.Get(ctx, client.ObjectKey{Name: wsName}, &ws); err == nil {
			wsPtr = &ws
			suspended = ws.Spec.Suspend
			rawCohort = ws.Spec.Cohort
		} else {
			wsPtr = &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: wsName}}
		}
	}
	if q.Spec.Cohort != "" {
		rawCohort = q.Spec.Cohort
	} else if rawCohort == "" && len(q.Spec.Flavors) > 0 && cohortExists(wellknown.DefaultComputeCohort) {
		rawCohort = wellknown.DefaultComputeCohort
	}
	if rawCohort != "" {
		cohortLabel = rawCohort
		if cohortExists(rawCohort) {
			cohort = rawCohort
		} else {
			cohort = wellknown.CohortName(rawCohort)
		}
	}

	poolNames := queuePoolOrder(&q)
	var (
		flavors      []tenancy.FlavorQuota
		hasTidal     bool
		anyAccepting bool
		anyDraining  bool
	)

	switch {
	case len(q.Spec.Flavors) > 0:
		var pools workspacev1alpha1.ResourcePoolList
		if err := r.List(ctx, &pools); err != nil && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
			return ctrl.Result{}, fmt.Errorf("list resourcepools: %w", err)
		}
		for _, fq := range q.Spec.Flavors {
			flavors = append(flavors, tenancy.FlavorQuota{
				Name:           fq.Name,
				NominalGPU:     fq.NominalQuota,
				BorrowLimitPtr: fq.BorrowLimit,
				LendingLimit:   fq.LendingLimit,
			})

			// Ensure a ResourceFlavor exists if neither ComputeCohort nor an existing RF has projected it yet.
			var curRF unstructured.Unstructured
			curRF.SetGroupVersionKind(kv.ResourceFlavor)
			if err := r.Get(ctx, client.ObjectKey{Name: fq.Name}, &curRF); apierrors.IsNotFound(err) && rawCohort == "" {
				rf := tenancy.ResourceFlavor(kv.ResourceFlavor, fq.Name, "", nil)
				if _, applyErr := r.applyUnstructured(ctx, rf); applyErr != nil {
					return ctrl.Result{}, applyErr
				}
			}

			isTidalFlavor := strings.HasSuffix(fq.Name, "-"+wellknown.ProvisioningTidal)
			matchedTidalPool := false
			for i := range pools.Items {
				p := &pools.Items[i]
				if rawCohort != "" && capacity.EffectivePoolCohort(p) != rawCohort {
					continue
				}
				prov := capacity.EffectivePoolProvisioning(p)
				if p.Name != fq.Name && capacity.PoolFlavorName(p) != fq.Name {
					continue
				}
				if kubeutil.IsTidalPool(p) && prov == wellknown.ProvisioningTidal {
					matchedTidalPool = true
					hasTidal = true
					if kubeutil.IsPoolAcceptingNewWorkloads(p) {
						anyAccepting = true
					}
					if kubeutil.PoolAvailabilityState(p) == workspacev1alpha1.ResourcePoolAvailabilityStateDraining {
						anyDraining = true
					}
				}
			}
			if !isTidalFlavor && !matchedTidalPool {
				anyAccepting = true
			}
		}
	case q.Spec.ResourcePool == "":
		rf := tenancy.ResourceFlavor(kv.ResourceFlavor, "default", "", nil)
		if _, err := r.applyUnstructured(ctx, rf); err != nil {
			return ctrl.Result{}, err
		}
		nom := q.Spec.NominalQuota
		if nom <= 0 && !strings.EqualFold(q.Spec.QueueClass, wellknown.QueueClassSpot) {
			nom = 1
		}
		flavors = append(flavors, tenancy.FlavorQuota{
			Name:        "default",
			NominalGPU:  nom,
			BorrowLimit: q.Spec.BorrowLimit,
		})
		anyAccepting = true
	default:
		for _, poolName := range poolNames {
			var pool workspacev1alpha1.ResourcePool
			err := r.Get(ctx, client.ObjectKey{Name: poolName}, &pool)
			if err != nil {
				if apierrors.IsNotFound(err) {
					// Preserve legacy behavior when the sole primary pool does not exist yet:
					// do not synthesize an unowned ResourceFlavor, but still project the ClusterQueue
					// referencing poolName when no fallback pools exist.
					if poolName == q.Spec.ResourcePool && len(q.Spec.FallbackPools) == 0 {
						nom := q.Spec.NominalQuota
						if nom <= 0 && !strings.EqualFold(q.Spec.QueueClass, wellknown.QueueClassSpot) {
							nom = 1
						}
						flavors = append(flavors, tenancy.FlavorQuota{
							Name:        poolName,
							NominalGPU:  nom,
							BorrowLimit: q.Spec.BorrowLimit,
						})
						anyAccepting = true
					}
					continue
				}
				return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", poolName, err)
			}

			if vErr := kubeutil.ValidatePoolAccess(wsPtr, &pool, ""); vErr != nil {
				q.Status.State = "Invalid"
				kubeutil.SetCondition(&q.Status.Conditions, &metav1.Condition{
					Type:               condProjected,
					Status:             metav1.ConditionFalse,
					Reason:             "ResourcePoolDenied",
					Message:            vErr.Error(),
					ObservedGeneration: q.Generation,
				})
				q.Status.ObservedGeneration = q.Generation
				return ctrl.Result{}, r.writeStatus(ctx, &q, base)
			}

			eff := kubeutil.EffectivePoolSpec(&pool)
			rf := tenancy.ResourceFlavorWithTaints(kv.ResourceFlavor, poolName, poolName, eff.NodeSelector, eff.Taints)
			// Every queue on a pool shares this flavor, so the pool owns it: the
			// garbage collector removes it when the pool is deleted.
			rf.SetOwnerReferences([]metav1.OwnerReference{kubeutil.OwnerRef(&pool)})
			if _, err := r.applyUnstructured(ctx, rf); err != nil {
				return ctrl.Result{}, err
			}

			isTidal := kubeutil.IsTidalPool(&pool)
			accepting := kubeutil.IsPoolAcceptingNewWorkloads(&pool)
			if isTidal {
				hasTidal = true
			}
			if accepting {
				anyAccepting = true
			}
			if isTidal && kubeutil.PoolAvailabilityState(&pool) == workspacev1alpha1.ResourcePoolAvailabilityStateDraining {
				anyDraining = true
			}

			var nom int32
			switch {
			case isTidal && !accepting:
				nom = 0
			case q.Spec.QuotaMode == workspacev1alpha1.QueueQuotaModeDynamicPool:
				avail := pool.Status.SchedulableGPU
				if q.Spec.NominalQuota > 0 && q.Spec.NominalQuota < avail {
					nom = q.Spec.NominalQuota
				} else {
					nom = avail
				}
			default:
				nom = q.Spec.NominalQuota
				if nom <= 0 && !isTidal && !strings.EqualFold(q.Spec.QueueClass, wellknown.QueueClassSpot) {
					nom = 1
				}
			}
			flavors = append(flavors, tenancy.FlavorQuota{
				Name:        poolName,
				NominalGPU:  nom,
				BorrowLimit: q.Spec.BorrowLimit,
			})
		}
	}

	if len(flavors) == 0 {
		// All named pools are currently missing; keep a placeholder primary flavor without
		// creating an unowned ResourceFlavor until a backing pool exists.
		nom := q.Spec.NominalQuota
		if nom <= 0 && !strings.EqualFold(q.Spec.QueueClass, wellknown.QueueClassSpot) {
			nom = 1
		}
		flavors = append(flavors, tenancy.FlavorQuota{
			Name:        q.Spec.ResourcePool,
			NominalGPU:  nom,
			BorrowLimit: q.Spec.BorrowLimit,
		})
	}

	stopPolicy := ""
	if hasTidal {
		switch {
		case anyAccepting:
			stopPolicy = "None"
		case anyDraining:
			stopPolicy = "HoldAndDrain"
		default:
			stopPolicy = "Hold"
		}
	}

	qProj := q
	if qProj.Spec.Workspace == "" {
		qProj.Spec.Workspace = wsName
	}
	specOpts := tenancy.ClusterQueueSpecOptions{
		QueueName:                  q.Name,
		Cohort:                     cohort,
		CohortLabel:                cohortLabel,
		QueueClass:                 q.Spec.QueueClass,
		Flavors:                    flavors,
		StopPolicy:                 stopPolicy,
		WithinClusterQueue:         q.Spec.PreemptionPolicy,
		BorrowMaxPriorityThreshold: q.Spec.BorrowMaxPriorityThreshold,
		AdmissionChecks:            q.Spec.AdmissionChecks,
	}
	if strings.EqualFold(q.Spec.QueueClass, wellknown.QueueClassSpot) {
		if specOpts.WithinClusterQueue == "" {
			specOpts.WithinClusterQueue = "Never"
		}
		specOpts.ReclaimWithinCohort = "Never"
		specOpts.BorrowWithinCohortPolicy = "Never"
	} else if len(q.Spec.Flavors) > 0 {
		if specOpts.WithinClusterQueue == "" {
			specOpts.WithinClusterQueue = "LowerPriority"
		}
		specOpts.ReclaimWithinCohort = "Any"
		specOpts.BorrowWithinCohortPolicy = "LowerPriority"
		if specOpts.BorrowMaxPriorityThreshold == nil {
			specOpts.BorrowMaxPriorityThreshold = kubeutil.PtrTo(wellknown.DefaultBorrowMaxPriorityThreshold)
		}
	}
	if q.Spec.FlavorFungibility != nil {
		specOpts.FlavorFungibility = &tenancy.FlavorFungibilitySpec{
			WhenCanBorrow:  q.Spec.FlavorFungibility.WhenCanBorrow,
			WhenCanPreempt: q.Spec.FlavorFungibility.WhenCanPreempt,
		}
	}
	cq := tenancy.ClusterQueueWithSpec(kv.ClusterQueue, &qProj, &specOpts)
	liveCQ, err := r.applyUnstructured(ctx, cq)
	if err != nil {
		return ctrl.Result{}, err
	}

	lq := tenancy.LocalQueue(kv.LocalQueue, &qProj, q.Namespace)
	if _, err := r.applyUnstructured(ctx, lq); err != nil {
		return ctrl.Result{}, err
	}

	runningJobs, pendingJobs, admittedGPU := tenancy.ExtractClusterQueueStatus(liveCQ)
	q.Status.RunningJobs = runningJobs
	q.Status.PendingJobs = pendingJobs
	q.Status.AdmittedGPU = admittedGPU
	q.Status.AdmittedByFlavor = tenancy.ExtractClusterQueueFlavorUsage(liveCQ)
	q.Status.State = tenancy.QueueStateWithStopPolicy(suspended, stopPolicy, admittedGPU, pendingJobs)
	q.Status.ObservedGeneration = q.Generation
	condReason := "Applied"
	switch stopPolicy {
	case "HoldAndDrain":
		condReason = "TidalDraining"
	case "Hold":
		condReason = "TidalHold"
	}
	kubeutil.SetCondition(&q.Status.Conditions, &metav1.Condition{
		Type:               condProjected,
		Status:             metav1.ConditionTrue,
		Reason:             condReason,
		Message:            fmt.Sprintf("ClusterQueue %s and LocalQueue %s/%s are current", cq.GetName(), lq.GetNamespace(), lq.GetName()),
		ObservedGeneration: q.Generation,
	})
	return ctrl.Result{}, r.writeStatus(ctx, &q, base)
}

func queuePoolOrder(q *workspacev1alpha1.Queue) []string {
	if q == nil {
		return nil
	}
	var out []string
	seen := map[string]struct{}{}
	add := func(name string) {
		if name == "" {
			return
		}
		if _, dup := seen[name]; dup {
			return
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	add(q.Spec.ResourcePool)
	for _, fb := range q.Spec.FallbackPools {
		add(fb)
	}
	return out
}

// applyUnstructured creates or updates the spec/metadata of an unstructured object
// only when the desired fields drift, and returns the live cluster object.
func (r *QueueReconciler) applyUnstructured(ctx context.Context, obj *unstructured.Unstructured) (*unstructured.Unstructured, error) {
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(obj.GroupVersionKind())
	err := r.Get(ctx, client.ObjectKeyFromObject(obj), &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, obj); err != nil {
			if !apierrors.IsAlreadyExists(err) {
				return nil, fmt.Errorf("create %s %s: %w", obj.GetKind(), obj.GetName(), err)
			}
			if getErr := r.Get(ctx, client.ObjectKeyFromObject(obj), &cur); getErr != nil {
				return nil, fmt.Errorf("get existing %s %s: %w", obj.GetKind(), obj.GetName(), getErr)
			}
			return &cur, nil
		}
		return obj, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get %s %s: %w", obj.GetKind(), obj.GetName(), err)
	}
	want, _, _ := unstructured.NestedMap(obj.Object, "spec")
	// Owners are compared only when the desired object names one, so objects
	// applied without owners keep whatever owners they already have.
	ownersMatch := len(obj.GetOwnerReferences()) == 0 ||
		apiequality.Semantic.DeepEqual(cur.GetOwnerReferences(), obj.GetOwnerReferences())
	if apiequality.Semantic.DeepEqual(cur.Object["spec"], want) &&
		maps.Equal(cur.GetLabels(), obj.GetLabels()) &&
		maps.Equal(cur.GetAnnotations(), obj.GetAnnotations()) &&
		ownersMatch {
		return &cur, nil
	}
	if len(obj.GetOwnerReferences()) > 0 {
		cur.SetOwnerReferences(obj.GetOwnerReferences())
	}
	cur.Object["spec"] = want
	cur.SetLabels(maps.Clone(obj.GetLabels()))
	if anns := obj.GetAnnotations(); len(anns) > 0 || len(cur.GetAnnotations()) > 0 {
		cur.SetAnnotations(maps.Clone(anns))
	}
	if err := r.Update(ctx, &cur); err != nil {
		return nil, fmt.Errorf("update %s %s: %w", obj.GetKind(), obj.GetName(), err)
	}
	return &cur, nil
}

// cleanup deletes the derived Kueue objects when the Queue goes away.
func (r *QueueReconciler) cleanup(ctx context.Context, q *workspacev1alpha1.Queue) error {
	if kv, err := tenancy.ResolveVersions(r.RESTMapper); err == nil {
		for _, ref := range []struct {
			gvk schema.GroupVersionKind
			key client.ObjectKey
		}{
			{kv.LocalQueue, client.ObjectKey{Namespace: q.Namespace, Name: q.Name}},
			{kv.ClusterQueue, client.ObjectKey{Name: tenancy.ClusterQueueName(q.Namespace, q.Name)}},
		} {
			obj := &unstructured.Unstructured{}
			obj.SetGroupVersionKind(ref.gvk)
			obj.SetNamespace(ref.key.Namespace)
			obj.SetName(ref.key.Name)
			if err := kubeutil.DeleteIfExists(ctx, r.Client, obj); err != nil {
				return err
			}
		}
	}
	if kubeutil.HasFinalizer(q, finalizerQueue) {
		base := q.DeepCopy()
		kubeutil.RemoveFinalizer(q, finalizerQueue)
		if err := r.Patch(ctx, q, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove queue finalizer: %w", err)
		}
	}
	return nil
}

func (r *QueueReconciler) writeStatus(ctx context.Context, q, base *workspacev1alpha1.Queue) error {
	if err := r.Status().Patch(ctx, q, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch queue status: %w", err)
	}
	return nil
}
