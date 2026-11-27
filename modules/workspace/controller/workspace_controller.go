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
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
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
	"github.com/scclabs/kubeport/modules/workspace/pkg/capacity"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// WorkspaceReconciler materializes a tenant's physical isolation boundary.
//
// A Workspace is a promise about physical isolation: create it and the tenant
// gets a namespace, an authorized_keys secret from its SSHKey objects, a
// ResourceQuota, and a default east-west isolation NetworkPolicy. Deleting it
// removes all of those namespaces and owned objects.
type WorkspaceReconciler struct {
	client.Client
}

// condition types this reconciler owns.
const (
	condNamespace     = "NamespaceReady"
	condKeys          = "AuthorizedKeysReady"
	condQuota         = "QuotaReady"
	condNetPol        = "NetworkIsolationReady"
	condManagedQueues = "ManagedQueuesReady"
)

// SetupWithManager registers the workspace controller.
func (r *WorkspaceReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&workspacev1alpha1.Workspace{}, builder.WithPredicates(predicate.GenerationChangedPredicate{})).
		Owns(&corev1.Namespace{}).
		Owns(&workspacev1alpha1.Queue{}).
		Watches(&workspacev1alpha1.SSHKey{}, handler.EnqueueRequestsFromMapFunc(r.workspaceForSSHKey)).
		Watches(&corev1.Pod{}, handler.EnqueueRequestsFromMapFunc(r.workspaceForGPUPod)).
		Watches(&workspacev1alpha1.ComputeCohort{}, handler.EnqueueRequestsFromMapFunc(r.allWorkspaces)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.allWorkspaces)).
		Named("workspace").
		Complete(r)
}

