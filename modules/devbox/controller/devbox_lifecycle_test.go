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
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func TestReconcileStoppingPausedAndRetentionAutoRelease(t *testing.T) {
	ctx := t.Context()
	s := testScheme(t)
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	db := newPlatformDevBox()
	db.CreationTimestamp = metav1.NewTime(now)
	db.Spec.SystemDisk.RetentionDaysAfterStop = 3
	db.Spec.Access = &devboxv1alpha1.DevBoxAccess{
		SSH: &devboxv1alpha1.DevBoxSSHAccess{PublicKeys: []string{newTestPubKey(t)}},
		Ports: []devboxv1alpha1.DevBoxPort{
			{Name: "web", Port: 8080, Protocol: "HTTP"},
			{Name: "rpc", Port: 9090, Protocol: "GRPC"},
		},
	}

	objs := append(substrateObjects(), db)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(objs...).
		WithStatusSubresource(&devboxv1alpha1.DevBox{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).
		Build()

	r := &DevBoxReconciler{Client: cl, Now: func() time.Time { return now }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	// 1. Initial reconcile creates Pod in AllocatingResources step.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatalf("Reconcile create: %v", err)
	}
	var got devboxv1alpha1.DevBox
	if err := cl.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseStarting || got.Status.StartingStep != devboxv1alpha1.StartingStepAllocatingResources {
		t.Fatalf("initial status = (%q, %q), want (Starting, AllocatingResources)", got.Status.Phase, got.Status.StartingStep)
	}

	// 2. Scheduled without container statuses -> MountingStorage.
	var pod corev1.Pod
	if err := cl.Get(ctx, req.NamespacedName, &pod); err != nil {
		t.Fatal(err)
	}
	pod.Spec.NodeName = "node-1"
	pod.Status.Phase = corev1.PodPending
	if err := cl.Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.StartingStep != devboxv1alpha1.StartingStepMountingStorage {
		t.Fatalf("scheduled without container statuses: step = %q, want MountingStorage", got.Status.StartingStep)
	}

	// 3. ImagePullBackOff -> PullingImage.
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:  "devbox",
		State: corev1.ContainerState{Waiting: &corev1.ContainerStateWaiting{Reason: "ImagePullBackOff"}},
	}}
	if err := cl.Status().Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.StartingStep != devboxv1alpha1.StartingStepPullingImage {
		t.Fatalf("ImagePullBackOff: step = %q, want PullingImage", got.Status.StartingStep)
	}

	// 4. Pod Ready -> Running, StartedAt set, Endpoints populated, StartingStep cleared.
	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name:    "devbox",
		Ready:   true,
		ImageID: "docker-pullable://ubuntu@sha256:abcd",
		State:   corev1.ContainerState{Running: &corev1.ContainerStateRunning{}},
	}}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if err := cl.Status().Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.Phase != wellknown.PhaseRunning || got.Status.StartingStep != devboxv1alpha1.StartingStepNone || got.Status.StartedAt == nil {
		t.Fatalf("running status unexpected: %+v", got.Status)
	}
	if got.Status.Endpoints == nil ||
		got.Status.Endpoints.SSH != "ssh://box-1.acme.svc.cluster.local:22" ||
		got.Status.Endpoints.Ports["web"] != "http://box-1.acme.svc.cluster.local:8080" ||
		got.Status.Endpoints.Ports["rpc"] != "grpc://box-1.acme.svc.cluster.local:9090" {
		t.Fatalf("unexpected endpoints: %+v", got.Status.Endpoints)
	}

	// 5. Trigger rebase -> deleting and recreating increments RebaseCount.
	if got.Annotations == nil {
		got.Annotations = map[string]string{}
	}
	got.Annotations[devboxpack.AnnotationRebase] = "true"
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.RebaseCount != 1 {
		t.Fatalf("RebaseCount = %d, want 1", got.Status.RebaseCount)
	}

	// 6. Suspend while Pod has a finalizer -> Stopping; then remove finalizer -> Paused + ScheduledReleaseTime.
	if err := cl.Get(ctx, req.NamespacedName, &pod); err != nil {
		t.Fatal(err)
	}
	pod.Finalizers = []string{"test.scclabs.dev/hold"}
	if err := cl.Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	got.Spec.Suspend = kubeutil.PtrTo(true)
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.Phase != wellknown.PhaseStopping || got.Status.StoppedAt != nil {
		t.Fatalf("expected Stopping while pod has finalizer, got phase=%q stoppedAt=%v", got.Status.Phase, got.Status.StoppedAt)
	}

	if err := cl.Get(ctx, req.NamespacedName, &pod); err != nil {
		t.Fatal(err)
	}
	pod.Finalizers = nil
	if err := cl.Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	res, err := r.Reconcile(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.Phase != wellknown.PhasePaused || got.Status.StoppedAt == nil || got.Status.ScheduledReleaseTime == nil {
		t.Fatalf("expected Paused with StoppedAt and ScheduledReleaseTime, got %+v", got.Status)
	}
	if want := 72 * time.Hour; res.RequeueAfter != want {
		t.Fatalf("RequeueAfter = %v, want %v", res.RequeueAfter, want)
	}

	// 7. Advance clock past ScheduledReleaseTime -> auto-deletes DevBox.
	now = now.Add(72 * time.Hour)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	if err := cl.Get(ctx, req.NamespacedName, &got); !apierrors.IsNotFound(err) {
		t.Fatalf("expected expired DevBox to be deleted, got err=%v phase=%q", err, got.Status.Phase)
	}
}

