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

//go:build integration

package controller_test

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	schedulingv1 "k8s.io/api/scheduling/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/train/controller"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// The integration tier exists for the three things a fake client cannot be
// asked: what the shipped CRDs admit and default, whether a status write goes
// through the subresource or over the spec, and whether deletion is really
// blocked by the finalizer. envtest runs no kubelet, scheduler, Kueue or
// garbage collector, so every pod here stays Pending and every cleanup below is
// the reconciler's own work rather than a controller-manager's.
//
// Kueue's CRDs are not in charts/kp-cluster/crds, which is deliberate: the
// labels and annotations a queue adds are plain pod metadata this tier can
// assert on, while the Workload that consumes them needs a cluster running
// Kueue and belongs to e2e.
const (
	trainWorkspace    = "acme"
	trainInstanceType = "sim-gpu8"
	trainPool         = "gpu-sim"
	// groupLabel is how the group controller finds its own members.
	groupLabel = "kubeport.scclabs.dev/group"
)

// startTrain boots envtest with the training controllers and the substrate a
// real cluster supplies: the tenant namespace, the workspace that authorizes
// the pool, the flavor the workers ask for, and the platform priority classes
// Helm installs. Creating them first means a failure below is the reconciler
// under test rather than a dependency it was asked to resolve.
func startTrain(t *testing.T) (*testenv.Env, context.Context, string) {
	t.Helper()
	env := testenv.Start(t)
	testenv.Manager(t, env, controller.Register)
	ctx := context.Background()

	ns := wellknown.WorkspaceNamespace(trainWorkspace)
	gpu := int32(8)
	preemptLower := corev1.PreemptLowerPriority
	preemptNever := corev1.PreemptNever
	substrate := []client.Object{
		&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: ns}},
		&schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: wellknown.PriorityTrain},
			Value: 1000, PreemptionPolicy: &preemptLower},
		&schedulingv1.PriorityClass{ObjectMeta: metav1.ObjectMeta{Name: wellknown.PrioritySpotOpportunistic},
			Value: -1000, PreemptionPolicy: &preemptNever},
		&workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: trainWorkspace},
			Spec: workspacev1alpha1.WorkspaceSpec{DisplayName: "acme"}},
		&workspacev1alpha1.InstanceType{ObjectMeta: metav1.ObjectMeta{Name: trainInstanceType},
			Spec: workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "64Gi", GPU: &gpu}},
		&workspacev1alpha1.ResourcePool{ObjectMeta: metav1.ObjectMeta{Name: trainPool},
			Spec: workspacev1alpha1.ResourcePoolSpec{DisplayName: "GPU sim"}},
	}
	for _, obj := range substrate {
		if err := env.Client.Create(ctx, obj); err != nil {
			t.Fatalf("create substrate %T %s: %v", obj, obj.GetName(), err)
		}
	}
	return env, ctx, ns
}

