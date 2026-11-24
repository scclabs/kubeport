// Copyright 2026 the scclabs Authors.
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

package meteringpack

import (
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
)

var t0 = time.Date(2026, 11, 20, 10, 0, 0, 0, time.UTC)

func res(vals map[corev1.ResourceName]string) corev1.ResourceList {
	out := corev1.ResourceList{}
	for name, v := range vals {
		out[name] = resource.MustParse(v)
	}
	return out
}

func TestQuantityInWindowIntegratesTheOverlap(t *testing.T) {
	obs := []Observation{{
		Metric: meteringv1alpha1.MetricGPUHour,
		Intervals: []Interval{
			{Start: t0.Add(10 * time.Minute), End: t0.Add(40 * time.Minute), Units: 8},
		},
	}}

	// Half of the hour with 8 cards is 4 card-hours.
	got, err := QuantityInWindow(meteringv1alpha1.MetricGPUHour, obs, t0, t0.Add(time.Hour))
	if err != nil || got != "4" {
		t.Fatalf("full-hour quantity = %q, %v", got, err)
	}
	// Only the first half of the window overlaps: 20 minutes, 8 cards.
	got, err = QuantityInWindow(meteringv1alpha1.MetricGPUHour, obs, t0, t0.Add(30*time.Minute))
	if err != nil || got != "2.6667" {
		t.Fatalf("half-window quantity = %q, %v", got, err)
	}
	// An interval that starts after the window contributes nothing, which is
	// what "never bill a window twice" depends on: the next period's record
	// only sees time from its own start.
	got, err = QuantityInWindow(meteringv1alpha1.MetricGPUHour, obs, t0.Add(-time.Hour), t0)
	if err != nil || got != "0" {
		t.Fatalf("earlier-window quantity = %q, %v", got, err)
	}
}

func TestQuantityInWindowCountsOverlapOnce(t *testing.T) {
	// Two sources describing the same pod — a restart that recomputed from
	// scratch, or two collectors — must not double the bill. Units are
	// milli-cores, so 4000 is four cores.
	dual := []Observation{
		{Metric: meteringv1alpha1.MetricCPUHour, Intervals: []Interval{{Start: t0, End: t0.Add(30 * time.Minute), Units: 4000}}},
		{Metric: meteringv1alpha1.MetricCPUHour, Intervals: []Interval{{Start: t0, End: t0.Add(30 * time.Minute), Units: 4000}}},
	}
	got, err := QuantityInWindow(meteringv1alpha1.MetricCPUHour, dual, t0, t0.Add(time.Hour))
	// 4 cores for half an hour is 2 core-hours; the second description of the
	// same span must not make it 4.
	if err != nil || got != "2" {
		t.Fatalf("merged quantity = %q, %v", got, err)
	}
	single := []Observation{dual[0]}
	once, err := QuantityInWindow(meteringv1alpha1.MetricCPUHour, single, t0, t0.Add(time.Hour))
	if err != nil || once != got {
		t.Fatalf("two descriptions of one span billed %q, one billed %q", got, once)
	}

	// Adjacent intervals with the same unit count are one span.
	split := []Observation{{Metric: meteringv1alpha1.MetricGPUHour, Intervals: []Interval{
		{Start: t0, End: t0.Add(20 * time.Minute), Units: 2},
		{Start: t0.Add(20 * time.Minute), End: t0.Add(40 * time.Minute), Units: 2},
	}}}
	got, err = QuantityInWindow(meteringv1alpha1.MetricGPUHour, split, t0, t0.Add(time.Hour))
	if err != nil || got != "1.3333" {
		t.Fatalf("adjacent quantity = %q, %v", got, err)
	}
}

func TestQuantityInWindowScalesCPUFromMillicores(t *testing.T) {
	obs := []Observation{{Intervals: []Interval{{Start: t0, End: t0.Add(time.Hour), Units: 1500}}}}
	got, err := QuantityInWindow(meteringv1alpha1.MetricCPUHour, obs, t0, t0.Add(time.Hour))
	if err != nil || got != "1.5" {
		t.Fatalf("cpu-hour = %q, %v", got, err)
	}
}

