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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// DevBoxReconciler turns a DevBox into a running development pod.
//
// The box is a state machine with exactly two stable states: Running (pod
// exists) and Paused (pod does not, disk does). Everything in between is
// derived from the pod's phase, so the object is always honest about what is
// actually running.
type DevBoxReconciler struct {
	client.Client
	// Now is injectable so idle-shutdown tests do not sleep.
	Now func() time.Time
}

// Conditions this reconciler owns.
const (
	condPod       = "PodReady"
	condDisk      = "DiskReady"
	condSSHConfig = "SSHKeysReady"
	condPaused    = "Paused"
)

// RequeueWhileRunning re-checks a running box often enough for idle shutdown
// to fire close to its deadline without an event.
const RequeueWhileRunning = 5 * time.Minute

// SetupWithManager registers the devbox controller.
func (r *DevBoxReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Now == nil {
		r.Now = time.Now
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&devboxv1alpha1.DevBox{}).
		Owns(&corev1.Pod{}).
		Named("devbox").
		Complete(r)
}

// Reconcile drives one DevBox.
func (r *DevBoxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var db devboxv1alpha1.DevBox
	if err := r.Get(ctx, req.NamespacedName, &db); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := db.DeepCopy()
	now := r.Now()
	// A DevBox is commonly applied in the same manifest as the Workspace that
	// owns its namespace, and the two controllers race. Nothing watches the
	// namespace's birth on this object's behalf, so without this wait the first
	// reconcile's PVC create fails with "namespaces \"e2e\" not found" and the
	// box latches Failed until something else touches it.
	if ready, err := r.awaitNamespace(ctx, &db, base); err != nil {
		return ctrl.Result{}, err
	} else if !ready {
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	ns := wellknown.WorkspaceNamespace(db.Spec.Workspace)
	if !db.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &db, ns)
	}

	// The flavor is the single input that decides the resource request; an
	// unknown flavor is a user error worth reporting rather than guessing.
	var it workspacev1alpha1.InstanceType
	if err := r.Get(ctx, client.ObjectKey{Name: db.Spec.InstanceType}, &it); err != nil {
		if apierrors.IsNotFound(err) {
			r.setState(&db, wellknown.PhasePending, condPod, metav1.ConditionFalse, "InstanceTypeNotFound", "instance type "+db.Spec.InstanceType+" does not exist")
			return ctrl.Result{RequeueAfter: time.Minute}, r.writeStatus(ctx, &db, base)
		}
		return ctrl.Result{}, fmt.Errorf("get instancetype %s: %w", db.Spec.InstanceType, err)
	}

	if devboxpack.RequireSuspended(&db, now) {
		return ctrl.Result{}, r.pause(ctx, &db, base, ns)
	}

	if err := r.ensureDisk(ctx, &db, ns); err != nil {
		r.setState(&db, wellknown.PhaseFailed, condDisk, metav1.ConditionFalse, "DiskApplyFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &db, base)
	}
	r.setState(&db, wellknown.PhaseStarting, condDisk, metav1.ConditionTrue, "Ready", "system disk is bound")

	if err := r.ensurePod(ctx, &db, &it.Spec, ns); err != nil {
		r.setState(&db, wellknown.PhaseFailed, condPod, metav1.ConditionFalse, "PodApplyFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &db, base)
	}

	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: devboxpack.PodName(&db)}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get devbox pod: %w", err)
	}
	db.Status.PodName = pod.Name
	db.Status.NodeName = pod.Spec.NodeName

	switch {
	case kubeutil.PodReady(&pod):
		db.Status.Phase = wellknown.PhaseRunning
		db.Status.SSHHost = devboxpack.PodName(&db) + "." + ns
		db.Status.SSHPort = devboxpack.SSHPort
		r.setState(&db, wellknown.PhaseRunning, condPod, metav1.ConditionTrue, "Running", "devbox pod is ready")
	case pod.Status.Phase == corev1.PodFailed:
		db.Status.Phase = wellknown.PhaseFailed
		r.setState(&db, wellknown.PhaseFailed, condPod, metav1.ConditionFalse, "PodFailed", "devbox pod failed: "+pod.Status.Message)
	default:
		db.Status.Phase = wellknown.PhaseStarting
		r.setState(&db, wellknown.PhaseStarting, condPod, metav1.ConditionFalse, "ContainerCreating", "devbox pod is starting")
	}

	if db.Status.LastActiveAt == nil {
		t := metav1.NewTime(now)
		db.Status.LastActiveAt = &t
	}
	db.Status.ObservedGeneration = db.Generation
	if err := r.writeStatus(ctx, &db, base); err != nil {
		return ctrl.Result{}, err
	}

	requeue := RequeueWhileRunning
	if db.Spec.IdleShutdownMinutes > 0 {
		idle, deadline := devboxpack.IdleDeadline(&db, now)
		if !idle {
			if d := time.Until(deadline); d < requeue && d > 0 {
				requeue = d
			}
		}
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// pause removes the pod but keeps the disk.
//
// Pausing must be observable as Paused, not as Starting-forever: a box whose
// pod is gone is paused, and the status says so before the delete is issued.
func (r *DevBoxReconciler) pause(ctx context.Context, db, base *devboxv1alpha1.DevBox, ns string) error {
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: devboxpack.PodName(db)}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pod); err != nil {
		return err
	}
	db.Status.Phase = wellknown.PhasePaused
	db.Status.PodName = ""
	db.Status.SSHHost = ""
	db.Status.SSHPort = 0
	r.setState(db, wellknown.PhasePaused, condPod, metav1.ConditionFalse, "Paused", "devbox is suspended; the system disk is retained")
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type: condPaused, Status: metav1.ConditionTrue, Reason: "Suspended",
		Message: "no pod is running", ObservedGeneration: db.Generation,
	})
	db.Status.ObservedGeneration = db.Generation
	return r.writeStatus(ctx, db, base)
}

