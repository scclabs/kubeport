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
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	apischeme "github.com/scclabs/kubeport/apis/scheme"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	if err := apischeme.AddToScheme(s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestDevBoxFinalizesEvenWithoutNamespace(t *testing.T) {
	scheme := testScheme(t)
	now := metav1.NewTime(time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC))
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "box1",
			Namespace:         "acme",
			Finalizers:        []string{wellknown.FinalizerDevbox},
			DeletionTimestamp: &now,
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "acme",
			Image:        "ubuntu:24.04",
			ResourcePool: "cpu",
			InstanceType: "2c4g",
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Namespace: "acme", Name: "box1"}}); err != nil {
		t.Fatalf("Reconcile deleting DevBox without namespace: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &got); err == nil {
		if kubeutil.HasFinalizer(&got, wellknown.FinalizerDevbox) {
			t.Fatal("finalizer should have been removed even when namespace does not exist")
		}
	}
}

func TestDevBoxResumeFromPausedRefreshesLastActiveAtAndClearsPausedCondition(t *testing.T) {
	scheme := testScheme(t)
	baseTime := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	stale := metav1.NewTime(baseTime.Add(-2 * time.Hour))

	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "box1",
			Namespace:  "acme",
			Generation: 2,
			Finalizers: []string{wellknown.FinalizerDevbox},
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:           "acme",
			Image:               "ubuntu:24.04",
			ResourcePool:        "cpu",
			InstanceType:        "2c4g",
			IdleShutdownMinutes: 30,
		},
		Status: devboxv1alpha1.DevBoxStatus{
			ObservedGeneration: 1,
			Phase:              wellknown.PhasePaused,
			LastActiveAt:       &stale,
			Conditions: []metav1.Condition{{
				Type: condPaused, Status: metav1.ConditionTrue, Reason: "UserPaused",
			}},
		},
	}

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	poolCPU := &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "cpu"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, ws, poolCPU, it, db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c, Now: func() time.Time { return baseTime }}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}); err != nil {
		t.Fatalf("Reconcile resumed DevBox: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase == wellknown.PhasePaused {
		t.Fatalf("resumed DevBox immediately re-paused because stale LastActiveAt was not refreshed")
	}
	if got.Status.LastActiveAt == nil || !got.Status.LastActiveAt.Time.Equal(baseTime) {
		t.Fatalf("LastActiveAt = %v, want %v", got.Status.LastActiveAt, baseTime)
	}
	for _, cond := range got.Status.Conditions {
		if cond.Type == condPaused && cond.Status != metav1.ConditionFalse {
			t.Fatalf("condPaused should be False when active, got %+v", cond)
		}
	}
}

