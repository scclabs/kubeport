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
	"time"

	corev1 "k8s.io/api/core/v1"
	networkingv1 "k8s.io/api/networking/v1"
	apiequality "k8s.io/apimachinery/pkg/api/equality"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/sandbox/pkg/sandboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// RequeueSandbox re-checks a warm or claimed sandbox. It is short because a
// warm sandbox's whole value is being noticed as ready quickly — a claim that
// waits on a stale cache pays that latency.
const RequeueSandbox = 15 * time.Second

// SandboxReconciler materializes one Sandbox as a pod plus its egress policy.
//
// It deliberately knows nothing about claims: the claim controller sets
// status.claimRef, this controller reacts to it. That split is what lets a
// released sandbox return to the pool without either controller holding a
// lock over the other.
type SandboxReconciler struct {
	client.Client
	Now func() time.Time
}

// SetupWithManager registers the sandbox controller.
func (r *SandboxReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Now == nil {
		r.Now = time.Now
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&sandboxv1alpha1.Sandbox{}).
		Owns(&corev1.Pod{}).
		Owns(&networkingv1.NetworkPolicy{}).
		Named("sandbox").
		Complete(r)
}

// Reconcile materializes the pod and policy for one sandbox.
func (r *SandboxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var sbx sandboxv1alpha1.Sandbox
	if err := r.Get(ctx, req.NamespacedName, &sbx); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := sbx.DeepCopy()
	now := time.Now()
	if r.Now != nil {
		now = r.Now()
	}
	ns := sbx.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&sbx, sbx.Spec.Workspace); err != nil {
		r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse, "InvalidWorkspace", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &sbx, base)
	}

	if !sbx.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &sbx, ns)
	}

	if kubeutil.AddFinalizer(&sbx, wellknown.FinalizerSandbox) {
		if err := r.Patch(ctx, &sbx, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add sandbox finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// The pool is read on every pass rather than copied into the sandbox:
	// an operator retuning warm size, image or isolation expects live
	// sandboxes to follow, not only newly created ones.
	var pool sandboxv1alpha1.SandboxPool
	if err := r.Get(ctx, client.ObjectKey{Name: sbx.Spec.Pool, Namespace: ns}, &pool); err != nil {
		if apierrors.IsNotFound(err) {
			// The pool is gone; the sandbox is garbage. Deleting it lets the
			// claim controller see the disappearance and fail/rebind.
			return ctrl.Result{}, client.IgnoreNotFound(r.Delete(ctx, &sbx))
		}
		return ctrl.Result{}, fmt.Errorf("get sandboxpool %s: %w", sbx.Spec.Pool, err)
	}
	if sbx.Spec.Workspace == "" {
		sbx.Spec.Workspace = pool.Spec.Workspace
		if ns == "" && sbx.Spec.Workspace != "" {
			ns = wellknown.WorkspaceNamespace(sbx.Spec.Workspace)
		}
	}

	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: pool.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse,
				"InstanceTypeNotFound", "instance type "+pool.Spec.InstanceType+" does not exist")
			return ctrl.Result{RequeueAfter: time.Minute}, r.writeStatus(ctx, &sbx, base)
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype %s: %w", pool.Spec.InstanceType, err)
	}

	var rpSpec *workspacev1alpha1.ResourcePoolSpec
	if pool.Spec.ResourcePool != "" {
		var rp workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: pool.Spec.ResourcePool}, &rp); err != nil {
			if apierrors.IsNotFound(err) {
				r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse,
					"ResourcePoolNotFound", "resource pool "+pool.Spec.ResourcePool+" does not exist")
				return ctrl.Result{RequeueAfter: time.Minute}, r.writeStatus(ctx, &sbx, base)
			}
			return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", pool.Spec.ResourcePool, err)
		}
		var wsPtr *workspacev1alpha1.Workspace
		if sbx.Spec.Workspace != "" {
			var fetched workspacev1alpha1.Workspace
			if err := r.Get(ctx, client.ObjectKey{Name: sbx.Spec.Workspace}, &fetched); err == nil {
				wsPtr = &fetched
			} else if !apierrors.IsNotFound(err) {
				return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", sbx.Spec.Workspace, err)
			}
		}
		if err := kubeutil.ValidatePoolAccess(wsPtr, &rp, wellknown.WorkloadSandbox); err != nil {
			r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse, "ResourcePoolDenied", err.Error())
			return ctrl.Result{RequeueAfter: time.Minute}, r.writeStatus(ctx, &sbx, base)
		}
		rpSpec = kubeutil.EffectivePoolSpec(&rp)
	}

	if err := r.ensureNetworkPolicy(ctx, &sbx, &pool, ns); err != nil {
		r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse, "NetworkPolicyApplyFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &sbx, base)
	}
	if err := r.ensurePod(ctx, &sbx, &pool, rpSpec, &it.Spec, ns); err != nil {
		r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse, "PodApplyFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &sbx, base)
	}

	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sandboxpack.PodName(&sbx)}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			// Just created, or deleted out from under us; a short requeue
			// lets the API server's informer catch up.
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get sandbox pod: %w", err)
	}

	sbx.Status.PodName = pod.Name
	sbx.Status.NodeName = pod.Spec.NodeName

	switch {
	case kubeutil.PodReady(&pod):
		r.setState(&sbx, claimedOrWarm(&sbx), metav1.ConditionTrue,
			"Ready", "sandbox is ready for exec")
		if sbx.Status.ClaimedAt == nil && sbx.Status.ClaimRef != "" {
			t := metav1.NewTime(now)
			sbx.Status.ClaimedAt = &t
		}
	case pod.Status.Phase == corev1.PodFailed:
		r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse,
			"PodFailed", "sandbox pod failed: "+pod.Status.Message)
	case pod.Status.Phase == corev1.PodSucceeded:
		// A sandbox is not a job: the process exiting is a crash, and a warm
		// pool must replace it rather than keep advertising an empty shell.
		r.setState(&sbx, wellknown.PhaseFailed, metav1.ConditionFalse,
			"PodExited", "sandbox process exited; the pool will replace this sandbox")
	default:
		r.setState(&sbx, wellknown.PhaseStarting, metav1.ConditionFalse,
			"ContainerCreating", "sandbox pod is starting")
	}

	if err := r.writeStatus(ctx, &sbx, base); err != nil {
		return ctrl.Result{}, err
	}

	// A failed sandbox is reaped by its claim (which rebinds) or by the pool
	// (which prunes). Requeue only the useful states.
	if sbx.Status.Phase == wellknown.PhaseFailed {
		return ctrl.Result{RequeueAfter: time.Minute}, nil
	}
	return ctrl.Result{RequeueAfter: RequeueSandbox}, nil
}

