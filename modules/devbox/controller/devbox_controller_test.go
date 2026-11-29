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
	meta "k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	for _, add := range []func(*runtime.Scheme) error{
		corev1.AddToScheme,
		storagev1.AddToScheme,
		devboxv1alpha1.AddToScheme,
		workspacev1alpha1.AddToScheme,
		imagev1alpha1.AddToScheme,
	} {
		if err := add(s); err != nil {
			t.Fatal(err)
		}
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

func newPlatformDevBox() *devboxv1alpha1.DevBox {
	return &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "box-1",
			Namespace: "acme",
			UID:       "uid-box-1",
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "acme",
			Image:        "ubuntu:24.04",
			ResourcePool: "cpu-aux",
			InstanceType: "cpu-2c4g",
			SystemDisk: &devboxv1alpha1.SystemDiskSpec{
				SizeGiB: 100,
			},
		},
	}
}

func substrateObjects() []client.Object {
	return []client.Object{
		&workspacev1alpha1.Workspace{
			ObjectMeta: metav1.ObjectMeta{Name: "acme"},
			Spec: workspacev1alpha1.WorkspaceSpec{
				DisplayName:   "Acme",
				ResourcePools: []string{"cpu-aux", "gpu-pool"},
			},
		},
		&workspacev1alpha1.InstanceType{
			ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c4g"},
			Spec: workspacev1alpha1.InstanceTypeSpec{
				CPU:    2,
				Memory: "4Gi",
			},
		},
		&workspacev1alpha1.InstanceType{
			ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-1x"},
			Spec: workspacev1alpha1.InstanceTypeSpec{
				CPU:     8,
				Memory:  "64Gi",
				GPU:     kubeutil.PtrTo(int32(1)),
				GPUType: "NVIDIA H800",
				RDMA:    true,
			},
		},
		&workspacev1alpha1.ResourcePool{
			ObjectMeta: metav1.ObjectMeta{Name: "cpu-aux"},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				DisplayName:   "CPU Aux",
				Provisioning:  wellknown.ProvisioningSharedDevBox,
				NodeSelector:  map[string]string{"pool": "cpu-aux"},
				InstanceTypes: []string{"cpu-2c4g"},
			},
		},
		&workspacev1alpha1.ResourcePool{
			ObjectMeta: metav1.ObjectMeta{Name: "gpu-pool"},
			Spec: workspacev1alpha1.ResourcePoolSpec{
				DisplayName:   "GPU Pool",
				Provisioning:  wellknown.ProvisioningOnDemand,
				NodeSelector:  map[string]string{"pool": "gpu-pool"},
				InstanceTypes: []string{"gpu-h800-1x"},
			},
		},
		&imagev1alpha1.ClusterImage{
			ObjectMeta: metav1.ObjectMeta{Name: "pytorch-default"},
			Spec: imagev1alpha1.ClusterImageSpec{
				DisplayName: "PyTorch",
				Image:       "harbor.internal/public/pytorch:2.5",
				Scopes:      []string{"devbox"},
			},
		},
	}
}

func TestReconcileLifecycleRunningPausedAndDiskGrow(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)
	db := newPlatformDevBox()
	k1 := newTestPubKey(t)
	k2 := newTestPubKey(t)
	db.Spec.Access = &devboxv1alpha1.DevBoxAccess{
		SSH: &devboxv1alpha1.DevBoxSSHAccess{
			PublicKeys: []string{k1, k2},
		},
	}

	objs := append(substrateObjects(), db)
	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&devboxv1alpha1.DevBox{}).
		WithObjects(objs...).
		Build()
	r := &DevBoxReconciler{Client: c, Now: func() time.Time { return time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC) }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	// 1. First reconcile adds finalizer.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 1 (finalizer): %v", err)
	}
	// 2. Second reconcile creates PVC, Secret, Service, Pod.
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
	if pod.Spec.NodeSelector["pool"] != "cpu-aux" {
		t.Fatalf("expected cpu-aux nodeSelector, got %+v", pod.Spec.NodeSelector)
	}

	// 3. Simulate Pod Running + Ready + ImageID -> DevBox becomes Running.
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
		gotDB.Status.ResourcePool != "cpu-aux" ||
		gotDB.Status.InstanceType != "cpu-2c4g" ||
		gotDB.Status.SSHHost != "box-1.acme.svc.cluster.local" ||
		gotDB.Status.SSHPort != 22 {
		t.Fatalf("unexpected running DevBox status: %+v", gotDB.Status)
	}

	// 4. Grow system disk -> PVC request expands without recreating Pod.
	gotDB.Spec.SystemDisk = &devboxv1alpha1.SystemDiskSpec{SizeGiB: 200}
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

