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

	corev1 "k8s.io/api/core/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/handler"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/catalog/pkg/catalogpack"
)

// DatasetReconciler maintains a dataset family's version index.
type DatasetReconciler struct {
	client.Client
}

// SetupWithManager registers the dataset controller.
func (r *DatasetReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&catalogv1alpha1.Dataset{}).
		Watches(&catalogv1alpha1.DatasetVersion{}, handler.EnqueueRequestsFromMapFunc(
			enqueueFamilyFromVersion(func(v *catalogv1alpha1.DatasetVersion) string { return v.Spec.Dataset }),
		)).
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
	return reconcileCatalogFamily(ctx, r.Client, &catalogFamilyParams{
		Object:     &ds,
		Base:       base,
		StatusKind: "dataset",
		Visibility: ds.Spec.Visibility,
		Workspace:  ds.Spec.Workspace,
		Conditions: &ds.Status.Conditions,
		ValidateSpec: func() error {
			if ds.Spec.DisplayName == "" {
				return fmt.Errorf("spec.displayName is required")
			}
			return nil
		},
		ListVersions: func(ctx context.Context, ns string) (int32, []string, error) {
			var list catalogv1alpha1.DatasetVersionList
			if err := r.List(ctx, &list, client.InNamespace(ns)); err != nil {
				return 0, nil, fmt.Errorf("list dataset versions: %w", err)
			}
			var count int32
			readyLabels := make([]string, 0, len(list.Items))
			for i := range list.Items {
				if list.Items[i].Spec.Dataset != ds.Name {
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
			ds.Status.VersionCount = count
			ds.Status.LatestVersion = latest
		},
		SetObserved: func() { ds.Status.ObservedGeneration = ds.Generation },
	})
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
	return reconcileCatalogVersion(ctx, r.Client, r.Scheme(), &catalogVersionParams{
		Object:       &v,
		Base:         base,
		StatusKind:   "datasetversion",
		Kind:         "dataset",
		ArtifactNoun: "data",
		FamilyName:   v.Spec.Dataset,
		Version:      v.Spec.Version,
		SourceType:   v.Spec.SourceType,
		Source:       v.Spec.Source,
		Revision:     v.Spec.Revision,
		SharedVolume: v.Spec.SharedVolume,
		MountPath:    catalogpack.DatasetMountPath(&v),
		ClaimName:    catalogpack.DatasetClaim(v.Name),
		SizeGiB:      v.Spec.SizeGiB,
		MinSizeGiB:   100,
		ValidateSpec: func() error {
			if v.Spec.Dataset == "" || v.Spec.Version == "" || v.Spec.Source == "" {
				return fmt.Errorf("spec.dataset, spec.version and spec.source are required")
			}
			return nil
		},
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

func (r *DatasetVersionReconciler) familyNamespace(ctx context.Context, versionNS, family string) (string, error) {
	return resolveFamilyNamespace(ctx, versionNS, family, "dataset", func(ctx context.Context, key client.ObjectKey) (familyMeta, error) {
		var ds catalogv1alpha1.Dataset
		if err := r.Get(ctx, key, &ds); err != nil {
			return familyMeta{}, err
		}
		return familyMeta{
			Visibility: ds.Spec.Visibility,
			Workspace:  ds.Spec.Workspace,
			Namespace:  ds.Namespace,
		}, nil
	})
}
