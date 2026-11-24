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
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
	"sigs.k8s.io/controller-runtime/pkg/handler"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/catalog/pkg/catalogpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// DatasetReconciler maintains a dataset family's version index.
type DatasetReconciler struct {
	client.Client
}

// SetupWithManager registers the dataset controller.
func (r *DatasetReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&catalogv1alpha1.Dataset{}).
		Watches(&catalogv1alpha1.DatasetVersion{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			v, ok := obj.(*catalogv1alpha1.DatasetVersion)
			if !ok || v.Spec.Dataset == "" {
				return nil
			}
			reqs := []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: v.Namespace, Name: v.Spec.Dataset}}}
			if v.Namespace != wellknown.SystemNamespace {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: wellknown.SystemNamespace, Name: v.Spec.Dataset}})
			}
			return reqs
		})).
		Named("dataset").
		Complete(r)
}

// Reconcile indexes the family's versions.
func (r *DatasetReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var ds catalogv1alpha1.Dataset
	if err := r.Get(ctx, req.NamespacedName, &ds); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := ds.DeepCopy()

	if ds.Spec.DisplayName == "" {
		kubeutil.SetCondition(&ds.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: "spec.displayName is required", ObservedGeneration: ds.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &ds, base)
	}
	if ds.Spec.Visibility == catalogv1alpha1.VisibilityWorkspace &&
		ds.Spec.Workspace != "" &&
		wellknown.WorkspaceNamespace(ds.Spec.Workspace) != ds.Namespace {
		kubeutil.SetCondition(&ds.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", ds.Spec.Workspace, ds.Namespace),
			ObservedGeneration: ds.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &ds, base)
	}
	kubeutil.SetCondition(&ds.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Valid",
		Message: "family entry is valid", ObservedGeneration: ds.Generation,
	})

	versions, err := r.versions(ctx, &ds)
	if err != nil {
		return ctrl.Result{}, err
	}
	readyLabels := make([]string, 0, len(versions))
	for i := range versions {
		if versions[i].Status.Phase == wellknown.PhaseRunning {
			readyLabels = append(readyLabels, versions[i].Spec.Version)
		}
	}
	ds.Status.VersionCount = int32(len(versions))
	ds.Status.LatestVersion = catalogpack.LatestVersion(readyLabels)
	kubeutil.SetCondition(&ds.Status.Conditions, &metav1.Condition{
		Type: condVersions, Status: metav1.ConditionTrue, Reason: "Indexed",
		Message:            fmt.Sprintf("%d versions (%d ready); latest %s", len(versions), len(readyLabels), ds.Status.LatestVersion),
		ObservedGeneration: ds.Generation,
	})
	return ctrl.Result{}, r.writeStatus(ctx, &ds, base)
}

func (r *DatasetReconciler) versions(ctx context.Context, ds *catalogv1alpha1.Dataset) ([]catalogv1alpha1.DatasetVersion, error) {
	ns := resolveCatalogNamespace(ds.Namespace, ds.Spec.Workspace)
	var list catalogv1alpha1.DatasetVersionList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list dataset versions: %w", err)
	}
	out := make([]catalogv1alpha1.DatasetVersion, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].Spec.Dataset == ds.Name {
			out = append(out, list.Items[i])
		}
	}
	return out, nil
}

func (r *DatasetReconciler) writeStatus(ctx context.Context, ds, base *catalogv1alpha1.Dataset) error {
	ds.Status.ObservedGeneration = ds.Generation
	if err := r.Status().Patch(ctx, ds, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch dataset status: %w", err)
	}
	return nil
}

// DatasetVersionReconciler materializes a dataset snapshot.
type DatasetVersionReconciler struct {
	client.Client
}

// SetupWithManager registers the dataset-version controller.
func (r *DatasetVersionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&catalogv1alpha1.DatasetVersion{}).
		Owns(&corev1.Pod{}).
		Named("datasetversion").
		Complete(r)
}

