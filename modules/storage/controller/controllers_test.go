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
	"time"

	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/storage/pkg/storagepack"
)

func storageTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, fn := range []func(*runtime.Scheme) error{corev1.AddToScheme, storagev1.AddToScheme, storagev1alpha1.AddToScheme, workspacev1alpha1.AddToScheme} {
		if err := fn(s); err != nil {
			t.Fatalf("AddToScheme: %v", err)
		}
	}
	return s
}

func TestSharedVolumeRevokesRemovedWorkspacePVC(t *testing.T) {
	s := storageTestScheme(t)
	sc := &storagev1.StorageClass{ObjectMeta: metav1.ObjectMeta{Name: "nfs"}}
	sv := &storagev1alpha1.SharedVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "datasets"},
		Spec: storagev1alpha1.SharedVolumeSpec{
			DisplayName:       "Datasets",
			Backend:           storagev1alpha1.BackendNFS,
			Capacity:          "1Ti",
			StorageClassName:  "nfs",
			AllowedWorkspaces: []string{"ws-a"},
		},
	}
	revokedPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kp-sharedvolume-datasets",
			Namespace: "ws-b",
		},
	}
	wsA := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "ws-a"}}
	wsB := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "ws-b"}}
	nsA := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "ws-a"}}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(sv).WithObjects(sc, sv, wsA, wsB, nsA, revokedPVC).Build()
	r := &SharedVolumeReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "datasets"}}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	var got corev1.PersistentVolumeClaim
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(revokedPVC), &got); !apierrors.IsNotFound(err) {
		t.Fatalf("expected revoked workspace PVC to be deleted, err=%v", err)
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "ws-a", Name: "kp-sharedvolume-datasets"}, &got); err != nil {
		t.Fatalf("expected allowed workspace PVC to exist: %v", err)
	}
}

func TestCloudDiskDeleteWithOwnerAndLostClaim(t *testing.T) {
	s := storageTestScheme(t)
	disk := &storagev1alpha1.CloudDisk{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "acme"},
		Spec: storagev1alpha1.CloudDiskSpec{
			Workspace:       "acme",
			Size:            "50Gi",
			DeleteWithOwner: true,
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(disk).WithObjects(disk).Build()
	r := &CloudDiskReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disk)}); err != nil {
		t.Fatalf("Reconcile create: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	pvcKey := types.NamespacedName{Namespace: "acme", Name: storagepack.DiskClaimName(disk)}
	if err := c.Get(context.Background(), pvcKey, &pvc); err != nil {
		t.Fatalf("expected PVC created: %v", err)
	}
	pvc.Status.Phase = corev1.ClaimLost
	if err := c.Status().Update(context.Background(), &pvc); err != nil {
		t.Fatalf("update PVC status: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disk)}); err != nil {
		t.Fatalf("Reconcile lost: %v", err)
	}
	var gotDisk storagev1alpha1.CloudDisk
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(disk), &gotDisk); err != nil {
		t.Fatalf("Get disk: %v", err)
	}
	if gotDisk.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("ClaimLost Phase = %q, want Failed", gotDisk.Status.Phase)
	}

	if err := c.Delete(context.Background(), &gotDisk); err != nil {
		t.Fatalf("Delete disk: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disk)}); err != nil {
		t.Fatalf("Reconcile finalize: %v", err)
	}
	if err := c.Get(context.Background(), pvcKey, &pvc); !apierrors.IsNotFound(err) {
		t.Fatalf("expected PVC deleted on DeleteWithOwner, err=%v", err)
	}
}

func TestPublicDataDoesNotImmediatelyResync(t *testing.T) {
	s := storageTestScheme(t)
	now := metav1.NewTime(time.Now().Add(-5 * time.Minute))
	pd := &storagev1alpha1.PublicData{
		ObjectMeta: metav1.ObjectMeta{Name: "imagenet", Namespace: wellknown.SystemNamespace, Generation: 2},
		Spec: storagev1alpha1.PublicDataSpec{
			Source: "s3://bucket/imagenet",
		},
		Status: storagev1alpha1.PublicDataStatus{
			LastSyncTime:       &now,
			ObservedGeneration: 2,
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(pd).WithObjects(pd).Build()
	r := &PublicDataReconciler{Client: c}

	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pd)})
	if err != nil {
		t.Fatalf("Reconcile: %v", err)
	}
	if res.RequeueAfter <= 0 {
		t.Fatalf("expected positive RequeueAfter until next SyncInterval, got %v", res.RequeueAfter)
	}
	var pods corev1.PodList
	if err := c.List(context.Background(), &pods); err != nil {
		t.Fatalf("List pods: %v", err)
	}
	if len(pods.Items) != 0 {
		t.Fatalf("expected no immediate sync pod within SyncInterval, got %d", len(pods.Items))
	}
}

