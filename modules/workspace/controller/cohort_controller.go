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

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/capacity"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// CohortProjectionReconciler computes cluster-wide N+1 hot-spare capacity across
// nodes, ResourcePools, and Workspaces, and projects Kueue ResourceFlavors and the
// single cluster root Cohort ("root-gpu-pool") directly without an intermediate CRD.
type CohortProjectionReconciler struct {
	client.Client
	RESTMapper           meta.RESTMapper
	DefaultHotSpareNodes int32
}

// SetupWithManager registers the internal cohort projection reconciler.
func (r *CohortProjectionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.RESTMapper == nil {
		r.RESTMapper = mgr.GetRESTMapper()
	}
	mapToRoot := func(context.Context, client.Object) []reconcile.Request {
		return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: wellknown.DefaultComputeCohort}}}
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.ResourcePool{}, builder.WithPredicates(predicate.NewPredicateFuncs(func(client.Object) bool { return false }))).
		Watches(&corev1.Node{}, handler.EnqueueRequestsFromMapFunc(mapToRoot)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(mapToRoot)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(mapToRoot)).
		Named("cohort-projection").
		Complete(r)
}

// Reconcile recomputes cluster capacity and projects Kueue ResourceFlavors and
// the root Cohort ("root-gpu-pool") when Kueue is installed.
func (r *CohortProjectionReconciler) Reconcile(ctx context.Context, _ ctrl.Request) (ctrl.Result, error) {
	mapper := r.RESTMapper
	if mapper == nil && r.Client != nil {
		mapper = r.Client.RESTMapper()
	}
	kv, kerr := tenancy.ResolveVersions(mapper)
	if kerr != nil {
		// Kueue is optional; skip projection quietly when CRDs are absent.
		return ctrl.Result{}, nil //nolint:nilerr // Kueue CRDs absent should skip projection without requeue error
	}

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

	opts := capacity.ClusterCapacityOptions{DefaultHotSpareNodes: r.DefaultHotSpareNodes}
	res := capacity.ComputeClusterCapacity(opts, nodes.Items, pools.Items, workspaces.Items)

	cohortFlavors := make([]tenancy.FlavorQuota, 0, len(res.Projections))
	for _, proj := range res.Projections {
		poolName := ""
		if proj.OwningPool != nil {
			poolName = proj.OwningPool.Name
		}
		rf := tenancy.ResourceFlavorWithTaints(kv.ResourceFlavor, proj.Name, poolName, proj.NodeLabels, proj.Taints)
		if proj.OwningPool != nil {
			rf.SetOwnerReferences([]metav1.OwnerReference{kubeutil.OwnerRef(proj.OwningPool)})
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
		kCohort := tenancy.Cohort(kv.Cohort, wellknown.DefaultComputeCohort, "", cohortFlavors)
		if err := applyUnstructuredObj(ctx, r.Client, kCohort); err != nil {
			return ctrl.Result{}, err
		}
	}

	return ctrl.Result{}, nil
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