// TestBenchmarkSuiteDefaultsAndQueueReachTheWorkerPods walks a suite from the
// object a user writes to the pod labels Kueue reads.
//
// It covers two defaults that were wrong in opposite directions. `rdma` must
// stay false when a suite does not ask for the fabric: the CRD used to default
// it true, so every ladder step requested rdma/hca and stayed unschedulable on
// any cluster without one. `queue` must reach the child job: without it a
// multi-node step's workers carry no PodGroup, so the ranks are scheduled one
// by one instead of admitted atomically and their footprint stays out of queue
// accounting.
func TestBenchmarkSuiteDefaultsAndQueueReachTheWorkerPods(t *testing.T) {
	env, ctx, ns := startTrain(t)

	const queue = "team-nlp-high"
	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "fabric-acceptance"},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    trainWorkspace,
			Pattern:      "all-reduce",
			Image:        "busybox:1.36",
			ResourcePool: trainPool,
			Queue:        queue,
			InstanceType: trainInstanceType,
		},
	}
	if err := env.Client.Create(ctx, suite); err != nil {
		t.Fatalf("create benchmark suite: %v", err)
	}

	// Read the suite back rather than inspecting the object we sent: every
	// value below is the chart CRD's doing, and the chart CRD is what a cluster
	// actually admits.
	var stored trainv1alpha1.BenchmarkSuite
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(suite), &stored); err != nil {
		t.Fatalf("get benchmark suite: %v", err)
	}
	if stored.Spec.RDMA {
		t.Error("spec.rdma = true for a suite that never asked for the fabric; the CRD must not default it on")
	}
	if stored.Spec.DurationSeconds != 600 {
		t.Errorf("spec.durationSeconds = %d, want the CRD default 600", stored.Spec.DurationSeconds)
	}
	if got := fmt.Sprint(stored.Spec.Ladder); got != "[8 64 256]" {
		t.Errorf("spec.ladder = %s, want the CRD default [8 64 256]", got)
	}
	if stored.Spec.Queue != queue {
		t.Errorf("spec.queue = %q, want %q", stored.Spec.Queue, queue)
	}

	// The first ladder step is the default's 8 workers.
	child := waitForChild(t, env, ctx, ns, trainpack.BenchmarkJobName(&stored, 0, 8))
	if child.Spec.Queue != queue {
		t.Errorf("child spec.queue = %q, want the suite's %q", child.Spec.Queue, queue)
	}
	if child.Spec.RDMA {
		t.Error("child spec.rdma = true, so its workers will request rdma/hca the suite never asked for")
	}
	if child.Spec.Workers != 8 {
		t.Errorf("child spec.workers = %d, want the first ladder step 8", child.Spec.Workers)
	}

	pod := waitForPod(t, env, ctx, ns, trainpack.WorkerName(&child, 0))
	for label, want := range map[string]string{
		wellknown.LabelQueue:             queue,
		wellknown.LabelKueueQueueName:    queue,
		wellknown.LabelKueuePodGroupName: trainpack.PodGroupName(&child, 0),
	} {
		if got := pod.Labels[label]; got != want {
			t.Errorf("worker pod label %s = %q, want %q", label, got, want)
		}
	}
	// The gang's member count is what Kueue admits atomically, so a wrong one
	// admits a partial step and leaves the rest of the ranks waiting forever.
	for ann, want := range map[string]string{
		wellknown.AnnotationKueuePodGroupTotalCount: "8",
		wellknown.AnnotationKueueRetriableInGroup:   wellknown.KueueUnretriable,
	} {
		if got := pod.Annotations[ann]; got != want {
			t.Errorf("worker pod annotation %s = %q, want %q", ann, got, want)
		}
	}
	if hasResource(&pod, kubeutil.ResourceRDMA) {
		t.Error("worker pod requests rdma/hca for a suite whose rdma is false")
	}
}

