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

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/builder"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/predicate"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// WorkspaceReconciler materializes a tenant.
//
// A Workspace is a promise about isolation: create it and the tenant gets a
// namespace, the RBAC that lets named people into that namespace and nothing
// else, an SSH key secret its workloads mount, and a quota object that makes
// overruns loud. Deleting it takes all of that away again.
type WorkspaceReconciler struct {
	client.Client
}

// condition types this reconciler owns.
const (
	condNamespace = "NamespaceReady"
	condRBAC      = "RBACReady"
	condKeys      = "AuthorizedKeysReady"
	condQuota     = "QuotaReady"
	condNetPol    = "NetworkIsolationReady"
)

// SetupWithManager registers the workspace controller.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.Workspace{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&corev1.Namespace{}).
		Watches(&workspacev1alpha1.SSHKey{}, handler.EnqueueRequestsFromMapFunc(r.workspaceForSSHKey)).
		Named("workspace").
		Complete(r)
}

// workspaceForSSHKey maps an SSHKey change to the owning Workspace so the
// tenant authorized_keys secret is rebuilt immediately.
func (r *WorkspaceReconciler) workspaceForSSHKey(ctx context.Context, obj client.Object) []reconcile.Request {
	ns := obj.GetNamespace()
	if ns == "" {
		return nil
	}
	var list workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	for i := range list.Items {
		if wellknown.WorkspaceNamespace(list.Items[i].Name) == ns {
			return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: list.Items[i].Name}}}
		}
	}
	return nil
}

