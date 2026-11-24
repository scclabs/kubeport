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

// Conditions the catalog module owns.
const (
	condValid        = "Valid"
	condMaterialized = "Materialized"
	condVersions     = "VersionsIndexed"
)

// phaseInvalid is the status of an object whose spec cannot be honored.
const phaseInvalid = "Invalid"

// requeueCatalog is the materialization poll interval.
const requeueCatalog = 15 * time.Second

func resolveCatalogNamespace(objNS, workspace string) string {
	if workspace != "" {
		return wellknown.WorkspaceNamespace(workspace)
	}
	if objNS != "" {
		return objNS
	}
	return wellknown.SystemNamespace
}

// ModelReconciler maintains a family's version index.
//
// Listing versions is a query, not bookkeeping, but the index is what the
// console and kpctl show without N API calls, and an infer service reads
// "latest" from status rather than from a label selector it would have to
// re-sort.
type ModelReconciler struct {
	client.Client
}

// SetupWithManager registers the model controller.
func (r *ModelReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&catalogv1alpha1.Model{}).
		Watches(&catalogv1alpha1.ModelVersion{}, handler.EnqueueRequestsFromMapFunc(func(_ context.Context, obj client.Object) []reconcile.Request {
			v, ok := obj.(*catalogv1alpha1.ModelVersion)
			if !ok || v.Spec.Model == "" {
				return nil
			}
			reqs := []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: v.Namespace, Name: v.Spec.Model}}}
			if v.Namespace != wellknown.SystemNamespace {
				reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: wellknown.SystemNamespace, Name: v.Spec.Model}})
			}
			return reqs
		})).
		Named("model").
		Complete(r)
}

// Reconcile indexes the family's versions.
func (r *ModelReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var model catalogv1alpha1.Model
	if err := r.Get(ctx, req.NamespacedName, &model); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := model.DeepCopy()

	if err := catalogpack.ValidateModel(&model); err != nil {
		kubeutil.SetCondition(&model.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: model.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &model, base)
	}
	if model.Spec.Visibility == catalogv1alpha1.VisibilityWorkspace &&
		model.Spec.Workspace != "" &&
		wellknown.WorkspaceNamespace(model.Spec.Workspace) != model.Namespace {
		kubeutil.SetCondition(&model.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", model.Spec.Workspace, model.Namespace),
			ObservedGeneration: model.Generation,
		})
		return ctrl.Result{}, r.writeStatus(ctx, &model, base)
	}
	kubeutil.SetCondition(&model.Status.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Valid",
		Message: "family entry is valid", ObservedGeneration: model.Generation,
	})

	versions, err := r.versions(ctx, &model)
	if err != nil {
		return ctrl.Result{}, err
	}
	readyLabels := make([]string, 0, len(versions))
	for i := range versions {
		if versions[i].Status.Phase == wellknown.PhaseRunning {
			readyLabels = append(readyLabels, versions[i].Spec.Version)
		}
	}
	model.Status.VersionCount = int32(len(versions))
	model.Status.LatestVersion = catalogpack.LatestVersion(readyLabels)
	kubeutil.SetCondition(&model.Status.Conditions, &metav1.Condition{
		Type: condVersions, Status: metav1.ConditionTrue, Reason: "Indexed",
		Message:            fmt.Sprintf("%d versions (%d ready); latest %s", len(versions), len(readyLabels), model.Status.LatestVersion),
		ObservedGeneration: model.Generation,
	})
	return ctrl.Result{}, r.writeStatus(ctx, &model, base)
}

// versions lists every ModelVersion referring to the family.
func (r *ModelReconciler) versions(ctx context.Context, model *catalogv1alpha1.Model) ([]catalogv1alpha1.ModelVersion, error) {
	ns := resolveCatalogNamespace(model.Namespace, model.Spec.Workspace)
	var list catalogv1alpha1.ModelVersionList
	if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
		return nil, fmt.Errorf("list model versions: %w", err)
	}
	out := make([]catalogv1alpha1.ModelVersion, 0, len(list.Items))
	for i := range list.Items {
		if list.Items[i].Spec.Model == model.Name {
			out = append(out, list.Items[i])
		}
	}
	return out, nil
}

