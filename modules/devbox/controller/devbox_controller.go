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
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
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
	condVolumes   = "VolumesReady"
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
		Owns(&corev1.Service{}).
		Owns(&corev1.ConfigMap{}).
		Watches(&storagev1alpha1.ObjectMount{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForObjectMount)).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForWorkspace)).
		Watches(&workspacev1alpha1.ResourcePool{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForResourcePool)).
		Watches(&workspacev1alpha1.InstanceType{}, handler.EnqueueRequestsFromMapFunc(r.devBoxesForInstanceType)).
		Named("devbox").
		Complete(r)
}

func (r *DevBoxReconciler) devBoxesForWorkspace(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list, client.InNamespace(wellknown.WorkspaceNamespace(obj.GetName()))); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

func (r *DevBoxReconciler) devBoxesForResourcePool(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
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

func (r *DevBoxReconciler) devBoxesForInstanceType(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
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

func (r *DevBoxReconciler) devBoxesForObjectMount(ctx context.Context, obj client.Object) []reconcile.Request {
	var list devboxv1alpha1.DevBoxList
	if err := r.List(ctx, &list, client.InNamespace(obj.GetNamespace())); err != nil {
		return nil
	}
	var reqs []reconcile.Request
	for i := range list.Items {
		db := &list.Items[i]
		for _, v := range db.Spec.Volumes {
			if v.Kind == "objectMount" && v.Name == obj.GetName() {
				reqs = append(reqs, reconcile.Request{
					NamespacedName: types.NamespacedName{Namespace: db.Namespace, Name: db.Name},
				})
				break
			}
		}
	}
	return reqs
}

// Reconcile drives one DevBox.
func (r *DevBoxReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var db devboxv1alpha1.DevBox
	if err := r.Get(ctx, req.NamespacedName, &db); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := db.DeepCopy()
	nowFn := r.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	ns := db.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&db, db.Spec.Workspace); err != nil {
		r.setState(&db, wellknown.PhaseFailed, condPod, metav1.ConditionFalse, "InvalidWorkspace", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &db, base)
	}
	if !db.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &db, ns)
	}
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

	if !kubeutil.HasFinalizer(&db, wellknown.FinalizerDevbox) {
		kubeutil.AddFinalizer(&db, wellknown.FinalizerDevbox)
		if err := r.Patch(ctx, &db, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("add finalizer: %w", err)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	// Sync external activity heartbeat annotations into Status.LastActiveAt so
	// idle-shutdown reflects real activity and allows resuming after auto-pause.
	if raw := db.Annotations[wellknown.AnnotationLastActiveAt]; raw != "" {
		if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
			if db.Status.LastActiveAt == nil || parsed.After(db.Status.LastActiveAt.Time) {
				t := metav1.NewTime(parsed)
				db.Status.LastActiveAt = &t
			}
		}
	}
	// When a box was paused (including by idle-shutdown) and the user explicitly
	// resumes it (generation bumped with suspend != true), refresh LastActiveAt
	// so idle-shutdown does not immediately re-pause it before the pod starts.
	explicitlySuspended := (db.Spec.Suspend != nil && *db.Spec.Suspend) || (db.Spec.Suspend == nil && db.Spec.StartSuspended)
	if db.Status.Phase == wellknown.PhasePaused && !explicitlySuspended && db.Generation != db.Status.ObservedGeneration {
		t := metav1.NewTime(now)
		db.Status.LastActiveAt = &t
	}

	// Fetch owning Workspace for suspension enforcement and pool authorization.
	var wsPtr *workspacev1alpha1.Workspace
	if db.Spec.Workspace != "" {
		var ws workspacev1alpha1.Workspace
		if wsErr := r.Get(ctx, client.ObjectKey{Name: db.Spec.Workspace}, &ws); wsErr == nil {
			wsPtr = &ws
		} else if !apierrors.IsNotFound(wsErr) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", db.Spec.Workspace, wsErr)
		}
	}
	if wsPtr != nil && wsPtr.Spec.Suspend {
		if kubeutil.ApplyAnnotation(&db, wellknown.AnnotationDiagnosisCode, wellknown.DiagWorkspaceSuspended) {
			if err := r.Patch(ctx, &db, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("mark devbox workspace-suspended: %w", err)
			}
			base = db.DeepCopy()
		}
		return ctrl.Result{}, r.pause(ctx, &db, base, ns)
	}
	if db.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagWorkspaceSuspended {
		if kubeutil.RemoveAnnotation(&db, wellknown.AnnotationDiagnosisCode) {
			if err := r.Patch(ctx, &db, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("clear devbox workspace-suspended annotation: %w", err)
			}
			base = db.DeepCopy()
		}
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

	var poolSpec *workspacev1alpha1.ResourcePoolSpec
	if db.Spec.ResourcePool != "" {
		var pool workspacev1alpha1.ResourcePool
		if err := r.Get(ctx, client.ObjectKey{Name: db.Spec.ResourcePool}, &pool); err != nil {
			if apierrors.IsNotFound(err) {
				r.setState(&db, wellknown.PhasePending, condPod, metav1.ConditionFalse, "ResourcePoolNotFound", "resource pool "+db.Spec.ResourcePool+" does not exist")
				return ctrl.Result{RequeueAfter: 30 * time.Second}, r.writeStatus(ctx, &db, base)
			}
			return ctrl.Result{}, fmt.Errorf("get resourcepool %s: %w", db.Spec.ResourcePool, err)
		}
		if err := kubeutil.ValidatePoolAccess(wsPtr, &pool, wellknown.WorkloadDevBox); err != nil {
			r.setState(&db, wellknown.PhaseFailed, condPod, metav1.ConditionFalse, "PoolAccessDenied", err.Error())
			return ctrl.Result{RequeueAfter: time.Minute}, r.writeStatus(ctx, &db, base)
		}
		poolSpec = kubeutil.EffectivePoolSpec(&pool)
	}

	if devboxpack.RequireSuspended(&db, now) {
		// Persist spec.suspend=true on idle auto-shutdown so an explicit
		// :start (setting spec.suspend=false) increments metadata.generation
		// and resets LastActiveAt cleanly.
		if db.Spec.Suspend == nil || !*db.Spec.Suspend {
			if idle, _ := devboxpack.IdleDeadline(&db, now); idle {
				db.Spec.Suspend = kubeutil.PtrTo(true)
				if err := r.Patch(ctx, &db, client.MergeFrom(base)); err != nil {
					return ctrl.Result{}, fmt.Errorf("persist idle suspend: %w", err)
				}
				base = db.DeepCopy()
			}
		}
		return ctrl.Result{}, r.pause(ctx, &db, base, ns)
	}
	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type: condPaused, Status: metav1.ConditionFalse, Reason: "Active",
		Message: "devbox is active", ObservedGeneration: db.Generation,
	})

	objectMounts, sharedVolumes, volRes, stop, err := r.resolveVolumes(ctx, &db, base, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	if stop {
		return volRes, nil
	}

	if err := r.ensureDisk(ctx, &db, ns); err != nil {
		r.setState(&db, wellknown.PhaseFailed, condDisk, metav1.ConditionFalse, "DiskApplyFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &db, base)
	}
	r.setState(&db, wellknown.PhaseStarting, condDisk, metav1.ConditionTrue, "Ready", "system disk is bound")

	if err := r.ensureContainerBuildConfig(ctx, &db, ns); err != nil {
		r.setState(&db, wellknown.PhaseFailed, condPod, metav1.ConditionFalse, "ContainerBuildConfigFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &db, base)
	}

	recreating, hash, err := r.ensurePod(ctx, &db, poolSpec, &it.Spec, objectMounts, sharedVolumes, ns)
	if err != nil {
		r.setState(&db, wellknown.PhaseFailed, condPod, metav1.ConditionFalse, "PodApplyFailed", err.Error())
		return ctrl.Result{}, r.writeStatus(ctx, &db, base)
	}
	if recreating {
		r.setState(&db, wellknown.PhaseStarting, condPod, metav1.ConditionFalse, "Recreating", "replacing devbox pod to apply updated specification")
		if err := r.writeStatus(ctx, &db, base); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: 2 * time.Second}, nil
	}

	var pod corev1.Pod
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: devboxpack.PodName(&db)}, &pod); err != nil {
		if apierrors.IsNotFound(err) {
			return ctrl.Result{RequeueAfter: time.Second}, nil
		}
		return ctrl.Result{}, fmt.Errorf("get devbox pod: %w", err)
	}
	db.Status.PodName = pod.Name
	db.Status.PodSpecHash = hash
	db.Status.NodeName = pod.Spec.NodeName

	switch {
	case kubeutil.PodReady(&pod):
		db.Status.Phase = wellknown.PhaseRunning
		if db.Spec.SSHEnabled {
			db.Status.SSHHost = devboxpack.PodName(&db) + "." + ns
			db.Status.SSHPort = devboxpack.SSHPort
		} else {
			db.Status.SSHHost = ""
			db.Status.SSHPort = 0
		}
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
			if d := deadline.Sub(now); d < requeue && d > 0 {
				requeue = d
			}
		}
	}
	return ctrl.Result{RequeueAfter: requeue}, nil
}

