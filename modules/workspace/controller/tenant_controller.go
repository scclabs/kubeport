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

	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// TenantReconciler materializes cluster-level multi-tenancy governance:
// delegated TenantAdmin RBAC (read-only on the Tenant itself, CRUD on owned
// Workspaces via the Hub gateway), Kueue Cohort naming, aggregate Workspace
// and GPU quota reporting, and cascade-suspend state.
type TenantReconciler struct {
	client.Client
}

const (
	condTenantRBAC    = "RBACReady"
	condTenantQuota   = "QuotaStatus"
	condTenantSuspend = "CascadeSuspend"
)

// SetupWithManager registers the Tenant controller.
func (r *TenantReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.Tenant{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&rbacv1.ClusterRole{}).
		Owns(&rbacv1.ClusterRoleBinding{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.tenantForWorkspace)).
		Watches(&workspacev1alpha1.Queue{}, handler.EnqueueRequestsFromMapFunc(r.tenantForQueue)).
		Named("tenant").
		Complete(r)
}

func (r *TenantReconciler) tenantForWorkspace(_ context.Context, obj client.Object) []reconcile.Request {
	ws, ok := obj.(*workspacev1alpha1.Workspace)
	if !ok || ws.Spec.Tenant == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: ws.Spec.Tenant}}}
}

func (r *TenantReconciler) tenantForQueue(ctx context.Context, obj client.Object) []reconcile.Request {
	q, ok := obj.(*workspacev1alpha1.Queue)
	if !ok {
		return nil
	}
	wsName := q.Spec.Workspace
	if wsName == "" {
		wsName = q.Namespace
	}
	if wsName == "" {
		return nil
	}
	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, client.ObjectKey{Name: wsName}, &ws); err != nil || ws.Spec.Tenant == "" {
		return nil
	}
	return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: ws.Spec.Tenant}}}
}

// Reconcile drives one Tenant to its declared state.
func (r *TenantReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var t workspacev1alpha1.Tenant
	if err := r.Get(ctx, req.NamespacedName, &t); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !t.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &t)
	}

	base := t.DeepCopy()
	if ok := kubeutil.AddFinalizer(&t, wellknown.FinalizerTenant); ok {
		if err := r.Patch(ctx, &t, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add tenant finalizer: %w", err)
		}
		base = t.DeepCopy()
	}

	if err := r.ensureRBAC(ctx, &t); err != nil {
		r.setCondition(&t, condTenantRBAC, metav1.ConditionFalse, "ApplyFailed", err.Error())
		_ = r.writeStatus(ctx, &t, base)
		return ctrl.Result{}, err
	}
	r.setCondition(&t, condTenantRBAC, metav1.ConditionTrue, "Applied", "tenant admin RBAC is current")

	workspaces, allocatedGPU, err := r.aggregateUsage(ctx, t.Name)
	if err != nil {
		return ctrl.Result{}, err
	}

	t.Status.Cohort = wellknown.TenantCohortName(t.Name)
	t.Status.Workspaces = workspaces
	t.Status.WorkspaceCount = int32(len(workspaces))
	t.Status.AllocatedGPU = allocatedGPU

	switch {
	case t.Spec.Quota.MaxWorkspaces > 0 && t.Status.WorkspaceCount > t.Spec.Quota.MaxWorkspaces:
		r.setCondition(&t, condTenantQuota, metav1.ConditionFalse, "MaxWorkspacesExceeded",
			fmt.Sprintf("tenant has %d workspaces (limit %d)", t.Status.WorkspaceCount, t.Spec.Quota.MaxWorkspaces))
	case t.Spec.Quota.MaxGPU > 0 && t.Status.AllocatedGPU > t.Spec.Quota.MaxGPU:
		r.setCondition(&t, condTenantQuota, metav1.ConditionFalse, "MaxGPUExceeded",
			fmt.Sprintf("tenant queues allocate %d GPUs (limit %d)", t.Status.AllocatedGPU, t.Spec.Quota.MaxGPU))
	default:
		r.setCondition(&t, condTenantQuota, metav1.ConditionTrue, "WithinQuota", "tenant usage is within configured limits")
	}

	if t.Spec.Suspend {
		r.setCondition(&t, condTenantSuspend, metav1.ConditionTrue, "Suspended",
			fmt.Sprintf("cascade suspend active across %d workspace(s)", len(workspaces)))
	} else {
		r.setCondition(&t, condTenantSuspend, metav1.ConditionFalse, "Active", "tenant is active")
	}

	rbacReady := kubeutil.IsConditionTrue(t.Status.Conditions, condTenantRBAC)
	t.Status.Phase = tenancy.TenantPhase(&t, rbacReady)
	t.Status.ObservedGeneration = t.Generation

	if err := r.writeStatus(ctx, &t, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func (r *TenantReconciler) ensureRBAC(ctx context.Context, t *workspacev1alpha1.Tenant) error {
	desiredCR := tenancy.TenantAdminClusterRole(t)
	var cr rbacv1.ClusterRole
	err := r.Get(ctx, client.ObjectKey{Name: desiredCR.Name}, &cr)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(t, desiredCR, r.Scheme()); err != nil {
			return fmt.Errorf("own tenant clusterrole: %w", err)
		}
		if err := r.Create(ctx, desiredCR); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create tenant clusterrole %s: %w", desiredCR.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get tenant clusterrole %s: %w", desiredCR.Name, err)
	default:
		cr.Rules = desiredCR.Rules
		cr.Labels = desiredCR.Labels
		if err := r.Update(ctx, &cr); err != nil {
			return fmt.Errorf("update tenant clusterrole %s: %w", cr.Name, err)
		}
	}

	desiredCRB := tenancy.TenantAdminClusterRoleBinding(t)
	var crb rbacv1.ClusterRoleBinding
	err = r.Get(ctx, client.ObjectKey{Name: desiredCRB.Name}, &crb)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(t, desiredCRB, r.Scheme()); err != nil {
			return fmt.Errorf("own tenant clusterrolebinding: %w", err)
		}
		if err := r.Create(ctx, desiredCRB); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create tenant clusterrolebinding %s: %w", desiredCRB.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get tenant clusterrolebinding %s: %w", desiredCRB.Name, err)
	default:
		crb.Subjects = desiredCRB.Subjects
		crb.RoleRef = desiredCRB.RoleRef
		crb.Labels = desiredCRB.Labels
		if err := r.Update(ctx, &crb); err != nil {
			return fmt.Errorf("update tenant clusterrolebinding %s: %w", crb.Name, err)
		}
	}
	return nil
}