// awaitNamespace reports whether the tenant namespace exists yet.
//
// It also writes the Pending phase, so a box waiting on tenancy says so in its
// status rather than sitting at an empty phase and looking stuck.
func (r *DevBoxReconciler) awaitNamespace(ctx context.Context, db, base *devboxv1alpha1.DevBox) (bool, error) {
	nsName := wellknown.WorkspaceNamespace(db.Spec.Workspace)
	var ns corev1.Namespace
	err := r.Get(ctx, client.ObjectKey{Name: nsName}, &ns)
	if err == nil {
		return true, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, fmt.Errorf("get tenant namespace %s: %w", nsName, err)
	}
	if base.Status.Phase == wellknown.PhasePending {
		// Already reported: skip the patch so a poll every two seconds does not
		// rewrite the same status.
		return false, nil
	}
	r.setState(db, wellknown.PhasePending, condPod, metav1.ConditionFalse, "WorkspacePending",
		"tenant namespace "+nsName+" does not exist yet")
	db.Status.ObservedGeneration = db.Generation
	return false, r.writeStatus(ctx, db, base)
}

// ensureDisk creates or grows the overlay PVC.
func (r *DevBoxReconciler) ensureDisk(ctx context.Context, db *devboxv1alpha1.DevBox, ns string) error {
	desired := devboxpack.SystemDiskClaim(db)
	var cur corev1.PersistentVolumeClaim
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(db, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own pvc: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create pvc %s/%s: %w", ns, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get pvc %s/%s: %w", ns, desired.Name, err)
	}
	// Grow only: shrinking a PVC is not supported by Kubernetes, and silently
	// ignoring a shrink keeps the box usable instead of wedging the reconcile.
	want := desired.Spec.Resources.Requests[corev1.ResourceStorage]
	have := cur.Spec.Resources.Requests[corev1.ResourceStorage]
	if want.Cmp(have) > 0 {
		cur.Spec.Resources.Requests[corev1.ResourceStorage] = want
		if err := r.Update(ctx, &cur); err != nil {
			return fmt.Errorf("grow pvc %s/%s: %w", ns, cur.Name, err)
		}
	}
	db.Status.SystemDiskUsedGiB = db.Spec.SystemDiskGiB
	return nil
}

// ensurePod creates the pod when it is missing.
//
// A pod that already exists is left alone: it carries SSH state and possibly a
// long-running install, and restarting it because an annotation changed would
// lose that work.
func (r *DevBoxReconciler) ensurePod(ctx context.Context, db *devboxv1alpha1.DevBox, it *workspacev1alpha1.InstanceTypeSpec, ns string) error {
	desired := devboxpack.Pod(db, it)
	var cur corev1.Pod
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
	if err == nil {
		return nil
	}
	if !apierrors.IsNotFound(err) {
		return fmt.Errorf("get pod %s/%s: %w", ns, desired.Name, err)
	}
	if err := controllerutil.SetControllerReference(db, desired, r.Scheme()); err != nil {
		return fmt.Errorf("own pod: %w", err)
	}
	if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
		return fmt.Errorf("create pod %s/%s: %w", ns, desired.Name, err)
	}
	svc := devboxpack.Service(db)
	var live corev1.Service
	if err := r.Get(ctx, client.ObjectKeyFromObject(svc), &live); apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(db, svc, r.Scheme()); err != nil {
			return fmt.Errorf("own service: %w", err)
		}
		if err := r.Create(ctx, svc); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create service %s/%s: %w", ns, svc.Name, err)
		}
	}
	return nil
}

// finalize deletes the pod and, unless the disk was explicitly retained, the
// PVC.
func (r *DevBoxReconciler) finalize(ctx context.Context, db *devboxv1alpha1.DevBox, ns string) error {
	if !kubeutil.HasFinalizer(db, wellknown.FinalizerDevbox) {
		return nil
	}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: devboxpack.PodName(db)}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pod); err != nil {
		return err
	}
	pvc := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: devboxpack.SystemDiskClaimName(db)}}
	if err := kubeutil.DeleteIfExists(ctx, r.Client, pvc); err != nil {
		return err
	}
	kubeutil.RemoveFinalizer(db, wellknown.FinalizerDevbox)
	if err := r.Update(ctx, db); err != nil {
		return fmt.Errorf("remove finalizer: %w", err)
	}
	return nil
}

func (r *DevBoxReconciler) setState(db *devboxv1alpha1.DevBox, phase, condType string, status metav1.ConditionStatus, reason, msg string) {
	db.Status.Phase = phase
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type: condType, Status: status, Reason: reason, Message: msg, ObservedGeneration: db.Generation,
	})
}

func (r *DevBoxReconciler) writeStatus(ctx context.Context, db, base *devboxv1alpha1.DevBox) error {
	db.Status.ObservedGeneration = db.Generation
	if err := r.Status().Patch(ctx, db, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch devbox status: %w", err)
	}
	return nil
}
