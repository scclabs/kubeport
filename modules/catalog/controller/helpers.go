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
	"k8s.io/apimachinery/pkg/runtime"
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

func enqueueFamilyFromVersion[T client.Object](familyName func(T) string) handler.MapFunc {
	return func(_ context.Context, obj client.Object) []reconcile.Request {
		v, ok := obj.(T)
		if !ok {
			return nil
		}
		name := familyName(v)
		if name == "" {
			return nil
		}
		reqs := []reconcile.Request{{NamespacedName: types.NamespacedName{Namespace: v.GetNamespace(), Name: name}}}
		if v.GetNamespace() != wellknown.SystemNamespace {
			reqs = append(reqs, reconcile.Request{NamespacedName: types.NamespacedName{Namespace: wellknown.SystemNamespace, Name: name}})
		}
		return reqs
	}
}

func patchCatalogStatus(ctx context.Context, c client.Client, obj, base client.Object, statusKind string, setObserved func()) error {
	setObserved()
	if err := c.Status().Patch(ctx, obj, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch %s status: %w", statusKind, err)
	}
	return nil
}

type catalogFamilyParams struct {
	Object       client.Object
	Base         client.Object
	StatusKind   string
	Visibility   catalogv1alpha1.CatalogVisibility
	Workspace    string
	Conditions   *[]metav1.Condition
	ValidateSpec func() error
	ListVersions func(ctx context.Context, ns string) (total int32, readyLabels []string, err error)
	SetSummary   func(count int32, latest string)
	SetObserved  func()
}

func reconcileCatalogFamily(ctx context.Context, c client.Client, p *catalogFamilyParams) (ctrl.Result, error) {
	gen := p.Object.GetGeneration()
	if err := p.ValidateSpec(); err != nil {
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: gen,
		})
		return ctrl.Result{}, patchCatalogStatus(ctx, c, p.Object, p.Base, p.StatusKind, p.SetObserved)
	}
	if p.Visibility == catalogv1alpha1.VisibilityWorkspace &&
		p.Workspace != "" &&
		wellknown.WorkspaceNamespace(p.Workspace) != p.Object.GetNamespace() {
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("spec.workspace %q does not match namespace %q", p.Workspace, p.Object.GetNamespace()),
			ObservedGeneration: gen,
		})
		return ctrl.Result{}, patchCatalogStatus(ctx, c, p.Object, p.Base, p.StatusKind, p.SetObserved)
	}
	kubeutil.SetCondition(p.Conditions, &metav1.Condition{
		Type: condValid, Status: metav1.ConditionTrue, Reason: "Valid",
		Message: "family entry is valid", ObservedGeneration: gen,
	})

	ns := resolveCatalogNamespace(p.Object.GetNamespace(), p.Workspace)
	total, readyLabels, err := p.ListVersions(ctx, ns)
	if err != nil {
		return ctrl.Result{}, err
	}
	latest := catalogpack.LatestVersion(readyLabels)
	p.SetSummary(total, latest)
	kubeutil.SetCondition(p.Conditions, &metav1.Condition{
		Type: condVersions, Status: metav1.ConditionTrue, Reason: "Indexed",
		Message:            fmt.Sprintf("%d versions (%d ready); latest %s", total, len(readyLabels), latest),
		ObservedGeneration: gen,
	})
	return ctrl.Result{}, patchCatalogStatus(ctx, c, p.Object, p.Base, p.StatusKind, p.SetObserved)
}

type familyMeta struct {
	Visibility catalogv1alpha1.CatalogVisibility
	Workspace  string
	Namespace  string
}