// TestBenchmarkCustomLauncherIsTheCallersArgv walks a "custom" suite from the
// object a user writes to the argv the container runs.
//
// Two halves of one decision are pinned here. The launcher reaches the container
// verbatim — not wrapped in a shell, not reinterpreted — because "custom" is the
// caller saying the launcher is theirs. And a suite with no launcher produces no
// job at all: it fails on the spot, which is the only outcome that keeps a green
// suite from meaning "ran the whole ladder and measured nothing".
//
// The refusal is the controller's, not the schema's, and that is deliberate:
// there is no CEL rule in apis/, so the API server admits a "custom" suite with
// no command — as it must, since nothing else in this group is validated there
// either — and the first reconcile is where it is answered.
func TestBenchmarkCustomLauncherIsTheCallersArgv(t *testing.T) {
	env, ctx, ns := startTrain(t)

	suite := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "bring-your-own"},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    trainWorkspace,
			Pattern:      trainpack.PatternCustom,
			Image:        "busybox:1.36",
			ResourcePool: trainPool,
			InstanceType: trainInstanceType,
			Ladder:       []int32{2},
			Command:      []string{"bash", "-lc"},
			Args:         []string{`echo "# Avg bus bandwidth    : 190.66"`},
		},
	}
	if err := env.Client.Create(ctx, suite); err != nil {
		t.Fatalf("create benchmark suite: %v", err)
	}

	var stored trainv1alpha1.BenchmarkSuite
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(suite), &stored); err != nil {
		t.Fatalf("get benchmark suite: %v", err)
	}
	if got := fmt.Sprint(stored.Spec.Command); got != "[bash -lc]" {
		t.Fatalf("spec.command = %s after a round trip, want [bash -lc]", got)
	}

	child := waitForChild(t, env, ctx, ns, trainpack.BenchmarkJobName(&stored, 0, 2))
	if got := fmt.Sprint(child.Spec.Command); got != "[bash -lc]" {
		t.Errorf("child spec.command = %s, want the suite's argv", got)
	}
	if len(child.Spec.Args) != 1 || child.Spec.Args[0] != stored.Spec.Args[0] {
		t.Errorf("child spec.args = %v, want the suite's %v", child.Spec.Args, stored.Spec.Args)
	}

	// The container runs that argv as it stands: `bash -lc` is the container's
	// command and the benchmark line is its argument, because the shell is the
	// caller's choice and not something the module inserts.
	pod := waitForPod(t, env, ctx, ns, trainpack.WorkerName(&child, 0))
	if len(pod.Spec.Containers) == 0 {
		t.Fatal("worker pod has no containers")
	}
	c := pod.Spec.Containers[0]
	if len(c.Command) != 2 || c.Command[0] != "bash" || c.Command[1] != "-lc" {
		t.Errorf("container command = %v, want [bash -lc] verbatim", c.Command)
	}
	if len(c.Args) != 1 || c.Args[0] != stored.Spec.Args[0] {
		t.Errorf("container args = %v, want %v", c.Args, stored.Spec.Args)
	}

	// The other half: no launcher, no job.
	empty := &trainv1alpha1.BenchmarkSuite{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "no-launcher"},
		Spec: trainv1alpha1.BenchmarkSuiteSpec{
			Workspace:    trainWorkspace,
			Pattern:      trainpack.PatternCustom,
			Image:        "busybox:1.36",
			ResourcePool: trainPool,
			InstanceType: trainInstanceType,
			Ladder:       []int32{2},
		},
	}
	if err := env.Client.Create(ctx, empty); err != nil {
		t.Fatalf("the API server refused a launcher-less suite; the refusal belongs to the controller: %v", err)
	}
	key := client.ObjectKeyFromObject(empty)
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		var live trainv1alpha1.BenchmarkSuite
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return live.Status.Phase == wellknown.PhaseFailed, nil
	})

	var live trainv1alpha1.BenchmarkSuite
	if err := env.Client.Get(ctx, key, &live); err != nil {
		t.Fatalf("get launcher-less suite: %v", err)
	}
	found := false
	for _, cond := range live.Status.Conditions {
		if cond.Reason == trainpack.ReasonMissingCommand {
			found = true
		}
	}
	if !found {
		t.Errorf("conditions = %+v, want one with reason %s",
			live.Status.Conditions, trainpack.ReasonMissingCommand)
	}
	var children trainv1alpha1.TrainJobList
	if err := env.Client.List(ctx, &children, client.InNamespace(ns), client.MatchingLabels{
		"kubeport.scclabs.dev/benchmark": empty.Name,
	}); err != nil {
		t.Fatalf("list child jobs: %v", err)
	}
	if len(children.Items) != 0 {
		t.Errorf("a suite with no launcher created %d child jobs, want none", len(children.Items))
	}
}