func TestObjectMountAnonymousReady(t *testing.T) {
	s := storageTestScheme(t)
	om := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "open-bucket", Namespace: "acme", Generation: 1},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace: "acme",
			Type:      "S3",
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "open-datasets",
			ReadOnly:  true,
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(om).WithObjects(om).Build()
	r := &ObjectMountReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(om)}); err != nil {
		t.Fatalf("Reconcile anonymous ObjectMount: %v", err)
	}
	var got storagev1alpha1.ObjectMount
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(om), &got); err != nil {
		t.Fatalf("Get ObjectMount: %v", err)
	}
	if got.Status.Phase != wellknown.PhaseRunning {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhaseRunning)
	}
	var ready bool
	for _, cond := range got.Status.Conditions {
		if cond.Type == "Ready" && cond.Status == metav1.ConditionTrue && cond.Reason == "AnonymousReady" {
			ready = true
		}
	}
	if !ready {
		t.Fatalf("expected Ready=True (AnonymousReady), got %+v", got.Status.Conditions)
	}
}

func TestCloudDiskStoragePoolAndPublicDataRunningGate(t *testing.T) {
	s := storageTestScheme(t)
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       workspacev1alpha1.WorkspaceSpec{StoragePools: []string{"fast-nvme"}},
	}
	disk := &storagev1alpha1.CloudDisk{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-disk", Namespace: "acme"},
		Spec:       storagev1alpha1.CloudDiskSpec{Workspace: "acme", Size: "10Gi", StorageClassName: "forbidden-sc"},
	}
	pd := &storagev1alpha1.PublicData{
		ObjectMeta: metav1.ObjectMeta{Name: "pile", Namespace: wellknown.SystemNamespace, Generation: 1},
		Spec:       storagev1alpha1.PublicDataSpec{Source: "s3://bucket/pile"},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(disk, pd).WithObjects(ws, disk, pd).Build()

	dr := &CloudDiskReconciler{Client: c}
	if _, err := dr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(disk)}); err != nil {
		t.Fatalf("CloudDisk Reconcile: %v", err)
	}
	var gotDisk storagev1alpha1.CloudDisk
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(disk), &gotDisk)
	if gotDisk.Status.Phase != wellknown.PhaseInvalid {
		t.Fatalf("CloudDisk phase = %q, want Invalid for disallowed storagePool", gotDisk.Status.Phase)
	}

	pdr := &PublicDataReconciler{Client: c}
	if _, err := pdr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pd)}); err != nil {
		t.Fatalf("PublicData Reconcile 1: %v", err)
	}
	var syncPod corev1.Pod
	podKey := client.ObjectKey{Namespace: wellknown.SystemNamespace, Name: storagepack.SyncJobName(pd)}
	if err := c.Get(context.Background(), podKey, &syncPod); err != nil {
		t.Fatalf("expected SyncPod: %v", err)
	}
	syncPod.Status.Phase = corev1.PodRunning
	if err := c.Status().Update(context.Background(), &syncPod); err != nil {
		t.Fatal(err)
	}
	if _, err := pdr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pd)}); err != nil {
		t.Fatalf("PublicData Reconcile 2: %v", err)
	}
	var gotPD storagev1alpha1.PublicData
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(pd), &gotPD)
	if gotPD.Status.Phase == wellknown.PhaseRunning {
		t.Fatalf("PublicData must not be Running while SyncPod is still Running, got %q", gotPD.Status.Phase)
	}
	syncPod.Status.Phase = corev1.PodSucceeded
	if err := c.Status().Update(context.Background(), &syncPod); err != nil {
		t.Fatal(err)
	}
	if _, err := pdr.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pd)}); err != nil {
		t.Fatalf("PublicData Reconcile 3: %v", err)
	}
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(pd), &gotPD)
	if gotPD.Status.Phase != wellknown.PhaseRunning {
		t.Fatalf("PublicData phase = %q after PodSucceeded, want Running", gotPD.Status.Phase)
	}
}

