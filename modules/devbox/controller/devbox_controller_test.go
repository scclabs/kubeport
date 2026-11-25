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
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	corev1 "k8s.io/api/core/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := storagev1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := devboxv1alpha1.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func newTestPubKey(t *testing.T) string {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := ssh.NewSignerFromKey(key)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(signer.PublicKey())))
}

func newStandaloneDevBox() *devboxv1alpha1.DevBox {
	return &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "box-1",
			Namespace: "acme",
			UID:       "uid-box-1",
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Image: "ubuntu:24.04",
			Resources: devboxv1alpha1.DevBoxResources{
				CPU:    "2",
				Memory: "4Gi",
			},
			RootDisk: devboxv1alpha1.RootDiskSpec{
				SizeGiB: 100,
			},
		},
	}
}

func TestReconcileLifecycleRunningPausedAndDiskGrow(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)
	db := newStandaloneDevBox()
	k1 := newTestPubKey(t)
	k2 := newTestPubKey(t)
	authSecret := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.DevBoxAuthorizedKeysSecret, Namespace: "acme"},
		Data:       map[string][]byte{devboxpack.SSHAuthorizedKeysDataKey: []byte(k1 + "\n")},
	}
	db.Spec.SSH = &devboxv1alpha1.DevBoxSSH{
		AuthorizedKeysSecretRef: wellknown.DevBoxAuthorizedKeysSecret,
		AuthorizedKeys:          []string{k2},
	}

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&devboxv1alpha1.DevBox{}).
		WithObjects(db, authSecret).
		Build()
	r := &DevBoxReconciler{Client: c, Now: func() time.Time { return time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC) }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	// 1. First reconcile adds finalizer.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 1 (finalizer): %v", err)
	}
	// 2. Second reconcile creates PVC, Secret, Service, Pod (even while PVC is Pending WaitForFirstConsumer).
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 2 (create resources): %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "box-1-system"}, &pvc); err != nil {
		t.Fatalf("expected system disk PVC: %v", err)
	}
	var svc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "box-1"}, &svc); err != nil {
		t.Fatalf("expected Service: %v", err)
	}
	var hostSecret corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "box-1-hostkey"}, &hostSecret); err != nil {
		t.Fatalf("expected SSH hostkey Secret: %v", err)
	}
	gotAuth := string(hostSecret.Data[devboxpack.SSHAuthorizedKeysDataKey])
	if !strings.Contains(gotAuth, k1) || !strings.Contains(gotAuth, k2) {
		t.Fatalf("authorized_keys = %q, want both keys", gotAuth)
	}

	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "box-1"}, &pod); err != nil {
		t.Fatalf("expected Pod: %v", err)
	}

	// 3. Simulate Pod Running + Ready + ImageID -> DevBox becomes Running with observed ActiveImageDigest.
	pod.Spec.NodeName = "worker-1"
	pod.Status.Phase = corev1.PodRunning
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:    "main",
		ImageID: "docker-pullable://ubuntu@sha256:deadbeef",
	}}
	if err := c.Status().Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 3 (running): %v", err)
	}
	var gotDB devboxv1alpha1.DevBox
	if err := c.Get(ctx, req.NamespacedName, &gotDB); err != nil {
		t.Fatal(err)
	}
	if gotDB.Status.Phase != wellknown.PhaseRunning ||
		gotDB.Status.ActiveImageDigest != "sha256:deadbeef" ||
		gotDB.Status.SSHHost != "box-1.acme.svc.cluster.local" ||
		gotDB.Status.SSHPort != 22 {
		t.Fatalf("unexpected running DevBox status: %+v", gotDB.Status)
	}

	// 4. Grow system disk -> PVC request expands without recreating Pod.
	gotDB.Spec.RootDisk.SizeGiB = 200
	if err := c.Update(ctx, &gotDB); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 4 (disk grow): %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(&pvc), &pvc); err != nil {
		t.Fatal(err)
	}
	gotSize := pvc.Spec.Resources.Requests[corev1.ResourceStorage]
	if gotSize.Cmp(resource.MustParse("200Gi")) != 0 {
		t.Fatalf("expected expanded PVC 200Gi, got %v", gotSize)
	}

	// 5. Suspend -> Pod deleted, PVC retained, Phase=Paused.
	if err := c.Get(ctx, req.NamespacedName, &gotDB); err != nil {
		t.Fatal(err)
	}
	gotDB.Spec.Suspend = kubeutil.PtrTo(true)
	if err := c.Update(ctx, &gotDB); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 5 (suspend): %v", err)
	}
	if err := c.Get(ctx, client.ObjectKeyFromObject(&pod), &pod); !apierrors.IsNotFound(err) {
		t.Fatalf("expected Pod deleted when suspended, got err=%v", err)
	}
	if err := c.Get(ctx, req.NamespacedName, &gotDB); err != nil {
		t.Fatal(err)
	}
	if gotDB.Status.Phase != wellknown.PhasePaused {
		t.Fatalf("expected Phase=Paused, got %s", gotDB.Status.Phase)
	}
}

func TestReconcileRejectsInvalidVolumeSpec(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)
	db := newStandaloneDevBox()
	db.Finalizers = []string{wellknown.FinalizerDevbox}
	db.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{{
		ClaimName: "team-vol",
		SubPath:   "../secret",
	}}
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&devboxv1alpha1.DevBox{}).WithObjects(db).Build()
	r := &DevBoxReconciler{Client: c}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(ctx, client.ObjectKeyFromObject(db), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("expected PhaseFailed on invalid volume subPath, got %s", got.Status.Phase)
	}
}

func TestReconcileWaitsForVolumeDetachBeforePodRecreate(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)
	db := newStandaloneDevBox()
	db.Finalizers = []string{wellknown.FinalizerDevbox}

	pvc := devboxpack.SystemDiskPVC(db)
	pvc.Spec.VolumeName = "pv-sys-1"
	va := &storagev1.VolumeAttachment{
		ObjectMeta: metav1.ObjectMeta{Name: "va-1"},
		Spec: storagev1.VolumeAttachmentSpec{
			NodeName: "node-a",
			Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: kubeutil.PtrTo("pv-sys-1")},
		},
		Status: storagev1.VolumeAttachmentStatus{Attached: true},
	}

	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&devboxv1alpha1.DevBox{}).WithObjects(db, pvc, va).Build()
	r := &DevBoxReconciler{Client: c}

	res, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)})
	if err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	if res.RequeueAfter == 0 {
		t.Fatal("expected RequeueAfter while RWO VolumeAttachment is still attached")
	}
	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "box-1"}, &pod); !apierrors.IsNotFound(err) {
		t.Fatalf("expected no Pod created until VolumeAttachment detaches, got err=%v", err)
	}
}
