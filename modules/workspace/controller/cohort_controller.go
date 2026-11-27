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

	corev1 "k8s.io/api/core/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/capacity"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ComputeCohortReconciler enforces N+1 hot-spare safety invariants across
// cluster nodes, pools, and Workspace guarantees, and projects Kueue
// ResourceFlavors and Cohorts.
type ComputeCohortReconciler struct {
	client.Client
	RESTMapper meta.RESTMapper
}

const (
	condInvariantHeld  = "CapacityInvariantHeld"
	condCohortProjects = "CohortProjected"
)

// SetupWithManager registers the ComputeCohort controller.
func (r *ComputeCohortReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.ComputeCohort{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(r.allCohorts)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.allCohorts)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.allCohorts)).
		Named("computecohort").
		Complete(r)
}

func (r *ComputeCohortReconciler) allCohorts(ctx context.Context, _ client.Object) []reconcile.Request {
	var list workspacev1alpha1.ComputeCohortList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile recomputes cohort flavor capacities, updates status, and projects
// Kueue ResourceFlavors and Cohort objects when Kueue is installed.
func (r *ComputeCohortReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var cohort workspacev1alpha1.ComputeCohort
	if err := r.Get(ctx, req.NamespacedName, &cohort); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := cohort.DeepCopy()

	var (
		nodes      corev1.NodeList
		pools      workspacev1alpha1.ResourcePoolList
		workspaces workspacev1alpha1.WorkspaceList
	)
	if err := r.List(ctx, &nodes); err != nil {
		return ctrl.Result{}, fmt.Errorf("list nodes: %w", err)
	}
	if err := r.List(ctx, &pools); err != nil {
		return ctrl.Result{}, fmt.Errorf("list resourcepools: %w", err)
	}
	if err := r.List(ctx, &workspaces); err != nil {
		return ctrl.Result{}, fmt.Errorf("list workspaces: %w", err)
	}

	res := capacity.ComputeCohortCapacity(&cohort, nodes.Items, pools.Items, workspaces.Items)
	cohort.Status.Phase = res.Phase
	cohort.Status.Flavors = res.Flavors
	cohort.Status.ObservedGeneration = cohort.Generation

	invStatus := metav1.ConditionFalse
	if res.InvariantHeld {
		invStatus = metav1.ConditionTrue
	}
	kubeutil.SetCondition(&cohort.Status.Conditions, &metav1.Condition{
		Type:               condInvariantHeld,
		Status:             invStatus,
		Reason:             res.Reason,
		Message:            res.Message,
		ObservedGeneration: cohort.Generation,
	})

	kv, kerr := tenancy.ResolveVersions(r.RESTMapper)
	if kerr != nil {
		kubeutil.SetCondition(&cohort.Status.Conditions, &metav1.Condition{
			Type:               condCohortProjects,
			Status:             metav1.ConditionFalse,
			Reason:             "KueueNotInstalled",
			Message:            kerr.Error() + "; cohort capacity calculated without Kueue projection",
			ObservedGeneration: cohort.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &cohort, base)
	}

	cohortFlavors := make([]tenancy.FlavorQuota, 0, len(res.Projections))
	for _, proj := range res.Projections {
		poolName := ""
		if proj.OwningPool != nil {
			poolName = proj.OwningPool.Name
		}
		rf := tenancy.ResourceFlavorWithTaints(kv.ResourceFlavor, proj.Name, poolName, proj.NodeLabels, proj.Taints)
		if proj.OwningPool != nil {
			rf.SetOwnerReferences([]metav1.OwnerReference{kubeutil.OwnerRef(proj.OwningPool)})
		} else {
			rf.SetOwnerReferences([]metav1.OwnerReference{kubeutil.OwnerRef(&cohort)})
		}
		if err := applyUnstructuredObj(ctx, r.Client, rf); err != nil {
			return ctrl.Result{}, err
		}
		cohortFlavors = append(cohortFlavors, tenancy.FlavorQuota{
			Name:       proj.Name,
			NominalGPU: proj.EffectiveCohortGPUs,
		})
	}

	if kv.HasCohort {
		kCohort := tenancy.Cohort(kv.Cohort, cohort.Name, cohort.Spec.ParentCohort, cohortFlavors)
		kCohort.SetOwnerReferences([]metav1.OwnerReference{kubeutil.OwnerRef(&cohort)})
		if err := applyUnstructuredObj(ctx, r.Client, kCohort); err != nil {
			return ctrl.Result{}, err
		}
		kubeutil.SetCondition(&cohort.Status.Conditions, &metav1.Condition{
			Type:               condCohortProjects,
			Status:             metav1.ConditionTrue,
			Reason:             "Applied",
			Message:            fmt.Sprintf("Kueue Cohort %s and %d ResourceFlavor(s) are current", cohort.Name, len(cohortFlavors)),
			ObservedGeneration: cohort.Generation,
		})
	} else {
		kubeutil.SetCondition(&cohort.Status.Conditions, &metav1.Condition{
			Type:               condCohortProjects,
			Status:             metav1.ConditionFalse,
			Reason:             "CohortCRDNotServed",
			Message:            fmt.Sprintf("projected %d ResourceFlavor(s); Kueue Cohort CRD is not served", len(cohortFlavors)),
			ObservedGeneration: cohort.Generation,
		})
	}

	return ctrl.Result{}, r.writeStatus(ctx, &cohort, base)
}

func (r *ComputeCohortReconciler) writeStatus(ctx context.Context, cohort, base *workspacev1alpha1.ComputeCohort) error {
	if apiequality.Semantic.DeepEqual(cohort.Status, base.Status) {
		return nil
	}
	if err := r.Status().Patch(ctx, cohort, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch computecohort status: %w", err)
	}
	return nil
}

func applyUnstructuredObj(ctx context.Context, c client.Client, obj *unstructured.Unstructured) error {
	var cur unstructured.Unstructured
	cur.SetGroupVersionKind(obj.GroupVersionKind())
	err := c.Get(ctx, client.ObjectKeyFromObject(obj), &cur)
	if apierrors.IsNotFound(err) {
		if err := c.Create(ctx, obj); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create %s %s: %w", obj.GetKind(), obj.GetName(), err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get %s %s: %w", obj.GetKind(), obj.GetName(), err)
	}
	wantSpec, _, _ := unstructured.NestedMap(obj.Object, "spec")
	ownersMatch := len(obj.GetOwnerReferences()) == 0 ||
		slices.EqualFunc(cur.GetOwnerReferences(), obj.GetOwnerReferences(), func(a, b metav1.OwnerReference) bool {
			return apiequality.Semantic.DeepEqual(a, b)
		})
	if apiequality.Semantic.DeepEqual(cur.Object["spec"], wantSpec) &&
		maps.Equal(cur.GetLabels(), obj.GetLabels()) &&
		maps.Equal(cur.GetAnnotations(), obj.GetAnnotations()) &&
		ownersMatch {
		return nil
	}
	if len(obj.GetOwnerReferences()) > 0 {
		cur.SetOwnerReferences(obj.GetOwnerReferences())
	}
	cur.Object["spec"] = wantSpec
	cur.SetLabels(maps.Clone(obj.GetLabels()))
	if anns := obj.GetAnnotations(); len(anns) > 0 || len(cur.GetAnnotations()) > 0 {
		cur.SetAnnotations(maps.Clone(anns))
	}
	if err := c.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update %s %s: %w", obj.GetKind(), obj.GetName(), err)
	}
	return nil
}