func (r *WorkspaceReconciler) allWorkspaces(ctx context.Context, _ client.Object) []reconcile.Request {
	var list workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// workspaceForSSHKey maps an SSHKey change to the owning Workspace so the
// tenant authorized_keys secret is rebuilt immediately.
func (r *WorkspaceReconciler) workspaceForSSHKey(ctx context.Context, obj client.Object) []reconcile.Request {
	return r.workspaceForNamespace(ctx, obj.GetNamespace())
}

func (r *WorkspaceReconciler) workspaceForGPUPod(ctx context.Context, obj client.Object) []reconcile.Request {
	pod, ok := obj.(*corev1.Pod)
	if !ok || podGPURequests(pod) <= 0 {
		return nil
	}
	if ws := strings.TrimSpace(pod.Labels[wellknown.LabelWorkspace]); ws != "" {
		return []reconcile.Request{{NamespacedName: client.ObjectKey{Name: ws}}}
	}
	return r.workspaceForNamespace(ctx, pod.Namespace)
}

func (r *WorkspaceReconciler) workspaceForNamespace(ctx context.Context, ns string) []reconcile.Request {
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

	var cohorts workspacev1alpha1.ComputeCohortList
	if err := r.List(ctx, &cohorts); err != nil && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
		return ctrl.Result{}, fmt.Errorf("list computecohorts: %w", err)
	}
	effectiveCohort := capacity.EffectiveWorkspaceCohort(&ws, hasDefaultRootCohort(cohorts.Items))
	ws.Status.EffectiveCohort = effectiveCohort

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
	if err := r.syncNamespaceCohortLabel(ctx, ns, effectiveCohort); err != nil {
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
	if err := r.syncNamespaceCohortLabel(ctx, buildNS, effectiveCohort); err != nil {
		return ctrl.Result{}, err
	}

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

	if err := r.ensureManagedQueues(ctx, &ws, ns, cohorts.Items); err != nil {
		_ = r.writeStatus(ctx, &ws, base)
		return ctrl.Result{}, err
	}
	allocatedGPUs, err := r.computeWorkspaceAllocatedGPUs(ctx, &ws, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	ws.Status.AllocatedGPUs = allocatedGPUs

	ready := kubeutil.IsConditionTrue(ws.Status.Conditions, condNamespace)
	ws.Status.Phase = tenancy.Phase(&ws, ready)
	ws.Status.ObservedGeneration = ws.Generation

	if err := r.writeStatus(ctx, &ws, base); err != nil {
		return ctrl.Result{}, err
	}
	return ctrl.Result{}, nil
}

func hasDefaultRootCohort(cohorts []workspacev1alpha1.ComputeCohort) bool {
	for i := range cohorts {
		if cohorts[i].Name == wellknown.DefaultComputeCohort {
			return true
		}
	}
	return false
}

// ensureManagedQueues reconciles the workspace's managed "ondemand" and "spot"
// Queue objects when enabled (via explicit ManagedQueues, ComputeQuotas/SpotQuota,
// or presence of a ComputeCohort).
func (r *WorkspaceReconciler) ensureManagedQueues(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string, cohorts []workspacev1alpha1.ComputeCohort) error {
	var pools workspacev1alpha1.ResourcePoolList
	if err := r.List(ctx, &pools); err != nil && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
		r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "ListPoolsFailed", err.Error())
		return fmt.Errorf("list resourcepools: %w", err)
	}

	if !capacity.ShouldManageWorkspaceQueues(ws, cohorts) {
		reason := "Inactive"
		msg := "managed queues inactive (no ComputeCohort or ComputeQuotas configured)"
		if ws.Spec.ManagedQueues != nil && !*ws.Spec.ManagedQueues {
			if err := r.pruneManagedQueues(ctx, ns, map[string]*workspacev1alpha1.Queue{}); err != nil {
				r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "PruneFailed", err.Error())
				return err
			}
			reason = "Disabled"
			msg = "managed queues explicitly disabled via spec.managedQueues"
		}
		ws.Status.ManagedQueues = nil
		r.setCondition(ws, condManagedQueues, metav1.ConditionTrue, reason, msg)
		return nil
	}

	desired := capacity.BuildManagedQueues(ws, cohorts, pools.Items)
	wantByName := make(map[string]*workspacev1alpha1.Queue, len(desired))
	for _, q := range desired {
		wantByName[q.Name] = q
	}
	if err := r.pruneManagedQueues(ctx, ns, wantByName); err != nil {
		r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "PruneFailed", err.Error())
		return err
	}

	liveQueues := make([]workspacev1alpha1.WorkspaceQueueStatus, 0, len(desired))
	for _, q := range desired {
		if err := controllerutil.SetControllerReference(ws, q, r.Scheme()); err != nil {
			r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "ApplyFailed", err.Error())
			return fmt.Errorf("own managed queue %s/%s: %w", ns, q.Name, err)
		}
		var cur workspacev1alpha1.Queue
		err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: q.Name}, &cur)
		liveQ := q
		switch {
		case apierrors.IsNotFound(err):
			if err := r.Create(ctx, q); err != nil && !apierrors.IsAlreadyExists(err) {
				r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "ApplyFailed", err.Error())
				return fmt.Errorf("create managed queue %s/%s: %w", ns, q.Name, err)
			}
			if getErr := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: q.Name}, &cur); getErr == nil {
				liveQ = &cur
			}
		case err != nil:
			r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "ApplyFailed", err.Error())
			return fmt.Errorf("get managed queue %s/%s: %w", ns, q.Name, err)
		default:
			liveQ = &cur
			if !apiequality.Semantic.DeepEqual(cur.Spec, q.Spec) ||
				!maps.Equal(cur.Labels, q.Labels) ||
				!maps.Equal(cur.Annotations, q.Annotations) ||
				!apiequality.Semantic.DeepEqual(cur.GetOwnerReferences(), q.GetOwnerReferences()) {
				cur.Spec = q.Spec
				cur.Labels = maps.Clone(q.Labels)
				cur.Annotations = maps.Clone(q.Annotations)
				cur.SetOwnerReferences(q.GetOwnerReferences())
				if err := r.Update(ctx, &cur); err != nil {
					r.setCondition(ws, condManagedQueues, metav1.ConditionFalse, "ApplyFailed", err.Error())
					return fmt.Errorf("update managed queue %s/%s: %w", ns, q.Name, err)
				}
			}
		}
		liveQueues = append(liveQueues, workspacev1alpha1.WorkspaceQueueStatus{
			Name:        liveQ.Name,
			QueueClass:  liveQ.Spec.QueueClass,
			State:       liveQ.Status.State,
			RunningJobs: liveQ.Status.RunningJobs,
			PendingJobs: liveQ.Status.PendingJobs,
			AdmittedGPU: liveQ.Status.AdmittedGPU,
		})
	}
	sort.Slice(liveQueues, func(i, j int) bool { return liveQueues[i].Name < liveQueues[j].Name })
	ws.Status.ManagedQueues = liveQueues
	r.setCondition(ws, condManagedQueues, metav1.ConditionTrue, "Applied", fmt.Sprintf("reconciled %d managed queue(s)", len(liveQueues)))
	return nil
}