func TestDevBoxCPUOnlyAndCrossPoolResize(t *testing.T) {
	scheme := testScheme(t)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	cpuIT := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	gpuCount := int32(1)
	gpuIT := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-1x"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 16, Memory: "128Gi", GPU: &gpuCount, GPUType: "H800"},
	}
	cpuPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-aux"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			BillingMode:  wellknown.BillingFree,
			NodeSelector: map[string]string{"pool": "cpu-aux"},
		},
	}
	gpuPool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "h800-rdma"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector: map[string]string{"pool": "h800-rdma"},
		},
	}
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "workbench",
			Namespace:  "acme",
			Finalizers: []string{wellknown.FinalizerDevbox},
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "acme",
			Image:        "ghcr.io/scclabs/kubeport/devbox-cpu:latest",
			ResourcePool: "cpu-aux",
			InstanceType: "cpu-2c4g",
			SSHEnabled:   true,
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, ws, cpuIT, gpuIT, cpuPool, gpuPool, db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("Reconcile CPU DevBox: %v", err)
	}

	var pvc corev1.PersistentVolumeClaim
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: wellknown.DevBoxSystemDiskClaim("workbench")}, &pvc); err != nil {
		t.Fatalf("CPU DevBox did not create system disk PVC: %v", err)
	}
	var svc corev1.Service
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "workbench"}, &svc); err != nil {
		t.Fatalf("CPU DevBox did not create ClusterIP Service: %v", err)
	}
	var pod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "workbench"}, &pod); err != nil {
		t.Fatalf("CPU DevBox did not create Pod: %v", err)
	}
	if pod.Spec.NodeSelector["pool"] != "cpu-aux" {
		t.Fatalf("CPU DevBox pod missing ResourcePool nodeSelector: %v", pod.Spec.NodeSelector)
	}
	if pod.Labels[wellknown.LabelWorkloadKind] != wellknown.WorkloadDevBox {
		t.Fatalf("CPU DevBox pod workload-kind = %q, want %q", pod.Labels[wellknown.LabelWorkloadKind], wellknown.WorkloadDevBox)
	}
	if _, hasGPU := pod.Spec.Containers[0].Resources.Requests[corev1.ResourceName(kubeutil.ResourceNVIDIA)]; hasGPU {
		t.Fatalf("CPU DevBox pod must not request GPU resources")
	}

	// Cross-pool resize from cpu-aux/cpu-2c4g to h800-rdma/gpu-h800-1x.
	var live devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &live); err != nil {
		t.Fatal(err)
	}
	live.Spec.ResourcePool = "h800-rdma"
	live.Spec.InstanceType = "gpu-h800-1x"
	if err := c.Update(context.Background(), &live); err != nil {
		t.Fatal(err)
	}

	// First reconcile deletes the outdated CPU pod and reports Recreating.
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("Reconcile cross-pool resize (delete old pod): %v", err)
	}
	// Second reconcile creates the GPU pod in h800-rdma while keeping the PVC.
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("Reconcile cross-pool resize (create new pod): %v", err)
	}

	var resized corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "workbench"}, &resized); err != nil {
		t.Fatalf("resized DevBox pod not created: %v", err)
	}
	if resized.Spec.NodeSelector["pool"] != "h800-rdma" {
		t.Fatalf("resized pod nodeSelector = %v, want pool=h800-rdma", resized.Spec.NodeSelector)
	}
	if q := resized.Spec.Containers[0].Resources.Requests[corev1.ResourceName(kubeutil.ResourceNVIDIA)]; q.Value() != 1 {
		t.Fatalf("resized pod GPU request = %v, want 1", q.String())
	}
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: wellknown.DevBoxSystemDiskClaim("workbench")}, &pvc); err != nil {
		t.Fatalf("system disk PVC must survive cross-pool resize: %v", err)
	}
}

func TestDevBoxRejectsCloudDiskVolume(t *testing.T) {
	scheme := testScheme(t)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "legacy-box",
			Namespace:  "acme",
			Finalizers: []string{wellknown.FinalizerDevbox},
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "acme",
			Image:        "ubuntu:24.04",
			InstanceType: "cpu-2c4g",
			Volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "cloudDisk", Name: "disk-a", MountPath: "/mnt/disk"},
			},
		},
	}

	wsBuild := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	poolBuild := &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "cpu-aux"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, wsBuild, poolBuild, it, db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}); err != nil {
		t.Fatalf("Reconcile returned unexpected error: %v", err)
	}

	var got devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("Phase = %q, want %q", got.Status.Phase, wellknown.PhaseFailed)
	}
	var found bool
	for _, cond := range got.Status.Conditions {
		if cond.Type == condVolumes && cond.Status == metav1.ConditionFalse && cond.Reason == "UnsupportedVolumeKind" {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected VolumesReady=False (UnsupportedVolumeKind), got %+v", got.Status.Conditions)
	}
	var pod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "legacy-box"}, &pod); err == nil {
		t.Fatalf("pod must not be created when cloudDisk is requested")
	}
}