func resolveFamilyNamespace(
	ctx context.Context,
	versionNS, family, kindLabel string,
	fetch func(ctx context.Context, key client.ObjectKey) (familyMeta, error),
) (string, error) {
	meta, err := fetch(ctx, client.ObjectKey{Namespace: versionNS, Name: family})
	fromSystemFallback := false
	if apierrors.IsNotFound(err) && versionNS != wellknown.SystemNamespace {
		meta, err = fetch(ctx, client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: family})
		fromSystemFallback = true
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", fmt.Errorf("%s %q does not exist", kindLabel, family)
		}
		return "", fmt.Errorf("get %s: %w", kindLabel, err)
	}
	if fromSystemFallback && meta.Visibility != catalogv1alpha1.VisibilityPublic {
		return "", fmt.Errorf("%s %q in %s is not public", kindLabel, family, wellknown.SystemNamespace)
	}
	if meta.Visibility == catalogv1alpha1.VisibilityWorkspace &&
		meta.Workspace != "" &&
		wellknown.WorkspaceNamespace(meta.Workspace) != meta.Namespace {
		return "", fmt.Errorf("%s %q workspace %q does not match namespace %q", kindLabel, family, meta.Workspace, meta.Namespace)
	}
	return resolveCatalogNamespace(meta.Namespace, meta.Workspace), nil
}

type catalogVersionParams struct {
	Object        client.Object
	Base          client.Object
	StatusKind    string
	Kind          string // "model" | "dataset"
	ArtifactNoun  string // "weights" | "data"
	FamilyName    string
	Version       string
	SourceType    catalogv1alpha1.ArtifactSourceType
	Source        string
	Revision      string
	SharedVolume  string
	PullPolicy    string
	MountPath     string
	ClaimName     string
	SizeGiB       int32
	MinSizeGiB    int32
	ValidateSpec  func() error
	ResolveFamily func(ctx context.Context, versionNS, family string) (string, error)
	Conditions    *[]metav1.Condition
	SetResult     func(phase, materializedPath string)
	SetObserved   func()
}