// TestTrainKindsRejectWhatTheSchemaDoesNotAllow pins the CRD schema as the
// contract. The enums and required fields live only in the generated chart
// CRD, so a bad edit there — or a lost marker in apis/ — leaves the API server
// accepting objects every consumer then has to re-validate.
//
// The objects a user writes are built as unstructured maps, because that is
// what a YAML file arrives as: only the keys they typed are present, so the
// CRD's `required` list and defaults are measured rather than assumed. A typed
// client cannot send an absent field at all — it sent `workers: 0` or
// `ladder: null` for every one of them.
func TestTrainKindsRejectWhatTheSchemaDoesNotAllow(t *testing.T) {
	env, ctx, ns := startTrain(t)

	validSpec := func() map[string]any {
		return map[string]any{
			"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
			"resourcePool": trainPool, "instanceType": trainInstanceType,
			"command": []any{"true"},
		}
	}
	trainJob := func(name string, spec map[string]any) *unstructured.Unstructured {
		return unstructuredObject(ns, name, "TrainJob", spec)
	}

	unknownFramework := validSpec()
	unknownFramework["framework"] = "Nope"
	noImage := validSpec()
	delete(noImage, "image")
	unknownPattern := map[string]any{
		"workspace": trainWorkspace, "pattern": "nope", "image": "busybox:1.36",
		"resourcePool": trainPool, "instanceType": trainInstanceType,
	}
	// A window of -1 members is not a smaller window, it is a group that can
	// never start; Minimum=0 is what the API server has to hold.
	negativeWindow := map[string]any{
		"workspace": trainWorkspace, "maxParallelism": -1,
		"jobs": []any{map[string]any{"name": "a", "trainJob": validSpec()}},
	}

	rejected := []struct {
		name string
		obj  client.Object
	}{
		{"TrainJob framework outside the enum", trainJob("unknown-framework", unknownFramework)},
		{"TrainJob without a required image", trainJob("no-image", noImage)},
		{"BenchmarkSuite pattern outside the enum",
			unstructuredObject(ns, "unknown-pattern", "BenchmarkSuite", unknownPattern)},
		{"TrainJobGroup with a negative maxParallelism",
			unstructuredObject(ns, "negative-window", "TrainJobGroup", negativeWindow)},
	}
	for _, tc := range rejected {
		err := env.Client.Create(ctx, tc.obj)
		if err == nil {
			t.Errorf("%s: accepted by the API server, want rejected", tc.name)
			continue
		}
		if !apierrors.IsInvalid(err) {
			t.Errorf("%s: error = %v, want an Invalid (schema) rejection", tc.name, err)
		}
	}

	// The same object without the offending key must be accepted, so the
	// rejections above are the field and not the shape of the fixture. Its
	// workers count comes from the CRD: the default is the only thing standing
	// between an omitted field and a job that would never schedule.
	accepted := trainJob("accepted", validSpec())
	if err := env.Client.Create(ctx, accepted); err != nil {
		t.Fatalf("valid TrainJob rejected: %v", err)
	}
	var stored trainv1alpha1.TrainJob
	if err := env.Client.Get(ctx, client.ObjectKeyFromObject(accepted), &stored); err != nil {
		t.Fatalf("get accepted trainjob: %v", err)
	}
	if stored.Spec.Workers != 1 {
		t.Errorf("spec.workers = %d for a job that omitted it, want the CRD default 1", stored.Spec.Workers)
	}
}

