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

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/storage/pkg/storagepack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ObjectMountReconciler validates bucket mounts.
//
// A FUSE cache is a sidecar, not a CRD: it is injected into the workload pod
// at render time, so the object's job is to prove the credential secret exists
// and the bucket contract is complete before a pod fails at mount time.
type ObjectMountReconciler struct {
	client.Client
}

// SetupWithManager registers the object-mount controller.
func (r *ObjectMountReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&storagev1alpha1.ObjectMount{}).
		Named("objectmount").
		Complete(r)
}

// Reconcile validates the mount and its credential.
func (r *ObjectMountReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var om storagev1alpha1.ObjectMount
	if err := r.Get(ctx, req.NamespacedName, &om); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := om.DeepCopy()

	if om.Spec.Workspace != "" && wellknown.WorkspaceNamespace(om.Spec.Workspace) != om.Namespace {
		om.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&om.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", om.Spec.Workspace, om.Namespace),
			ObservedGeneration: om.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &om, base)
	}

	if err := storagepack.ValidateObjectMount(&om); err != nil {
		om.Status.Phase = wellknown.PhaseInvalid
		kubeutil.SetCondition(&om.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: om.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &om, base)
	}

	if om.Spec.CredentialSecretRef == "" {
		om.Status.Phase = wellknown.PhaseRunning
		kubeutil.SetCondition(&om.Status.Conditions, &metav1.Condition{
			Type: condReady, Status: metav1.ConditionTrue, Reason: "AnonymousReady",
			Message: "anonymous bucket " + om.Spec.Bucket + " at " + om.Spec.Endpoint, ObservedGeneration: om.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &om, base)
	}

	var sec corev1.Secret
	err := r.Get(ctx, client.ObjectKey{
		Namespace: om.Namespace,
		Name:      om.Spec.CredentialSecretRef,
	}, &sec)
	if apierrors.IsNotFound(err) {
		om.Status.Phase = wellknown.PhasePending
		kubeutil.SetCondition(&om.Status.Conditions, &metav1.Condition{
			Type: condReady, Status: metav1.ConditionFalse, Reason: "CredentialMissing",
			Message:            "credential secret " + om.Spec.CredentialSecretRef + " is missing",
			ObservedGeneration: om.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &om, base)
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("get credential secret: %w", err)
	}

	om.Status.Phase = wellknown.PhaseRunning
	kubeutil.SetCondition(&om.Status.Conditions, &metav1.Condition{
		Type: condReady, Status: metav1.ConditionTrue, Reason: "CredentialReady",
		Message: "bucket " + om.Spec.Bucket + " at " + om.Spec.Endpoint, ObservedGeneration: om.Generation,
	})
	return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &om, base)
}

func (r *ObjectMountReconciler) writeStatus(ctx context.Context, om, base *storagev1alpha1.ObjectMount) error {
	om.Status.ObservedGeneration = om.Generation
	if err := r.Status().Patch(ctx, om, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch objectmount status: %w", err)
	}
	return nil
}

// PublicDataReconciler maintains the read-only dataset mirrors.
//
// The mirror is a claim plus a periodic sync pod. The reconciler only starts a
// sync when the previous one finished: two syncers writing the same dataset
// concurrently produce a corrupt cache, and the cost of being a few minutes
// stale is nothing against re-downloading 500GB.
type PublicDataReconciler struct {
	client.Client
}

// SyncInterval is the default re-sync cadence when spec.syncCron is empty.
const SyncInterval = 24 * time.Hour

// SetupWithManager registers the public-data controller.
func (r *PublicDataReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&storagev1alpha1.PublicData{}).
		Owns(&corev1.Pod{}).
		Named("publicdata").
		Complete(r)
}

