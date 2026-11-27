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
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	apischeme "github.com/scclabs/kubeport/apis/scheme"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/infer/pkg/inferpack"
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

func TestInferRevisionHashStableAcrossReplicaScaleAndUpdatesServicePort(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "acme", UID: types.UID("uid-qwen"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:0.7",
			InstanceType: "1xh800",
			Replicas:     1,
			Port:         8000,
			Rollout:      &inferv1alpha1.InferRolloutSpec{Strategy: "Canary"},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, svc).WithStatusSubresource(svc).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #1: %v", err)
	}
	var got inferv1alpha1.InferService
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	rev1 := got.Status.CurrentRevision
	// Unready canary must NOT report "canary replicas are healthy".
	for _, cond := range got.Status.Conditions {
		if cond.Type == condCanary {
			if cond.Status != metav1.ConditionFalse || strings.Contains(cond.Message, "healthy") {
				t.Fatalf("unexpected canary condition when unready: %+v", cond)
			}
		}
	}

	// Scaling replicas + bumping Generation must keep PodRevisionHash identical.
	got.Spec.Replicas = 2
	got.Generation = 2
	if err := c.Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #2: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.CurrentRevision != rev1 {
		t.Fatalf("scaling replicas changed revision: %q -> %q", rev1, got.Status.CurrentRevision)
	}

	// Changing spec.port updates the ClusterIP Service port AND changes revision.
	got.Spec.Port = 9000
	got.Generation = 3
	if err := c.Update(context.Background(), &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #3: %v", err)
	}
	var ksvc corev1.Service
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "qwen"}, &ksvc); err != nil {
		t.Fatal(err)
	}
	if len(ksvc.Spec.Ports) != 1 || ksvc.Spec.Ports[0].Port != 9000 {
		t.Fatalf("Service port not updated: %+v", ksvc.Spec.Ports)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.CurrentRevision == rev1 {
		t.Fatalf("changing spec.port should bump pod revision hash")
	}
}

func TestInferServiceLWSOwnershipSelectorAndReplicaCounting(t *testing.T) {
	scheme := testScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{inferpack.LeaderWorkerSetGVK.GroupVersion()})
	mapper.Add(inferpack.LeaderWorkerSetGVK, meta.RESTScopeNamespace)

	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "8xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 32, Memory: "256Gi"},
	}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen-dist", Namespace: "acme", UID: types.UID("uid-dist")},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:0.7",
			Model:        "qwen-72b",
			InstanceType: "8xh800",
			Replicas:     1,
			Distributed:  &inferv1alpha1.DistributedInferenceSpec{Workers: 3, Parallelism: "tensor", TensorParallelSize: 4},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).WithObjects(it, svc).WithStatusSubresource(svc).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile LWS #1: %v", err)
	}

	// Verify LWS carries ControllerReference and full pod template.
	var lws unstructured.Unstructured
	lws.SetGroupVersionKind(inferpack.LeaderWorkerSetGVK)
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "qwen-dist"}, &lws); err != nil {
		t.Fatalf("LWS not created: %v", err)
	}
	if !metav1.IsControlledBy(&lws, svc) {
		t.Fatalf("LWS missing ControllerReference: %+v", lws.GetOwnerReferences())
	}
	// DeepCopy must succeed (verifies no non-JSON map[string]string inside unstructured).
	_ = lws.DeepCopy()

	// Verify Service selector targets only leader pods (worker-index: "0").
	var ksvc corev1.Service
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "acme", Name: "qwen-dist"}, &ksvc); err != nil {
		t.Fatal(err)
	}
	if ksvc.Spec.Selector[inferpack.LabelLWSWorkerIndex] != "0" {
		t.Fatalf("LWS Service selector missing worker-index=0: %v", ksvc.Spec.Selector)
	}

	// Create one ready LWS leader pod + one worker pod (not directly owned by InferService).
	rev := inferpack.PodRevisionHashWithQueue(svc, "", nil, &it.Spec, nil, nil, "")
	leader := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "qwen-dist-0",
			Namespace: "acme",
			Labels: map[string]string{
				"kubeport.scclabs.dev/service":  "qwen-dist",
				"kubeport.scclabs.dev/revision": rev,
				inferpack.LabelLWSWorkerIndex:   "0",
			},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	worker := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "qwen-dist-0-1",
			Namespace: "acme",
			Labels: map[string]string{
				"kubeport.scclabs.dev/service":  "qwen-dist",
				"kubeport.scclabs.dev/revision": rev,
				inferpack.LabelLWSWorkerIndex:   "1",
			},
		},
		Status: corev1.PodStatus{
			Phase:      corev1.PodRunning,
			Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
		},
	}
	if err := c.Create(context.Background(), leader); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(context.Background(), worker); err != nil {
		t.Fatal(err)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile LWS #2: %v", err)
	}
	var got inferv1alpha1.InferService
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(svc), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.TotalReplicas != 1 || got.Status.ReadyReplicas != 1 || got.Status.UpdatedReplicas != 1 {
		t.Fatalf("LWS replica counts = total:%d ready:%d updated:%d, want 1/1/1", got.Status.TotalReplicas, got.Status.ReadyReplicas, got.Status.UpdatedReplicas)
	}
}

