package controller

import (
	"context"
	"math"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
)

// benchmarkFixture is a BenchmarkSuite on a single ladder step whose child
// TrainJob has already reached the given status. The status is a pointer
// because it carries the run's measurement slice and is no longer cheap to copy.
func benchmarkFixture(t *testing.T, childStatus *trainv1alpha1.TrainJobStatus) (*fake.ClientBuilder, *trainv1alpha1.BenchmarkSuite) {
	t.Helper()
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
		},
	}
	child := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: trainpack.BenchmarkJobName(suite, 0, 2), Namespace: ns},
		Status:     *childStatus,
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite, child).WithStatusSubresource(suite, child)
	return c, suite
}

// reconcileN runs the reconciler n times, as the watch on its own status
// writes would, and returns the final stored suite.
func reconcileN(t *testing.T, c client.Client, key types.NamespacedName, n int) *trainv1alpha1.BenchmarkSuite {
	t.Helper()
	r := &BenchmarkSuiteReconciler{Client: c}
	for i := 0; i < n; i++ {
		if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
			t.Fatalf("reconcile %d: %v", i, err)
		}
	}
	var got trainv1alpha1.BenchmarkSuite
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	return &got
}

// measuredBusBandwidth is a ladder step's bus bandwidth in the unit nccl-tests
// reports, which is the one metric a scaling efficiency is computed for.
func measuredBusBandwidth(value float64) trainv1alpha1.TrainMetric {
	return trainv1alpha1.TrainMetric{
		Name: trainv1alpha1.MetricBusBandwidth, Value: value, Unit: trainv1alpha1.UnitGigabytesPerSecond,
	}
}

// measuredBusBandwidthPtr is measuredBusBandwidth where a result needs a metric
// of its own rather than a value to copy.
func measuredBusBandwidthPtr(value float64) *trainv1alpha1.TrainMetric {
	m := measuredBusBandwidth(value)
	return &m
}

// A failed ladder step must be recorded exactly once, however many times the
// reconciler runs after the failure. Before the fix, every status write
// re-entered the Failed branch and appended another BenchmarkResult.
func TestBenchmarkFailedStepRecordedOnce(t *testing.T) {
	b, suite := benchmarkFixture(t, &trainv1alpha1.TrainJobStatus{Phase: wellknown.PhaseFailed})
	got := reconcileN(t, b.Build(), client.ObjectKeyFromObject(suite), 5)

	if n := len(got.Status.Results); n != 1 {
		t.Fatalf("results = %d after 5 reconciles of one failed step, want 1", n)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, wellknown.PhaseFailed)
	}
}

// A suite that names a queue must hand it to every ladder step's child job.
// Without the forward the child has queue "", so a multi-node step gets no
// Kueue PodGroup: its ranks are scheduled one by one and its footprint stays
// outside queue accounting.
func TestBenchmarkChildInheritsSuiteQueue(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: "gpu-sim",
			Queue:        "team-nlp-high",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite).WithStatusSubresource(suite).Build()
	key := client.ObjectKeyFromObject(suite)

	if _, err := (&BenchmarkSuiteReconciler{Client: c}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var child trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKey{
		Namespace: ns, Name: trainpack.BenchmarkJobName(suite, 0, 2),
	}, &child); err != nil {
		t.Fatalf("get child: %v", err)
	}
	if child.Spec.Queue != "team-nlp-high" {
		t.Fatalf("child spec.queue = %q, want %q", child.Spec.Queue, "team-nlp-high")
	}
}

// A suite that names no queue must not have one invented for it: the child
// stays unqueued, which is what every suite created before this field did.
func TestBenchmarkChildWithoutSuiteQueueStaysUnqueued(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite).WithStatusSubresource(suite).Build()
	key := client.ObjectKeyFromObject(suite)

	if _, err := (&BenchmarkSuiteReconciler{Client: c}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var child trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKey{
		Namespace: ns, Name: trainpack.BenchmarkJobName(suite, 0, 2),
	}, &child); err != nil {
		t.Fatalf("get child: %v", err)
	}
	if child.Spec.Queue != "" {
		t.Fatalf("child spec.queue = %q for a suite that set none, want empty", child.Spec.Queue)
	}
}