func TestQuantityInWindowSumsDifferentUnitCounts(t *testing.T) {
	// A resized instance: 4 cards for the first half hour, 8 for the second.
	obs := []Observation{{Metric: meteringv1alpha1.MetricGPUHour, Intervals: []Interval{
		{Start: t0, End: t0.Add(30 * time.Minute), Units: 4},
		{Start: t0.Add(30 * time.Minute), End: t0.Add(time.Hour), Units: 8},
	}}}
	got, err := QuantityInWindow(meteringv1alpha1.MetricGPUHour, obs, t0, t0.Add(time.Hour))
	if err != nil || got != "6" {
		t.Fatalf("resized quantity = %q, %v", got, err)
	}
}

func TestQuantityInWindowSandboxSeconds(t *testing.T) {
	obs := []Observation{{Metric: meteringv1alpha1.MetricSandboxSecond, Intervals: []Interval{
		{Start: t0, End: t0.Add(90 * time.Second), Units: 1},
	}}}
	got, err := QuantityInWindow(meteringv1alpha1.MetricSandboxSecond, obs, t0, t0.Add(time.Hour))
	if err != nil || got != "90" {
		t.Fatalf("sandbox-second = %q, %v", got, err)
	}
}

func TestQuantityInWindowGaugeTakesThePeak(t *testing.T) {
	// A registry holds 10 GiB from :00 to :30, then 30 GiB from :30. The
	// gauge metric bills the capacity held, so the answer is the peak, not
	// the average and not the sum.
	obs := []Observation{{Metric: meteringv1alpha1.MetricRegistryGiB, Intervals: []Interval{
		{Start: t0, End: t0.Add(30 * time.Minute), Units: 10},
		{Start: t0.Add(30 * time.Minute), End: t0.Add(time.Hour), Units: 30},
	}}}
	got, err := QuantityInWindow(meteringv1alpha1.MetricRegistryGiB, obs, t0, t0.Add(time.Hour))
	if err != nil || got != "30" {
		t.Fatalf("registry-gib = %q, %v", got, err)
	}
}

func TestQuantityInWindowRejectsUnknownMetric(t *testing.T) {
	if _, err := QuantityInWindow("flops-hour", nil, t0, t0.Add(time.Hour)); err == nil {
		t.Fatal("an unpriceable metric must be an error, not a zero bill")
	}
}

func TestPeriodStartIsHourAlignedUTC(t *testing.T) {
	local := time.Date(2026, 11, 20, 10, 45, 30, 123, time.FixedZone("CST", 8*3600))
	got := PeriodStart(local)
	want := time.Date(2026, 11, 20, 2, 0, 0, 0, time.UTC)
	if !got.Equal(want) {
		t.Fatalf("PeriodStart = %s, want %s", got, want)
	}
	if !PeriodEnd(t0).Equal(t0.Add(time.Hour)) {
		t.Fatal("PeriodEnd must be one hour after PeriodStart")
	}
}

func TestPeriodsBetweenCoversMissedHoursOnce(t *testing.T) {
	from := t0.Add(20 * time.Minute)
	now := t0.Add(2*time.Hour + 5*time.Minute)
	got := PeriodsBetween(from, now)
	want := []time.Time{t0, t0.Add(time.Hour), t0.Add(2 * time.Hour)}
	if len(got) != len(want) {
		t.Fatalf("periods = %v, want %v", got, want)
	}
	for i := range want {
		if !got[i].Equal(want[i]) {
			t.Fatalf("period %d = %s, want %s", i, got[i], want[i])
		}
	}
}

