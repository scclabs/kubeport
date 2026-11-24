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
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	"github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// This test drives Sample against the fake client rather than envtest: the
// windowing rule is pure arithmetic over the objects' own timestamps, so it
// can be asserted with three objects and no API server.

func collectedPod(start time.Time) *corev1.Pod {
	l := wellknown.WorkloadLabels("acme", "h800", "8xh800", wellknown.WorkloadTrain)
	l["kubeport.scclabs.dev/job"] = "llama"
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "llama-0",
			Namespace:         "acme",
			CreationTimestamp: metav1.NewTime(start),
			Labels:            l,
		},
		Status: corev1.PodStatus{Phase: corev1.PodRunning},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("4"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			}},
		}}},
	}
}

func collectedPVC(start time.Time) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "disk",
			Namespace:         "acme",
			CreationTimestamp: metav1.NewTime(start),
			Labels:            map[string]string{wellknown.LabelWorkspace: "acme"},
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase:    corev1.ClaimBound,
			Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("100Gi")},
		},
	}
}

// testScheme is the platform's scheme plus the core types the collector reads.
// apis/scheme deliberately registers only kubeport groups, so core has to be
// added here, exactly as a cmd/ entrypoint does for the manager it builds.
func testScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	s := scheme.Scheme()
	if err := corev1.AddToScheme(s); err != nil {
		t.Fatalf("register core: %v", err)
	}
	return s
}

// newCollector returns a collector over a fake cluster holding whatever objs
// the caller seeds, with the clock fixed at now.
func newCollector(t *testing.T, now *time.Time, objs ...client.Object) *Collector {
	t.Helper()
	return &Collector{
		Client: fake.NewClientBuilder().
			WithScheme(testScheme(t)).
			WithObjects(objs...).
			WithStatusSubresource(&workspacev1alpha1.Workspace{}).
			Build(),
		Cluster: "spoke-a",
		Now:     func() time.Time { return *now },
	}
}

// recordsByKey indexes the records by metric and window start, which is the
// identity the collector gives them. Both sides are UTC, because the window is
// a UTC hour and the test must not depend on the machine's zone.
func recordsByKey(t *testing.T, c client.Client) map[string]meteringv1alpha1.UsageRecord {
	t.Helper()
	var list meteringv1alpha1.UsageRecordList
	if err := c.List(context.Background(), &list); err != nil {
		t.Fatalf("list records: %v", err)
	}
	out := make(map[string]meteringv1alpha1.UsageRecord, len(list.Items))
	for i := range list.Items {
		r := &list.Items[i]
		out[recordKey(r.Spec.Metric, r.Spec.WindowStart.Time)] = *r
	}
	return out
}

func recordKey(metric meteringv1alpha1.UsageMetric, start time.Time) string {
	return string(metric) + "/" + start.UTC().Format(time.RFC3339)
}