// A succeeded step with no measurement must not be reported as passed: the
// status would otherwise claim a benchmark result that was never produced. A
// benchmark that produced no number did not pass, it merely finished.
func TestBenchmarkUnmeasuredStepIsNotPassed(t *testing.T) {
	b, suite := benchmarkFixture(t, &trainv1alpha1.TrainJobStatus{Phase: wellknown.PhaseSucceeded})
	got := reconcileN(t, b.Build(), client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(got.Status.Results))
	}
	if got.Status.Results[0].Passed {
		t.Fatal("unmeasured step reported passed=true; want false")
	}
	if got.Status.BestMetric != nil {
		t.Fatalf("bestMetric = %+v for an unmeasured run, want none", got.Status.BestMetric)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, condMeasurement)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "NoMeasurement" {
		t.Fatalf("%s condition = %+v, want False/NoMeasurement", condMeasurement, cond)
	}
}

// A step's number, read by the TrainJob out of the workload's output, is what
// the ladder reports: the result carries it, the step passes because it exists,
// and the best-so-far records both the number and the worker count that reached
// it — 312 GB/s at 8 workers and at 256 are different findings.
func TestBenchmarkStepRecordsTheMeasuredNumber(t *testing.T) {
	measured := measuredBusBandwidth(190.66)
	b, suite := benchmarkFixture(t, &trainv1alpha1.TrainJobStatus{
		Phase:   wellknown.PhaseSucceeded,
		Metrics: []trainv1alpha1.TrainMetric{measured},
	})
	got := reconcileN(t, b.Build(), client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(got.Status.Results))
	}
	result := got.Status.Results[0]
	if result.Metric == nil || result.Metric.Value != 190.66 {
		t.Fatalf("result metric = %+v, want the step's measurement", result.Metric)
	}
	if !result.Passed {
		t.Fatal("measured step reported passed=false")
	}
	if result.Workers != 2 {
		t.Fatalf("result workers = %d, want the step's ladder count 2", result.Workers)
	}
	if got.Status.BestMetric == nil || got.Status.BestMetric.Metric == nil ||
		got.Status.BestMetric.Metric.Value != 190.66 || got.Status.BestMetric.Workers != 2 {
		t.Fatalf("bestMetric = %+v, want 190.66 GB/s at 2 workers", got.Status.BestMetric)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, condMeasurement)
	if cond == nil || cond.Status != metav1.ConditionTrue || cond.Reason != "Measured" {
		t.Fatalf("%s condition = %+v, want True/Measured", condMeasurement, cond)
	}
}

// The step the ladder is recorded from is its own baseline, so it is written as
// 1 without a special case in the controller. That is what makes the result a
// complete column: every step of the ladder carries a number to compare, and
// the first one is not an unexplained blank.
func TestBenchmarkFirstStepIsItsOwnBaseline(t *testing.T) {
	b, suite := benchmarkFixture(t, &trainv1alpha1.TrainJobStatus{
		Phase:   wellknown.PhaseSucceeded,
		Metrics: []trainv1alpha1.TrainMetric{measuredBusBandwidth(190.66)},
	})
	got := reconcileN(t, b.Build(), client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(got.Status.Results))
	}
	eff := got.Status.Results[0].ScalingEfficiency
	if eff == nil || *eff != 1 {
		t.Fatalf("first step scalingEfficiency = %v, want 1", eff)
	}
}

// Each step is read against the ladder's first step, not against the step
// before it: a ladder is a series of points against one baseline, and chaining
// per-step ratios would make the last step's number depend on every step in
// between. The numbers are the ones a real run produced.
func TestBenchmarkStepIsReadAgainstTheFirstStep(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	one := 1.0
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2, 4},
		},
		Status: trainv1alpha1.BenchmarkSuiteStatus{
			Phase:       wellknown.PhaseRunning,
			CurrentStep: 1,
			Results: []trainv1alpha1.BenchmarkResult{{
				Workers: 2, Passed: true, ScalingEfficiency: &one,
				Metric: measuredBusBandwidthPtr(190.66),
			}},
			BestMetric: &trainv1alpha1.BenchmarkResult{Workers: 2, Passed: true, Metric: measuredBusBandwidthPtr(190.66)},
		},
	}
	child := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: trainpack.BenchmarkJobName(suite, 1, 4), Namespace: ns},
		Status: trainv1alpha1.TrainJobStatus{
			Phase:   wellknown.PhaseSucceeded,
			Metrics: []trainv1alpha1.TrainMetric{measuredBusBandwidth(180.25)},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite, child).WithStatusSubresource(suite, child).Build()
	got := reconcileN(t, c, client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(got.Status.Results))
	}
	eff := got.Status.Results[1].ScalingEfficiency
	if eff == nil {
		t.Fatal("second step scalingEfficiency = nil, want a ratio against the first step")
	}
	if math.Abs(*eff-0.9454) > 1e-4 {
		t.Fatalf("second step scalingEfficiency = %v, want 180.25/190.66 = 0.9454", *eff)
	}
	if first := got.Status.Results[0].ScalingEfficiency; first == nil || *first != 1 {
		t.Fatalf("first step scalingEfficiency = %v, want it left at 1", first)
	}
}

