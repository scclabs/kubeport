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
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/catalog/pkg/catalogpack"
)

func catalogTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, catalogv1alpha1.AddToScheme, storagev1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func TestModelLatestVersionOnlyCountsRunning(t *testing.T) {
	s := catalogTestScheme(t)
	m := &catalogv1alpha1.Model{
		ObjectMeta: metav1.ObjectMeta{Name: "llama3", Namespace: "acme"},
		Spec:       catalogv1alpha1.ModelSpec{DisplayName: "Llama 3", Workspace: "acme"},
	}
	v1 := &catalogv1alpha1.ModelVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "llama3-v1", Namespace: "acme"},
		Spec:       catalogv1alpha1.ModelVersionSpec{Model: "llama3", Version: "v1", Source: "hf://meta/llama3"},
		Status:     catalogv1alpha1.ModelVersionStatus{Phase: wellknown.PhaseRunning},
	}
	v2 := &catalogv1alpha1.ModelVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "llama3-v2", Namespace: "acme"},
		Spec:       catalogv1alpha1.ModelVersionSpec{Model: "llama3", Version: "v2", Source: "hf://meta/llama3"},
		Status:     catalogv1alpha1.ModelVersionStatus{Phase: wellknown.PhaseFailed},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(m).WithObjects(m, v1, v2).Build()
	r := &ModelReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(m)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var got catalogv1alpha1.Model
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(m), &got); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status.LatestVersion != "v1" {
		t.Fatalf("LatestVersion = %q, want v1 (failed v2 must be skipped)", got.Status.LatestVersion)
	}
}

func TestDatasetVersionStartsPullerOnPendingPVCAndStopsOnFailedPod(t *testing.T) {
	s := catalogTestScheme(t)
	ds := &catalogv1alpha1.Dataset{
		ObjectMeta: metav1.ObjectMeta{Name: "wiki", Namespace: "acme"},
		Spec:       catalogv1alpha1.DatasetSpec{DisplayName: "Wiki", Workspace: "acme"},
	}
	ver := &catalogv1alpha1.DatasetVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "wiki-v1", Namespace: "acme"},
		Spec: catalogv1alpha1.DatasetVersionSpec{
			Dataset:    "wiki",
			Version:    "v1",
			SourceType: catalogv1alpha1.SourceHF,
			Source:     "wikipedia",
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(ver).WithObjects(ds, ver).Build()
	r := &DatasetVersionReconciler{Client: c}

	// First reconcile should create PVC + puller pod even though PVC is still Pending (WaitForFirstConsumer).
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ver)}); err != nil {
		t.Fatalf("Reconcile 1: %v", err)
	}
	podKey := types.NamespacedName{Namespace: "acme", Name: catalogpack.VersionPodName("dataset", "wiki", "v1")}
	var pod corev1.Pod
	if err := c.Get(context.Background(), podKey, &pod); err != nil {
		t.Fatalf("expected puller pod created on Pending PVC: %v", err)
	}

	// Simulate pod failure: reconciler should mark Failed without infinite RequeueAfter.
	pod.Status.Phase = corev1.PodFailed
	if err := c.Status().Update(context.Background(), &pod); err != nil {
		t.Fatalf("update pod status: %v", err)
	}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(ver)})
	if err != nil {
		t.Fatalf("Reconcile 2: %v", err)
	}
	if res.RequeueAfter != 0 {
		t.Fatalf("expected no periodic requeue on terminal PodFailed, got %v", res.RequeueAfter)
	}
	var got catalogv1alpha1.DatasetVersion
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(ver), &got); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("Phase = %q, want Failed", got.Status.Phase)
	}
}