// Reconcile drives one Workspace to its declared state.
func (r *WorkspaceReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	log := ctrl.LoggerFrom(ctx)

	var ws workspacev1alpha1.Workspace
	if err := r.Get(ctx, req.NamespacedName, &ws); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	if !ws.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &ws)
	}

	base := ws.DeepCopy()
	if ok := kubeutil.AddFinalizer(&ws, wellknown.FinalizerWorkspace); ok {
		if err := r.Patch(ctx, &ws, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
		base = ws.DeepCopy()
	}

	ns := wellknown.WorkspaceNamespace(ws.Name)
	created, err := kubeutil.EnsureNamespace(ctx, r.Client, ns, ws.Name, &ws)
	if err != nil {
		r.setCondition(&ws, condNamespace, metav1.ConditionFalse, "CreateFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	if created {
		log.Info("provisioned workspace namespace", "workspace", ws.Name, "namespace", ns)
	}
	if err := r.syncNamespaceCohortLabel(ctx, ns, ws.Spec.Cohort); err != nil {
		return ctrl.Result{}, err
	}
	r.setCondition(&ws, condNamespace, metav1.ConditionTrue, "Provisioned", "namespace "+ns+" is ready")
	ws.Status.Namespace = ns

	// The build namespace is separate so rootless BuildKit privileges never
	// co-mingle with a workspace's runtime pods.
	buildNS := wellknown.BuildNamespace(ws.Name)
	if _, err := kubeutil.EnsureNamespace(ctx, r.Client, buildNS, ws.Name, &ws); err != nil {
		r.setCondition(&ws, condNamespace, metav1.ConditionFalse, "BuildNamespaceFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	if err := r.syncNamespaceCohortLabel(ctx, buildNS, ws.Spec.Cohort); err != nil {
		return ctrl.Result{}, err
	}

	if err := r.ensureRBAC(ctx, &ws, ns); err != nil {
		r.setCondition(&ws, condRBAC, metav1.ConditionFalse, "ApplyFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	r.setCondition(&ws, condRBAC, metav1.ConditionTrue, "Applied", "role bindings match the member list")

	if err := r.ensureAuthorizedKeys(ctx, &ws, ns); err != nil {
		r.setCondition(&ws, condKeys, metav1.ConditionFalse, "ApplyFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	r.setCondition(&ws, condKeys, metav1.ConditionTrue, "Applied", "authorized_keys secret is current")

	if err := r.ensureQuota(ctx, &ws, ns); err != nil {
		r.setCondition(&ws, condQuota, metav1.ConditionFalse, "ApplyFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	r.setCondition(&ws, condQuota, metav1.ConditionTrue, "Applied", "resource quota is current")

	if err := r.syncDevBoxSuspension(ctx, &ws, ns); err != nil {
		return ctrl.Result{}, err
	}

	isolated, err := r.ensureBaselineNetworkPolicy(ctx, &ws, ns)
	if err != nil {
		r.setCondition(&ws, condNetPol, metav1.ConditionFalse, "ApplyFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	buildIsolated, err := r.ensureBaselineNetworkPolicy(ctx, &ws, buildNS)
	if err != nil {
		r.setCondition(&ws, condNetPol, metav1.ConditionFalse, "ApplyFailed", err.Error())
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	if isolated && buildIsolated {
		r.setCondition(&ws, condNetPol, metav1.ConditionTrue, "Applied", "default cross-workspace east-west isolation is active")
	} else {
		r.setCondition(&ws, condNetPol, metav1.ConditionTrue, "Disabled", "cross-workspace isolation explicitly disabled via spec.network.isolateCrossWorkspace")
	}

	ready := kubeutil.IsConditionTrue(ws.Status.Conditions, condNamespace) &&
		kubeutil.IsConditionTrue(ws.Status.Conditions, condRBAC)
	ws.Status.Phase = tenancy.Phase(&ws, ready)
	ws.Status.ObservedGeneration = ws.Generation

	if err := r.writeStatus(ctx, &ws, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

// ensureBaselineNetworkPolicy maintains the default east-west ingress isolation
// NetworkPolicy inside the tenant namespace, removing it when explicitly disabled.
func (r *WorkspaceReconciler) ensureBaselineNetworkPolicy(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) (bool, error) {
	desired := tenancy.BaselineIngressNetworkPolicy(ws, ns)
	var cur networkingv1.NetworkPolicy
	key := client.ObjectKey{Namespace: ns, Name: tenancy.BaselineIngressNetworkPolicyName}
	err := r.Get(ctx, key, &cur)
	if desired == nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("get baseline networkpolicy %s/%s: %w", ns, tenancy.BaselineIngressNetworkPolicyName, err)
		}
		if err := r.Delete(ctx, &cur); err != nil && !apierrors.IsNotFound(err) {
			return false, fmt.Errorf("delete baseline networkpolicy %s/%s: %w", ns, cur.Name, err)
		}
		return false, nil
	}
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, desired, r.Scheme()); err != nil {
			return false, fmt.Errorf("own baseline networkpolicy: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return false, fmt.Errorf("create baseline networkpolicy %s/%s: %w", ns, desired.Name, err)
		}
	case err != nil:
		return false, fmt.Errorf("get baseline networkpolicy %s/%s: %w", ns, desired.Name, err)
	default:
		if apiequality.Semantic.DeepEqual(cur.Spec, desired.Spec) && apiequality.Semantic.DeepEqual(cur.Labels, desired.Labels) {
			return true, nil
		}
		cur.Spec = desired.Spec
		cur.Labels = desired.Labels
		if err := r.Update(ctx, &cur); err != nil {
			return false, fmt.Errorf("update baseline networkpolicy %s/%s: %w", ns, cur.Name, err)
		}
	}
	return true, nil
}

// syncNamespaceCohortLabel keeps workspace.scclabs.dev/cohort aligned on the
// workspace's managed namespaces without overwriting other labels.
func (r *WorkspaceReconciler) syncNamespaceCohortLabel(ctx context.Context, nsName, cohort string) error {
	var ns corev1.Namespace
	if err := r.Get(ctx, client.ObjectKey{Name: nsName}, &ns); err != nil {
		return client.IgnoreNotFound(err)
	}
	cur := ns.Labels[wellknown.LabelCohort]
	if cur == cohort {
		return nil
	}
	base := ns.DeepCopy()
	if ns.Labels == nil {
		ns.Labels = map[string]string{}
	}
	if cohort == "" {
		delete(ns.Labels, wellknown.LabelCohort)
	} else {
		ns.Labels[wellknown.LabelCohort] = cohort
	}
	return r.Patch(ctx, &ns, client.MergeFrom(base))
}

// ensureRBAC creates one ClusterRole per membership role and binds the
// members into the namespace.
func (r *WorkspaceReconciler) ensureRBAC(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) error {
	// The impersonation group is the path every kp-apiserver proxied request
	// takes, and it is not one of the membership roles, so it is emitted first
	// and kept outside the loop below.
	if err := r.ensureGroupRBAC(ctx, ws, ns); err != nil {
		return err
	}

	roles := tenancy.Roles(ws)
	keep := map[string]bool{tenancy.GroupRoleName(ws.Name): true}
	for _, role := range roles {
		keep[tenancy.RoleName(ws.Name, role)] = true
		if err := r.ensureClusterRole(ctx, ws, role); err != nil {
			return err
		}
		if err := r.ensureRoleBinding(ctx, ws, tenancy.RoleBinding(ws, role, ns)); err != nil {
			return err
		}
	}

	// Bindings for roles that no longer have members must go, or a removed
	// member keeps access after their entry disappears from the spec. The
	// group binding is in keep, so it survives this sweep.
	var bindings rbacv1.RoleBindingList
	if err := r.List(ctx, &bindings, client.InNamespace(ns), client.MatchingLabels{wellknown.LabelWorkspace: ws.Name}); err != nil {
		return fmt.Errorf("list rolebindings in %s: %w", ns, err)
	}
	for i := range bindings.Items {
		rb := &bindings.Items[i]
		role := rb.Name
		if len(role) > 3 && role[:3] == "kp-" {
			role = role[3:]
		}
		if keep[tenancy.RoleName(ws.Name, role)] && len(rb.Subjects) > 0 {
			continue
		}
		if err := r.Delete(ctx, rb); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete stale rolebinding %s/%s: %w", ns, rb.Name, err)
		}
	}
	return nil
}

func (r *WorkspaceReconciler) ensureClusterRole(ctx context.Context, ws *workspacev1alpha1.Workspace, role string) error {
	var cr rbacv1.ClusterRole
	desired := tenancy.ClusterRole(ws, role)
	err := r.Get(ctx, client.ObjectKey{Name: desired.Name}, &cr)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own clusterrole: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create clusterrole %s: %w", desired.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get clusterrole %s: %w", desired.Name, err)
	default:
		cr.Rules = desired.Rules
		cr.Labels = desired.Labels
		if err := r.Update(ctx, &cr); err != nil {
			return fmt.Errorf("update clusterrole %s: %w", cr.Name, err)
		}
	}
	return nil
}

func (r *WorkspaceReconciler) ensureRoleBinding(ctx context.Context, ws *workspacev1alpha1.Workspace, wantBinding *rbacv1.RoleBinding) error {
	var rb rbacv1.RoleBinding
	rbKey := client.ObjectKey{Namespace: wantBinding.Namespace, Name: wantBinding.Name}
	err := r.Get(ctx, rbKey, &rb)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, wantBinding, r.Scheme()); err != nil {
			return fmt.Errorf("own rolebinding %s/%s: %w", wantBinding.Namespace, wantBinding.Name, err)
		}
		if err := r.Create(ctx, wantBinding); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create rolebinding %s/%s: %w", wantBinding.Namespace, wantBinding.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get rolebinding %s/%s: %w", wantBinding.Namespace, rbKey.Name, err)
	default:
		rb.Subjects = wantBinding.Subjects
		rb.RoleRef = wantBinding.RoleRef
		rb.Labels = wantBinding.Labels
		if err := r.Update(ctx, &rb); err != nil {
			return fmt.Errorf("update rolebinding %s/%s: %w", wantBinding.Namespace, rb.Name, err)
		}
	}
	return nil
}

// ensureGroupRBAC emits the ClusterRole and binding for the tenant's
// impersonation group.
//
// It is separate from ensureRBAC's role loop because it is not a membership
// role: no member carries it, and the subject is a Group rather than a list of
// User names. Without it `kpctl` requests through kp-apiserver get a 403 —
// the impersonated identity has the group, nothing on Kubernetes RBAC
// authorizes it, and the per-member bindings next to it match a different
// subject.
func (r *WorkspaceReconciler) ensureGroupRBAC(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) error {
	desiredRole := tenancy.GroupClusterRole(ws)
	var cr rbacv1.ClusterRole
	err := r.Get(ctx, client.ObjectKey{Name: desiredRole.Name}, &cr)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, desiredRole, r.Scheme()); err != nil {
			return fmt.Errorf("own group clusterrole: %w", err)
		}
		if err := r.Create(ctx, desiredRole); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create group clusterrole %s: %w", desiredRole.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get group clusterrole %s: %w", desiredRole.Name, err)
	default:
		cr.Rules = desiredRole.Rules
		cr.Labels = desiredRole.Labels
		if err := r.Update(ctx, &cr); err != nil {
			return fmt.Errorf("update group clusterrole %s: %w", cr.Name, err)
		}
	}

	want := tenancy.GroupRoleBinding(ws, ns)
	var rb rbacv1.RoleBinding
	err = r.Get(ctx, client.ObjectKey{Namespace: ns, Name: want.Name}, &rb)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, want, r.Scheme()); err != nil {
			return fmt.Errorf("own group rolebinding: %w", err)
		}
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create group rolebinding %s/%s: %w", ns, want.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get group rolebinding %s/%s: %w", ns, want.Name, err)
	default:
		rb.Subjects = want.Subjects
		rb.RoleRef = want.RoleRef
		if err := r.Update(ctx, &rb); err != nil {
			return fmt.Errorf("update group rolebinding %s/%s: %w", ns, rb.Name, err)
		}
	}
	return nil
}