func TestInferUnreadyRolloutRollbackNotDeadlockedAndTenantIsolation(t *testing.T) {
	scheme := testScheme(t)
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "llm", Namespace: "acme", UID: types.UID("uid-llm")},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:good",
			InstanceType: "1xh800",
			Replicas:     1,
		},
	}
	// Broken unready pod from previous bad revision must still be replaced even when unavailable == maxUnavailable (1).
	brokenPod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      "llm-0",
			Namespace: "acme",
			Labels: map[string]string{
				"kubeport.scclabs.dev/service":  "llm",
				"kubeport.scclabs.dev/revision": "bad-rev",
			},
			OwnerReferences: []metav1.OwnerReference{{
				APIVersion: "infer.scclabs.dev/v1alpha1", Kind: "InferService",
				Name: svc.Name, UID: svc.UID, Controller: &[]bool{true}[0],
			}},
		},
		Status: corev1.PodStatus{Phase: corev1.PodPending},
	}
	spoof := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "spoof", Namespace: "acme"},
		Spec:       inferv1alpha1.InferServiceSpec{Workspace: "other", Image: "vllm:0.7", InstanceType: "1xh800", Replicas: 1},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, ws, svc, brokenPod, spoof).WithStatusSubresource(svc, spoof).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile rollback: %v", err)
	}
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(brokenPod), &corev1.Pod{}); err == nil {
		t.Fatal("unready stale pod should have been deleted for rollback instead of deadlocking")
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spoof)}); err != nil {
		t.Fatal(err)
	}
	var gotSpoof inferv1alpha1.InferService
	_ = c.Get(context.Background(), client.ObjectKeyFromObject(spoof), &gotSpoof)
	if gotSpoof.Status.Phase != "Failed" {
		t.Fatalf("spoof status phase = %q, want Failed", gotSpoof.Status.Phase)
	}
}

func markPodReady(ctx context.Context, c client.Client, name string) {
	var p corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: name}, &p); err != nil {
		return
	}
	p.Status.Phase = corev1.PodRunning
	p.Status.Conditions = []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}
	_ = c.Status().Update(ctx, &p)
}