func (r *TenantReconciler) aggregateUsage(ctx context.Context, tenantName string) (workspaces []string, allocatedGPU int32, err error) {
	var wsList workspacev1alpha1.WorkspaceList
	if err = r.List(ctx, &wsList); err != nil {
		return nil, 0, fmt.Errorf("list workspaces for tenant %s: %w", tenantName, err)
	}
	wsSet := map[string]bool{}
	workspaces = make([]string, 0)
	for i := range wsList.Items {
		ws := &wsList.Items[i]
		if ws.Spec.Tenant == tenantName && ws.DeletionTimestamp.IsZero() {
			workspaces = append(workspaces, ws.Name)
			wsSet[ws.Name] = true
			wsSet[wellknown.WorkspaceNamespace(ws.Name)] = true
		}
	}
	sort.Strings(workspaces)

	if len(workspaces) > 0 {
		var qList workspacev1alpha1.QueueList
		if err = r.List(ctx, &qList); err != nil {
			return nil, 0, fmt.Errorf("list queues for tenant %s: %w", tenantName, err)
		}
		for i := range qList.Items {
			q := &qList.Items[i]
			if !q.DeletionTimestamp.IsZero() {
				continue
			}
			ws := q.Spec.Workspace
			if ws == "" {
				ws = q.Namespace
			}
			if wsSet[ws] || wsSet[q.Namespace] {
				allocatedGPU += q.Spec.NominalQuota
			}
		}
	}
	return workspaces, allocatedGPU, nil
}

func (r *TenantReconciler) finalize(ctx context.Context, t *workspacev1alpha1.Tenant) error {
	if !kubeutil.HasFinalizer(t, wellknown.FinalizerTenant) {
		return nil
	}
	roleName := tenancy.TenantAdminRoleName(t.Name)
	if err := kubeutil.DeleteIfExists(ctx, r.Client, &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: roleName}}); err != nil {
		return err
	}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, &rbacv1.ClusterRole{ObjectMeta: metav1.ObjectMeta{Name: roleName}}); err != nil {
		return err
	}
	base := t.DeepCopy()
	kubeutil.RemoveFinalizer(t, wellknown.FinalizerTenant)
	return r.Patch(ctx, t, client.MergeFrom(base))
}

func (r *TenantReconciler) setCondition(t *workspacev1alpha1.Tenant, condType string, status metav1.ConditionStatus, reason, msg string) {
	kubeutil.SetCondition(&t.Status.Conditions, &metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: t.Generation,
	})
}

func (r *TenantReconciler) writeStatus(ctx context.Context, t, base *workspacev1alpha1.Tenant) error {
	t.Status.ObservedGeneration = t.Generation
	if err := r.Status().Patch(ctx, t, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch tenant status: %w", err)
	}
	return nil
}