// A baseline that never reported a number leaves the rest of the ladder without
// an efficiency: the ladder's baseline is its first step, and the ratio to a
// step that measured nothing does not exist. Recording nothing is the honest
// answer, and it points at the step that has to be fixed.
func TestBenchmarkUnmeasuredBaselineLeavesNoEfficiency(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2, 4},
		},
		Status: trainv1alpha1.BenchmarkSuiteStatus{
			Phase:       wellknown.PhaseRunning,
			CurrentStep: 1,
			Results:     []trainv1alpha1.BenchmarkResult{{Workers: 2, Passed: false}},
		},
	}
	child := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: trainpack.BenchmarkJobName(suite, 1, 4), Namespace: ns},
		Status: trainv1alpha1.TrainJobStatus{
			Phase:   wellknown.PhaseSucceeded,
			Metrics: []trainv1alpha1.TrainMetric{measuredBusBandwidth(180.25)},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite, child).WithStatusSubresource(suite, child).Build()
	got := reconcileN(t, c, client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(got.Status.Results))
	}
	if eff := got.Status.Results[1].ScalingEfficiency; eff != nil {
		t.Fatalf("second step scalingEfficiency = %v with no baseline, want none", *eff)
	}
	if !got.Status.Results[1].Passed {
		t.Fatal("the step measured a number, so it still passes; only its efficiency is unanswerable")
	}
}

// The ladder's best step is the fastest one, not the last one. Reporting the
// last step as best would call a scale-out collapse a peak, which is the one
// thing the ladder exists to detect.
func TestBenchmarkBestMetricKeepsTheFastestStep(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2, 4},
		},
		Status: trainv1alpha1.BenchmarkSuiteStatus{
			Phase:       wellknown.PhaseRunning,
			CurrentStep: 1,
			Results: []trainv1alpha1.BenchmarkResult{{
				Workers: 2, Passed: true,
				Metric: &trainv1alpha1.TrainMetric{
					Name: trainv1alpha1.MetricBusBandwidth, Value: 190.66, Unit: trainv1alpha1.UnitGigabytesPerSecond,
				},
			}},
			BestMetric: &trainv1alpha1.BenchmarkResult{
				Workers: 2, Passed: true,
				Metric: &trainv1alpha1.TrainMetric{
					Name: trainv1alpha1.MetricBusBandwidth, Value: 190.66, Unit: trainv1alpha1.UnitGigabytesPerSecond,
				},
			},
		},
	}
	// The second step is twice the workers and half the bandwidth.
	child := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: trainpack.BenchmarkJobName(suite, 1, 4), Namespace: ns},
		Status: trainv1alpha1.TrainJobStatus{
			Phase: wellknown.PhaseSucceeded,
			Metrics: []trainv1alpha1.TrainMetric{
				{Name: trainv1alpha1.MetricBusBandwidth, Value: 95.5, Unit: trainv1alpha1.UnitGigabytesPerSecond},
			},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite, child).WithStatusSubresource(suite, child).Build()
	got := reconcileN(t, c, client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 2 {
		t.Fatalf("results = %d, want 2", len(got.Status.Results))
	}
	if got.Status.BestMetric == nil || got.Status.BestMetric.Workers != 2 || got.Status.BestMetric.Metric.Value != 190.66 {
		t.Fatalf("bestMetric = %+v, want the 2-worker step at 190.66", got.Status.BestMetric)
	}
	if got.Status.Phase != wellknown.PhaseSucceeded {
		t.Fatalf("phase = %q after the last step, want %q", got.Status.Phase, wellknown.PhaseSucceeded)
	}
}