func TestInferCanaryDualServiceRolloutAndPromote(t *testing.T) {
	scheme := testScheme(t)
	ctx := context.Background()
	it := &workspacev1alpha1.InstanceType{ObjectMeta: metav1.ObjectMeta{Name: "1xh800"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"}}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "llm", Namespace: "acme", UID: types.UID("uid-canary"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:v1",
			InstanceType: "1xh800",
			Replicas:     2,
			Rollout:      &inferv1alpha1.InferRolloutSpec{Strategy: "Canary", CanaryReplicas: 1, CanaryTrafficPercent: 20},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, svc).WithStatusSubresource(svc, &corev1.Pod{}).Build()
	r := &InferServiceReconciler{Client: c}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #1: %v", err)
	}
	markPodReady(ctx, c, "llm-0")
	markPodReady(ctx, c, "llm-1")
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #2: %v", err)
	}

	var got inferv1alpha1.InferService
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	rev1 := got.Status.CurrentRevision
	if got.Status.Phase != wellknown.PhaseRunning || len(got.Status.Revisions) != 1 {
		t.Fatalf("expected Running + 1 revision, got phase=%q revs=%d", got.Status.Phase, len(got.Status.Revisions))
	}

	// Trigger v2 rollout -> enters Canary with dual Services while keeping stable v1 pods running.
	got.Spec.Image = "vllm:v2"
	got.Generation = 2
	if err := c.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile canary start: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if got.Status.RolloutState != inferpack.RolloutStateCanary || got.Status.StableService != "llm-stable" || got.Status.CanaryService != "llm-canary" {
		t.Fatalf("expected active Canary dual services, got %+v", got.Status)
	}
	if got.Status.CurrentRevision != rev1 || got.Status.TargetRevision == rev1 || len(got.Status.Revisions) != 2 {
		t.Fatalf("expected Current=%q Target!=rev1 and 2 revisions, got cur=%q tgt=%q len=%d", rev1, got.Status.CurrentRevision, got.Status.TargetRevision, len(got.Status.Revisions))
	}
	var canaryPod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "llm-canary-0"}, &canaryPod); err != nil {
		t.Fatalf("expected canary pod llm-canary-0: %v", err)
	}
	var canarySvc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "llm-canary"}, &canarySvc); err != nil {
		t.Fatalf("expected canary Service: %v", err)
	}

	// Promote -> clears canary pod + dual services and updates stable pods across bounded steps.
	targetRev := got.Status.TargetRevision
	got.Annotations = map[string]string{wellknown.AnnotationInferPromoteRevision: targetRev}
	if err := c.Update(ctx, &got); err != nil {
		t.Fatal(err)
	}
	for range 6 {
		if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
			t.Fatalf("Reconcile promote: %v", err)
		}
		markPodReady(ctx, c, "llm-0")
		markPodReady(ctx, c, "llm-1")
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if got.Status.CurrentRevision != targetRev || got.Status.RolloutState != inferpack.RolloutStateIdle {
		t.Fatalf("expected promote completion cur=%q target=%q state=%q", got.Status.CurrentRevision, targetRev, got.Status.RolloutState)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "llm-canary"}, &corev1.Service{}); err == nil {
		t.Fatal("canary service should be deleted after promote")
	}
}

func TestInferManualBatchAutoPauseRevisionPruneAndRollback(t *testing.T) {
	scheme := testScheme(t)
	ctx := context.Background()
	limit := int32(2)
	it := &workspacev1alpha1.InstanceType{ObjectMeta: metav1.ObjectMeta{Name: "1xh800"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"}}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "mb", Namespace: "acme", UID: types.UID("uid-mb"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:v1",
			InstanceType: "1xh800",
			Replicas:     2,
			Rollout:      &inferv1alpha1.InferRolloutSpec{Strategy: "ManualBatch", BatchSize: 1, RevisionHistoryLimit: &limit},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(it, svc).WithStatusSubresource(svc, &corev1.Pod{}).Build()
	r := &InferServiceReconciler{Client: c}

	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)})
	markPodReady(ctx, c, "mb-0")
	markPodReady(ctx, c, "mb-1")
	_, _ = r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)})

	// Bump image -> ManualBatch deletes 1 pod and auto-pauses before updating mb-1.
	var got inferv1alpha1.InferService
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	got.Spec.Image = "vllm:v2"
	got.Generation = 2
	_ = c.Update(ctx, &got)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile batch 1: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if !got.Spec.Paused || got.Status.RolloutState != inferpack.RolloutStatePaused {
		t.Fatalf("expected ManualBatch auto-pause, got paused=%v state=%q", got.Spec.Paused, got.Status.RolloutState)
	}

	// Update image again to test pruning (limit=2) and rollback to "previous".
	got.Spec.Image = "vllm:v3"
	got.Spec.Paused = false
	got.Generation = 3
	_ = c.Update(ctx, &got)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile v3: %v", err)
	}
	var revs appsv1.ControllerRevisionList
	_ = c.List(ctx, &revs, client.InNamespace("acme"))
	if len(revs.Items) > 2 {
		t.Fatalf("expected ControllerRevisions pruned to <= 2, got %d", len(revs.Items))
	}

	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	got.Annotations = map[string]string{wellknown.AnnotationInferRollbackTo: "previous"}
	_ = c.Update(ctx, &got)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile rollback: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if got.Spec.Image == "vllm:v3" {
		t.Fatalf("expected rollback to restore earlier image, still %q", got.Spec.Image)
	}
	if _, ok := got.Annotations[wellknown.AnnotationInferRollbackTo]; ok {
		t.Fatal("rollback annotation should be cleared")
	}
}