func TestRecordNameIsStablePerPeriod(t *testing.T) {
	// The name carries every dimension that makes two records different, and
	// never the window end: the open window is rewritten under the same name
	// on every pass.
	got := RecordNameFor("c1", "TrainJob", "llama", meteringv1alpha1.MetricGPUHour, t0)
	want := "c1-trainjob-llama-gpu-hour-20261120t100000"
	if got != want {
		t.Fatalf("RecordNameFor = %q, want %q", got, want)
	}
	// Records live in the tenant's own namespace, so the name does not repeat
	// the workspace; the cluster prefix keeps distinct clusters apart.
	spec := meteringv1alpha1.UsageRecordSpec{
		Workspace: "acme", WorkloadKind: "DevBox", WorkloadName: "box",
		Metric: meteringv1alpha1.MetricCPUHour, WindowStart: metav1.NewTime(t0),
	}
	if a, b := RecordName(&spec), RecordNameForCluster(&spec, ""); a != b {
		t.Fatalf("an empty cluster must not change the name: %q vs %q", a, b)
	}
	if c := RecordNameForCluster(&spec, "cluster-a"); !strings.HasPrefix(c, "cluster-a-devbox-box-cpu-hour-") {
		t.Fatalf("cluster-qualified name = %q", c)
	}

	// The window start is the identity: the same subject one hour later is a
	// different record.
	if same := RecordNameFor("c1", "TrainJob", "llama", meteringv1alpha1.MetricGPUHour, t0); same != got {
		t.Fatal("RecordNameFor must be deterministic")
	}
	if next := RecordNameFor("c1", "TrainJob", "llama", meteringv1alpha1.MetricGPUHour, t0.Add(time.Hour)); next == got {
		t.Fatal("a new period must open a new record")
	}
}

func TestRecordNameFitsTheAPI(t *testing.T) {
	long := strings.Repeat("very-long-job-name-", 8)
	got := RecordNameFor("production-eu-west", "TrainJob", long, meteringv1alpha1.MetricStorageGiBHour, t0)
	if len(got) > MaxNameLength {
		t.Fatalf("name is %d chars: %q", len(got), got)
	}
	// The stamp must survive the trim, because it is the idempotency key.
	if !strings.HasSuffix(got, "20261120t100000") {
		t.Fatalf("trim ate the window stamp: %q", got)
	}
	// A name must not begin or end with a dash, or the API rejects it.
	if strings.HasPrefix(got, "-") || strings.HasSuffix(got, "-") {
		t.Fatalf("name is not a DNS-1123 label: %q", got)
	}
}

func TestRecordNameForStorageWithoutSubjectName(t *testing.T) {
	got := RecordNameFor("c1", "Workspace", "", meteringv1alpha1.MetricStorageGiBHour, t0)
	if got != "c1-workspace-storage-gib-hour-20261120t100000" {
		t.Fatalf("storage name = %q", got)
	}
	if strings.Contains(got, "--") {
		t.Fatalf("an empty subject name must not leave a double dash: %q", got)
	}
}

func TestRecordNameSeparatesInstanceTypeAndResourcePool(t *testing.T) {
	specA := meteringv1alpha1.UsageRecordSpec{
		Workspace: "acme", WorkloadKind: "RLJob", WorkloadName: "ppo",
		Metric: meteringv1alpha1.MetricGPUHour, InstanceType: "gpu-4090-1x", ResourcePool: "rollout-pool",
		WindowStart: metav1.NewTime(t0),
	}
	specB := specA
	specB.InstanceType = "gpu-h800-8x"
	specB.ResourcePool = "trainer-pool"

	nameA := RecordNameForCluster(&specA, "c1")
	nameB := RecordNameForCluster(&specB, "c1")
	if nameA == nameB {
		t.Fatalf("distinct pool/instanceType specs collided on record name %q", nameA)
	}
	if len(nameA) > MaxNameLength || len(nameB) > MaxNameLength {
		t.Fatalf("record names exceed %d chars: %q / %q", MaxNameLength, nameA, nameB)
	}
	if a, b := RecordName(&specA), RecordNameForCluster(&specA, ""); a != b {
		t.Fatalf("RecordName (%q) must equal RecordNameForCluster with empty cluster (%q)", a, b)
	}
}