func TestReconcileMaxRuntimeAndInvalidEnvAccess(t *testing.T) {
	ctx := t.Context()
	s := testScheme(t)
	now := time.Date(2026, 5, 1, 10, 0, 0, 0, time.UTC)

	db := newPlatformDevBox()
	db.CreationTimestamp = metav1.NewTime(now)
	var zeroIdle int32
	db.Spec.Lifecycle = &devboxv1alpha1.DevBoxLifecycle{
		IdleShutdownMinutes: &zeroIdle,
		MaxRuntimeHours:     2,
	}

	objs := append(substrateObjects(), db)
	cl := fake.NewClientBuilder().
		WithScheme(s).
		WithObjects(objs...).
		WithStatusSubresource(&devboxv1alpha1.DevBox{}, &corev1.Pod{}, &corev1.PersistentVolumeClaim{}).
		Build()

	r := &DevBoxReconciler{Client: cl, Now: func() time.Time { return now }}
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(db)}

	// Create + mark Pod ready at T=0.
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	if err := cl.Get(ctx, req.NamespacedName, &pod); err != nil {
		t.Fatal(err)
	}
	pod.Spec.NodeName = "node-1"
	pod.Status.Phase = corev1.PodRunning
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{Name: "devbox", Ready: true}}
	pod.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	if err := cl.Status().Update(ctx, &pod); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}

	// Advance +2h1m -> MaxRuntimeExceeded auto-suspend.
	now = now.Add(2*time.Hour + time.Minute)
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	var got devboxv1alpha1.DevBox
	if err := cl.Get(ctx, req.NamespacedName, &got); err != nil {
		t.Fatal(err)
	}
	if !devboxpack.IsSuspended(&got) || got.Annotations[wellknown.AnnotationSuspendReason] != "MaxRuntimeExceeded" || got.Status.Phase != wellknown.PhasePaused {
		t.Fatalf("expected MaxRuntimeExceeded auto-suspend, got suspend=%v reason=%q phase=%q", got.Spec.Suspend, got.Annotations[wellknown.AnnotationSuspendReason], got.Status.Phase)
	}

	// Resuming clears StoppedAt and recreates Pod cleanly without immediate re-suspend.
	got.Spec.Suspend = kubeutil.PtrTo(false)
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.Phase != wellknown.PhaseStarting || got.Status.StoppedAt != nil {
		t.Fatalf("expected resumed Starting with cleared StoppedAt, got %+v", got.Status)
	}

	// Reserved env var triggers PhaseFailed with Status.Message.
	got.Spec.Env = map[string]string{"KP_SECRET": "bad"}
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.Phase != wellknown.PhaseFailed || got.Status.Message == "" {
		t.Fatalf("expected PhaseFailed with message for reserved env, got %+v", got.Status)
	}

	// Invalid port name ("ssh") triggers PhaseFailed with Status.Message.
	got.Spec.Env = nil
	got.Spec.Access = &devboxv1alpha1.DevBoxAccess{Ports: []devboxv1alpha1.DevBoxPort{{Name: "ssh", Port: 2222}}}
	if err := cl.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, req); err != nil {
		t.Fatal(err)
	}
	_ = cl.Get(ctx, req.NamespacedName, &got)
	if got.Status.Phase != wellknown.PhaseFailed || got.Status.Message == "" {
		t.Fatalf("expected PhaseFailed with message for invalid port, got %+v", got.Status)
	}
}