func TestReconcileZeroConfigDefaultsAndCrossPoolResize(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)
	// Zero-config DevBox: omits image, instanceType, resourcePool, workspace.
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "zero-box",
			Namespace: "acme",
			UID:       "uid-zero",
		},
	}
	objs := append(substrateObjects(), db)
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&devboxv1alpha1.DevBox{}).WithObjects(objs...).Build()
	r := &DevBoxReconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile zero-config: %v", err)
	}

	var got devboxv1alpha1.DevBox
	if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.ActiveImage != "harbor.internal/public/pytorch:2.5" ||
		got.Status.InstanceType != "cpu-2c4g" ||
		got.Status.ResourcePool != "cpu-aux" {
		t.Fatalf("unexpected auto-resolved status: %+v", got.Status)
	}

	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "zero-box"}, &pod); err != nil {
		t.Fatal(err)
	}
	if pod.Spec.Containers[0].Image != "harbor.internal/public/pytorch:2.5" || pod.Spec.NodeSelector["pool"] != "cpu-aux" {
		t.Fatalf("unexpected pod image/selector: img=%s sel=%+v", pod.Spec.Containers[0].Image, pod.Spec.NodeSelector)
	}

	// Cross-pool resize: update instanceType=gpu-h800-1x and clear resourcePool -> deletes old pod, resolves gpu-pool.
	got.Spec.InstanceType = "gpu-h800-1x"
	got.Spec.ResourcePool = ""
	if err := c.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile resize delete old pod: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "zero-box"}, &pod); !apierrors.IsNotFound(err) {
		t.Fatalf("expected old pod deleted on resize, got err=%v", err)
	}
	// Next reconcile creates new pod on gpu-pool with 1 GPU + RDMA.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile resize create new pod: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "zero-box"}, &pod); err != nil {
		t.Fatalf("expected resized pod: %v", err)
	}
	if pod.Spec.NodeSelector["pool"] != "gpu-pool" {
		t.Fatalf("expected gpu-pool nodeSelector after cross-pool resize, got %+v", pod.Spec.NodeSelector)
	}
	if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.ResourcePool != "gpu-pool" || got.Status.InstanceType != "gpu-h800-1x" {
		t.Fatalf("expected status updated to gpu-pool/gpu-h800-1x, got %+v", got.Status)
	}
}

func TestReconcileLogicalQueueAndSpotRejection(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)

	objs := substrateObjects()
	objs[0].(*workspacev1alpha1.Workspace).Status.Queues = []workspacev1alpha1.WorkspaceQueueStatus{
		{Name: wellknown.QueueOnDemand, QueueClass: "OnDemand", State: "Open"},
	}
	dbLogical := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "logical-box", Namespace: "acme"},
		Spec:       devboxv1alpha1.DevBoxSpec{InstanceType: "gpu-h800-1x"},
	}
	dbSpot := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "spot-box", Namespace: "acme"},
		Spec:       devboxv1alpha1.DevBoxSpec{Queue: wellknown.QueueSpot, InstanceType: "gpu-h800-1x"},
	}

	objs = append(objs, dbLogical, dbSpot)
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&devboxv1alpha1.DevBox{}).WithObjects(objs...).Build()
	r := &DevBoxReconciler{Client: c}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dbLogical)}); err != nil {
		t.Fatalf("reconcile logical-box: %v", err)
	}
	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "logical-box"}, &pod); err != nil {
		t.Fatalf("expected logical-box pod: %v", err)
	}
	if pod.Labels[wellknown.LabelKueueQueueName] != wellknown.QueueOnDemand ||
		pod.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassOnDemand ||
		pod.Spec.NodeSelector[wellknown.LabelGPUModel] != "h800" ||
		pod.Spec.NodeSelector[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected logical queue pod placement: labels=%+v sel=%+v", pod.Labels, pod.Spec.NodeSelector)
	}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dbSpot)}); err != nil {
		t.Fatalf("reconcile spot-box: %v", err)
	}
	var gotSpot devboxv1alpha1.DevBox
	if err := c.Get(ctx, client.ObjectKeyFromObject(dbSpot), &gotSpot); err != nil {
		t.Fatal(err)
	}
	if gotSpot.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("expected spot queue DevBox to fail, got %s", gotSpot.Status.Phase)
	}
}