func TestInferAutoscalerLLMRoutingModelObjectMountIsolationAndDisagg(t *testing.T) {
	scheme := testScheme(t)
	ctx := context.Background()
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		inferpack.KEDAScaledObjectGVK.GroupVersion(),
		inferpack.InferencePoolV1GVK.GroupVersion(),
	})
	mapper.Add(inferpack.KEDAScaledObjectGVK, meta.RESTScopeNamespace)
	mapper.Add(inferpack.InferencePoolV1GVK, meta.RESTScopeNamespace)

	it := &workspacev1alpha1.InstanceType{ObjectMeta: metav1.ObjectMeta{Name: "1xh800"}, Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"}}
	model := &catalogv1alpha1.Model{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen", Namespace: "acme"},
		Spec:       catalogv1alpha1.ModelSpec{DisplayName: "Qwen2.5-72B", Workspace: "acme"},
		Status:     catalogv1alpha1.ModelStatus{LatestVersion: "qwen-v2"},
	}
	om := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "weights-om", Namespace: "acme"},
		Spec:       storagev1alpha1.ObjectMountSpec{Workspace: "acme", Type: "s3", Endpoint: "s3.local", Bucket: "weights"},
	}
	svc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "qwen-svc", Namespace: "acme", UID: types.UID("uid-all"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:0.7",
			Model:        "qwen",
			InstanceType: "1xh800",
			Replicas:     1,
			Autoscaling:  &inferv1alpha1.InferAutoscalingSpec{MinReplicas: 1, MaxReplicas: 4, Metric: "qps", Target: "5"},
			Schedule:     &inferv1alpha1.InferScheduleSpec{ScaleUpCron: "0 8 * * *", ScaleDownCron: "0 20 * * *"},
			LLMRouting:   &inferv1alpha1.InferLLMRoutingSpec{Enabled: true, PrefixCacheAware: true},
			Volumes:      []inferv1alpha1.InferVolume{{Kind: "objectMount", Name: "weights-om", MountPath: "/mnt/weights"}},
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).
		WithObjects(it, model, om, svc).WithStatusSubresource(svc, model, &corev1.Pod{}).Build()
	r := &InferServiceReconciler{Client: c, RESTMapper: mapper}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile #1 (KEDA+GAIE present): %v", err)
	}
	var got inferv1alpha1.InferService
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if got.Status.ResolvedModelVersion != "qwen-v2" {
		t.Fatalf("expected auto-resolved ModelVersion qwen-v2, got %q", got.Status.ResolvedModelVersion)
	}
	if got.Status.AutoscalerBackend != inferpack.AutoscalerBackendKEDA || got.Status.InferencePoolName != "qwen-svc-pool" {
		t.Fatalf("unexpected KEDA/GAIE status: %+v", got.Status)
	}

	var so unstructured.Unstructured
	so.SetGroupVersionKind(inferpack.KEDAScaledObjectGVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc"}, &so); err != nil {
		t.Fatalf("expected KEDA ScaledObject: %v", err)
	}
	var pool unstructured.Unstructured
	pool.SetGroupVersionKind(inferpack.InferencePoolV1GVK)
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc-pool"}, &pool); err != nil {
		t.Fatalf("expected InferencePool: %v", err)
	}

	// Mark pod ready, then isolate it declaratively without changing PodRevisionHash.
	markPodReady(ctx, c, "qwen-svc-0")
	revBefore := got.Status.CurrentRevision
	got.Spec.IsolatedPods = []string{"qwen-svc-0"}
	_ = c.Update(ctx, &got)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile isolate: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if got.Status.CurrentRevision != revBefore || got.Status.IsolatedReplicas != 1 || got.Status.ReadyReplicas != 0 {
		t.Fatalf("isolation failure: rev=%q->%q iso=%d ready=%d", revBefore, got.Status.CurrentRevision, got.Status.IsolatedReplicas, got.Status.ReadyReplicas)
	}
	var pod0 corev1.Pod
	_ = c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc-0"}, &pod0)
	if pod0.Labels[wellknown.LabelInferServing] != "false" || pod0.Labels[wellknown.LabelInferIsolated] != "true" {
		t.Fatalf("pod labels after isolation = %v", pod0.Labels)
	}
	if len(pod0.Spec.InitContainers) != 1 || !strings.HasPrefix(pod0.Spec.InitContainers[0].Name, "geesefs-") {
		t.Fatalf("expected GeeseFS sidecar on pod: %+v", pod0.Spec.InitContainers)
	}

	// Graceful degradation when KEDA + GAIE absent, cpu metric -> HPA fallback.
	emptyMapper := meta.NewDefaultRESTMapper(nil)
	rNoCRD := &InferServiceReconciler{Client: c, RESTMapper: emptyMapper}
	got.Spec.Autoscaling.Metric = "cpu"
	got.Spec.Autoscaling.Target = "70"
	got.Spec.IsolatedPods = nil
	_ = c.Update(ctx, &got)
	if _, err := rNoCRD.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile degraded fallback: %v", err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	if got.Status.AutoscalerBackend != inferpack.AutoscalerBackendHPA || got.Status.InferencePoolName != "" ||
		kubeutil.IsConditionTrue(got.Status.Conditions, condLLMRouting) {
		t.Fatalf("expected HPA fallback + degraded LLMRoutingReady=False, got %+v", got.Status)
	}
	var hpa autoscalingv2.HorizontalPodAutoscaler
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc"}, &hpa); err != nil {
		t.Fatalf("expected HPA fallback object: %v", err)
	}

	// Disaggregated P/D mode reconciliation.
	got.Spec.LLMRouting = nil
	got.Spec.Distributed = &inferv1alpha1.DistributedInferenceSpec{
		Mode:    "disaggregated",
		Prefill: &inferv1alpha1.InferDisaggRoleSpec{Replicas: 1},
		Decode:  &inferv1alpha1.InferDisaggRoleSpec{Replicas: 1},
	}
	_ = c.Update(ctx, &got)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile disaggregated: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc-prefill-0"}, &corev1.Pod{}); err != nil {
		t.Fatalf("expected prefill pod: %v", err)
	}
	var prefillSvc corev1.Service
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc-prefill"}, &prefillSvc); err != nil {
		t.Fatalf("expected prefill headless Service: %v", err)
	}
	if prefillSvc.Spec.ClusterIP != corev1.ClusterIPNone || prefillSvc.Spec.Selector[wellknown.LabelInferRole] != "prefill" {
		t.Fatalf("unexpected prefill headless Service: %+v", prefillSvc.Spec)
	}
	var decodePod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc-decode-0"}, &decodePod); err != nil {
		t.Fatalf("expected decode pod: %v", err)
	}
	if len(decodePod.Spec.Containers[0].Ports) == 0 || decodePod.Spec.Containers[0].Ports[0].ContainerPort != 8200 {
		t.Fatalf("expected decode main container port 8200, got %+v", decodePod.Spec.Containers[0].Ports)
	}
	var sidecarFound bool
	for _, ic := range decodePod.Spec.InitContainers {
		if ic.Name == "routing-sidecar" {
			sidecarFound = true
			if len(ic.Ports) == 0 || ic.Ports[0].ContainerPort != 8000 {
				t.Fatalf("expected routing-sidecar port 8000, got %+v", ic.Ports)
			}
		}
	}
	if !sidecarFound {
		t.Fatalf("expected routing-sidecar init container, got %+v", decodePod.Spec.InitContainers)
	}
	// Switching back to standard mode cleans up the prefill headless Service.
	_ = c.Get(ctx, client.ObjectKeyFromObject(svc), &got)
	got.Spec.Distributed = nil
	_ = c.Update(ctx, &got)
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(svc)}); err != nil {
		t.Fatalf("Reconcile standard after disaggregated: %v", err)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "qwen-svc-prefill"}, &corev1.Service{}); err == nil {
		t.Fatalf("expected prefill headless Service to be cleaned up when leaving disaggregated mode")
	}
}