func TestSampleIsIdempotentAndSealsTheHour(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}

	now := start.Add(30 * time.Minute)
	c := newCollector(t, &now, collectedPod(start), collectedPVC(start), ws)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("first pass: %v", err)
	}

	recs := recordsByKey(t, c.Client)
	if len(recs) != 3 {
		t.Fatalf("first pass wrote %d records, want gpu-hour + cpu-hour + storage-gib-hour:\n%+v", len(recs), recs)
	}
	// Half an hour in: 8 cards → 4 card-hours, 4 cores → 2 core-hours,
	// 100 GiB → 50 GiB-hours. Every one is an exact number an operator can
	// check by hand, which is the point of an hour-long window.
	for _, want := range []struct {
		metric meteringv1alpha1.UsageMetric
		qty    string
	}{
		{meteringv1alpha1.MetricGPUHour, "4"},
		{meteringv1alpha1.MetricCPUHour, "2"},
		{meteringv1alpha1.MetricStorageGiBHour, "50"},
	} {
		r, ok := recs[recordKey(want.metric, start)]
		if !ok {
			t.Fatalf("no %s record for the open hour: %+v", want.metric, recs)
		}
		if r.Spec.Quantity != want.qty {
			t.Fatalf("%s after 30 minutes = %q, want %q", want.metric, r.Spec.Quantity, want.qty)
		}
	}

	// A second pass at the same instant is what a duplicate tick or a
	// restarted collector looks like: the same records with the same numbers.
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if again := recordsByKey(t, c.Client); len(again) != len(recs) {
		t.Fatalf("a repeated pass wrote %d records, want %d", len(again), len(recs))
	}

	// The health condition is how an operator sees the producer is alive; a
	// UsageRecord has no status to carry it.
	var got workspacev1alpha1.Workspace
	if err := c.Client.Get(context.Background(), client.ObjectKey{Name: "acme"}, &got); err != nil {
		t.Fatalf("read workspace: %v", err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, ConditionCollecting)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != ConditionReasonObserved {
		t.Fatalf("collector health = %+v", cond)
	}

	// Ten minutes into the next hour the first period is closed exactly on its
	// boundary and a fresh record opens for the new one.
	now = start.Add(time.Hour + 10*time.Minute)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("third pass: %v", err)
	}
	recs = recordsByKey(t, c.Client)
	if len(recs) != 6 {
		t.Fatalf("after the hour boundary: %d records, want 6:\n%+v", len(recs), recs)
	}
	for _, want := range []struct {
		metric meteringv1alpha1.UsageMetric
		qty    string
	}{
		{meteringv1alpha1.MetricGPUHour, "8"},
		{meteringv1alpha1.MetricCPUHour, "4"},
		{meteringv1alpha1.MetricStorageGiBHour, "100"},
	} {
		r, ok := recs[recordKey(want.metric, start)]
		if !ok {
			t.Fatalf("no sealed %s record: %+v", want.metric, recs)
		}
		if r.Spec.WindowEnd == nil || !r.Spec.WindowEnd.Time.Equal(start.Add(time.Hour)) {
			t.Fatalf("sealed %s ends at %v, want the period boundary", want.metric, r.Spec.WindowEnd)
		}
		if r.Spec.Quantity != want.qty {
			t.Fatalf("sealed %s = %q, want a full hour of %s", want.metric, r.Spec.Quantity, want.qty)
		}
	}
	// The new period bills only its own ten minutes, not the hour before it.
	next, ok := recs[recordKey(meteringv1alpha1.MetricGPUHour, start.Add(time.Hour))]
	if !ok {
		t.Fatalf("no record for the next hour: %+v", recs)
	}
	if next.Spec.Quantity != "1.3333" {
		t.Fatalf("next hour after 10 minutes = %q, want 1.3333", next.Spec.Quantity)
	}
}

func TestARestartDoesNotRewriteASettledWindow(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}

	now := start.Add(2 * time.Hour)
	first := newCollector(t, &now, collectedPod(start), ws)
	if err := first.Sample(context.Background()); err != nil {
		t.Fatalf("first collector: %v", err)
	}
	before := recordsByKey(t, first.Client)

	// Nothing about the workloads changed, so a collector that comes up with
	// no memory of the last one — sharing only the API — must land on exactly
	// the numbers already published.
	second := newCollector(t, &now, collectedPod(start), ws)
	if err := second.Sample(context.Background()); err != nil {
		t.Fatalf("restarted collector: %v", err)
	}
	after := recordsByKey(t, second.Client)

	if len(after) != len(before) {
		t.Fatalf("a restart wrote %d records, want the %d already settled", len(after), len(before))
	}
	for key, r := range before {
		got := after[key]
		if got.Spec.Quantity != r.Spec.Quantity {
			t.Fatalf("%s was rewritten from %q to %q across a restart", key, r.Spec.Quantity, got.Spec.Quantity)
		}
		if (r.Spec.WindowEnd == nil) != (got.Spec.WindowEnd == nil) ||
			(r.Spec.WindowEnd != nil && !got.Spec.WindowEnd.Time.Equal(r.Spec.WindowEnd.Time)) {
			t.Fatalf("%s window moved from %v to %v across a restart", key, r.Spec.WindowEnd, got.Spec.WindowEnd)
		}
	}
}

