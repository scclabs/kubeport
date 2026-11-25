package controller

import (
	"context"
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
// TrainJob has already reached childPhase.
func benchmarkFixture(t *testing.T, childPhase string) (*fake.ClientBuilder, *trainv1alpha1.BenchmarkSuite) {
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
		Status:     trainv1alpha1.TrainJobStatus{Phase: childPhase},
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

// A failed ladder step must be recorded exactly once, however many times the
// reconciler runs after the failure. Before the fix, every status write
// re-entered the Failed branch and appended another BenchmarkResult.
func TestBenchmarkFailedStepRecordedOnce(t *testing.T) {
	b, suite := benchmarkFixture(t, wellknown.PhaseFailed)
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
// status would otherwise claim a benchmark result that was never produced.
func TestBenchmarkUnmeasuredStepIsNotPassed(t *testing.T) {
	b, suite := benchmarkFixture(t, wellknown.PhaseSucceeded)
	got := reconcileN(t, b.Build(), client.ObjectKeyFromObject(suite), 3)

	if len(got.Status.Results) != 1 {
		t.Fatalf("results = %d, want 1", len(got.Status.Results))
	}
	if got.Status.Results[0].Passed {
		t.Fatal("unmeasured step reported passed=true; want false")
	}
	if got.Status.BestThroughput != "" {
		t.Fatalf("bestThroughput = %q for an unmeasured run, want empty", got.Status.BestThroughput)
	}
	cond := meta.FindStatusCondition(got.Status.Conditions, condMeasurement)
	if cond == nil || cond.Status != metav1.ConditionFalse || cond.Reason != "NoMeasurement" {
		t.Fatalf("%s condition = %+v, want False/NoMeasurement", condMeasurement, cond)
	}
}