func TestInferServiceTidalPoolAccessAndScaleDown(t *testing.T) {
	scheme := testScheme(t)
	ctx := context.Background()
	mapper := meta.NewDefaultRESTMapper(nil)

	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-infer"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			Provisioning: wellknown.ProvisioningTidal,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
			},
		},
		Status: workspacev1alpha1.ResourcePoolStatus{
			AvailabilityState: workspacev1alpha1.ResourcePoolAvailabilityStateOnline,
		},
	}

	// 1. Non-preemptible InferService on Tidal pool must be rejected (ResourcePoolDenied).
	strictSvc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "strict-infer", Namespace: "acme", UID: types.UID("uid-strict"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:0.7",
			ResourcePool: "tidal-infer",
			InstanceType: "1xh800",
			Replicas:     1,
		},
	}

	// 2. AllowPreemptible=true InferService on Online Tidal pool reconciles normally and scales to 0 on PreDrain/Draining.
	spotSvc := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-svc", Namespace: "acme", UID: types.UID("uid-tidal-svc"), Generation: 1},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:        "acme",
			Image:            "vllm:0.7",
			ResourcePool:     "tidal-infer",
			InstanceType:     "1xh800",
			Replicas:         1,
			AllowPreemptible: true,
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).
		WithObjects(ws, it, pool, strictSvc, spotSvc).
		WithStatusSubresource(pool, strictSvc, spotSvc, &corev1.Pod{}).Build()
	r := &InferServiceReconciler{Client: c, RESTMapper: mapper}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(strictSvc)}); err != nil {
		t.Fatal(err)
	}
	var gotStrict inferv1alpha1.InferService
	_ = c.Get(ctx, client.ObjectKeyFromObject(strictSvc), &gotStrict)
	if gotStrict.Status.Phase != wellknown.PhasePending || len(gotStrict.Status.Conditions) == 0 ||
		gotStrict.Status.Conditions[0].Reason != "ResourcePoolDenied" {
		t.Fatalf("strict InferService on tidal pool should be denied, got status=%+v", gotStrict.Status)
	}

	reqSpot := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(spotSvc)}
	if _, err := r.Reconcile(ctx, reqSpot); err != nil {
		t.Fatal(err)
	}
	var gotSpot inferv1alpha1.InferService
	_ = c.Get(ctx, client.ObjectKeyFromObject(spotSvc), &gotSpot)
	if gotSpot.Status.ScaledDown {
		t.Fatalf("Online tidal pool should not scale down InferService: %+v", gotSpot.Status)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "tidal-svc-0"}, &corev1.Pod{}); err != nil {
		t.Fatalf("expected tidal InferService replica pod: %v", err)
	}

	// Flip pool to PreDrain -> scales down to 0, deletes replica pod, sets DiagTidalReclaimed.
	if err := c.Get(ctx, client.ObjectKeyFromObject(pool), pool); err != nil {
		t.Fatal(err)
	}
	pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain
	if err := c.Status().Update(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reqSpot); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(spotSvc), &gotSpot)
	if !gotSpot.Status.ScaledDown || gotSpot.Annotations[wellknown.AnnotationDiagnosisCode] != wellknown.DiagTidalReclaimed {
		t.Fatalf("PreDrain should scale down + annotate DiagTidalReclaimed, got status=%+v annotations=%+v", gotSpot.Status, gotSpot.Annotations)
	}
	var pods corev1.PodList
	_ = c.List(ctx, &pods, client.InNamespace("acme"), client.MatchingLabels{wellknown.LabelInferService: "tidal-svc"})
	if len(pods.Items) != 0 {
		t.Fatalf("expected 0 pods during PreDrain scale-down, got %d", len(pods.Items))
	}

	// Return pool to Online -> clears DiagTidalReclaimed and restores replica pod.
	if err := c.Get(ctx, client.ObjectKeyFromObject(pool), pool); err != nil {
		t.Fatal(err)
	}
	pool.Status.AvailabilityState = workspacev1alpha1.ResourcePoolAvailabilityStateOnline
	if err := c.Status().Update(ctx, pool); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Reconcile(ctx, reqSpot); err != nil {
		t.Fatal(err)
	}
	_ = c.Get(ctx, client.ObjectKeyFromObject(spotSvc), &gotSpot)
	if gotSpot.Status.ScaledDown || gotSpot.Annotations[wellknown.AnnotationDiagnosisCode] == wellknown.DiagTidalReclaimed {
		t.Fatalf("Online return should clear scaleDown and DiagTidalReclaimed, got status=%+v annotations=%+v", gotSpot.Status, gotSpot.Annotations)
	}
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "tidal-svc-0"}, &corev1.Pod{}); err != nil {
		t.Fatalf("expected tidal InferService replica pod restored on Online: %v", err)
	}
}

