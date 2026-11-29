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
	"slices"
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/storage/pkg/storagepack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Conditions the storage module owns.
const (
	condValid   = "Valid"
	condReady   = "Ready"
	condBound   = "Bound"
	condSyncing = "SyncReady"
)

// requeueStorage re-checks claim binding.
const requeueStorage = 2 * time.Minute

// SharedVolumeReconciler verifies that a declared filesystem exists and
// projects a kp-sharedvolume-<name> PVC into every authorized workspace
// namespace so workloads can mount it seamlessly.
type SharedVolumeReconciler struct {
	client.Client
}

// SetupWithManager registers the shared-volume controller.
func (r *SharedVolumeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&storagev1alpha1.SharedVolume{}).
		Watches(&workspacev1alpha1.Workspace{}, handler.EnqueueRequestsFromMapFunc(r.volumesForWorkspace)).
		Named("sharedvolume").
		Complete(r)
}

func (r *SharedVolumeReconciler) volumesForWorkspace(ctx context.Context, _ client.Object) []reconcile.Request {
	var list storagev1alpha1.SharedVolumeList
	if err := r.List(ctx, &list); err != nil {
		return nil
	}
	reqs := make([]reconcile.Request, 0, len(list.Items))
	for i := range list.Items {
		reqs = append(reqs, reconcile.Request{NamespacedName: client.ObjectKeyFromObject(&list.Items[i])})
	}
	return reqs
}

// Reconcile validates the export, confirms its StorageClass, and projects PVCs
// into authorized workspace namespaces.
func (r *SharedVolumeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var sv storagev1alpha1.SharedVolume
	if err := r.Get(ctx, req.NamespacedName, &sv); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := sv.DeepCopy()

	if err := storagepack.ValidateSharedVolume(&sv); err != nil {
		sv.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&sv.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: sv.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &sv, base)
	}

	var sc storagev1.StorageClass
	err := r.Get(ctx, client.ObjectKey{Name: sv.Spec.StorageClassName}, &sc)
	switch {
	case apierrors.IsNotFound(err):
		sv.Status.Phase = wellknown.PhasePending
		kubeutil.SetCondition(&sv.Status.Conditions, &metav1.Condition{
			Type: condReady, Status: metav1.ConditionFalse, Reason: "StorageClassMissing",
			Message:            "storage class " + sv.Spec.StorageClassName + " is not installed",
			ObservedGeneration: sv.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &sv, base)
	case err != nil:
		return ctrl.Result{}, fmt.Errorf("get storage class: %w", err)
	}

	if err := r.projectWorkspaceClaims(ctx, &sv); err != nil {
		return ctrl.Result{}, err
	}

	sv.Status.Phase = wellknown.PhaseRunning
	sv.Status.Capacity = sv.Spec.Capacity
	kubeutil.SetCondition(&sv.Status.Conditions, &metav1.Condition{
		Type: condReady, Status: metav1.ConditionTrue, Reason: "StorageClassReady",
		Message: "backed by " + sv.Spec.StorageClassName, ObservedGeneration: sv.Generation,
	})
	return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &sv, base)
}

