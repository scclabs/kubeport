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
	"math"
	"strconv"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// ncclSummary is the tail of what all_reduce_perf prints on rank 0.
const ncclSummary = `# Out of bounds values : 0 OK
# Avg bus bandwidth    : 190.66
#
# Collective test concluded: all_reduce_perf
`

// fakeLogs serves canned container output and records which pods were asked.
type fakeLogs struct {
	byPod map[string]string
	asked []string
}

func (f *fakeLogs) read(_ context.Context, _, pod, _ string) (string, error) {
	f.asked = append(f.asked, pod)
	return f.byPod[pod], nil
}

// succeededJobWorld is a TrainJob whose workers have all exited 0, which is the
// state a benchmark reaches when it has a number to report.
func succeededJobWorld(t *testing.T, job *trainv1alpha1.TrainJob, pods ...*corev1.Pod) client.Client {
	t.Helper()
	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "1xh800"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "32Gi"},
	}
	ws := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: job.Spec.Workspace}}
	objs := []client.Object{it, ws, job}
	for _, p := range pods {
		objs = append(objs, p)
	}
	return fake.NewClientBuilder().WithScheme(testScheme(t)).
		WithObjects(objs...).WithStatusSubresource(job).Build()
}

// succeededWorker is one worker pod that exited 0, as the kubelet leaves it.
func succeededWorker(job *trainv1alpha1.TrainJob, rank int) *corev1.Pod {
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      job.Name + "-" + strconv.Itoa(rank),
			Namespace: job.Namespace,
			Labels: map[string]string{
				"kubeport.scclabs.dev/job":  job.Name,
				"kubeport.scclabs.dev/rank": strconv.Itoa(rank),
			},
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(job)},
		},
		Spec:   corev1.PodSpec{Containers: []corev1.Container{{Name: "main", Image: "pytorch:latest"}}},
		Status: corev1.PodStatus{Phase: corev1.PodSucceeded},
	}
}

func measureJob(name string, workers int32) *trainv1alpha1.TrainJob {
	return &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{
			Name:       name,
			Namespace:  "acme",
			UID:        types.UID("uid-" + name),
			Finalizers: []string{wellknown.FinalizerTrainJob},
		},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:    "acme",
			Framework:    trainv1alpha1.FrameworkTorch,
			Image:        "pytorch:latest",
			InstanceType: "1xh800",
			Workers:      workers,
			Command:      []string{"all_reduce_perf"},
		},
		Status: trainv1alpha1.TrainJobStatus{Phase: wellknown.PhaseRunning},
	}
}

// A job that ran a benchmark must come out of the reconcile in which it
// succeeded carrying the number the benchmark measured, because that is the only
// pass it gets: a terminal job is never reconciled again, so a number left in a
// worker's log is a number nobody will ever read.
func TestTrainJobMeasuresSucceededRun(t *testing.T) {
	job := measureJob("bench", 2)
	logs := &fakeLogs{byPod: map[string]string{"bench-0": ncclSummary}}
	c := succeededJobWorld(t, job, succeededWorker(job, 0), succeededWorker(job, 1))
	r := &TrainJobReconciler{Client: c, Logs: logs.read}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseSucceeded {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, wellknown.PhaseSucceeded)
	}
	if len(got.Status.Metrics) != 1 {
		t.Fatalf("metrics = %+v, want the one the workload printed", got.Status.Metrics)
	}
	m := got.Status.Metrics[0]
	if m.Name != trainv1alpha1.MetricBusBandwidth || math.Abs(m.Value-190.66) > 1e-9 ||
		m.Unit != trainv1alpha1.UnitGigabytesPerSecond {
		t.Fatalf("metric = %+v, want bus-bandwidth 190.66 GB/s", m)
	}
	// Rank 0 is the rank that measures, and the read stops there: a 1024-worker
	// success must not become 1024 log reads.
	if len(logs.asked) != 1 || logs.asked[0] != "bench-0" {
		t.Fatalf("log reads = %v, want exactly [bench-0]", logs.asked)
	}
}