func (r *ModelReconciler) writeStatus(ctx context.Context, model, base *catalogv1alpha1.Model) error {
	model.Status.ObservedGeneration = model.Generation
	if err := r.Status().Patch(ctx, model, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch model status: %w", err)
	}
	return nil
}

// ModelVersionReconciler materializes weights.
//
// Materialization is a claim plus a one-shot puller pod. Idempotency matters
// here more than anywhere else in the platform: pulling 400GB twice costs a
// queue slot and an hour, so the claim is created empty, the pod fills it, and
// status records the path and materialized digest once the pod succeeds.
type ModelVersionReconciler struct {
	client.Client
}

// SetupWithManager registers the version controller.
func (r *ModelVersionReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&catalogv1alpha1.ModelVersion{}).
		Owns(&corev1.Pod{}).
		Named("modelversion").
		Complete(r)
}

// Reconcile drives one version to Materialized.
func (r *ModelVersionReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var v catalogv1alpha1.ModelVersion
	if err := r.Get(ctx, req.NamespacedName, &v); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	if !v.DeletionTimestamp.IsZero() {
		return ctrl.Result{}, nil
	}
	base := v.DeepCopy()

	if err := catalogpack.ValidateModelVersion(&v); err != nil {
		v.Status.Phase = phaseInvalid
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeModelVersionStatus(ctx, &v, base)
	}

	ns, err := r.familyNamespace(ctx, v.Namespace, v.Spec.Model)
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
		return ctrl.Result{}, r.writeModelVersionStatus(ctx, &v, base)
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
				return ctrl.Result{RequeueAfter: requeueCatalog}, r.writeModelVersionStatus(ctx, &v, base)
			}
			return ctrl.Result{}, fmt.Errorf("get sharedvolume: %w", err)
		}
		v.Status.Phase = wellknown.PhaseRunning
		v.Status.MaterializedPath = catalogpack.MaterializedPath(catalogpack.ModelMountPath(&v), v.Spec.Version)
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "AlreadyOnSharedVolume",
			Message: v.Spec.Source, ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeModelVersionStatus(ctx, &v, base)
	}

	claimName := catalogpack.ModelClaim(v.Name)
	claim, err := r.ensureClaim(ctx, &v, ns, claimName)
	if err != nil {
		return ctrl.Result{}, err
	}

	digest := catalogpack.ExpectedDigest(v.Spec.SourceType, v.Spec.Source, v.Spec.Revision)
	materialized := catalogpack.IsMaterialized(claim, digest)
	if !catalogpack.NeedMaterialization(v.Spec.SourceType, v.Spec.PullPolicy, materialized) {
		v.Status.Phase = wellknown.PhaseRunning
		v.Status.MaterializedPath = catalogpack.MaterializedPath(catalogpack.ModelMountPath(&v), v.Spec.Version)
		v.Status.ResolvedRevision = v.Spec.Revision
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "ClaimMaterialized",
			Message: "weights already present in " + claimName, ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeModelVersionStatus(ctx, &v, base)
	}

	pod := catalogpack.MaterializePod(
		catalogpack.VersionPodName("model", v.Spec.Model, v.Spec.Version),
		ns, claimName, string(v.Spec.SourceType), v.Spec.Source, v.Spec.Revision,
		catalogpack.ModelMountPath(&v),
	)
	pod.Annotations = map[string]string{wellknown.AnnotationMaterializedDigest: digest}
	var cur corev1.Pod
	err = r.Get(ctx, client.ObjectKeyFromObject(pod), &cur)
	if apierrors.IsNotFound(err) {
		if pod.Namespace == v.Namespace {
			if err := controllerutil.SetControllerReference(&v, pod, r.Scheme()); err != nil {
				return ctrl.Result{}, fmt.Errorf("own puller pod: %w", err)
			}
		}
		if err := r.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create puller pod: %w", err)
		}
		v.Status.Phase = wellknown.PhaseStarting
		return ctrl.Result{RequeueAfter: requeueCatalog}, r.writeModelVersionStatus(ctx, &v, base)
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
			if err := r.Patch(ctx, claim, client.MergeFrom(claimBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("stamp materialized digest: %w", err)
			}
		}
		v.Status.Phase = wellknown.PhaseRunning
		v.Status.ResolvedRevision = v.Spec.Revision
		v.Status.SizeBytes = int64(v.Spec.SizeGiB) << 30
		v.Status.MaterializedPath = catalogpack.MaterializedPath(catalogpack.ModelMountPath(&v), v.Spec.Version)
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "Pulled",
			Message: "weights available at " + v.Status.MaterializedPath, ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeModelVersionStatus(ctx, &v, base)
	case corev1.PodFailed:
		v.Status.Phase = wellknown.PhaseFailed
		kubeutil.SetCondition(&v.Status.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionFalse, Reason: "PullFailed",
			Message: "puller pod failed; check its logs", ObservedGeneration: v.Generation,
		})
		return ctrl.Result{}, r.writeModelVersionStatus(ctx, &v, base)
	}
	v.Status.Phase = wellknown.PhaseStarting
	return ctrl.Result{RequeueAfter: requeueCatalog}, r.writeModelVersionStatus(ctx, &v, base)
}