// ensureAuthorizedKeys keeps the tenant key secret in step with the members'
// published keys.
func (r *WorkspaceReconciler) ensureAuthorizedKeys(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) error {
	var keys workspacev1alpha1.SSHKeyList
	if err := r.List(ctx, &keys, client.InNamespace(ns)); err != nil {
		return fmt.Errorf("list ssh keys in %s: %w", ns, err)
	}
	desired := tenancy.AuthorizedKeysSecret(ws, ns, keys.Items)
	var cur corev1.Secret
	key := client.ObjectKey{Namespace: ns, Name: desired.Name}
	err := r.Get(ctx, key, &cur)
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own secret: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create secret %s/%s: %w", ns, desired.Name, err)
		}
		return nil
	case err != nil:
		return fmt.Errorf("get secret %s/%s: %w", ns, desired.Name, err)
	}
	want := desired.StringData["authorized_keys"]
	if string(cur.Data["authorized_keys"]) == want {
		return nil
	}
	cur.Data = map[string][]byte{"authorized_keys": []byte(want)}
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update secret %s/%s: %w", ns, cur.Name, err)
	}
	return nil
}

// ensureQuota creates the namespace quota when the spec declares caps, and
// removes it when the last cap is dropped.
func (r *WorkspaceReconciler) ensureQuota(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) error {
	desired := tenancy.ResourceQuota(ws, ns)
	var cur corev1.ResourceQuota
	key := client.ObjectKey{Namespace: ns, Name: tenancy.QuotaName}
	err := r.Get(ctx, key, &cur)
	if desired == nil {
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("get resourcequota %s/%s: %w", ns, key.Name, err)
		}
		if err := r.Delete(ctx, &cur); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete resourcequota %s/%s: %w", ns, key.Name, err)
		}
		return nil
	}
	switch {
	case apierrors.IsNotFound(err):
		if err := controllerutil.SetControllerReference(ws, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own resourcequota: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create resourcequota %s/%s: %w", ns, key.Name, err)
		}
	case err != nil:
		return fmt.Errorf("get resourcequota %s/%s: %w", ns, key.Name, err)
	default:
		cur.Spec.Hard = desired.Spec.Hard
		if err := r.Update(ctx, &cur); err != nil {
			return fmt.Errorf("update resourcequota %s/%s: %w", ns, key.Name, err)
		}
	}
	return nil
}