// A payload that reports on another rank must still be heard. Rank 0 is asked
// first because that is where a launcher prints, but a silent rank 0 is not the
// end of the search.
func TestTrainJobMeasuresFallbackRankWhenRankZeroReportsNothing(t *testing.T) {
	job := measureJob("fallback", 2)
	logs := &fakeLogs{byPod: map[string]string{
		"fallback-0": "epoch 1 loss 2.31\n",
		"fallback-1": "{\"metric\":{\"name\":\"tokens-per-second\",\"value\":1234.5,\"unit\":\"tok/s\"}}\n",
	}}
	c := succeededJobWorld(t, job, succeededWorker(job, 0), succeededWorker(job, 1))
	r := &TrainJobReconciler{Client: c, Logs: logs.read}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.Metrics) != 1 || got.Status.Metrics[0].Name != "tokens-per-second" {
		t.Fatalf("metrics = %+v, want the rank-1 report", got.Status.Metrics)
	}
	if len(logs.asked) != 2 || logs.asked[0] != "fallback-0" || logs.asked[1] != "fallback-1" {
		t.Fatalf("log reads = %v, want rank 0 then rank 1", logs.asked)
	}
}

// A job that finished without reporting a number is a success with no
// measurement. It must not be given a fabricated one, and it must not fail
// either: plenty of training jobs have nothing to report.
func TestTrainJobWithoutReportSucceedsUnmeasured(t *testing.T) {
	job := measureJob("quiet", 1)
	logs := &fakeLogs{byPod: map[string]string{"quiet-0": "epoch 100 loss 1.02\n"}}
	c := succeededJobWorld(t, job, succeededWorker(job, 0))
	r := &TrainJobReconciler{Client: c, Logs: logs.read}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseSucceeded {
		t.Fatalf("phase = %q, want %q", got.Status.Phase, wellknown.PhaseSucceeded)
	}
	if len(got.Status.Metrics) != 0 {
		t.Fatalf("metrics = %+v for a run that printed none, want empty", got.Status.Metrics)
	}
}

// A reconciler with no injected reader — which is how every other unit test in
// this package builds one — must not panic and must not claim a measurement.
func TestTrainJobWithoutLogReaderDoesNotPanic(t *testing.T) {
	job := measureJob("noreader", 1)
	c := succeededJobWorld(t, job, succeededWorker(job, 0))

	if _, err := (&TrainJobReconciler{Client: c}).Reconcile(context.Background(),
		ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile without a log reader: %v", err)
	}

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != wellknown.PhaseSucceeded || len(got.Status.Metrics) != 0 {
		t.Fatalf("phase = %q metrics = %+v, want a bare success", got.Status.Phase, got.Status.Metrics)
	}
}

// The container's termination message is read before its log stream: it is
// where a payload can put its number so that it survives a log that was
// truncated or rotated away.
func TestTrainJobMeasuresTerminationMessageFirst(t *testing.T) {
	job := measureJob("termmsg", 1)
	pod := succeededWorker(job, 0)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "main",
		State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{
			ExitCode: 0,
			Message:  "{\"metric\":{\"name\":\"tokens-per-second\",\"value\":77}}\n",
		}},
	}}
	logs := &fakeLogs{byPod: map[string]string{"termmsg-0": "log rotated away\n"}}
	c := succeededJobWorld(t, job, pod)
	r := &TrainJobReconciler{Client: c, Logs: logs.read}

	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}); err != nil {
		t.Fatalf("Reconcile: %v", err)
	}

	var got trainv1alpha1.TrainJob
	if err := c.Get(context.Background(), client.ObjectKeyFromObject(job), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Status.Metrics) != 1 || got.Status.Metrics[0].Value != 77 {
		t.Fatalf("metrics = %+v, want the termination-message report", got.Status.Metrics)
	}
	if len(logs.asked) != 0 {
		t.Fatalf("log reads = %v, want none: the termination message answered first", logs.asked)
	}
}