// ensureClaim creates the version claim if absent.
func (r *ModelVersionReconciler) ensureClaim(ctx context.Context, v *catalogv1alpha1.ModelVersion, ns, claimName string) (*corev1.PersistentVolumeClaim, error) {
	want := catalogpack.ClaimFor(v.Name, ns, claimName, fmt.Sprintf("%dGi", atLeast(v.Spec.SizeGiB, 50)), "")
	var cur corev1.PersistentVolumeClaim
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: claimName}, &cur)
	if apierrors.IsNotFound(err) {
		if err := r.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("create model claim: %w", err)
		}
		return want, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get model claim: %w", err)
	}
	return &cur, nil
}

// familyNamespace resolves the namespace of the owning Model, looking in the
// version's namespace first and falling back to SystemNamespace only for public
// models.
func (r *ModelVersionReconciler) familyNamespace(ctx context.Context, versionNS, family string) (string, error) {
	var model catalogv1alpha1.Model
	err := r.Get(ctx, client.ObjectKey{Namespace: versionNS, Name: family}, &model)
	fromSystemFallback := false
	if apierrors.IsNotFound(err) && versionNS != wellknown.SystemNamespace {
		err = r.Get(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: family}, &model)
		fromSystemFallback = true
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("model %q does not exist", family)
		}
		return "", fmt.Errorf("get model: %w", err)
	}
	if fromSystemFallback && model.Spec.Visibility != catalogv1alpha1.VisibilityPublic {
		return "", fmt.Errorf("model %q in %s is not public", family, wellknown.SystemNamespace)
	}
	if model.Spec.Visibility == catalogv1alpha1.VisibilityWorkspace &&
		model.Spec.Workspace != "" &&
		wellknown.WorkspaceNamespace(model.Spec.Workspace) != model.Namespace {
		return "", fmt.Errorf("model %q workspace %q does not match namespace %q", family, model.Spec.Workspace, model.Namespace)
	}
	return resolveCatalogNamespace(model.Namespace, model.Spec.Workspace), nil
}

func (r *ModelVersionReconciler) writeModelVersionStatus(ctx context.Context, v, base *catalogv1alpha1.ModelVersion) error {
	v.Status.ObservedGeneration = v.Generation
	if err := r.Status().Patch(ctx, v, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch modelversion status: %w", err)
	}
	return nil
}

func atLeast(a, b int32) int32 {
	if a > b {
		return a
	}
	return b
}

func isPullerPodStale(pod *corev1.Pod, digest, sourceType, source, revision string) bool {
	if pod == nil {
		return false
	}
	if got := pod.Annotations[wellknown.AnnotationMaterializedDigest]; got != "" {
		return got != digest
	}
	if len(pod.Spec.Containers) == 0 {
		return true
	}
	var gotType, gotSource, gotRev string
	for _, e := range pod.Spec.Containers[0].Env {
		switch e.Name {
		case "KP_SOURCE_TYPE":
			gotType = e.Value
		case "KP_SOURCE":
			gotSource = e.Value
		case "KP_REVISION":
			gotRev = e.Value
		}
	}
	return gotType != sourceType || gotSource != source || gotRev != revision
}