// Reconcile drives one snapshot to Materialized.
func (r *DatasetVersionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var v catalogv1alpha1.DatasetVersion
	if err := r.Get(ctx, req.NamespacedName, &v); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !v.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	base := v.DeepCopy()

	if v.Spec.Dataset == "" || v.Spec.Version == "" || v.Spec.Source == "" {
		v.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: "spec.dataset, spec.version and spec.source are required", ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeDSVersionStatus(ctx, &v, base)
	}

	ns, err := r.familyNamespace(ctx, v.Namespace, v.Spec.Dataset)
	if err != nil {
		return ctrl.Result{}, err
	}
	if (ns == wellknown.SystemNamespace && v.Namespace != wellknown.SystemNamespace) || ns != v.Namespace {
		v.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("cannot create catalog resources in namespace %q from %q", ns, v.Namespace),
			ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeDSVersionStatus(ctx, &v, base)
	}

	if v.Spec.SourceType == catalogv1alpha1.SourceSharedVolume {
		var sv storagev1alpha1.SharedVolume
		if err := r.Get(ctx, client.ObjectKey{Name: v.Spec.SharedVolume}, &sv); err != nil {
			if apierrors.IsNotFound(err) {
				v.Status.Phase = wellknown.PhasePending
				kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
					Type: condMaterialized, Status: metav1.ConditionFalse, Reason: "SharedVolumeMissing",
					Message: "shared volume " + v.Spec.SharedVolume + " does not exist", ObservedGeneration: v.Generation,
				})
				return ctrl.Result{RequeueAfter: requeueCatalog}, r.writeDSVersionStatus(ctx, &v, base)
			}
			return ctrl.Result{}, fmt.Errorf("get sharedvolume: %w", err)
		}
		v.Status.Phase = wellknown.PhaseRunning
		v.Status.MaterializedPath = catalogpack.MaterializedPath(catalogpack.DatasetMountPath(&v), v.Spec.Version)
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "AlreadyOnSharedVolume",
			Message: v.Spec.Source, ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeDSVersionStatus(ctx, &v, base)
	}

	claimName := catalogpack.DatasetClaim(v.Name)
	want := catalogpack.ClaimFor(v.Name, ns, claimName, fmt.Sprintf("%dGi", atLeast(v.Spec.SizeGiB, 100)), "")
	var claim corev1.PersistentVolumeClaim
	err = r.Get(ctx, client.ObjectKey{Namespace: ns, Name: claimName}, &claim)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create dataset claim: %w", err)
		}
		claim = *want
	} else if err != nil {
		return ctrl.Result{}, fmt.Errorf("get dataset claim: %w", err)
	}

	digest := catalogpack.ExpectedDigest(v.Spec.SourceType, v.Spec.Source, v.Spec.Revision)
	if catalogpack.IsMaterialized(&claim, digest) {
		v.Status.Phase = wellknown.PhaseRunning
		v.Status.MaterializedPath = catalogpack.MaterializedPath(catalogpack.DatasetMountPath(&v), v.Spec.Version)
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "ClaimMaterialized",
			Message: "data already present in " + claimName, ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeDSVersionStatus(ctx, &v, base)
	}

	pod := catalogpack.MaterializePod(
		catalogpack.VersionPodName("dataset", v.Spec.Dataset, v.Spec.Version),
		ns, claimName, string(v.Spec.SourceType), v.Spec.Source, v.Spec.Revision,
		catalogpack.DatasetMountPath(&v),
	)
	pod.Annotations = map[string]string{wellknown.AnnotationMaterializedDigest: digest}
	var cur corev1.Pod
	err = r.Get(ctx, client.ObjectKeyFromObject(pod), &cur)
	if apierrors.IsNotFound(err) {
		// Create the puller pod immediately even if the PVC is still Pending so
		// WaitForFirstConsumer StorageClasses can bind the claim when the pod schedules.
		if pod.Namespace == v.Namespace {
			if err := controllerutil.SetControllerReference(&v, pod, r.Scheme()); err != nil {
				return ctrl.Result{}, fmt.Errorf("own puller pod: %w", err)
			}
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create puller pod: %w", err)
		}
		v.Status.Phase = wellknown.PhaseStarting
		return ctrl.Result{RequeueAfter: requeueCatalog}, r.writeDSVersionStatus(ctx, &v, base)
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("get puller pod: %w", err)
	}
	if isPullerPodStale(&cur, digest, string(v.Spec.SourceType), v.Spec.Source, v.Spec.Revision) {
		if delErr := kubeutil.DeleteIfExists(ctx, r.Client, &cur); delErr != nil {
			return ctrl.Result{}, fmt.Errorf("delete stale puller pod: %w", delErr)
		}
		return ctrl.Result{RequeueAfter: time.Second}, nil
	}

	switch cur.Status.Phase {
	case corev1.PodSucceeded:
		if claim.Annotations == nil || claim.Annotations[wellknown.AnnotationMaterializedDigest] != digest {
			claimBase := claim.DeepCopy()
			if claim.Annotations == nil {
				claim.Annotations = map[string]string{}
			}
			claim.Annotations[wellknown.AnnotationMaterializedDigest] = digest
			if err := r.Patch(ctx, &claim, client.MergeFrom(claimBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("stamp materialized digest: %w", err)
			}
		}
		v.Status.Phase = wellknown.PhaseRunning
		v.Status.SizeBytes = int64(v.Spec.SizeGiB) << 30
		v.Status.MaterializedPath = catalogpack.MaterializedPath(catalogpack.DatasetMountPath(&v), v.Spec.Version)
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "Pulled",
			Message: "data available at " + v.Status.MaterializedPath, ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeDSVersionStatus(ctx, &v, base)
	case corev1.PodFailed:
		v.Status.Phase = wellknown.PhaseFailed
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionFalse, Reason: "PullFailed",
			Message: "puller pod failed; check its logs", ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeDSVersionStatus(ctx, &v, base)
	}
	v.Status.Phase = wellknown.PhaseStarting
	return ctrl.Result{RequeueAfter: requeueCatalog}, r.writeDSVersionStatus(ctx, &v, base)
}