func (r *SharedVolumeReconciler) projectWorkspaceClaims(ctx context.Context, sv *storagev1alpha1.SharedVolume) error {
	var workspaces workspacev1alpha1.WorkspaceList
	if err := r.List(ctx, &workspaces); err != nil {
		return fmt.Errorf("list workspaces: %w", err)
	}
	var errs []error
	for i := range workspaces.Items {
		ws := &workspaces.Items[i]
		nsName := wellknown.WorkspaceNamespace(ws.Name)
		want := storagepack.SharedVolumeClaim(sv, ws.Name)
		poolAllowed := len(ws.Spec.StoragePools) == 0 || slices.Contains(ws.Spec.StoragePools, sv.Spec.StorageClassName)
		if !storagepack.AllowsWorkspace(sv, ws.Name) || !poolAllowed {
			if err := kubeutil.DeleteIfExists(ctx, r.Client, &corev1.PersistentVolumeClaim{
				ObjectMeta: metav1.ObjectMeta{Namespace: want.Namespace, Name: want.Name},
			}); err != nil {
				errs = append(errs, fmt.Errorf("revoke shared volume claim %s/%s: %w", want.Namespace, want.Name, err))
			}
			continue
		}
		var ns corev1.Namespace
		if err := r.Get(ctx, client.ObjectKey{Name: nsName}, &ns); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			errs = append(errs, fmt.Errorf("get workspace namespace %s: %w", nsName, err))
			continue
		}
		var cur corev1.PersistentVolumeClaim
		err := r.Get(ctx, client.ObjectKey{Namespace: want.Namespace, Name: want.Name}, &cur)
		switch {
		case apierrors.IsNotFound(err):
			if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
				errs = append(errs, fmt.Errorf("create shared volume claim %s/%s: %w", want.Namespace, want.Name, err))
			}
		case err != nil:
			errs = append(errs, fmt.Errorf("get shared volume claim %s/%s: %w", want.Namespace, want.Name, err))
		default:
			changed := false
			for _, key := range []string{
				wellknown.AnnotationVolumeSubPathPrefix,
				wellknown.AnnotationVolumeReadOnly,
				wellknown.AnnotationVolumeDefaultMountPath,
			} {
				wantVal, wantOK := want.Annotations[key]
				curVal, curOK := cur.Annotations[key]
				if wantOK != curOK || wantVal != curVal {
					if cur.Annotations == nil {
						cur.Annotations = map[string]string{}
					}
					if wantOK {
						cur.Annotations[key] = wantVal
					} else {
						delete(cur.Annotations, key)
					}
					changed = true
				}
			}
			if changed {
				if err := r.Update(ctx, &cur); err != nil {
					errs = append(errs, fmt.Errorf("update shared volume claim %s/%s: %w", want.Namespace, want.Name, err))
				}
			}
		}
	}
	return errors.Join(errs...)
}

func (r *SharedVolumeReconciler) writeStatus(ctx context.Context, sv, base *storagev1alpha1.SharedVolume) error {
	sv.Status.ObservedGeneration = sv.Generation
	if err := r.Status().Patch(ctx, sv, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch sharedvolume status: %w", err)
	}
	return nil
}

// CloudDiskReconciler materializes a personal disk as a PVC.
//
// The claim is created in the tenant namespace and is not owned by the
// CloudDisk: the disk outlives the devbox that mounted it, and a PVC must
// survive a devbox rebuild or the user loses their work.
type CloudDiskReconciler struct {
	client.Client
}

// SetupWithManager registers the disk controller.
func (r *CloudDiskReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&storagev1alpha1.CloudDisk{}).
		Watches(&corev1.PersistentVolumeClaim{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			name := obj.GetLabels()["kubeport.scclabs.dev/disk"]
			if name == "" || obj.GetNamespace() == "" {
				return nil
			}
			return []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: obj.GetNamespace(), Name: name}}}
		})).
		Named("clouddisk").
		Complete(r)
}