// claimedOrWarm names the phase a ready sandbox reports.
func claimedOrWarm(sbx *sandboxv1alpha1.Sandbox) string {
	if sbx.Status.ClaimRef != "" || sbx.Annotations[wellknown.AnnotationClaimRef] != "" {
		return sandboxpack.PhaseClaimed
	}
	return sandboxpack.PhaseWarm
}

// ensureNetworkPolicy creates the sandbox's egress policy, or updates it when
// the pool's allowlist changed.
//
// Only spec.egress and the labels are copied: NetworkPolicy has no other
// mutating field this module sets, and a full Update would fight the API
// server's defaulting on every pass.
func (r *SandboxReconciler) ensureNetworkPolicy(ctx context.Context, sbx *sandboxv1alpha1.Sandbox, pool *sandboxv1alpha1.SandboxPool, ns string) error {
	desired := sandboxpack.NetworkPolicy(sbx, pool, ns)
	var cur networkingv1.NetworkPolicy
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(sbx, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own networkpolicy: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create networkpolicy %s/%s: %w", ns, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get networkpolicy %s/%s: %w", ns, desired.Name, err)
	}
	if equalEgress(&cur.Spec, &desired.Spec) {
		return nil
	}
	cur.Spec = desired.Spec
	if err := r.Update(ctx, &cur); err != nil {
		return fmt.Errorf("update networkpolicy %s/%s: %w", ns, cur.Name, err)
	}
	return nil
}