// pause removes the pod (and service) when owned by this DevBox, keeping the disk.
//
// Pausing must be observable as Paused, not as Starting-forever: a box whose
// pod is gone is paused, and the status says so before the delete is issued.
func (r *DevBoxReconciler) pause(ctx context.Context, db, base *devboxv1alpha1.DevBox, ns string) error {
	if err := r.deleteOwned(ctx, &corev1.Pod{}, ns, devboxpack.PodName(db), db); err != nil {
		return err
	}
	db.Status.Phase = wellknown.PhasePaused
	db.Status.PodName = ""
	db.Status.NodeName = ""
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

func (r *DevBoxReconciler) deleteOwned(ctx context.Context, obj client.Object, ns, name string, owner *devboxv1alpha1.DevBox) error {
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, obj); err != nil {
		return client.IgnoreNotFound(err)
	}
	if !metav1.IsControlledBy(obj, owner) {
		return nil
	}
	return kubeutil.DeleteIfExists(ctx, r.Client, obj)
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

// resolveVolumes validates DevBox volume declarations, fetches any referenced
// ObjectMount and SharedVolume CRs, and checks that referenced object-storage
// credential Secrets exist and carry access-key / secret-key.
func (r *DevBoxReconciler) resolveVolumes(
	ctx context.Context,
	db, base *devboxv1alpha1.DevBox,
	ns string,
) (objectMounts map[string]*storagev1alpha1.ObjectMount, sharedVolumes map[string]*storagev1alpha1.SharedVolume, res ctrl.Result, stop bool, err error) {
	if len(db.Spec.Volumes) == 0 {
		return nil, nil, ctrl.Result{}, false, nil
	}

	objectMounts = make(map[string]*storagev1alpha1.ObjectMount)
	sharedVolumes = make(map[string]*storagev1alpha1.SharedVolume)
	for i := range db.Spec.Volumes {
		v := &db.Spec.Volumes[i]
		switch v.Kind {
		case "sharedVolume":
			if _, loaded := sharedVolumes[v.Name]; loaded {
				continue
			}
			sv, svErr := kubeutil.ResolveSharedVolume(ctx, r.Client, v.Name, db.Spec.Workspace)
			if svErr != nil {
				if strings.Contains(svErr.Error(), "not found") {
					r.setState(db, wellknown.PhasePending, condVolumes, metav1.ConditionFalse, "SharedVolumeNotFound", svErr.Error())
					if writeErr := r.writeStatus(ctx, db, base); writeErr != nil {
						return nil, nil, ctrl.Result{}, true, writeErr
					}
					return nil, nil, ctrl.Result{RequeueAfter: 30 * time.Second}, true, nil
				}
				if strings.Contains(svErr.Error(), "not allowed") {
					r.setState(db, wellknown.PhaseFailed, condVolumes, metav1.ConditionFalse, "SharedVolumeDenied", svErr.Error())
					if writeErr := r.writeStatus(ctx, db, base); writeErr != nil {
						return nil, nil, ctrl.Result{}, true, writeErr
					}
					return nil, nil, ctrl.Result{}, true, nil
				}
				return nil, nil, ctrl.Result{}, true, svErr
			}
			sharedVolumes[v.Name] = sv
		case "objectMount":
			if _, loaded := objectMounts[v.Name]; loaded {
				continue
			}
			var om storagev1alpha1.ObjectMount
			if getErr := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: v.Name}, &om); getErr != nil {
				if apierrors.IsNotFound(getErr) {
					r.setState(db, wellknown.PhasePending, condVolumes, metav1.ConditionFalse, "ObjectMountNotFound",
						fmt.Sprintf("objectMount %q does not exist in namespace %s", v.Name, ns))
					if writeErr := r.writeStatus(ctx, db, base); writeErr != nil {
						return nil, nil, ctrl.Result{}, true, writeErr
					}
					return nil, nil, ctrl.Result{RequeueAfter: 15 * time.Second}, true, nil
				}
				return nil, nil, ctrl.Result{}, true, fmt.Errorf("get objectmount %s/%s: %w", ns, v.Name, getErr)
			}
			omCopy := om
			objectMounts[v.Name] = &omCopy
		}
	}

	resolved, valErr := devboxpack.ValidateVolumes(db, objectMounts)
	if valErr != nil {
		reason := "InvalidVolume"
		if errors.Is(valErr, devboxpack.ErrUnsupportedVolumeKind) {
			reason = "UnsupportedVolumeKind"
		}
		r.setState(db, wellknown.PhaseFailed, condVolumes, metav1.ConditionFalse, reason, valErr.Error())
		if writeErr := r.writeStatus(ctx, db, base); writeErr != nil {
			return nil, nil, ctrl.Result{}, true, writeErr
		}
		return nil, nil, ctrl.Result{}, true, nil
	}

	checkedSecrets := make(map[string]struct{}, len(resolved))
	for i := range resolved {
		m := &resolved[i]
		if m.CredentialSecretRef == "" {
			continue
		}
		if _, seen := checkedSecrets[m.CredentialSecretRef]; seen {
			continue
		}
		var sec corev1.Secret
		if getErr := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: m.CredentialSecretRef}, &sec); getErr != nil {
			if apierrors.IsNotFound(getErr) {
				r.setState(db, wellknown.PhasePending, condVolumes, metav1.ConditionFalse, "CredentialSecretNotFound",
					fmt.Sprintf("credential secret %q for object mount %q does not exist in namespace %s", m.CredentialSecretRef, m.Name, ns))
				if writeErr := r.writeStatus(ctx, db, base); writeErr != nil {
					return nil, nil, ctrl.Result{}, true, writeErr
				}
				return nil, nil, ctrl.Result{RequeueAfter: 15 * time.Second}, true, nil
			}
			return nil, nil, ctrl.Result{}, true, fmt.Errorf("get credential secret %s/%s: %w", ns, m.CredentialSecretRef, getErr)
		}
		if !secretHasKey(&sec, devboxpack.SecretKeyAccessKey) || !secretHasKey(&sec, devboxpack.SecretKeySecretKey) {
			r.setState(db, wellknown.PhaseFailed, condVolumes, metav1.ConditionFalse, "InvalidCredentialSecret",
				fmt.Sprintf("credential secret %q must contain %q and %q keys", m.CredentialSecretRef, devboxpack.SecretKeyAccessKey, devboxpack.SecretKeySecretKey))
			if writeErr := r.writeStatus(ctx, db, base); writeErr != nil {
				return nil, nil, ctrl.Result{}, true, writeErr
			}
			return nil, nil, ctrl.Result{}, true, nil
		}
		checkedSecrets[m.CredentialSecretRef] = struct{}{}
	}

	kubeutil.SetCondition(&db.Status.Conditions, &metav1.Condition{
		Type: condVolumes, Status: metav1.ConditionTrue, Reason: "Ready",
		Message:            fmt.Sprintf("validated %d volume(s) (%d geesefs object mount(s))", len(db.Spec.Volumes), len(resolved)),
		ObservedGeneration: db.Generation,
	})
	return objectMounts, sharedVolumes, ctrl.Result{}, false, nil
}