func TestDevBoxObjectMountsReconcile(t *testing.T) {
	scheme := testScheme(t)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}
	// Anonymous public bucket ObjectMount exists upfront (no credentialSecretRef required).
	publicOM := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "public-s3", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace:     "acme",
			Type:          "S3",
			Endpoint:      "https://s3.amazonaws.com",
			Bucket:        "open-datasets",
			ReadOnly:      true,
			MemoryLimitMB: 1024,
			ExtraArgs:     []string{"--stat-cache-ttl=30s"},
		},
	}
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "s3-box",
			Namespace:  "acme",
			Finalizers: []string{wellknown.FinalizerDevbox},
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "acme",
			Image:        "ubuntu:24.04",
			InstanceType: "cpu-2c4g",
			Volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "objectMount", Name: "s3-data", MountPath: "/mnt/s3"},
				{Kind: "objectMount", Name: "public-s3", MountPath: "/mnt/public"},
			},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, it, publicOM, db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	// 1. Missing ObjectMount -> Pending (ObjectMountNotFound).
	res, err := r.Reconcile(context.Background(), req)
	if err != nil {
		t.Fatalf("reconcile missing ObjectMount: %v", err)
	}
	if res.RequeueAfter == 0 {
		t.Fatalf("expected requeue while waiting for ObjectMount")
	}
	var got devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhasePending || !hasCondition(got.Status.Conditions, condVolumes, "ObjectMountNotFound") {
		t.Fatalf("unexpected status before ObjectMount exists: phase=%q conds=%+v", got.Status.Phase, got.Status.Conditions)
	}

	// 2. Create credentialed ObjectMount, still missing Secret -> Pending (CredentialSecretNotFound).
	om := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "s3-data", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace:           "acme",
			Type:                "S3",
			Endpoint:            "https://s3.amazonaws.com",
			Bucket:              "team-data",
			CredentialSecretRef: "s3-creds",
		},
	}
	if err := c.Create(context.Background(), om); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile missing Secret: %v", err)
	}
	if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhasePending || !hasCondition(got.Status.Conditions, condVolumes, "CredentialSecretNotFound") {
		t.Fatalf("unexpected status before Secret exists: phase=%q conds=%+v", got.Status.Phase, got.Status.Conditions)
	}

	// 3. Create Secret missing secret-key -> Failed (InvalidCredentialSecret).
	badSec := &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "s3-creds", Namespace: "acme"},
		Data:       map[string][]byte{"access-key": []byte("AKIA")},
	}
	if err := c.Create(context.Background(), badSec); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile invalid Secret: %v", err)
	}
	if err := c.Get(context.Background(), req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseFailed || !hasCondition(got.Status.Conditions, condVolumes, "InvalidCredentialSecret") {
		t.Fatalf("unexpected status with invalid Secret: phase=%q conds=%+v", got.Status.Phase, got.Status.Conditions)
	}

	// 4. Fix Secret -> Pod created with two GeeseFS native sidecars (credentialed + anonymous).
	badSec.Data["secret-key"] = []byte("SECRET")
	if err := c.Update(context.Background(), badSec); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile valid object mounts: %v", err)
	}

	var pod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "s3-box"}, &pod); err != nil {
		t.Fatalf("expected Pod to be created: %v", err)
	}
	if len(pod.Spec.InitContainers) != 2 {
		t.Fatalf("expected 2 GeeseFS sidecars, got %d", len(pod.Spec.InitContainers))
	}
	if len(pod.Spec.InitContainers[0].Env) != 2 {
		t.Fatalf("credentialed sidecar env = %+v, want 2 keys", pod.Spec.InitContainers[0].Env)
	}
	if len(pod.Spec.InitContainers[1].Env) != 0 {
		t.Fatalf("anonymous sidecar env = %+v, want empty", pod.Spec.InitContainers[1].Env)
	}
	firstHash := pod.Annotations[wellknown.AnnotationPodSpecHash]

	// 5. Watch mapping maps ObjectMount changes back to referencing DevBox.
	reqs := r.devBoxesForObjectMount(context.Background(), om)
	if len(reqs) != 1 || reqs[0].NamespacedName != req.NamespacedName {
		t.Fatalf("devBoxesForObjectMount = %+v, want [%v]", reqs, req.NamespacedName)
	}

	// 6. Updating ObjectMount bucket triggers hash-driven Pod replacement.
	om.Spec.Bucket = "team-data-v2"
	if err := c.Update(context.Background(), om); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile ObjectMount update (delete old pod): %v", err)
	}
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("reconcile ObjectMount update (create new pod): %v", err)
	}
	var updatedPod corev1.Pod
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "s3-box"}, &updatedPod); err != nil {
		t.Fatalf("expected replacement Pod: %v", err)
	}
	if updatedPod.Annotations[wellknown.AnnotationPodSpecHash] == firstHash {
		t.Fatalf("replacement Pod hash must differ after ObjectMount update")
	}
}

func hasCondition(conds []metav1.Condition, condType, reason string) bool {
	for _, c := range conds {
		if c.Type == condType && c.Status == metav1.ConditionFalse && c.Reason == reason {
			return true
		}
	}
	return false
}