// Reconcile ensures the claim exists and grows to the requested size.
func (r *CloudDiskReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var disk storagev1alpha1.CloudDisk
	if err := r.Get(ctx, req.NamespacedName, &disk); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := disk.DeepCopy()

	if disk.Spec.Workspace != "" && wellknown.WorkspaceNamespace(disk.Spec.Workspace) != disk.Namespace {
		if !disk.DeletionTimestamp.IsZero() {
			if kubeutil.HasFinalizer(&disk, wellknown.FinalizerStorage) {
				kubeutil.RemoveFinalizer(&disk, wellknown.FinalizerStorage)
				if err := r.Patch(ctx, &disk, client.MergeFrom(base)); err != nil {
					return ctrl.Result{}, fmt.Errorf("remove storage finalizer: %w", err)
				}
			}
			return ctrl.Result{}, nil
		}
		disk.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&disk.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", disk.Spec.Workspace, disk.Namespace),
			ObservedGeneration: disk.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &disk, base)
	}

	if !disk.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, r.finalize(ctx, &disk)
	}

	if disk.Spec.StorageClassName != "" {
		wsName := disk.Spec.Workspace
		if wsName == "" {
			wsName = disk.Namespace
		}
		var ws workspacev1alpha1.Workspace
		if err := r.Get(ctx, client.ObjectKey{Name: wsName}, &ws); err == nil {
			if len(ws.Spec.StoragePools) > 0 && !slices.Contains(ws.Spec.StoragePools, disk.Spec.StorageClassName) {
				disk.Status.Phase = wellknown.PhaseInvalid
				kubeutil.SetCondition(&disk.Status.Conditions, &metav1.Condition{
					Type: condValid, Status: metav1.ConditionFalse, Reason: "StoragePoolDenied",
					Message:            fmt.Sprintf("storage class %q is not in workspace %q storagePools", disk.Spec.StorageClassName, ws.Name),
					ObservedGeneration: disk.Generation,
				})
				return ctrl.Result{}, r.writeStatus(ctx, &disk, base)
			}
		} else if !apierrors.IsNotFound(err) {
			return ctrl.Result{}, fmt.Errorf("get workspace %s: %w", wsName, err)
		}
	}

	if disk.Spec.DeleteWithOwner {
		if kubeutil.AddFinalizer(&disk, wellknown.FinalizerStorage) {
			if err := r.Patch(ctx, &disk, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, fmt.Errorf("add storage finalizer: %w", err)
			}
			base = disk.DeepCopy()
		}
	} else if kubeutil.HasFinalizer(&disk, wellknown.FinalizerStorage) {
		kubeutil.RemoveFinalizer(&disk, wellknown.FinalizerStorage)
		if err := r.Patch(ctx, &disk, client.MergeFrom(base)); err != nil {
			return ctrl.Result{}, fmt.Errorf("remove storage finalizer: %w", err)
		}
		base = disk.DeepCopy()
	}

	want, err := storagepack.DiskClaim(&disk)
	if err != nil {
		disk.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&disk.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: disk.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &disk, base)
	}

	var cur corev1.PersistentVolumeClaim
	getErr := r.Get(ctx, client.ObjectKey{Namespace: want.Namespace, Name: want.Name}, &cur)
	if apierrors.IsNotFound(getErr) {
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create disk claim: %w", err)
		}
		disk.Status.Phase = wellknown.PhasePending
		disk.Status.PVCName = want.Name
		return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &disk, base)
	}
	if getErr != nil {
		return ctrl.Result{}, fmt.Errorf("get disk claim: %w", getErr)
	}

	// Growth only: a shrinking request is rejected by the API server on most
	// classes anyway, and silently ignoring it is kinder than failing.
	if requested := want.Spec.Resources.Requests[corev1.ResourceStorage]; cur.Spec.Resources.Requests.Storage().Cmp(requested) < 0 {
		cur.Spec.Resources.Requests[corev1.ResourceStorage] = requested
		if err := r.Update(ctx, &cur); err != nil {
			return ctrl.Result{}, fmt.Errorf("grow disk claim: %w", err)
		}
	}

	disk.Status.PVCName = cur.Name
	switch cur.Status.Phase {
	case corev1.ClaimLost:
		disk.Status.Phase = wellknown.PhaseFailed
	case corev1.ClaimPending, "":
		disk.Status.Phase = wellknown.PhasePending
	default:
		disk.Status.Phase = wellknown.PhaseRunning
	}
	kubeutil.SetCondition(&disk.Status.Conditions, &metav1.Condition{
		Type: condBound, Status: condStatus(cur.Status.Phase == corev1.ClaimBound),
		Reason: "Observed", Message: "claim " + cur.Name + " is " + string(cur.Status.Phase),
		ObservedGeneration: disk.Generation,
	})
	return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &disk, base)
}

// finalize removes the claim when the user asked the disk to die with its owner.
func (r *CloudDiskReconciler) finalize(ctx context.Context, disk *storagev1alpha1.CloudDisk) error {
	if disk.Spec.DeleteWithOwner {
		claim := &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{
			Name: storagepack.DiskClaimName(disk), Namespace: disk.Namespace,
		}}
		if err := kubeutil.DeleteIfExists(ctx, r.Client, claim); err != nil {
			return err
		}
	}
	if kubeutil.HasFinalizer(disk, wellknown.FinalizerStorage) {
		base := disk.DeepCopy()
		kubeutil.RemoveFinalizer(disk, wellknown.FinalizerStorage)
		if err := r.Patch(ctx, disk, client.MergeFrom(base)); err != nil {
			return fmt.Errorf("remove storage finalizer: %w", err)
		}
	}
	return nil
}

func (r *CloudDiskReconciler) writeStatus(ctx context.Context, disk, base *storagev1alpha1.CloudDisk) error {
	disk.Status.ObservedGeneration = disk.Generation
	if err := r.Status().Patch(ctx, disk, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch clouddisk status: %w", err)
	}
	return nil
}

// condStatus maps a boolean onto a condition status.
func condStatus(ok bool) metav1.ConditionStatus {
	if ok {
		return metav1.ConditionTrue
	}
	return metav1.ConditionFalse
}