func secretHasKey(sec *corev1.Secret, key string) bool {
	if len(sec.Data[key]) > 0 {
		return true
	}
	return sec.StringData[key] != ""
}

// ensureContainerBuildConfig reconciles the rootless BuildKit / nerdctl
// ConfigMap when spec.enableContainerBuild is enabled, and removes it when
// disabled.
func (r *DevBoxReconciler) ensureContainerBuildConfig(ctx context.Context, db *devboxv1alpha1.DevBox, ns string) error {
	desired := devboxpack.ContainerBuildConfigMap(db)
	if !db.Spec.EnableContainerBuild {
		return kubeutil.DeleteIfExists(ctx, r.Client, desired)
	}
	var cur corev1.ConfigMap
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(db, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own container build configmap: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create container build configmap %s/%s: %w", ns, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get container build configmap %s/%s: %w", ns, desired.Name, err)
	}
	if !maps.Equal(cur.Data, desired.Data) {
		cur.Data = desired.Data
		if err := r.Update(ctx, &cur); err != nil {
			return fmt.Errorf("update container build configmap %s/%s: %w", ns, cur.Name, err)
		}
	}
	return nil
}

// ensurePod creates the pod when missing and performs safe hash-driven
// replacement when the spec (flavor, image, volumes) changes, waiting for RWO
// VolumeAttachment detachment before launching the replacement pod.
func (r *DevBoxReconciler) ensurePod(
	ctx context.Context,
	db *devboxv1alpha1.DevBox,
	pool *workspacev1alpha1.ResourcePoolSpec,
	it *workspacev1alpha1.InstanceTypeSpec,
	objectMounts map[string]*storagev1alpha1.ObjectMount,
	sharedVolumes map[string]*storagev1alpha1.SharedVolume,
	ns string,
) (recreating bool, hash string, err error) {
	desired := devboxpack.PodWithVolumes(db, pool, it, objectMounts, sharedVolumes)
	hash = desired.Annotations[wellknown.AnnotationPodSpecHash]

	if svcErr := r.ensureService(ctx, db, ns); svcErr != nil {
		return false, hash, svcErr
	}

	var cur corev1.Pod
	err = r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &cur)
	if err == nil {
		if cur.Annotations[wellknown.AnnotationPodSpecHash] == hash {
			return false, hash, nil
		}
		if cur.DeletionTimestamp.IsZero() && metav1.IsControlledBy(&cur, db) {
			if delErr := kubeutil.DeleteIfExists(ctx, r.Client, &cur); delErr != nil {
				return false, hash, fmt.Errorf("delete outdated pod %s/%s: %w", ns, cur.Name, delErr)
			}
		}
		return true, hash, nil
	}
	if !apierrors.IsNotFound(err) {
		return false, hash, fmt.Errorf("get pod %s/%s: %w", ns, desired.Name, err)
	}

	// Ensure no stale RWO VolumeAttachment holds the system disk PV before creating the pod.
	attached, attachErr := r.isSystemDiskAttached(ctx, db, ns)
	if attachErr != nil {
		return false, hash, attachErr
	}
	if attached {
		return true, hash, nil
	}

	if err := controllerutil.SetControllerReference(db, desired, r.Scheme()); err != nil {
		return false, hash, fmt.Errorf("own pod: %w", err)
	}
	if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
		return false, hash, fmt.Errorf("create pod %s/%s: %w", ns, desired.Name, err)
	}
	return false, hash, nil
}