// finalize removes the tenant namespaces once every owned object is gone.
func (r *WorkspaceReconciler) finalize(ctx context.Context, ws *workspacev1alpha1.Workspace) error {
	if !kubeutil.HasFinalizer(ws, wellknown.FinalizerWorkspace) {
		return nil
	}
	for _, ns := range []string{wellknown.BuildNamespace(ws.Name), wellknown.WorkspaceNamespace(ws.Name)} {
		if ns == wellknown.SystemNamespace {
			continue
		}
		obj := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}}
		// Only delete a namespace this workspace actually owns; a name clash
		// with a platform namespace must never destroy it.
		var live corev1.Namespace
		if err := r.Get(ctx, client.ObjectKey{Name: ns}, &live); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return fmt.Errorf("get namespace %s: %w", ns, err)
		}
		if live.Labels[wellknown.LabelWorkspace] != ws.Name {
			continue
		}
		if err := kubeutil.DeleteIfExists(ctx, r.Client, obj); err != nil {
			return err
		}
	}

	base := ws.DeepCopy()
	kubeutil.RemoveFinalizer(ws, wellknown.FinalizerWorkspace)
	return r.Patch(ctx, ws, client.MergeFrom(base))
}

func (r *WorkspaceReconciler) setCondition(ws *workspacev1alpha1.Workspace, condType string, status metav1.ConditionStatus, reason, msg string) {
	kubeutil.SetCondition(&ws.Status.Conditions, &metav1.Condition{
		Type:               condType,
		Status:             status,
		Reason:             reason,
		Message:            msg,
		ObservedGeneration: ws.Generation,
	})
}