// Reconcile ensures the mirror exists and runs its sync.
func (r *PublicDataReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pd storagev1alpha1.PublicData
	if err := r.Get(ctx, req.NamespacedName, &pd); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := pd.DeepCopy()

	claim := storagepack.PublicDataClaim(&pd)
	var cur corev1.PersistentVolumeClaim
	err := r.Get(ctx, client.ObjectKey{Namespace: claim.Namespace, Name: claim.Name}, &cur)
	switch {
	case apierrors.IsNotFound(err):
		if pd.Spec.SharedVolume == "" {
			if err := r.Create(ctx, claim); err != nil && !apierrors.IsAlreadyExists(err) {
				return ctrl.Result{}, fmt.Errorf("create public data claim: %w", err)
			}
		}
	case err != nil:
		return ctrl.Result{}, fmt.Errorf("get public data claim: %w", err)
	}

	pod := storagepack.SyncPod(&pd)
	var existing corev1.Pod
	err = r.Get(ctx, client.ObjectKeyFromObject(pod), &existing)
	if apierrors.IsNotFound(err) {
		if pd.Status.LastSyncTime != nil && pd.Status.ObservedGeneration == pd.Generation {
			if elapsed := time.Since(pd.Status.LastSyncTime.Time); elapsed < SyncInterval {
				return ctrl.Result{RequeueAfter: SyncInterval - elapsed}, nil
			}
		}
		if err := controllerutil.SetControllerReference(&pd, pod, r.Scheme()); err != nil {
			return ctrl.Result{}, fmt.Errorf("own sync pod: %w", err)
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create sync pod: %w", err)
		}
		pd.Status.Phase = wellknown.PhaseStarting
		return ctrl.Result{RequeueAfter: 10 * time.Second}, r.writeStatus(ctx, &pd, base)
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("get sync pod: %w", err)
	}

	switch existing.Status.Phase {
	case corev1.PodSucceeded:
		now := metav1.NewTime(time.Now())
		pd.Status.LastSyncTime = &now
		pd.Status.Phase = wellknown.PhaseRunning
		kubeutil.SetCondition(&pd.Status.Conditions, &metav1.Condition{
			Type: condSyncing, Status: metav1.ConditionTrue, Reason: "Synced",
			Message: "mirror " + pd.Spec.Source + " is current", ObservedGeneration: pd.Generation,
		})
		// The finished pod is removed so the next due cycle can create a fresh one.
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &existing); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: SyncInterval}, r.writeStatus(ctx, &pd, base)
	case corev1.PodFailed:
		pd.Status.Phase = wellknown.PhaseFailed
		kubeutil.SetCondition(&pd.Status.Conditions, &metav1.Condition{
			Type: condSyncing, Status: metav1.ConditionFalse, Reason: "SyncFailed",
			Message: "sync pod failed; see its logs", ObservedGeneration: pd.Generation,
		})
		if err := kubeutil.DeleteIfExists(ctx, r.Client, &existing); err != nil {
			return ctrl.Result{}, err
		}
		return ctrl.Result{RequeueAfter: requeueStorage}, r.writeStatus(ctx, &pd, base)
	}
	pd.Status.Phase = wellknown.PhaseStarting
	if existing.Status.Phase == corev1.PodPending || existing.Status.Phase == "" {
		pd.Status.Phase = wellknown.PhasePending
	}
	kubeutil.SetCondition(&pd.Status.Conditions, &metav1.Condition{
		Type: condSyncing, Status: metav1.ConditionFalse, Reason: "Syncing",
		Message: "waiting for sync pod " + existing.Name + " to complete", ObservedGeneration: pd.Generation,
	})
	return ctrl.Result{RequeueAfter: 30 * time.Second}, r.writeStatus(ctx, &pd, base)
}

func (r *PublicDataReconciler) writeStatus(ctx context.Context, pd, base *storagev1alpha1.PublicData) error {
	pd.Status.ObservedGeneration = pd.Generation
	if err := r.Status().Patch(ctx, pd, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch publicdata status: %w", err)
	}
	return nil
}