// equalEgress reports whether two policies express the same egress rules,
// comparing pod selectors, policy types, peers (CIDRs, exceptions, namespace
// and pod selectors), and destination ports.
func equalEgress(a, b *networkingv1.NetworkPolicySpec) bool {
	return apiequality.Semantic.DeepEqual(a.PodSelector, b.PodSelector) &&
		apiequality.Semantic.DeepEqual(a.PolicyTypes, b.PolicyTypes) &&
		apiequality.Semantic.DeepEqual(a.Egress, b.Egress)
}

// ensurePod creates the sandbox pod when missing.
//
// An existing pod is never recreated: a sandbox's whole promise is that
// in-progress work survives. A spec change reaches it only by releasing the
// claim (which deletes the sandbox) or by the pod failing.
func (r *SandboxReconciler) ensurePod(ctx context.Context, sbx *sandboxv1alpha1.Sandbox, pool *sandboxv1alpha1.SandboxPool, rp *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, ns string) error {
	var sizeLimit string
	if it != nil {
		sizeLimit = it.EphemeralStorage
	}
	claimRef := sbx.Status.ClaimRef
	if claimRef == "" {
		claimRef = sbx.Annotations[wellknown.AnnotationClaimRef]
	}
	shape := &sandboxpack.PodShape{
		Command:   claimedCommand(ctx, r.Client, ns, claimRef),
		Env:       claimedEnv(ctx, r.Client, ns, claimRef),
		SizeLimit: sizeLimit,
	}
	desired := sandboxpack.PodWithPool(sbx, pool, rp, it, shape)

	var cur corev1.Pod
	err := r.Get(ctx, client.ObjectKeyFromObject(desired), &cur)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get pod %s/%s: %w", ns, desired.Name, err)
	}
	if err := controllerutil.SetControllerReference(sbx, desired, r.Scheme()); err != nil {
		return fmt.Errorf("own pod: %w", err)
	}
	if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create pod %s/%s: %w", ns, desired.Name, err)
	}
	return nil
}

// claimedCommand returns the entrypoint a claim asked for, or nothing.
func claimedCommand(ctx context.Context, c client.Client, ns, claim string) []string {
	if claim == "" {
		return nil
	}
	var sc sandboxv1alpha1.SandboxClaim
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: claim}, &sc); err != nil {
		return nil
	}
	return sc.Spec.Command
}

// claimedEnv returns the claim's environment, or nothing.
func claimedEnv(ctx context.Context, c client.Client, ns, claim string) map[string]string {
	if claim == "" {
		return nil
	}
	var sc sandboxv1alpha1.SandboxClaim
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: claim}, &sc); err != nil {
		return nil
	}
	return sc.Spec.Env
}

// finalize is a no-op beyond releasing the finalizer: the pod and policy are
// owned by this object and are garbage-collected with it.
func (r *SandboxReconciler) finalize(ctx context.Context, sbx *sandboxv1alpha1.Sandbox, ns string) error {
	if !kubeutil.HasFinalizer(sbx, wellknown.FinalizerSandbox) {
		return nil
	}
	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: sandboxpack.PodName(sbx)}, &pod); err == nil {
		if metav1.IsControlledBy(&pod, sbx) {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &pod); err != nil {
				return err
			}
		}
	} else if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get sandbox pod during finalize: %w", err)
	}
	base := sbx.DeepCopy()
	kubeutil.RemoveFinalizer(sbx, wellknown.FinalizerSandbox)
	if err := r.Patch(ctx, sbx, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("remove sandbox finalizer: %w", err)
	}
	return nil
}

func (r *SandboxReconciler) setState(sbx *sandboxv1alpha1.Sandbox, phase string, status metav1.ConditionStatus, reason, msg string) {
	sbx.Status.Phase = phase
	kubeutil.SetCondition(&sbx.Status.Conditions, &metav1.Condition{
		Type: condSandboxReady, Status: status, Reason: reason, Message: msg, ObservedGeneration: sbx.Generation,
	})
}

func (r *SandboxReconciler) writeStatus(ctx context.Context, sbx, base *sandboxv1alpha1.Sandbox) error {
	sbx.Status.ObservedGeneration = sbx.Generation
	if err := r.Status().Patch(ctx, sbx, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sandbox status: %w", err)
	}
	return nil
}
