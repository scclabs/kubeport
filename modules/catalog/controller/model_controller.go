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
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/catalog/pkg/catalogpack"
)

// Conditions the catalog module owns.
const (
	condValid        = "Valid"
	condMaterialized = "Materialized"
	condVersions     = "VersionsIndexed"
)

// requeueCatalog is the materialization poll interval.
const requeueCatalog = 15 * time.Second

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
		Watches(&catalogv1alpha1.ModelVersion{}, handler.EnqueueRequestsFromMapFunc(
			enqueueFamilyFromVersion(func(v *catalogv1alpha1.ModelVersion) string { return v.Spec.Model }),
		)).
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
	return reconcileCatalogFamily(ctx, r.Client, &catalogFamilyParams{
		Object:       &model,
		Base:         base,
		StatusKind:   "model",
		Visibility:   model.Spec.Visibility,
		Workspace:    model.Spec.Workspace,
		Conditions:   &model.Status.Conditions,
		ValidateSpec: func() error { return catalogpack.ValidateModel(&model) },
		ListVersions: func(ctx context.Context, ns string) (int32, []string, error) {
			var list catalogv1alpha1.ModelVersionList
			if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
				return 0, nil, fmt.Errorf("list model versions: %w", err)
			}
			var count int32
			readyLabels := make([]string, 0, len(list.Items))
			for i := range list.Items {
				if list.Items[i].Spec.Model != model.Name {
					continue
				}
				count++
				if list.Items[i].Status.Phase == wellknown.PhaseRunning {
					readyLabels = append(readyLabels, list.Items[i].Spec.Version)
				}
			}
			return count, readyLabels, nil
		},
		SetSummary: func(count int32, latest string) {
			model.Status.VersionCount = count
			model.Status.LatestVersion = latest
		},
		SetObserved: func() { model.Status.ObservedGeneration = model.Generation },
	})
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
	return reconcileCatalogVersion(ctx, r.Client, r.Scheme(), &catalogVersionParams{
		Object:        &v,
		Base:          base,
		StatusKind:    "modelversion",
		Kind:          "model",
		ArtifactNoun:  "weights",
		FamilyName:    v.Spec.Model,
		Version:       v.Spec.Version,
		SourceType:    v.Spec.SourceType,
		Source:        v.Spec.Source,
		Revision:      v.Spec.Revision,
		SharedVolume:  v.Spec.SharedVolume,
		PullPolicy:    v.Spec.PullPolicy,
		MountPath:     catalogpack.ModelMountPath(&v),
		ClaimName:     catalogpack.ModelClaim(v.Name),
		SizeGiB:       v.Spec.SizeGiB,
		MinSizeGiB:    50,
		ValidateSpec:  func() error { return catalogpack.ValidateModelVersion(&v) },
		ResolveFamily: r.familyNamespace,
		Conditions:    &v.Status.Conditions,
		SetResult: func(phase, materializedPath string) {
			v.Status.Phase = phase
			if materializedPath != "" {
				v.Status.MaterializedPath = materializedPath
			}
		},
		SetObserved: func() { v.Status.ObservedGeneration = v.Generation },
	})
}

// familyNamespace resolves the namespace of the owning Model, looking in the
// version's namespace first and falling back to SystemNamespace only for public
// models.
func (r *ModelVersionReconciler) familyNamespace(ctx context.Context, versionNS, family string) (string, error) {
	return resolveFamilyNamespace(ctx, versionNS, family, "model", func(ctx context.Context, key client.ObjectKey) (familyMeta, error) {
		var model catalogv1alpha1.Model
		if err := r.Get(ctx, key, &model); err != nil {
			return familyMeta{}, err
		}
		return familyMeta{
			Visibility: model.Spec.Visibility,
			Workspace:  model.Spec.Workspace,
			Namespace:  model.Namespace,
		}, nil
	})
}