func TestSharedVolumeReconcilerSyncsVolumeAnnotations(t *testing.T) {
	s := storageTestScheme(t)
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
	}
	ns := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.WorkspaceNamespace("acme")},
	}
	sc := &storagev1.StorageClass{
		ObjectMeta: metav1.ObjectMeta{Name: "lustre"},
	}
	sv := &storagev1alpha1.SharedVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "shared"},
		Spec: storagev1alpha1.SharedVolumeSpec{
			Backend:           storagev1alpha1.BackendLustre,
			StorageClassName:  "lustre",
			AllowedWorkspaces: []string{"acme"},
			ReadOnly:          true,
			MountPath:         "/mnt/team",
			SubPathTemplate:   "tenants/{workspace}",
		},
	}
	existing := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      storagepack.ClaimName("sharedVolume", "shared"),
			Namespace: wellknown.WorkspaceNamespace("acme"),
			Annotations: map[string]string{
				"pv.kubernetes.io/bind-completed":       "yes",
				wellknown.AnnotationVolumeSubPathPrefix: "old-prefix",
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(sv).WithObjects(ws, ns, sc, sv, existing).Build()
	r := &SharedVolumeReconciler{Client: c}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(sv)}); err != nil {
		t.Fatalf("Reconcile 1: %v", err)
	}
	var got corev1.PersistentVolumeClaim
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(existing), &got); err != nil {
		t.Fatalf("Get PVC: %v", err)
	}
	if got.Annotations["pv.kubernetes.io/bind-completed"] != "yes" {
		t.Fatalf("unrelated annotation clobbered: %v", got.Annotations)
	}
	if got.Annotations[wellknown.AnnotationVolumeReadOnly] != "true" {
		t.Fatalf("read-only annotation = %q, want true", got.Annotations[wellknown.AnnotationVolumeReadOnly])
	}
	if got.Annotations[wellknown.AnnotationVolumeDefaultMountPath] != "/mnt/team" {
		t.Fatalf("default-mount-path = %q", got.Annotations[wellknown.AnnotationVolumeDefaultMountPath])
	}
	if got.Annotations[wellknown.AnnotationVolumeSubPathPrefix] != "tenants/acme" {
		t.Fatalf("subpath-prefix = %q, want tenants/acme", got.Annotations[wellknown.AnnotationVolumeSubPathPrefix])
	}

	// Clearing ReadOnly / SubPathTemplate removes only the managed annotations.
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(sv), sv); err != nil {
		t.Fatal(err)
	}
	sv.Spec.ReadOnly = false
	sv.Spec.SubPathTemplate = ""
	if err := c.Update(context.Background(), sv); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(sv)}); err != nil {
		t.Fatalf("Reconcile 2: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(existing), &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Annotations[wellknown.AnnotationVolumeReadOnly]; ok {
		t.Fatalf("expected read-only annotation removed, got %v", got.Annotations)
	}
	if _, ok := got.Annotations[wellknown.AnnotationVolumeSubPathPrefix]; ok {
		t.Fatalf("expected subpath-prefix annotation removed, got %v", got.Annotations)
	}
	if got.Annotations[wellknown.AnnotationVolumeDefaultMountPath] != "/mnt/team" {
		t.Fatalf("default-mount-path should remain, got %v", got.Annotations)
	}
}