func TestReconcileNativePVCVolumesAndPlatformGuards(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)

	svPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kp-sharedvolume-team-fs",
			Namespace: "acme",
			Annotations: map[string]string{
				wellknown.AnnotationVolumeDefaultMountPath: "/mnt/shared",
				wellknown.AnnotationVolumeSubPathPrefix:    "acme",
			},
		},
	}
	pdPVC := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "kp-publicdata-imagenet",
			Namespace: "acme",
		},
	}
	dbGood := newPlatformDevBox()
	dbGood.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{ClaimName: "kp-sharedvolume-team-fs"},
		{ClaimName: "kp-publicdata-imagenet", MountPath: "/mnt/public/imagenet"},
	}
	dbBad := newPlatformDevBox()
	dbBad.Name = "box-bad"
	dbBad.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{ClaimName: devboxpack.SystemDiskClaimName(dbBad)},
	}
	dbPending := newPlatformDevBox()
	dbPending.Name = "box-pending-sv"
	dbPending.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{ClaimName: "kp-sharedvolume-unprojected"},
	}

	objs := append(substrateObjects(), svPVC, pdPVC, dbGood, dbBad, dbPending)
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&devboxv1alpha1.DevBox{}).WithObjects(objs...).Build()
	r := &DevBoxReconciler{Client: c}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dbGood)}); err != nil {
		t.Fatalf("reconcile dbGood: %v", err)
	}
	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "box-1"}, &pod); err != nil {
		t.Fatalf("expected pod for dbGood: %v", err)
	}
	foundSV, foundPD := false, false
	for _, vm := range pod.Spec.Containers[0].VolumeMounts {
		if vm.MountPath == "/mnt/shared" && vm.SubPath == "acme" {
			foundSV = true
		}
		if vm.MountPath == "/mnt/public/imagenet" && vm.ReadOnly {
			foundPD = true
		}
	}
	if !foundSV || !foundPD {
		t.Fatalf("expected projected sharedVolume and forced-RO publicData mounts, got %+v", pod.Spec.Containers[0].VolumeMounts)
	}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dbBad)}); err != nil {
		t.Fatalf("reconcile dbBad: %v", err)
	}
	var gotBad devboxv1alpha1.DevBox
	if err := c.Get(ctx, client.ObjectKeyFromObject(dbBad), &gotBad); err != nil {
		t.Fatal(err)
	}
	if gotBad.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("expected PhaseFailed on self system disk PVC mount, got %s", gotBad.Status.Phase)
	}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(dbPending)}); err != nil {
		t.Fatalf("reconcile dbPending: %v", err)
	}
	var gotPending devboxv1alpha1.DevBox
	if err := c.Get(ctx, client.ObjectKeyFromObject(dbPending), &gotPending); err != nil {
		t.Fatal(err)
	}
	if gotPending.Status.Phase != wellknown.PhasePending {
		t.Fatalf("expected PhasePending on missing kp-sharedvolume-* PVC, got %s", gotPending.Status.Phase)
	}
}

func TestReconcileWaitsForVolumeDetachBeforePodRecreate(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)
	db := newPlatformDevBox()

	pvc := devboxpack.SystemDiskPVC(db, &devboxpack.BuildInput{Workspace: "acme", PoolName: "cpu-aux", InstanceType: "cpu-2c4g"})
	pvc.Spec.VolumeName = "pv-sys-1"
	va := &storagev1.VolumeAttachment{
		ObjectMeta: metav1.ObjectMeta{Name: "va-1"},
		Spec: storagev1.VolumeAttachmentSpec{
			NodeName: "node-a",
			Source:   storagev1.VolumeAttachmentSource{PersistentVolumeName: kubeutil.PtrTo("pv-sys-1")},
		},
		Status: storagev1.VolumeAttachmentStatus{Attached: true},
	}

	objs := append(substrateObjects(), db, pvc, va)
	c := fake.NewClientBuilder().WithScheme(s).WithStatusSubresource(&devboxv1alpha1.DevBox{}).WithObjects(objs...).Build()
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

func TestReconcileStoragePoolsEnforcement(t *testing.T) {
	ctx := context.Background()
	s := testScheme(t)

	objs := substrateObjects()
	ws := objs[0].(*workspacev1alpha1.Workspace)
	ws.Spec.StoragePools = []string{"fast-nvme"}

	db := newPlatformDevBox()
	db.Spec.SystemDisk = &devboxv1alpha1.SystemDiskSpec{
		SizeGiB:          100,
		StorageClassName: "slow-nfs",
	}
	objs = append(objs, db)

	c := fake.NewClientBuilder().
		WithScheme(s).
		WithStatusSubresource(&devboxv1alpha1.DevBox{}).
		WithObjects(objs...).
		Build()
	r := &DevBoxReconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	// Pass 1: finalizer addition.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 1: %v", err)
	}
	// Pass 2: rejected because slow-nfs is not in workspace storagePools.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile 2: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhaseFailed)
	}
	diskCond := meta.FindStatusCondition(got.Status.Conditions, condDisk)
	if diskCond == nil || diskCond.Status != metav1.ConditionFalse || diskCond.Reason != "StoragePoolDenied" {
		t.Fatalf("Disk condition = %+v, want False/StoragePoolDenied", diskCond)
	}

	// Switching storageClassName to an allowed pool unblocks reconciliation.
	got.Spec.SystemDisk.StorageClassName = "fast-nvme"
	if err := c.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("reconcile allowed: %v", err)
	}
	if err := c.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase == wellknown.PhaseFailed {
		t.Fatalf("expected DevBox to recover after switching to allowed storagePool, got Failed (%+v)", got.Status.Conditions)
	}
	var pvcs corev1.PersistentVolumeClaimList
	if err := c.List(ctx, &pvcs, client.InNamespace("acme")); err != nil {
		t.Fatal(err)
	}
	if len(pvcs.Items) != 1 || pvcs.Items[0].Spec.StorageClassName == nil || *pvcs.Items[0].Spec.StorageClassName != "fast-nvme" {
		t.Fatalf("expected PVC with storageClassName=fast-nvme, got %+v", pvcs.Items)
	}
}