func (r *DatasetVersionReconciler) familyNamespace(ctx context.Context, versionNS, family string) (string, error) {
	var ds catalogv1alpha1.Dataset
	err := r.Get(ctx, client.ObjectKey{Namespace: versionNS, Name: family}, &ds)
	fromSystemFallback := false
	if apierrors.IsNotFound(err) && versionNS != wellknown.SystemNamespace {
		err = r.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: family}, &ds)
		fromSystemFallback = true
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("dataset %q does not exist", family)
		}
		return "", fmt.Errorf("get dataset: %w", err)
	}
	if fromSystemFallback && ds.Spec.Visibility != catalogv1alpha1.VisibilityPublic {
		return "", fmt.Errorf("dataset %q in %s is not public", family, wellknown.SystemNamespace)
	}
	if ds.Spec.Visibility == catalogv1alpha1.VisibilityWorkspace &&
		ds.Spec.Workspace != "" &&
		wellknown.WorkspaceNamespace(ds.Spec.Workspace) != ds.Namespace {
		return "", fmt.Errorf("dataset %q workspace %q does not match namespace %q", family, ds.Spec.Workspace, ds.Namespace)
	}
	return resolveCatalogNamespace(ds.Namespace, ds.Spec.Workspace), nil
}

func (r *DatasetVersionReconciler) writeDSVersionStatus(ctx context.Context, v, base *catalogv1alpha1.DatasetVersion) error {
	v.Status.ObservedGeneration = v.Generation
	if err := r.Status().Patch(ctx, v, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch datasetversion status: %w", err)
	}
	return nil
}