// TestTrainMetricSurvivesTheAPIServerAsANumber covers the one field in this
// group that is not a string, from the write to the number a reader gets back.
//
// A measurement is stored as a JSON number rather than a formatted string, which
// puts a real loss question in the path: the API server decodes custom resources
// into unstructured maps, and a hop that turns a fractional number into text, an
// integer or a float32 loses the measurement without failing anything. The
// values below are picked so a lossy hop shows up — 190.66 has no exact binary
// representation, and 0.1+0.2 needs all seventeen digits of a float64 to come
// back whole. The rejected write pins the other half of the decision: the field
// is a number, so "190.66" as a string is refused rather than stored beside real
// ones, where it would compare as neither greater nor smaller.
func TestTrainMetricSurvivesTheAPIServerAsANumber(t *testing.T) {
	env, ctx, ns := startTrain(t)

	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "measured"},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace: trainWorkspace, Framework: "Torchrun", Image: "busybox:1.36",
			ResourcePool: trainPool, InstanceType: trainInstanceType,
			Workers: 1, Command: []string{"true"},
		},
	}
	if err := env.Client.Create(ctx, job); err != nil {
		t.Fatalf("create trainjob: %v", err)
	}
	key := client.ObjectKeyFromObject(job)

	want := []trainv1alpha1.TrainMetric{
		{Name: "bus-bandwidth", Value: 190.66, Unit: "GB/s"},
		{Name: "loss", Value: 0.1 + 0.2},
	}
	// The job's own reconciler writes this status too, so the write is retried
	// on conflict rather than assumed to win the first time.
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		var live trainv1alpha1.TrainJob
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		live.Status.Metrics = want
		if err := env.Client.Status().Update(ctx, &live); err != nil {
			if apierrors.IsConflict(err) {
				return false, nil
			}
			return false, err
		}
		return true, nil
	})

	var got trainv1alpha1.TrainJob
	if err := env.Client.Get(ctx, key, &got); err != nil {
		t.Fatalf("get measured trainjob: %v", err)
	}
	if len(got.Status.Metrics) != len(want) {
		t.Fatalf("status.metrics = %+v, want %+v", got.Status.Metrics, want)
	}
	for _, w := range want {
		found := metricNamed(got.Status.Metrics, w.Name)
		if found == nil {
			t.Errorf("metric %q missing from %+v", w.Name, got.Status.Metrics)
			continue
		}
		if found.Value != w.Value || found.Unit != w.Unit {
			t.Errorf("metric %q came back as %+v, want %+v: the measurement did not survive the API server",
				w.Name, *found, w)
		}
	}

	// A formatted string is not a measurement this API stores. The object is
	// built unstructured because that is what a YAML file arrives as, and the
	// write goes through the status subresource because that is where the field
	// lives — creating it with a bad status would be stripped, not validated.
	asText := unstructuredObject(ns, "measured-as-text", "TrainJob", map[string]any{
		"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
		"resourcePool": trainPool, "instanceType": trainInstanceType,
		"workers": 1, "command": []any{"true"},
	})
	if err := env.Client.Create(ctx, asText); err != nil {
		t.Fatalf("create trainjob for the text write: %v", err)
	}
	textKey := client.ObjectKeyFromObject(asText)
	var err error
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); {
		var live unstructured.Unstructured
		live.SetGroupVersionKind(asText.GroupVersionKind())
		if getErr := env.Client.Get(ctx, textKey, &live); getErr != nil {
			t.Fatalf("get trainjob for the text write: %v", getErr)
		}
		if setErr := unstructured.SetNestedSlice(live.Object,
			[]any{map[string]any{"name": "bus-bandwidth", "value": "190.66"}}, "status", "metrics"); setErr != nil {
			t.Fatalf("build the text metric: %v", setErr)
		}
		if err = env.Client.Status().Update(ctx, &live); !apierrors.IsConflict(err) {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if err == nil {
		t.Error("the API server stored a string as a measurement value; the CRD must type it as a number")
	} else if !apierrors.IsInvalid(err) {
		t.Errorf("string measurement value: error = %v, want an Invalid (schema) rejection", err)
	}
}

// metricNamed returns the metric with that name, wherever the API server put it.
func metricNamed(metrics []trainv1alpha1.TrainMetric, name string) *trainv1alpha1.TrainMetric {
	for i := range metrics {
		if metrics[i].Name == name {
			return &metrics[i]
		}
	}
	return nil
}

// TestTrainJobFinalizerHoldsDeletionUntilWorkersAreGone covers the cleanup path
// end to end: the finalizer goes on, the workers and the rendezvous service
// exist, deletion is refused until the reconciler has removed them, and the
// object then goes away.
//
// envtest runs no garbage collector, so the pods and the service disappearing
// is finalize() deleting them. That matters because owner-reference GC hides a
// missing cleanup on a real cluster: the same test there would pass with an
// empty finalizer.
func TestTrainJobFinalizerHoldsDeletionUntilWorkersAreGone(t *testing.T) {
	env, ctx, ns := startTrain(t)

	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "gang"},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace: trainWorkspace, Framework: "Torchrun", Image: "busybox:1.36",
			ResourcePool: trainPool, InstanceType: trainInstanceType,
			// A queue the cluster has no Kueue for: deleting the group's
			// Workload must be a no-op, not a failure that wedges deletion.
			Queue: "team-nlp-high", Workers: 2, Command: []string{"sleep", "3600"},
		},
	}
	if err := env.Client.Create(ctx, job); err != nil {
		t.Fatalf("create trainjob: %v", err)
	}
	key := client.ObjectKeyFromObject(job)

	for rank := int32(0); rank < 2; rank++ {
		waitForPod(t, env, ctx, ns, trainpack.WorkerName(job, rank))
	}
	svcKey := types.NamespacedName{Namespace: ns, Name: trainpack.MasterServiceName(job)}
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		var svc corev1.Service
		err := env.Client.Get(ctx, svcKey, &svc)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	})

	// The status subresource is the only writer of status: the reconciler's
	// writes land there and leave the spec — including the workers count a
	// status write could otherwise clobber — exactly as it was created.
	var live trainv1alpha1.TrainJob
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return live.Status.ObservedGeneration == live.Generation && live.Status.Phase != "", nil
	})
	if live.Spec.Workers != 2 || live.Spec.Queue != "team-nlp-high" {
		t.Errorf("spec changed under status writes: workers=%d queue=%q", live.Spec.Workers, live.Spec.Queue)
	}
	if !kubeutil.HasFinalizer(&live, wellknown.FinalizerTrainJob) {
		t.Fatalf("worker pods exist but the job carries no %s finalizer", wellknown.FinalizerTrainJob)
	}
	if live.Status.MasterAddr == "" || live.Status.Workers != 2 {
		t.Errorf("status.masterAddr=%q workers=%d, want the rendezvous address and 2", live.Status.MasterAddr, live.Status.Workers)
	}

	if err := env.Client.Delete(ctx, job); err != nil {
		t.Fatalf("delete trainjob: %v", err)
	}
	// Deletion is refused: the object is still here, only marked. Nothing else
	// may remove it, so if this Get returns NotFound the finalizer was holding
	// nothing.
	var held trainv1alpha1.TrainJob
	if err := env.Client.Get(ctx, key, &held); err != nil {
		t.Fatalf("job gone right after delete, before any cleanup: %v", err)
	}
	if held.DeletionTimestamp.IsZero() {
		t.Fatal("job has no deletionTimestamp after delete: the API server did not begin deletion")
	}

	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		err := env.Client.Get(ctx, key, &held)
		if apierrors.IsNotFound(err) {
			return true, nil
		}
		return false, err
	})
	for rank := int32(0); rank < 2; rank++ {
		var pod corev1.Pod
		name := trainpack.WorkerName(job, rank)
		err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &pod)
		if !apierrors.IsNotFound(err) {
			t.Errorf("worker %s still exists after the job was finalized (err=%v)", name, err)
		}
	}
	var svc corev1.Service
	if err := env.Client.Get(ctx, svcKey, &svc); !apierrors.IsNotFound(err) {
		t.Errorf("rendezvous service %s still exists after the job was finalized (err=%v)", svcKey.Name, err)
	}
}