func TestSampleSumsMultiPodGangAndMultiPVC(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}

	pod0 := collectedPod(start)
	pod0.UID = "uid-pod-0"
	pod1 := collectedPod(start)
	pod1.Name = "llama-1"
	pod1.UID = "uid-pod-1"

	pvc0 := collectedPVC(start)
	pvc0.UID = "uid-pvc-0"
	pvc1 := collectedPVC(start)
	pvc1.Name = "disk-2"
	pvc1.UID = "uid-pvc-1"

	now := start.Add(30 * time.Minute)
	c := newCollector(t, &now, pod0, pod1, pvc0, pvc1, ws)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("sample: %v", err)
	}
	recs := recordsByKey(t, c.Client)
	if got := recs[recordKey(meteringv1alpha1.MetricGPUHour, start)].Spec.Quantity; got != "8" {
		t.Fatalf("2x 8-GPU pods for 30m = %q, want 8", got)
	}
	if got := recs[recordKey(meteringv1alpha1.MetricCPUHour, start)].Spec.Quantity; got != "4" {
		t.Fatalf("2x 4-CPU pods for 30m = %q, want 4", got)
	}
	if got := recs[recordKey(meteringv1alpha1.MetricStorageGiBHour, start)].Spec.Quantity; got != "100" {
		t.Fatalf("2x 100Gi PVCs for 30m = %q, want 100", got)
	}
}

func TestSampleIsolatesSameNamedWorkloadsAcrossWorkspaces(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	wsA := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	wsB := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "globex"}}

	podA := collectedPod(start)
	podA.UID = "uid-a"
	podB := collectedPod(start)
	podB.Namespace = "globex"
	podB.UID = "uid-b"
	podB.Labels[wellknown.LabelWorkspace] = "globex"
	podB.Spec.Containers[0].Resources.Requests[corev1.ResourceName("nvidia.com/gpu")] = resource.MustParse("2")

	now := start.Add(30 * time.Minute)
	c := newCollector(t, &now, podA, podB, wsA, wsB)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("sample: %v", err)
	}

	var list meteringv1alpha1.UsageRecordList
	if err := c.Client.List(context.Background(), &list); err != nil {
		t.Fatalf("list: %v", err)
	}
	gpuByWS := map[string]string{}
	for i := range list.Items {
		r := &list.Items[i]
		if r.Spec.Metric == meteringv1alpha1.MetricGPUHour {
			gpuByWS[r.Namespace] = r.Spec.Quantity
		}
	}
	if gpuByWS["acme"] != "4" || gpuByWS["globex"] != "1" {
		t.Fatalf("cross-workspace gpu records = %+v, want acme=4, globex=1", gpuByWS)
	}
}

func TestSettleNeverLowersPublishedQuantity(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}

	pod0 := collectedPod(start)
	pod0.UID = "uid-pod-0"
	pod1 := collectedPod(start)
	pod1.Name = "llama-1"
	pod1.UID = "uid-pod-1"

	now := start.Add(30 * time.Minute)
	c := newCollector(t, &now, pod0, pod1, ws)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("first sample: %v", err)
	}
	// Pod1 disappears before next tick; WindowEnd advances but Quantity must not drop below 8.
	if err := c.Client.Delete(context.Background(), pod1); err != nil {
		t.Fatalf("delete pod1: %v", err)
	}
	now = start.Add(35 * time.Minute)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("second sample: %v", err)
	}
	recs := recordsByKey(t, c.Client)
	got := recs[recordKey(meteringv1alpha1.MetricGPUHour, start)]
	if got.Spec.Quantity != "8" {
		t.Fatalf("quantity dropped to %q, want monotonic 8", got.Spec.Quantity)
	}
	if got.Spec.WindowEnd == nil || !got.Spec.WindowEnd.Time.Equal(now) {
		t.Fatalf("WindowEnd = %v, want %v", got.Spec.WindowEnd, now)
	}
}