func TestResourceUnits(t *testing.T) {
	if got := ResourceUnits(res(map[corev1.ResourceName]string{corev1.ResourceCPU: "500m"}), meteringv1alpha1.MetricCPUHour); got != 500 {
		t.Fatalf("500m cpu units = %d", got)
	}
	if got := ResourceUnits(res(map[corev1.ResourceName]string{"nvidia.com/gpu": "8"}), meteringv1alpha1.MetricGPUHour); got != 8 {
		t.Fatalf("nvidia units = %d", got)
	}
	// A vendor that registers its own key is counted the same as NVIDIA: the
	// flavor passes the key through verbatim when it contains a slash.
	if got := ResourceUnits(res(map[corev1.ResourceName]string{"amd.com/gpu": "4"}), meteringv1alpha1.MetricGPUHour); got != 4 {
		t.Fatalf("amd units = %d", got)
	}
	// The platform's bare alias counts too.
	if got := ResourceUnits(res(map[corev1.ResourceName]string{"gpu": "2"}), meteringv1alpha1.MetricGPUHour); got != 2 {
		t.Fatalf("alias units = %d", got)
	}
	// Memory is not a meterable dimension in the API and must never be
	// mistaken for one.
	if got := ResourceUnits(res(map[corev1.ResourceName]string{corev1.ResourceMemory: "16Gi"}), meteringv1alpha1.MetricGPUHour); got != 0 {
		t.Fatalf("memory as gpu units = %d", got)
	}
}

func TestContainerUnits(t *testing.T) {
	containers := []corev1.Container{
		{Resources: corev1.ResourceRequirements{Requests: res(map[corev1.ResourceName]string{
			corev1.ResourceCPU: "2", "nvidia.com/gpu": "4",
		})}},
		{Resources: corev1.ResourceRequirements{Requests: res(map[corev1.ResourceName]string{
			corev1.ResourceCPU: "500m", "nvidia.com/gpu": "4",
		})}},
	}
	// Both CPU and GPU extended resources are allocated exclusively per container.
	if got := ContainerUnits(containers, meteringv1alpha1.MetricCPUHour); got != 2500 {
		t.Fatalf("pod cpu units = %d, want 2500", got)
	}
	if got := ContainerUnits(containers, meteringv1alpha1.MetricGPUHour); got != 8 {
		t.Fatalf("pod gpu units = %d, want 8", got)
	}
}

func TestPodUnitsAccountsForInitAndSidecarContainers(t *testing.T) {
	always := corev1.ContainerRestartPolicyAlways
	spec := &corev1.PodSpec{
		InitContainers: []corev1.Container{
			{
				RestartPolicy: &always,
				Resources: corev1.ResourceRequirements{Requests: res(map[corev1.ResourceName]string{
					corev1.ResourceCPU: "500m",
				})},
			},
			{
				Resources: corev1.ResourceRequirements{Requests: res(map[corev1.ResourceName]string{
					corev1.ResourceCPU: "4", "nvidia.com/gpu": "8",
				})},
			},
		},
		Containers: []corev1.Container{
			{Resources: corev1.ResourceRequirements{Requests: res(map[corev1.ResourceName]string{
				corev1.ResourceCPU: "2", "nvidia.com/gpu": "2",
			})}},
			{Resources: corev1.ResourceRequirements{Requests: res(map[corev1.ResourceName]string{
				corev1.ResourceCPU: "1", "nvidia.com/gpu": "2",
			})}},
		},
	}
	// Init peak CPU = 500m (sidecar) + 4000m (init) = 4500m > regular+sidecar (3500m).
	if got := PodUnits(spec, meteringv1alpha1.MetricCPUHour); got != 4500 {
		t.Fatalf("PodUnits CPU = %d, want 4500", got)
	}
	// Init GPU = 8 > regular GPU sum (4).
	if got := PodUnits(spec, meteringv1alpha1.MetricGPUHour); got != 8 {
		t.Fatalf("PodUnits GPU = %d, want 8", got)
	}
}

