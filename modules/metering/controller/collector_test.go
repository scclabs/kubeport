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