func TestInferServiceQueueAdmissionAndDefaultQueue(t *testing.T) {
	scheme := testScheme(t)
	mapper := meta.NewDefaultRESTMapper(nil)
	ctx := context.Background()

	gpus := int32(1)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi", GPU: &gpus, GPUType: "NVIDIA H800", RDMA: true},
	}

	strictSpot := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "strict-spot", Namespace: "acme", UID: types.UID("uid-ss")},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:latest",
			InstanceType: "1xh800",
			Queue:        wellknown.QueueSpot,
			Replicas:     1,
		},
	}
	autoOD := &inferv1alpha1.InferService{
		ObjectMeta: metav1.ObjectMeta{Name: "auto-od", Namespace: "acme", UID: types.UID("uid-ao")},
		Spec: inferv1alpha1.InferServiceSpec{
			Workspace:    "acme",
			Image:        "vllm:latest",
			InstanceType: "1xh800",
			Replicas:     1,
		},
	}

	c := fake.NewClientBuilder().WithScheme(scheme).WithRESTMapper(mapper).
		WithObjects(ws, it, strictSpot, autoOD).
		WithStatusSubresource(strictSpot, autoOD, &corev1.Pod{}).Build()
	r := &InferServiceReconciler{Client: c, RESTMapper: mapper}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(strictSpot)}); err != nil {
		t.Fatal(err)
	}
	var gotStrict inferv1alpha1.InferService
	_ = c.Get(ctx, client.ObjectKeyFromObject(strictSpot), &gotStrict)
	if gotStrict.Status.Phase != wellknown.PhasePending || len(gotStrict.Status.Conditions) == 0 ||
		gotStrict.Status.Conditions[0].Reason != "QueueDenied" {
		t.Fatalf("non-preemptible InferService on spot queue should be QueueDenied, got status=%+v", gotStrict.Status)
	}

	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: client.ObjectKeyFromObject(autoOD)}); err != nil {
		t.Fatal(err)
	}
	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: "acme", Name: "auto-od-0"}, &pod); err != nil {
		t.Fatalf("expected auto-od-0 pod: %v", err)
	}
	if pod.Labels[wellknown.LabelKueueQueueName] != wellknown.QueueOnDemand ||
		pod.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassOnDemand ||
		pod.Spec.PriorityClassName != wellknown.PriorityInferHigh {
		t.Fatalf("expected defaulted ondemand infer pod, got labels=%+v priority=%q", pod.Labels, pod.Spec.PriorityClassName)
	}
	if pod.Spec.NodeSelector[wellknown.LabelGPUModel] != "h800" || pod.Spec.NodeSelector[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected logical hardware selector: %+v", pod.Spec.NodeSelector)
	}
}