func TestUsageRecordReconcilerPricingAndBillingRuleWatch(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	rule := &meteringv1alpha1.BillingRule{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-default"},
		Spec: meteringv1alpha1.BillingRuleSpec{
			Metric:    meteringv1alpha1.MetricGPUHour,
			UnitPrice: "10",
			FreeTier:  "100", // monthly allowance: must NOT be subtracted hourly
			Currency:  "CNY",
		},
	}
	rec := &meteringv1alpha1.UsageRecord{
		ObjectMeta: metav1.ObjectMeta{Name: "rec-1", Namespace: "acme"},
		Spec: meteringv1alpha1.UsageRecordSpec{
			Workspace:   "acme",
			Cluster:     "spoke-a",
			Metric:      meteringv1alpha1.MetricGPUHour,
			Quantity:    "4",
			WindowStart: metav1.NewTime(start),
		},
	}
	cl := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(rule, rec).Build()
	r := &UsageRecordReconciler{Client: cl}

	// Watch mapper should enqueue the unpriced GPU record for this rule.
	reqs := r.enqueueUnpricedForRule(context.Background(), rule)
	if len(reqs) != 1 || reqs[0].Name != "rec-1" || reqs[0].Namespace != "acme" {
		t.Fatalf("enqueueUnpricedForRule = %+v, want [acme/rec-1]", reqs)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rec)}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}
	var got meteringv1alpha1.UsageRecord
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatalf("get priced record: %v", err)
	}
	if got.Spec.Amount != "40" || got.Spec.UnitPrice != "10" || got.Spec.Currency != "CNY" {
		t.Fatalf("priced spec = %+v, want amount=40 unitPrice=10 currency=CNY", got.Spec)
	}

	// When the collector later extends Quantity and clears Amount (keeping UnitPrice),
	// re-pricing must preserve the original UnitPrice even if the BillingRule changed.
	rule.Spec.UnitPrice = "99"
	if err := cl.Update(context.Background(), rule); err != nil {
		t.Fatalf("update rule: %v", err)
	}
	got.Spec.Quantity = "8"
	got.Spec.Amount = ""
	if err := cl.Update(context.Background(), &got); err != nil {
		t.Fatalf("extend record: %v", err)
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(rec)}); err != nil {
		t.Fatalf("re-reconcile: %v", err)
	}
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(rec), &got); err != nil {
		t.Fatalf("get re-priced record: %v", err)
	}
	if got.Spec.Amount != "80" || got.Spec.UnitPrice != "10" {
		t.Fatalf("re-priced spec = %+v, want amount=80 unitPrice=10", got.Spec)
	}
}

func TestBillingRuleReconcilerDoesNotRequeueOnInvalidSpec(t *testing.T) {
	bad := &meteringv1alpha1.BillingRule{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-rule"},
		Spec: meteringv1alpha1.BillingRuleSpec{
			Metric:    meteringv1alpha1.MetricGPUHour,
			UnitPrice: "-5",
		},
	}
	good := &meteringv1alpha1.BillingRule{
		ObjectMeta: metav1.ObjectMeta{Name: "good-rule"},
		Spec: meteringv1alpha1.BillingRuleSpec{
			Metric:    meteringv1alpha1.MetricGPUHour,
			UnitPrice: "12.50",
		},
	}
	cl := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(bad, good).
		WithStatusSubresource(&meteringv1alpha1.BillingRule{}).
		Build()
	r := &BillingRuleReconciler{Client: cl}
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(bad)})
	if err != nil || res.RequeueAfter != 0 {
		t.Fatalf("invalid static rule must not requeue in backoff loop: res=%+v err=%v", res, err)
	}
	var gotBad meteringv1alpha1.BillingRule
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(bad), &gotBad); err != nil {
		t.Fatalf("get bad rule: %v", err)
	}
	if gotBad.Status.Phase != "Invalid" {
		t.Fatalf("bad rule phase = %q, want Invalid", gotBad.Status.Phase)
	}
	cond := meta.FindStatusCondition(gotBad.Status.Conditions, "Valid")
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "InvalidSpec" {
		t.Fatalf("bad rule Valid condition = %+v, want False/InvalidSpec", cond)
	}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(good)}); err != nil {
		t.Fatalf("reconcile valid rule: %v", err)
	}
	var gotGood meteringv1alpha1.BillingRule
	if err := cl.Get(context.Background(), client.ObjectKeyFromObject(good), &gotGood); err != nil {
		t.Fatalf("get good rule: %v", err)
	}
	if gotGood.Status.Phase != "Ready" {
		t.Fatalf("good rule phase = %q, want Ready", gotGood.Status.Phase)
	}
	goodCond := meta.FindStatusCondition(gotGood.Status.Conditions, "Valid")
	if goodCond == nil || goodCond.Status != metav1.ConditionTrue || goodCond.Reason != "ValidSpec" {
		t.Fatalf("good rule Valid condition = %+v, want True/ValidSpec", goodCond)
	}
}