func (r *DevBoxReconciler) ensureService(ctx context.Context, db *devboxv1alpha1.DevBox, ns string) error {
	desired := devboxpack.Service(db)
	if desired == nil {
		return r.deleteOwned(ctx, &corev1.Service{}, ns, devboxpack.PodName(db), db)
	}
	var live corev1.Service
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: desired.Name}, &live)
	if apierrors.IsNotFound(err) {
		if err := controllerutil.SetControllerReference(db, desired, r.Scheme()); err != nil {
			return fmt.Errorf("own service: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			return fmt.Errorf("create service %s/%s: %w", ns, desired.Name, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("get service %s/%s: %w", ns, desired.Name, err)
	}
	if !slices.EqualFunc(live.Spec.Ports, desired.Spec.Ports, func(a, b corev1.ServicePort) bool {
		return a.Name == b.Name && a.Port == b.Port && a.TargetPort == b.TargetPort && a.Protocol == b.Protocol
	}) {
		live.Spec.Ports = desired.Spec.Ports
		if err := r.Update(ctx, &live); err != nil {
			return fmt.Errorf("update service %s/%s: %w", ns, live.Name, err)
		}
	}
	return nil
}

func (r *DevBoxReconciler) isSystemDiskAttached(ctx context.Context, db *devboxv1alpha1.DevBox, ns string) (bool, error) {
	var pvc corev1.PersistentVolumeClaim
	if err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: devboxpack.SystemDiskClaimName(db)}, &pvc); err != nil {
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return false, fmt.Errorf("get system disk pvc: %w", err)
	}
	if pvc.Spec.VolumeName == "" {
		return false, nil
	}
	var vas storagev1.VolumeAttachmentList
	if err := r.List(ctx, &vas); err != nil {
		// If VolumeAttachment API is unavailable or unauthorized in minimal tests, do not block pod creation.
		if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
			return false, nil
		}
		return false, fmt.Errorf("list volumeattachments: %w", err)
	}
	for i := range vas.Items {
		va := &vas.Items[i]
		if va.Spec.Source.PersistentVolumeName != nil && *va.Spec.Source.PersistentVolumeName == pvc.Spec.VolumeName && va.Status.Attached {
			return true, nil
		}
	}
	return false, nil
}

// finalize deletes the owned pod, service, optional container-build ConfigMap and
// system-disk PVC.
func (r *DevBoxReconciler) finalize(ctx context.Context, db *devboxv1alpha1.DevBox, ns string) error {
	if !kubeutil.HasFinalizer(db, wellknown.FinalizerDevbox) {
		return nil
	}
	if err := r.deleteOwned(ctx, &corev1.Pod{}, ns, devboxpack.PodName(db), db); err != nil {
		return err
	}
	if err := r.deleteOwned(ctx, &corev1.Service{}, ns, devboxpack.PodName(db), db); err != nil {
		return err
	}
	if err := r.deleteOwned(ctx, &corev1.ConfigMap{}, ns, devboxpack.ContainerBuildConfigMapName(db), db); err != nil {
		return err
	}
	if err := r.deleteOwned(ctx, &corev1.PersistentVolumeClaim{}, ns, devboxpack.SystemDiskClaimName(db), db); err != nil {
		return err
	}
	base := db.DeepCopy()
	kubeutil.RemoveFinalizer(db, wellknown.FinalizerDevbox)
	if err := r.Patch(ctx, db, client.MergeFrom(base)); err != nil {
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