func TestDevBoxContainerBuildLifecycle(t *testing.T) {
	scheme := testScheme(t)
	ns := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "cpu-4c8g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 4, Memory: "8Gi"},
	}
	db := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{
			Name:       "builder-box",
			Namespace:  "acme",
			Finalizers: []string{wellknown.FinalizerDevbox},
		},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:            "acme",
			Image:                "ubuntu:24.04",
			ResourcePool:         "cpu-aux",
			InstanceType:         "cpu-4c8g",
			EnableContainerBuild: true,
		},
	}

	wsBuild := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	poolBuild := &workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: "cpu-aux"}}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(ns, wsBuild, poolBuild, it, db).WithStatusSubresource(db).Build()
	r := &DevBoxReconciler{Client: c}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("Reconcile enableContainerBuild=true: %v", err)
	}

	var cm corev1.ConfigMap
	cmKey := types.NamespacedName{Namespace: "acme", Name: devboxpack.ContainerBuildConfigMapName(db)}
	if err := c.Get(context.Background(), cmKey, &cm); err != nil {
		t.Fatalf("expected container-build ConfigMap: %v", err)
	}
	if cm.Data["buildkitd.toml"] == "" || cm.Data["nerdctl.toml"] == "" {
		t.Fatalf("unexpected ConfigMap data: %+v", cm.Data)
	}

	var pod corev1.Pod
	podKey := types.NamespacedName{Namespace: "acme", Name: devboxpack.PodName(db)}
	if err := c.Get(context.Background(), podKey, &pod); err != nil {
		t.Fatalf("expected devbox pod: %v", err)
	}
	hasDocker := false
	for _, v := range pod.Spec.Volumes {
		if v.Name == "docker-config" {
			hasDocker = true
		}
	}
	if !hasDocker {
		t.Fatal("expected docker-config volume when enableContainerBuild=true")
	}

	// Toggle enableContainerBuild -> false: ConfigMap must be deleted and pod recreated.
	var live devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(db), &live); err != nil {
		t.Fatal(err)
	}
	live.Spec.EnableContainerBuild = false
	if err := c.Update(context.Background(), &live); err != nil {
		t.Fatal(err)
	}

	// First reconcile deletes ConfigMap and outdated Pod.
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("Reconcile disable container build (step 1): %v", err)
	}
	if err := c.Get(context.Background(), cmKey, &cm); !apierrors.IsNotFound(err) {
		t.Fatalf("expected container-build ConfigMap deleted, got err=%v", err)
	}

	// Second reconcile recreates the Pod without container build mounts.
	if _, err := r.Reconcile(context.Background(), req); err != nil {
		t.Fatalf("Reconcile disable container build (step 2): %v", err)
	}
	var updated corev1.Pod
	if err := c.Get(context.Background(), podKey, &updated); err != nil {
		t.Fatalf("expected recreated pod: %v", err)
	}
	for _, v := range updated.Spec.Volumes {
		if v.Name == "docker-config" || v.Name == "container-build" || v.Name == "container-build-config" {
			t.Fatalf("stale container build volume %q survived disable", v.Name)
		}
	}
}