func (r *WorkspaceReconciler) pruneManagedQueues(ctx context.Context, ns string, keep map[string]*workspacev1alpha1.Queue) error {
	var existing workspacev1alpha1.QueueList
	if err := r.List(ctx, &existing, client.InNamespace(ns)); err != nil {
		return fmt.Errorf("list queues in %s: %w", ns, err)
	}
	for i := range existing.Items {
		q := &existing.Items[i]
		if q.Annotations[capacity.ManagedQueueAnnotation] != "true" {
			continue
		}
		if _, ok := keep[q.Name]; ok {
			continue
		}
		if err := r.Delete(ctx, q); err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("delete stale managed queue %s/%s: %w", ns, q.Name, err)
		}
	}
	return nil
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

// ensureAuthorizedKeys keeps the tenant key secret in step with all registered
// SSHKey objects in the workspace namespace.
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
	if apiequality.Semantic.DeepEqual(ws.Status, base.Status) {
		return nil
	}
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

func (r *WorkspaceReconciler) computeWorkspaceAllocatedGPUs(ctx context.Context, ws *workspacev1alpha1.Workspace, ns string) (map[string]int32, error) {
	byFam := map[string]int32{}

	var ondemandQ workspacev1alpha1.Queue
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: wellknown.QueueOnDemand}, &ondemandQ)
	if err == nil {
		for flavorName, count := range ondemandQ.Status.AdmittedByFlavor {
			if count <= 0 {
				continue
			}
			if fam, ok := capacity.FlavorFamilyKey(flavorName); ok {
				byFam[fam] += count
			}
		}
	} else if !apierrors.IsNotFound(err) && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
		return nil, fmt.Errorf("get queue %s/%s: %w", ns, wellknown.QueueOnDemand, err)
	}

	var pods corev1.PodList
	if err := r.List(ctx, &pods, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list pods in %s: %w", ns, err)
	}
	podByFam := map[string]int32{}
	for i := range pods.Items {
		p := &pods.Items[i]
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if isReclaimableSpotPod(p) {
			continue
		}
		gpuReq := podGPURequests(p)
		if gpuReq <= 0 {
			continue
		}
		fam := r.podHardwareFamily(ctx, ws, p)
		podByFam[fam] += gpuReq
	}
	for fam, count := range podByFam {
		if count > byFam[fam] {
			byFam[fam] = count
		}
	}
	if len(byFam) == 0 {
		return nil, nil
	}
	return byFam, nil
}

func (r *WorkspaceReconciler) podHardwareFamily(ctx context.Context, ws *workspacev1alpha1.Workspace, p *corev1.Pod) string {
	if model := strings.TrimSpace(p.Spec.NodeSelector[wellknown.LabelGPUModel]); model != "" {
		rdma := p.Spec.NodeSelector[wellknown.LabelNetworkRDMA] == "true"
		return wellknown.HardwareFamilyKey(model, rdma)
	}
	if poolName := strings.TrimSpace(p.Labels[wellknown.LabelResourcePool]); poolName != "" {
		var rp workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: poolName}, &rp); err == nil && strings.TrimSpace(rp.Spec.GPUModel) != "" {
			return wellknown.HardwareFamilyKey(rp.Spec.GPUModel, rp.Spec.RDMAEnabled)
		}
	}
	if ws != nil && len(ws.Spec.ComputeQuotas) == 1 {
		q := ws.Spec.ComputeQuotas[0]
		if !slices.Contains([]string{"", wellknown.GPUModelCPU}, strings.ToLower(strings.TrimSpace(q.GPUModel))) {
			return wellknown.HardwareFamilyKey(q.GPUModel, q.RDMA)
		}
	}
	return "generic"
}