func reconcileCatalogVersion(ctx context.Context, c client.Client, scheme *runtime.Scheme, p *catalogVersionParams) (ctrl.Result, error) {
	gen := p.Object.GetGeneration()
	patch := func() error {
		return patchCatalogStatus(ctx, c, p.Object, p.Base, p.StatusKind, p.SetObserved)
	}

	if err := p.ValidateSpec(); err != nil {
		p.SetResult(wellknown.PhaseInvalid, "")
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message: err.Error(), ObservedGeneration: gen,
		})
		return ctrl.Result{}, patch()
	}

	ns, err := p.ResolveFamily(ctx, p.Object.GetNamespace(), p.FamilyName)
	if err != nil {
		return ctrl.Result{}, err
	}
	if (ns == wellknown.SystemNamespace && p.Object.GetNamespace() != wellknown.SystemNamespace) || ns != p.Object.GetNamespace() {
		p.SetResult(wellknown.PhaseInvalid, "")
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condValid, Status: metav1.ConditionFalse, Reason: "InvalidSpec",
			Message:            fmt.Sprintf("cannot create catalog resources in namespace %q from %q", ns, p.Object.GetNamespace()),
			ObservedGeneration: gen,
		})
		return ctrl.Result{}, patch()
	}

	readyPath := catalogpack.MaterializedPath(p.MountPath, p.Version)

	if p.SourceType == catalogv1alpha1.SourceSharedVolume {
		var sv storagev1alpha1.SharedVolume
		if err := c.Get(ctx, client.ObjectKey{Name: p.SharedVolume}, &sv); err != nil {
			if apierrors.IsNotFound(err) {
				p.SetResult(wellknown.PhasePending, "")
				kubeutil.SetCondition(p.Conditions, &metav1.Condition{
					Type: condMaterialized, Status: metav1.ConditionFalse, Reason: "SharedVolumeMissing",
					Message: "shared volume " + p.SharedVolume + " does not exist", ObservedGeneration: gen,
				})
				return ctrl.Result{RequeueAfter: requeueCatalog}, patch()
			}
			return ctrl.Result{}, fmt.Errorf("get sharedvolume: %w", err)
		}
		p.SetResult(wellknown.PhaseRunning, readyPath)
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "AlreadyOnSharedVolume",
			Message: p.Source, ObservedGeneration: gen,
		})
		return ctrl.Result{}, patch()
	}

	claim, err := ensureCatalogClaim(ctx, c, p.Kind, p.Object.GetName(), ns, p.ClaimName, p.SizeGiB, p.MinSizeGiB)
	if err != nil {
		return ctrl.Result{}, err
	}

	digest := catalogpack.ExpectedDigest(p.SourceType, p.Source, p.Revision)
	materialized := catalogpack.IsMaterialized(claim, digest)
	if !catalogpack.NeedMaterialization(p.SourceType, p.PullPolicy, materialized) {
		p.SetResult(wellknown.PhaseRunning, readyPath)
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "ClaimMaterialized",
			Message: p.ArtifactNoun + " already present in " + p.ClaimName, ObservedGeneration: gen,
		})
		return ctrl.Result{}, patch()
	}

	pod := catalogpack.MaterializePod(
		catalogpack.VersionPodName(p.Kind, p.FamilyName, p.Version),
		ns, p.ClaimName, string(p.SourceType), p.Source, p.Revision, p.MountPath,
	)
	pod.Annotations = map[string]string{wellknown.AnnotationMaterializedDigest: digest}
	var cur corev1.Pod
	err = c.Get(ctx, client.ObjectKeyFromObject(pod), &cur)
	if apierrors.IsNotFound(err) {
		// Create the puller pod immediately even if the PVC is still Pending so
		// WaitForFirstConsumer StorageClasses can bind the claim when the pod schedules.
		if pod.Namespace == p.Object.GetNamespace() {
			if err := controllerutil.SetControllerReference(p.Object, pod, scheme); err != nil {
				return ctrl.Result{}, fmt.Errorf("own puller pod: %w", err)
			}
		}
		if err := c.Create(ctx, pod); err != nil && !apierrors.IsAlreadyExists(err) {
			return ctrl.Result{}, fmt.Errorf("create puller pod: %w", err)
		}
		p.SetResult(wellknown.PhaseStarting, "")
		return ctrl.Result{RequeueAfter: requeueCatalog}, patch()
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("get puller pod: %w", err)
	}
	if isPullerPodStale(&cur, digest, string(p.SourceType), p.Source, p.Revision) {
		if delErr := kubeutil.DeleteIfExists(ctx, c, &cur); delErr != nil {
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
			if err := c.Patch(ctx, claim, client.MergeFrom(claimBase)); err != nil {
				return ctrl.Result{}, fmt.Errorf("stamp materialized digest: %w", err)
			}
		}
		p.SetResult(wellknown.PhaseRunning, readyPath)
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionTrue, Reason: "Pulled",
			Message: p.ArtifactNoun + " available at " + readyPath, ObservedGeneration: gen,
		})
		return ctrl.Result{}, patch()
	case corev1.PodFailed:
		p.SetResult(wellknown.PhaseFailed, "")
		kubeutil.SetCondition(p.Conditions, &metav1.Condition{
			Type: condMaterialized, Status: metav1.ConditionFalse, Reason: "PullFailed",
			Message: "puller pod failed; check its logs", ObservedGeneration: gen,
		})
		return ctrl.Result{}, patch()
	}
	p.SetResult(wellknown.PhaseStarting, "")
	return ctrl.Result{RequeueAfter: requeueCatalog}, patch()
}

func ensureCatalogClaim(ctx context.Context, c client.Client, kindLabel, objName, ns, claimName string, sizeGiB, minGiB int32) (*corev1.PersistentVolumeClaim, error) {
	want := catalogpack.ClaimFor(objName, ns, claimName, fmt.Sprintf("%dGi", atLeast(sizeGiB, minGiB)), "")
	var cur corev1.PersistentVolumeClaim
	err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: claimName}, &cur)
	if apierrors.IsNotFound(err) {
		if err := c.Create(ctx, want); err != nil && !apierrors.IsAlreadyExists(err) {
			return nil, fmt.Errorf("create %s claim: %w", kindLabel, err)
		}
		return want, nil
	}
	if err != nil {
		return nil, fmt.Errorf("get %s claim: %w", kindLabel, err)
	}
	return &cur, nil
}

func resolveCatalogNamespace(objNS, workspace string) string {
	if workspace != "" {
		return wellknown.WorkspaceNamespace(workspace)
	}
	if objNS != "" {
		return objNS
	}
	return wellknown.SystemNamespace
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