func TestDevBoxTenantIsolationWorkspaceSuspendAndMissingPool(t *testing.T) {
	scheme := testScheme(t)
	nsAcme := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	nsVictim := &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: "victim"}}
	victimPod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "shared-name", Namespace: "victim"}}
	wsAcme := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "2c4g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 2, Memory: "4Gi"},
	}

	// 1. Cross-namespace spoofing must fail before touching victim namespace or adding finalizers.
	spoof := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "shared-name", Namespace: "acme"},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace:    "victim",
			Image:        "ubuntu:24.04",
			InstanceType: "2c4g",
			Suspend:      kubeutil.PtrTo(true),
		},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).
		WithObjects(nsAcme, nsVictim, victimPod, wsAcme, it, spoof).
		WithStatusSubresource(spoof).
		Build()
	r := &DevBoxReconciler{Client: c}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spoof)}); err != nil {
		t.Fatalf("reconcile spoof: %v", err)
	}
	var gotSpoof devboxv1alpha1.DevBox
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(spoof), &gotSpoof); err != nil {
		t.Fatal(err)
	}
	if gotSpoof.Status.Phase != wellknown.PhaseFailed || !hasCondition(gotSpoof.Status.Conditions, condPod, "InvalidWorkspace") {
		t.Fatalf("spoof status = phase:%q conds:%+v, want InvalidWorkspace", gotSpoof.Status.Phase, gotSpoof.Status.Conditions)
	}
	if kubeutil.HasFinalizer(&gotSpoof, wellknown.FinalizerDevbox) {
		t.Fatal("spoofing DevBox must not receive finalizer")
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(victimPod), &corev1.Pod{}); err != nil {
		t.Fatalf("victim pod was touched by cross-namespace DevBox: %v", err)
	}

	// 2. Missing ResourcePool -> Pending (ResourcePoolNotFound), never bypassed.
	missingPoolBox := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "box-rp", Namespace: "acme", Finalizers: []string{wellknown.FinalizerDevbox}},
		Spec:       devboxv1alpha1.DevBoxSpec{Workspace: "acme", Image: "ubuntu:24.04", ResourcePool: "ghost", InstanceType: "2c4g"},
	}
	if err := c.Create(context.Background(), missingPoolBox); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(missingPoolBox)}); err != nil {
		t.Fatalf("reconcile missing pool: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(missingPoolBox), missingPoolBox); err != nil {
		t.Fatal(err)
	}
	if missingPoolBox.Status.Phase != wellknown.PhasePending || !hasCondition(missingPoolBox.Status.Conditions, condPod, "ResourcePoolNotFound") {
		t.Fatalf("missing pool status = phase:%q conds:%+v, want ResourcePoolNotFound", missingPoolBox.Status.Phase, missingPoolBox.Status.Conditions)
	}

	// 3. Denied SharedVolume -> Failed (SharedVolumeDenied).
	deniedSV := &storagev1alpha1.SharedVolume{
		ObjectMeta: metav1.ObjectMeta{Name: "secret-fs"},
		Spec:       storagev1alpha1.SharedVolumeSpec{DisplayName: "Secret", Backend: storagev1alpha1.BackendNFS, StorageClassName: "nfs", AllowedWorkspaces: []string{"victim"}},
	}
	svBox := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "sv-box", Namespace: "acme", Finalizers: []string{wellknown.FinalizerDevbox}},
		Spec: devboxv1alpha1.DevBoxSpec{
			Workspace: "acme", Image: "ubuntu:24.04", InstanceType: "2c4g",
			Volumes: []devboxv1alpha1.DevBoxVolume{{Kind: "sharedVolume", Name: "secret-fs"}},
		},
	}
	if err := c.Create(context.Background(), deniedSV); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(context.Background(), svBox); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svBox)}); err != nil {
		t.Fatalf("reconcile denied SharedVolume: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svBox), svBox); err != nil {
		t.Fatal(err)
	}
	if svBox.Status.Phase != wellknown.PhaseFailed || !hasCondition(svBox.Status.Conditions, condVolumes, "SharedVolumeDenied") {
		t.Fatalf("denied sv status = phase:%q conds:%+v, want SharedVolumeDenied", svBox.Status.Phase, svBox.Status.Conditions)
	}

	// 4. Workspace.Spec.Suspend freezes DevBox with WORKSPACE_SUSPENDED diagnosis.
	liveBox := &devboxv1alpha1.DevBox{
		ObjectMeta: metav1.ObjectMeta{Name: "live-box", Namespace: "acme", Finalizers: []string{wellknown.FinalizerDevbox}},
		Spec:       devboxv1alpha1.DevBoxSpec{Workspace: "acme", Image: "ubuntu:24.04", InstanceType: "2c4g"},
	}
	if err := c.Create(context.Background(), liveBox); err != nil {
		t.Fatal(err)
	}
	wsAcme.Spec.Suspend = true
	if err := c.Update(context.Background(), wsAcme); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(liveBox)}); err != nil {
		t.Fatalf("reconcile suspended workspace: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(liveBox), liveBox); err != nil {
		t.Fatal(err)
	}
	if liveBox.Status.Phase != wellknown.PhasePaused || liveBox.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagWorkspaceSuspended {
		t.Fatalf("suspended ws box = phase:%q diag:%q", liveBox.Status.Phase, liveBox.Annotations[wellknown.AnnotationDiagnosisCode])
	}
}