func (r *WorkspaceReconciler) writeStatus(ctx context.Context, ws, base *workspacev1alpha1.Workspace) error {
	ws.Status.ObservedGeneration = ws.Generation
	if err := r.Status().Patch(ctx, ws, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch workspace status: %w", err)
	}
	return nil
}

// syncDevBoxSuspension cascades Workspace.spec.suspend to DevBoxes inside the
// workspace namespace, tagging them with DiagWorkspaceSuspended so an unsuspend
// only restores boxes paused by the workspace rather than manually by users.
func (r *WorkspaceReconciler) syncDevBoxSuspension(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) error {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		if meta.IsNoMatchError(err) || runtime.IsNotRegisteredError(err) {
			return nil
		}
		return fmt.Errorf("list devboxes in %s: %w", ns, err)
	}
	for i := range list.Items {
		db := &list.Items[i]
		if !db.DeletionTimestamp.IsZero() {
			continue
		}
		if ws.Spec.Suspend {
			if db.Spec.Suspend != nil && *db.Spec.Suspend {
				continue
			}
			db.Spec.Suspend = kubeutil.PtrTo(true)
			kubeutil.ApplyAnnotation(db, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended)
			if err := r.Update(ctx, db); err != nil && !apierrors.IsNotFound(err) {
				return fmt.Errorf("suspend devbox %s/%s for workspace suspension: %w", ns, db.Name, err)
			}
			continue
		}
		if db.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagWorkspaceSuspended {
			continue
		}
		kubeutil.RemoveAnnotation(db, wellknown.AnnotationDiagnosisCode)
		db.Spec.Suspend = kubeutil.PtrTo(false)
		if err := r.Update(ctx, db); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("resume devbox %s/%s after workspace unsuspension: %w", ns, db.Name, err)
		}
	}
	return nil
}