// A "custom" suite's command is its launcher, so the ladder step's child job
// must run exactly that argv. Nothing wraps it in a shell and nothing reads the
// suite's pattern to decide what to run.
func TestBenchmarkCustomSuiteRunsTheCallersCommand(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      trainpack.PatternCustom,
			Image:        "ubuntu:22.04",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
			Command:      []string{"bash", "-lc"},
			Args:         []string{"nccl-tests/build/all_reduce_perf -b 8 -e 8G"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite).WithStatusSubresource(suite).Build()

	if _, err := (&BenchmarkSuiteReconciler{Client: c}).Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(suite)}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var child trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKey{
		Namespace: ns, Name: trainpack.BenchmarkJobName(suite, 0, 2),
	}, &child); err != nil {
		t.Fatalf("get child: %v", err)
	}
	if len(child.Spec.Command) != 2 || child.Spec.Command[0] != "bash" || child.Spec.Command[1] != "-lc" {
		t.Fatalf("child command = %v, want the suite's argv verbatim", child.Spec.Command)
	}
	if len(child.Spec.Args) != 1 || child.Spec.Args[0] != "nccl-tests/build/all_reduce_perf -b 8 -e 8G" {
		t.Fatalf("child args = %v, want the suite's argv verbatim", child.Spec.Args)
	}
}

// A suite with no launcher cannot measure anything, so it fails before a single
// child job exists. The alternative — creating the step anyway — spends the
// whole ladder to end green having measured nothing.
func TestBenchmarkSuiteWithoutLauncherFailsBeforeCreatingAJob(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      trainpack.PatternCustom,
			Image:        "ubuntu:22.04",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite).WithStatusSubresource(suite).Build()
	key := client.ObjectKeyFromObject(suite)

	if _, err := (&BenchmarkSuiteReconciler{Client: c}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got trainv1alpha1.BenchmarkSuite
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, wellknown.PhaseFailed)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, condWorkers)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != trainpack.ReasonMissingCommand {
		t.Fatalf("%s condition = %+v, want False/%s", condWorkers, cond, trainpack.ReasonMissingCommand)
	}
	var jobs trainv1alpha1.TrainJobList
	if err := c.List(context.Background(), &jobs, client.InNamespace(ns)); err != nil {
		t.Fatal(err)
	}
	if len(jobs.Items) != 0 {
		t.Fatalf("created %d child jobs for a suite with no launcher, want none", len(jobs.Items))
	}
}

// A named pattern carries the module's launcher. A command beside it cannot be
// honoured, and accepting it quietly would run the built-in launcher while the
// caller believed their own command was running.
func TestBenchmarkNamedPatternWithACommandIsRefused(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "nccl-test",
			Image:        "ubuntu:22.04",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
			Command:      []string{"bash", "-lc"},
			Args:         []string{"echo mine"},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite).WithStatusSubresource(suite).Build()
	key := client.ObjectKeyFromObject(suite)

	if _, err := (&BenchmarkSuiteReconciler{Client: c}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got trainv1alpha1.BenchmarkSuite
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseFailed {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, wellknown.PhaseFailed)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, condWorkers)
	if cond == nil || cond.Reason != trainpack.ReasonCommandNotAllowed {
		t.Fatalf("%s condition = %+v, want reason %s", condWorkers, cond, trainpack.ReasonCommandNotAllowed)
	}
}

// The three launcher faults have three different fixes, so the reason must name
// which one it is rather than reporting every one of them as an invalid pattern.
func TestBenchmarkUnknownPatternNamesThePattern(t *testing.T) {
	ns := wellknown.WorkspaceNamespace("acme")
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Name: "bench", Namespace: ns, UID: "suite-uid", Generation: 1},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    "acme",
			Pattern:      "perf-test",
			Image:        "ubuntu:22.04",
			ResourcePool: "gpu-sim",
			InstanceType: "sim-gpu8",
			Ladder:       []int32{2},
		},
	}
	c := fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(suite).WithStatusSubresource(suite).Build()
	key := client.ObjectKeyFromObject(suite)

	if _, err := (&BenchmarkSuiteReconciler{Client: c}).Reconcile(context.Background(), ctrl.Request{NamespacedName: key}); err != nil {
		t.Fatalf("reconcile: %v", err)
	}

	var got trainv1alpha1.BenchmarkSuite
	if err := c.Get(context.Background(), key, &got); err != nil {
		t.Fatal(err)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, condWorkers)
	if cond == nil || cond.Reason != trainpack.ReasonInvalidPattern {
		t.Fatalf("%s condition = %+v, want reason %s", condWorkers, cond, trainpack.ReasonInvalidPattern)
	}
}