func TestPodMeterReconcilerSettlesInWorkspaceNamespace(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	now := start.Add(15 * time.Minute)
	pod := collectedPod(start)
	pod.Namespace = "build-ns" // differs from workspace namespace "acme"
	pod.UID = "uid-build-pod"
	pod.Finalizers = []string{wellknown.FinalizerMetering}
	pod.Status.Phase = corev1.PodSucceeded
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "main",
		State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.NewTime(now)},
		},
	}}
	cl := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(pod).Build()
	r := &PodMeterReconciler{
		Client:    cl,
		Collector: &Collector{Client: cl, Cluster: "spoke-a", Now: func() time.Time { return now }},
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pod)}); err != nil {
		t.Fatalf("reconcile terminated pod: %v", err)
	}
	var recs meteringv1alpha1.UsageRecordList
	if err := cl.List(context.Background(), &recs, client.InNamespace("acme")); err != nil {
		t.Fatalf("list records in workspace ns: %v", err)
	}
	if len(recs.Items) != 2 {
		t.Fatalf("settled records in workspace ns = %d, want 2", len(recs.Items))
	}
}

func TestSamplePropagatesExternalLabelsToUsageRecord(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}

	pod := collectedPod(start)
	pod.Annotations = map[string]string{
		wellknown.ExternalLabelAnnotationPrefix + "order_id":    "ord-2026-001",
		wellknown.ExternalLabelAnnotationPrefix + "cost_center": "ai-lab",
	}

	now := start.Add(30 * time.Minute)
	c := newCollector(t, &now, pod, ws)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("sample: %v", err)
	}
	recs := recordsByKey(t, c.Client)
	gpu := recs[recordKey(meteringv1alpha1.MetricGPUHour, start)]
	if gpu.Spec.ExternalLabels["order_id"] != "ord-2026-001" || gpu.Spec.ExternalLabels["cost_center"] != "ai-lab" {
		t.Fatalf("UsageRecord externalLabels = %+v, want order_id=ord-2026-001 cost_center=ai-lab", gpu.Spec.ExternalLabels)
	}
}

func TestPodMeterReconcilerPreservesActiveGangSiblings(t *testing.T) {
	start := time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)
	now := start.Add(30 * time.Minute)

	pod0 := collectedPod(start)
	pod0.Name = "llama-0"
	pod0.UID = "uid-0"
	pod0.Finalizers = []string{wellknown.FinalizerMetering}
	pod0.Status.Phase = corev1.PodSucceeded
	pod0.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "main",
		State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.NewTime(start.Add(15 * time.Minute))},
		},
	}}

	pod1 := collectedPod(start)
	pod1.Name = "llama-1"
	pod1.UID = "uid-1"
	pod1.Status.Phase = corev1.PodRunning

	cl := fake.NewClientBuilder().WithScheme(testScheme(t)).WithObjects(pod0, pod1).Build()
	r := &PodMeterReconciler{
		Client:    cl,
		Collector: &Collector{Client: cl, Cluster: "c1", Now: func() time.Time { return now }},
	}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(pod0)}); err != nil {
		t.Fatalf("reconcile terminating gang sibling: %v", err)
	}
	recs := recordsByKey(t, cl)
	gpu := recs[recordKey(meteringv1alpha1.MetricGPUHour, start)]
	// pod0 held 8 GPUs for 0.25h (2) + pod1 held 8 GPUs for 0.5h (4) = 6 gpu-hours; WindowEnd must advance to now.
	if gpu.Spec.Quantity != "6" || gpu.Spec.WindowEnd == nil || !gpu.Spec.WindowEnd.Time.Equal(now) {
		t.Fatalf("unexpected gang settled GPU record: %+v", gpu.Spec)
	}
}

func TestCollectorSampleBoundsLookbackTo48Hours(t *testing.T) {
	start := time.Date(2026, 11, 10, 10, 0, 0, 0, time.UTC)
	now := start.Add(120 * time.Hour)
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "acme"}}
	pod := collectedPod(start)
	c := newCollector(t, &now, pod, ws)
	if err := c.Sample(context.Background()); err != nil {
		t.Fatalf("sample: %v", err)
	}
	var list meteringv1alpha1.UsageRecordList
	if err := c.Client.List(context.Background(), &list); err != nil {
		t.Fatal(err)
	}
	minAllowed := now.Add(-48 * time.Hour).UTC().Truncate(time.Hour)
	for i := range list.Items {
		if list.Items[i].Spec.WindowStart.Time.Before(minAllowed) {
			t.Fatalf("collector scanned past 48h cap: got WindowStart %s < %s", list.Items[i].Spec.WindowStart.Time, minAllowed)
		}
	}
}