func TestDatasetVersionRejectsPrivateSystemNamespaceFallback(t *testing.T) {
	s := catalogTestScheme(t)
	privateSystemDS := &catalogv1alpha1.Dataset{
		ObjectMeta: metav1.ObjectMeta{Name: "secret-ds", Namespace: wellknown.SystemNamespace},
		Spec:       catalogv1alpha1.DatasetSpec{DisplayName: "Secret", Visibility: catalogv1alpha1.VisibilityWorkspace},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithObjects(privateSystemDS).Build()
	r := &DatasetVersionReconciler{Client: c}

	if ns, err := r.familyNamespace(context.Background(), "acme", "secret-ds"); err == nil {
		t.Fatalf("expected error for private system dataset fallback, got ns=%q", ns)
	}
}

func TestCatalogSecurityAndStalePullerCleanupAndVersionsCondition(t *testing.T) {
	s := catalogTestScheme(t)
	pubModel := &catalogv1alpha1.Model{
		ObjectMeta: metav1.ObjectMeta{Name: "pub-m", Namespace: wellknown.SystemNamespace},
		Spec:       catalogv1alpha1.ModelSpec{DisplayName: "Public", Visibility: catalogv1alpha1.VisibilityPublic},
	}
	tenantVer := &catalogv1alpha1.ModelVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "hijack", Namespace: "tenant-b"},
		Spec:       catalogv1alpha1.ModelVersionSpec{Model: "pub-m", Version: "v1", SourceType: catalogv1alpha1.SourceHF, Source: "evil/repo"},
	}
	wsDS := &catalogv1alpha1.Dataset{
		ObjectMeta: metav1.ObjectMeta{Name: "wiki", Namespace: "acme"},
		Spec:       catalogv1alpha1.DatasetSpec{DisplayName: "Wiki", Workspace: "acme"},
	}
	wsDVer := &catalogv1alpha1.DatasetVersion{
		ObjectMeta: metav1.ObjectMeta{Name: "wiki-v1", Namespace: "acme"},
		Spec:       catalogv1alpha1.DatasetVersionSpec{Dataset: "wiki", Version: "v1", SourceType: catalogv1alpha1.SourceHF, Source: "org/new", Revision: "rev2"},
		Status:     catalogv1alpha1.DatasetVersionStatus{Phase: wellknown.PhaseRunning},
	}
	stalePod := catalogpack.MaterializePod(
		catalogpack.VersionPodName("dataset", "wiki", "v1"),
		"acme", catalogpack.DatasetClaim("wiki-v1"), "HuggingFace", "org/old", "rev1",
		catalogpack.DatasetMountPath(wsDVer),
	)
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(tenantVer, wsDS, wsDVer).
		WithObjects(pubModel, tenantVer, wsDS, wsDVer, stalePod).Build()

	mvr := &ModelVersionReconciler{Client: c}
	if _, err := mvr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(tenantVer)}); err != nil {
		t.Fatalf("ModelVersion Reconcile: %v", err)
	}
	var gotMV catalogv1alpha1.ModelVersion
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(tenantVer), &gotMV)
	if gotMV.Status.Phase != wellknown.PhaseInvalid {
		t.Fatalf("cross-namespace system materialization phase = %q, want Invalid", gotMV.Status.Phase)
	}
	var pods corev1.PodList
	_ = c.List(context.Background(), &pods, client.InNamespace(wellknown.SystemNamespace))
	if len(pods.Items) != 0 {
		t.Fatalf("expected 0 puller pods in kubeport-system, got %d", len(pods.Items))
	}

	dsr := &DatasetReconciler{Client: c}
	if _, err := dsr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(wsDS)}); err != nil {
		t.Fatalf("Dataset Reconcile: %v", err)
	}
	var gotDS catalogv1alpha1.Dataset
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(wsDS), &gotDS)
	var indexed bool
	for _, cond := range gotDS.Status.Conditions {
		if cond.Type == condVersions && cond.Status == metav1.ConditionTrue {
			indexed = true
		}
	}
	if !indexed {
		t.Fatalf("expected VersionsIndexed=True on Dataset, got %+v", gotDS.Status.Conditions)
	}

	dvr := &DatasetVersionReconciler{Client: c}
	if _, err := dvr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(wsDVer)}); err != nil {
		t.Fatalf("DatasetVersion Reconcile: %v", err)
	}
	var gotClaim corev1.PersistentVolumeClaim
	_ = c.Get(context.Background(), client.ObjectKey{Namespace: "acme", Name: catalogpack.DatasetClaim("wiki-v1")}, &gotClaim)
	if gotClaim.Labels[wellknown.LabelWorkspace] != "acme" {
		t.Fatalf("catalog PVC missing workspace label: %+v", gotClaim.Labels)
	}
	var gotPod corev1.Pod
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(stalePod), &gotPod); err == nil {
		t.Fatalf("expected stale puller pod to be deleted on source/revision change")
	}
}