// TestTrainJobGroupSequentialRunsMembersOneAtATime covers the sweep state
// machine: a group materializes one member, and only after that member
// succeeds does the next appear.
//
// The member's Succeeded status is written by this test rather than by a
// container, because envtest has no kubelet to finish a job. That is the point
// of the test — the group must advance on a member's status, and a fake client
// would let it advance on its own writes instead.
func TestTrainJobGroupSequentialRunsMembersOneAtATime(t *testing.T) {
	env, ctx, ns := startTrain(t)

	member := func(name string) map[string]any {
		return map[string]any{
			"name": name,
			"trainJob": map[string]any{
				"workspace": trainWorkspace, "framework": "Torchrun", "image": "busybox:1.36",
				"resourcePool": trainPool, "instanceType": trainInstanceType,
				"workers": 1, "command": []any{"true"},
			},
		}
	}
	// Mode is left out on purpose. The CRD defaults it to Sequential, and the
	// ordering this test asserts is that default doing its job: were the group
	// to come out Parallel, both members would appear at once below.
	group := unstructuredObject(ns, "sweep", "TrainJobGroup", map[string]any{
		"workspace": trainWorkspace,
		"jobs":      []any{member("a"), member("b")},
	})
	if err := env.Client.Create(ctx, group); err != nil {
		t.Fatalf("create trainjobgroup: %v", err)
	}
	key := client.ObjectKeyFromObject(group)

	var live trainv1alpha1.TrainJobGroup
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		return live.Status.TotalJobs == 2 && live.Status.Phase != "", nil
	})
	if live.Spec.Mode != "Sequential" {
		t.Fatalf("spec.mode = %q for a group that omitted it, want the CRD default Sequential", live.Spec.Mode)
	}

	first := waitForMembers(t, env, ctx, ns, "sweep")
	if len(first) != 1 || first[0].Name != "sweep-a" {
		t.Fatalf("sequential group created %s, want only sweep-a", memberNames(first))
	}

	// Mark the first member done, as a real kubelet would, and the group must
	// move on. The loop re-writes until the write sticks: the member's own
	// reconciler may be mid-flight with a Pending status from before this one.
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		var a trainv1alpha1.TrainJob
		if err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: "sweep-a"}, &a); err != nil {
			return false, err
		}
		if a.Status.Phase != wellknown.PhaseSucceeded {
			a.Status.Phase = wellknown.PhaseSucceeded
			if err := env.Client.Status().Update(ctx, &a); err != nil && !apierrors.IsConflict(err) {
				return false, err
			}
		}
		var second trainv1alpha1.TrainJob
		err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: "sweep-b"}, &second)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	})
}