func TestQuantityInWindowSumsDistinctResourcesAndDeduplicatesSameResource(t *testing.T) {
	// Two distinct pods in the same TrainJob running concurrently for 30m each
	// with 8 GPUs must sum to 8 GPU-hours, while a duplicate observation of
	// pod-0 must still be deduplicated.
	obs := []Observation{
		{Metric: meteringv1alpha1.MetricGPUHour, Intervals: []Interval{
			{Start: t0, End: t0.Add(30 * time.Minute), Units: 8, ResourceID: "uid-pod-0"},
		}},
		{Metric: meteringv1alpha1.MetricGPUHour, Intervals: []Interval{
			{Start: t0, End: t0.Add(30 * time.Minute), Units: 8, ResourceID: "uid-pod-0"},
		}},
		{Metric: meteringv1alpha1.MetricGPUHour, Intervals: []Interval{
			{Start: t0, End: t0.Add(30 * time.Minute), Units: 8, ResourceID: "uid-pod-1"},
		}},
	}
	got, err := QuantityInWindow(meteringv1alpha1.MetricGPUHour, obs, t0, t0.Add(time.Hour))
	if err != nil || got != "8" {
		t.Fatalf("multi-pod quantity = %q, %v; want 8", got, err)
	}
}

func TestGaugeInWindowDeduplicatesSameResourceAndIsOrderIndependent(t *testing.T) {
	// Reversed adjacent intervals must not transiently sum at the boundary, and
	// duplicate observations of the same resource must not double the peak.
	obs := []Observation{{Metric: meteringv1alpha1.MetricRegistryGiB, Intervals: []Interval{
		{Start: t0.Add(30 * time.Minute), End: t0.Add(time.Hour), Units: 30, ResourceID: "reg-a"},
		{Start: t0, End: t0.Add(30 * time.Minute), Units: 10, ResourceID: "reg-a"},
		{Start: t0.Add(30 * time.Minute), End: t0.Add(time.Hour), Units: 30, ResourceID: "reg-a"},
		{Start: t0.Add(30 * time.Minute), End: t0.Add(time.Hour), Units: 5, ResourceID: "reg-b"},
	}}}
	if got := GaugeInWindow(obs, t0, t0.Add(time.Hour)); got != 35 {
		t.Fatalf("GaugeInWindow = %d, want 35", got)
	}
}

func TestGiBRoundsUp(t *testing.T) {
	if got := GiB(resource.MustParse("100Gi")); got != 100 {
		t.Fatalf("100Gi = %d", got)
	}
	// Capacity that exists but is not a whole GiB is still capacity.
	if got := GiB(resource.MustParse("1.5Gi")); got != 2 {
		t.Fatalf("1.5Gi = %d", got)
	}
	if got := GiB(resource.MustParse("0")); got != 0 {
		t.Fatalf("0 = %d", got)
	}
}

func TestAtLeast(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"4", "4", true},
		{"4.0001", "4", true},
		{"3.9999", "4", false},
		{"0", "0", true},
		{"", "0", false},
		{"abc", "0", false},
	}
	for _, c := range cases {
		if got := AtLeast(c.a, c.b); got != c.want {
			t.Errorf("AtLeast(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}

func TestMergeKeepsSubjectsApart(t *testing.T) {
	a := Subject{Workspace: "acme", Kind: "DevBox", Name: "box"}
	b := Subject{Workspace: "globex", Kind: "DevBox", Name: "box"}
	obs := []Observation{
		{Subject: a, Metric: meteringv1alpha1.MetricCPUHour, Intervals: []Interval{{Start: t0, End: t0.Add(time.Minute), Units: 1}}},
		{Subject: b, Metric: meteringv1alpha1.MetricCPUHour, Intervals: []Interval{{Start: t0, End: t0.Add(time.Minute), Units: 1}}},
		{Subject: a, Metric: meteringv1alpha1.MetricCPUHour, Intervals: []Interval{{Start: t0.Add(time.Minute), End: t0.Add(2 * time.Minute), Units: 1}}},
	}
	got := Merge(obs)
	if len(got) != 2 {
		t.Fatalf("subjects merged to %d, want 2", len(got))
	}
	if n := len(got[0].Intervals); n != 2 {
		t.Fatalf("same subject did not merge: %d intervals", n)
	}
}