// unstructuredObject builds one object the way a YAML file arrives: only the
// keys the author wrote are present.
func unstructuredObject(ns, name, kind string, spec map[string]any) *unstructured.Unstructured {
	u := &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "train.scclabs.dev/v1alpha1",
		"kind":       kind,
		"metadata":   map[string]any{"namespace": ns, "name": name},
		"spec":       spec,
	}}
	u.SetGroupVersionKind(schema.GroupVersionKind{Group: "train.scclabs.dev", Version: "v1alpha1", Kind: kind})
	return u
}

// waitForChild waits for a ladder step's child job and returns it.
func waitForChild(t *testing.T, env *testenv.Env, ctx context.Context, ns, name string) trainv1alpha1.TrainJob {
	t.Helper()
	var child trainv1alpha1.TrainJob
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &child)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	})
	return child
}

// waitForPod waits for one worker pod and returns it.
func waitForPod(t *testing.T, env *testenv.Env, ctx context.Context, ns, name string) corev1.Pod {
	t.Helper()
	var pod corev1.Pod
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		err := env.Client.Get(ctx, types.NamespacedName{Namespace: ns, Name: name}, &pod)
		if apierrors.IsNotFound(err) {
			return false, nil
		}
		return err == nil, err
	})
	return pod
}

// waitForMembers returns the group's member jobs, once there are any.
func waitForMembers(t *testing.T, env *testenv.Env, ctx context.Context, ns, group string) []trainv1alpha1.TrainJob {
	t.Helper()
	var members []trainv1alpha1.TrainJob
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		var list trainv1alpha1.TrainJobList
		if err := env.Client.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{groupLabel: group}); err != nil {
			return false, err
		}
		members = list.Items
		return len(members) > 0, nil
	})
	return members
}

// hasResource reports whether any container requests or limits the named resource.
func hasResource(pod *corev1.Pod, name string) bool {
	for i := range pod.Spec.Containers {
		res := corev1.ResourceName(name)
		if _, ok := pod.Spec.Containers[i].Resources.Requests[res]; ok {
			return true
		}
		if _, ok := pod.Spec.Containers[i].Resources.Limits[res]; ok {
			return true
		}
	}
	return false
}

// memberNames renders member jobs for a failure message.
func memberNames(items []trainv1alpha1.TrainJob) string {
	if len(items) == 0 {
		return "nothing"
	}
	names := make([]string, 0, len(items))
	for i := range items {
		names = append(names, items[i].Name)
	}
	return strings.Join(names, ", ")
}
