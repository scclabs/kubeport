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

package trainpack

import (
	"errors"
	"math"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func testJob() *trainv1alpha1.TrainJob {
	return &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: "llama", Namespace: "acme"},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:    "acme",
			Framework:    trainv1alpha1.FrameworkTorch,
			Image:        "harbor.example.com/acme/torch:2.5",
			ResourcePool: "h800",
			Queue:        "acme-train",
			InstanceType: "8xh800",
			Workers:      4,
			Command:      []string{"torchrun", "train.py"},
			RDMA:         true,
			Env:          map[string]string{"WANDB": "1"},
			Checkpoint:   &trainv1alpha1.TrainCheckpoint{Volume: "ckpt", Path: "/mnt/ckpt", IntervalSeconds: 600},
		},
	}
}

func testFlavor() *workspacev1alpha1.InstanceTypeSpec {
	gpu := int32(8)
	return &workspacev1alpha1.InstanceTypeSpec{CPU: 64, Memory: "512Gi", GPU: &gpu, GPUType: "H800"}
}

func TestMasterAddrIsRankZeroDNS(t *testing.T) {
	job := testJob()
	if got := MasterAddr(job); got != "llama-0.llama-master.acme.svc:29500" {
		t.Fatalf("MasterAddr = %q", got)
	}
}

func TestRendezvousEnvCarriesRankAndWorld(t *testing.T) {
	job := testJob()
	env := RendezvousEnv(job, 2)
	if env["RANK"] != "2" || env["WORLD_SIZE"] != "4" {
		t.Fatalf("env = %v", env)
	}
	if env["MASTER_ADDR"] != "llama-0.llama-master.acme.svc" || env["MASTER_PORT"] != "29500" {
		t.Fatalf("rendezvous = %v", env)
	}
	if env["WANDB"] != "1" {
		t.Fatal("user env must survive")
	}
	if env["NCCL_IB_HCA"] != "mlx5" {
		t.Fatal("RDMA jobs must pin the InfiniBand HCA")
	}
	if env["KP_CHECKPOINT_INTERVAL"] != "600" {
		t.Fatal("checkpoint cadence must reach the worker")
	}
}

func TestWorkerLabelsAndRank(t *testing.T) {
	job := testJob()
	job.Status.SuspectedBadNodes = []string{"gpu-node-bad"}
	pool := &workspacev1alpha1.ResourcePoolSpec{
		NodeSelector: map[string]string{"pool": "h800"},
	}
	pod := WorkerWithVolumes(job, pool, testFlavor(), 3, nil)
	if pod.Name != "llama-3" {
		t.Fatalf("pod name = %q", pod.Name)
	}
	if pod.Spec.Hostname != "llama-3" || pod.Spec.Subdomain != "llama-master" {
		t.Fatalf("hostname/subdomain = %q/%q", pod.Spec.Hostname, pod.Spec.Subdomain)
	}
	if pod.Labels["kubeport.scclabs.dev/rank"] != "3" {
		t.Fatalf("rank label = %q", pod.Labels["kubeport.scclabs.dev/rank"])
	}
	if pod.Labels[wellknown.LabelWorkloadKind] != "train" {
		t.Fatalf("kind label = %q", pod.Labels[wellknown.LabelWorkloadKind])
	}
	if pod.Labels["kueue.x-k8s.io/queue-name"] != "acme-train" {
		t.Fatal("the job must declare its Kueue local queue")
	}
	if !pod.Spec.HostNetwork {
		t.Fatal("multi-node RDMA needs host networking")
	}
	if pod.Spec.NodeSelector["pool"] != "h800" {
		t.Fatalf("pool nodeSelector not merged: %v", pod.Spec.NodeSelector)
	}
	if pod.Spec.Affinity == nil || pod.Spec.Affinity.NodeAffinity == nil {
		t.Fatal("suspected bad nodes must produce node anti-affinity")
	}
	var hasShm bool
	for _, v := range pod.Spec.Volumes {
		if v.Name == "dshm" && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory {
			hasShm = true
		}
	}
	if !hasShm {
		t.Fatal("training worker must mount memory-backed /dev/shm")
	}
	if got := pod.Spec.Containers[0].Resources.Requests[corev1.ResourceName("rdma/hca")]; got.Value() != 1 {
		t.Fatalf("rdma request = %v", got.String())
	}
}

func TestSingleWorkerHasNoHostNetwork(t *testing.T) {
	job := testJob()
	job.Spec.Workers = 1
	if WorkerWithVolumes(job, nil, testFlavor(), 0, nil).Spec.HostNetwork {
		t.Fatal("a single-node job must not take the host network")
	}
}

func TestMasterServiceIsHeadless(t *testing.T) {
	svc := MasterService(testJob())
	if svc.Spec.ClusterIP != corev1.ClusterIPNone {
		t.Fatalf("clusterIP = %q, want None", svc.Spec.ClusterIP)
	}
	if svc.Spec.Selector["kubeport.scclabs.dev/job"] != "llama" {
		t.Fatalf("selector = %v", svc.Spec.Selector)
	}
}

func TestMultiNodeJobEmitsKueuePodGroupOnDefaultScheduler(t *testing.T) {
	job := testJob()
	job.Spec.Priority = "kp-train-low"
	pod := WorkerWithVolumes(job, nil, testFlavor(), 0, nil)
	if pod.Spec.SchedulerName != "" {
		t.Fatalf("SchedulerName = %q, want empty (default kube-scheduler)", pod.Spec.SchedulerName)
	}
	if pod.Labels[wellknown.LabelQueue] != "acme-train" || pod.Labels[wellknown.LabelKueueQueueName] != "acme-train" {
		t.Fatalf("queue labels = %v", pod.Labels)
	}
	// Kueue reads pod-group-name from labels; an annotation is silently ignored.
	if pod.Labels[wellknown.LabelKueuePodGroupName] != "llama" {
		t.Fatalf("pod-group-name label = %q, want llama", pod.Labels[wellknown.LabelKueuePodGroupName])
	}
	if _, ok := pod.Annotations["kueue.x-k8s.io/pod-group-name"]; ok {
		t.Fatalf("pod-group-name must be a label, found it in annotations: %v", pod.Annotations)
	}
	if pod.Annotations[wellknown.AnnotationKueuePodGroupTotalCount] != "4" {
		t.Fatalf("pod-group-total-count = %q, want 4", pod.Annotations[wellknown.AnnotationKueuePodGroupTotalCount])
	}
	if pod.Spec.PriorityClassName != "kp-train-low" {
		t.Fatalf("PriorityClassName = %q, want kp-train-low", pod.Spec.PriorityClassName)
	}

	single := testJob()
	single.Spec.Workers = 1
	singlePod := WorkerWithVolumes(single, nil, testFlavor(), 0, nil)
	if _, ok := singlePod.Labels[wellknown.LabelKueuePodGroupName]; ok {
		t.Fatalf("single-node job should not emit a pod-group label: %v", singlePod.Labels)
	}
}

func TestPhaseAggregatesWorkers(t *testing.T) {
	cases := []struct {
		name   string
		phases []corev1.PodPhase
		want   string
	}{
		{"none", nil, wellknown.PhasePending},
		{"starting", []corev1.PodPhase{corev1.PodPending, corev1.PodPending}, wellknown.PhaseStarting},
		{"running", []corev1.PodPhase{corev1.PodRunning, corev1.PodPending}, wellknown.PhaseRunning},
		{"succeeded", []corev1.PodPhase{corev1.PodSucceeded, corev1.PodSucceeded}, wellknown.PhaseSucceeded},
		{"one failed", []corev1.PodPhase{corev1.PodSucceeded, corev1.PodFailed}, wellknown.PhaseFailed},
	}
	for _, tc := range cases {
		pods := make([]corev1.Pod, len(tc.phases))
		for i, p := range tc.phases {
			pods[i].Status.Phase = p
		}
		if got := Phase(pods); got != tc.want {
			t.Fatalf("%s: Phase = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestExpandSweepIsCartesianAndStable(t *testing.T) {
	combos := ExpandSweep(&trainv1alpha1.TrainSweepSpec{
		EnvKeys: []string{"LR", "BS"},
		Values:  map[string][]string{"LR": {"1e-4", "1e-5"}, "BS": {"32", "64"}},
	})
	if len(combos) != 4 {
		t.Fatalf("combos = %d, want 4", len(combos))
	}
	again := ExpandSweep(&trainv1alpha1.TrainSweepSpec{
		EnvKeys: []string{"BS", "LR"},
		Values:  map[string][]string{"LR": {"1e-4", "1e-5"}, "BS": {"32", "64"}},
	})
	for i := range combos {
		if combos[i]["LR"] != again[i]["LR"] || combos[i]["BS"] != again[i]["BS"] {
			t.Fatalf("sweep order is unstable: %v vs %v", combos, again)
		}
	}
	if name := SweepJobName("sweep", "base", combos[0]); name != SweepJobName("sweep", "base", again[0]) {
		t.Fatalf("sweep job names differ: %q vs %q", name, SweepJobName("sweep", "base", again[0]))
	}
	// Distinct raw values that sanitize identically must not collide.
	nDot := SweepJobName("sweep", "base", map[string]string{"LR": "0.001"})
	nDash := SweepJobName("sweep", "base", map[string]string{"LR": "0-001"})
	if nDot == nDash {
		t.Fatalf("distinct sweep values collided: %q", nDot)
	}
	// Partial succeeded workers must stay Running rather than latching Succeeded.
	if got := Phase([]corev1.Pod{{Status: corev1.PodStatus{Phase: corev1.PodSucceeded}}}, 4); got != wellknown.PhaseRunning {
		t.Fatalf("partial succeeded (1/4) Phase = %q, want Running", got)
	}
}

func TestGroupPhase(t *testing.T) {
	if got := GroupPhase(3, 3, 0); got != wellknown.PhaseSucceeded {
		t.Fatalf("all succeeded = %q", got)
	}
	if got := GroupPhase(3, 1, 1); got != wellknown.PhaseFailed {
		t.Fatalf("any failed = %q", got)
	}
	if got := GroupPhase(3, 1, 0); got != wellknown.PhaseRunning {
		t.Fatalf("partial = %q", got)
	}
}

func TestGroupWindowFallsBackToTheMode(t *testing.T) {
	cases := []struct {
		mode        string
		parallelism int32
		want        int32
	}{
		// Unset: the mode's own window, which is what keeps the field additive.
		{trainv1alpha1.GroupModeSequential, 0, 1},
		{trainv1alpha1.GroupModeParallel, 0, 0}, // 0 = unbounded
		// An explicit bound wins in both modes.
		{trainv1alpha1.GroupModeSequential, 3, 3},
		{trainv1alpha1.GroupModeParallel, 3, 3},
		// The CRD rejects an unknown mode, but the resolver must not hand a
		// group a window of zero members if one ever reaches it.
		{"", 0, 1},
	}
	for _, tc := range cases {
		if got := GroupWindow(tc.mode, tc.parallelism); got != tc.want {
			t.Errorf("GroupWindow(%q, %d) = %d, want %d", tc.mode, tc.parallelism, got, tc.want)
		}
	}
}

// The window slides: a member that finished frees its slot, so the next one
// starts. This is the whole difference between a window and a phase barrier.
func TestGroupScheduleSlidesTheWindow(t *testing.T) {
	missing := GroupMemberState{}
	running := GroupMemberState{Exists: true, Phase: wellknown.PhaseRunning}
	succeeded := GroupMemberState{Exists: true, Phase: wellknown.PhaseSucceeded}
	failed := GroupMemberState{Exists: true, Phase: wellknown.PhaseFailed}

	cases := []struct {
		name        string
		mode        string
		parallelism int32
		members     []GroupMemberState
		want        int
	}{
		{"window of two fills both slots then stops", trainv1alpha1.GroupModeParallel, 2,
			[]GroupMemberState{running, running, missing, missing}, 2},
		{"a finished member frees its slot", trainv1alpha1.GroupModeParallel, 2,
			[]GroupMemberState{succeeded, running, missing, missing}, 3},
		{"unbounded creates the whole group", trainv1alpha1.GroupModeParallel, 0,
			[]GroupMemberState{missing, missing, missing}, 3},
		// The pre-existing shape: a Sequential group with no window set.
		{"sequential default runs one at a time", trainv1alpha1.GroupModeSequential, 0,
			[]GroupMemberState{running, missing, missing}, 1},
		{"sequential advances after a success", trainv1alpha1.GroupModeSequential, 0,
			[]GroupMemberState{succeeded, missing, missing}, 2},
		// Nothing to create: every member in the prefix already exists.
		{"an empty group schedules nothing", trainv1alpha1.GroupModeParallel, 0, nil, 0},
		// A window lowered under a running group stops the next start instead of
		// evicting anyone: the two members in flight stay in flight.
		{"a lowered window does not evict", trainv1alpha1.GroupModeParallel, 1,
			[]GroupMemberState{running, running, missing}, 2},
	}
	for _, tc := range cases {
		if got := GroupSchedule(tc.mode, tc.parallelism, tc.members); got != tc.want {
			t.Errorf("%s: GroupSchedule = %d, want %d", tc.name, got, tc.want)
		}
	}

	// Fail-fast is the mode, not the window: three at a time still stops at the
	// first failure once a member has actually failed.
	if got := GroupSchedule(trainv1alpha1.GroupModeSequential, 3,
		[]GroupMemberState{succeeded, failed, running, missing}); got != 2 {
		t.Errorf("fail-fast with a window of 3 scheduled %d members, want 2 (the failed member and nothing after it)", got)
	}
	// The same states under Parallel keep going: best-effort means a failure is
	// recorded, not fatal.
	if got := GroupSchedule(trainv1alpha1.GroupModeParallel, 2,
		[]GroupMemberState{succeeded, failed, running, missing}); got != 4 {
		t.Errorf("parallel scheduled %d members over a failure, want 4", got)
	}
}

func TestPreemptibleWorkerSetsSpotPriorityAndBillingMode(t *testing.T) {
	job := testJob()
	job.Spec.Preemptible = true
	pool := &workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningOnDemand}
	pod := WorkerWithVolumes(job, pool, testFlavor(), 0, nil)
	if pod.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("PriorityClassName = %q, want %q", pod.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
	}
	if pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
		t.Fatalf("billing-mode label = %q, want %q", pod.Labels[wellknown.LabelBillingMode], wellknown.BillingSpot)
	}

	preempted := &corev1.Pod{Status: corev1.PodStatus{Reason: "Preempting"}}
	if !IsPodPreempted(preempted) {
		t.Fatal("expected Reason=Preempting pod to be classified as preempted")
	}
	disrupted := &corev1.Pod{
		Status: corev1.PodStatus{
			Conditions: []corev1.PodCondition{{Type: corev1.DisruptionTarget, Status: corev1.ConditionTrue}},
		},
	}
	if !IsPodPreempted(disrupted) {
		t.Fatal("expected DisruptionTarget=True pod to be classified as preempted")
	}
}

// Kueue finishes a pod group only when every member is terminal and the group
// is unretriable. kubeport restarts a gang itself, so group members must be
// marked unretriable; otherwise a failed gang keeps its quota forever.
func TestMultiNodeGroupPodsAreUnretriableInGroup(t *testing.T) {
	job := testJob()
	pod := WorkerWithVolumes(job, nil, testFlavor(), 0, nil)
	if got := pod.Annotations["kueue.x-k8s.io/retriable-in-group"]; got != "false" {
		t.Fatalf("retriable-in-group = %q, want false", got)
	}
	single := testJob()
	single.Spec.Workers = 1
	if _, ok := WorkerWithVolumes(single, nil, testFlavor(), 0, nil).Annotations["kueue.x-k8s.io/retriable-in-group"]; ok {
		t.Fatal("single-node pod must not be marked unretriable in group")
	}
}

// A suite that says "custom" is saying the launcher is the caller's, so the
// caller's argv is what the ladder step runs — command and args both, unchanged.
func TestBenchmarkLauncherForwardsTheCallersCommand(t *testing.T) {
	cmd, args, err := BenchmarkLauncher(PatternCustom, 8,
		[]string{"bash", "-lc"}, []string{"torchrun --nnodes=$WORLD_SIZE train.py"})
	if err != nil {
		t.Fatalf("custom launcher: %v", err)
	}
	if len(cmd) != 2 || cmd[0] != "bash" || cmd[1] != "-lc" {
		t.Fatalf("command = %v, want the caller's argv verbatim", cmd)
	}
	if len(args) != 1 || args[0] != "torchrun --nnodes=$WORLD_SIZE train.py" {
		t.Fatalf("args = %v, want the caller's argv verbatim", args)
	}
}

// "custom" with no command has nothing to run. It must be refused rather than
// resolved to something else: a suite that ran a placeholder instead would take
// the whole ladder to end green without having measured anything.
func TestBenchmarkLauncherRefusesCustomWithoutCommand(t *testing.T) {
	if _, _, err := BenchmarkLauncher(PatternCustom, 8, nil, nil); err == nil {
		t.Fatal("custom with no command resolved to a launcher; want a refusal")
	}
	var le *LauncherError
	if _, _, err := BenchmarkLauncher(PatternCustom, 8, nil, nil); !errors.As(err, &le) {
		t.Fatalf("err = %v, want a *LauncherError", err)
	} else if le.Reason != ReasonMissingCommand {
		t.Fatalf("reason = %q, want %q", le.Reason, ReasonMissingCommand)
	}
	// args alone are not a launcher either.
	if _, _, err := BenchmarkLauncher(PatternCustom, 8, nil, []string{"--steps", "100"}); err == nil {
		t.Fatal("custom with args but no command resolved to a launcher; want a refusal")
	}
}

// A named pattern carries a launcher this module owns. A command beside it
// cannot be honoured — the ladder step runs the built-in launcher — so it is
// refused instead of dropped, because dropping it runs some other program and
// still looks like it had worked.
func TestBenchmarkLauncherRefusesACommandBesideANamedPattern(t *testing.T) {
	for _, pattern := range []string{"all-reduce", "nccl-test", "llama-pretrain", "resnet"} {
		_, _, err := BenchmarkLauncher(pattern, 8, []string{"bash", "-lc"}, nil)
		if err == nil {
			t.Fatalf("pattern %q accepted a command; want a refusal", pattern)
		}
		var le *LauncherError
		if !errors.As(err, &le) || le.Reason != ReasonCommandNotAllowed {
			t.Fatalf("pattern %q err = %v, want %s", pattern, err, ReasonCommandNotAllowed)
		}
		// args count too: they would be appended to somebody else's launcher.
		if _, _, err := BenchmarkLauncher(pattern, 8, nil, []string{"--steps", "100"}); err == nil {
			t.Fatalf("pattern %q accepted args; want a refusal", pattern)
		}
	}
}

// An unknown pattern is still the pattern's fault, and a command beside it does
// not change that: the reason names what the caller has to fix.
func TestBenchmarkLauncherReportsAnUnknownPattern(t *testing.T) {
	var le *LauncherError
	_, _, err := BenchmarkLauncher("perf-test", 8, nil, nil)
	if !errors.As(err, &le) || le.Reason != ReasonInvalidPattern {
		t.Fatalf("err = %v, want %s", err, ReasonInvalidPattern)
	}
}

// A named pattern still resolves to its built-in launcher, sized by the ladder
// step it is running at.
func TestBenchmarkLauncherResolvesNamedPatterns(t *testing.T) {
	cmd, args, err := BenchmarkLauncher("nccl-test", 64, nil, nil)
	if err != nil {
		t.Fatalf("nccl-test launcher: %v", err)
	}
	if len(cmd) == 0 || cmd[0] != "all_reduce_perf" {
		t.Fatalf("command = %v, want nccl-test's built-in launcher", cmd)
	}
	if len(args) != 0 {
		t.Fatalf("args = %v for a named pattern, want none", args)
	}
	small, _, err := BenchmarkLauncher("llama-pretrain", 8, nil, nil)
	if err != nil {
		t.Fatalf("llama-pretrain launcher: %v", err)
	}
	large, _, err := BenchmarkLauncher("llama-pretrain", 256, nil, nil)
	if err != nil {
		t.Fatalf("llama-pretrain launcher: %v", err)
	}
	if strings.Join(small, " ") == strings.Join(large, " ") {
		t.Fatal("llama-pretrain launcher ignores the ladder step's worker count")
	}
}

func TestTidalWorkerPreservesAlwaysOnPriorityAndDefaultGrace(t *testing.T) {
	tidalPool := &workspacev1alpha1.ResourcePoolSpec{
		Provisioning: wellknown.ProvisioningTidal,
		Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
			Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
		},
	}

	job := testJob()
	job.Spec.Preemptible = false
	pod := WorkerWithVolumes(job, tidalPool, testFlavor(), 0, nil)
	if pod.Spec.PriorityClassName != wellknown.PriorityTrain {
		t.Fatalf("tidal non-preemptible PriorityClassName = %q, want %q", pod.Spec.PriorityClassName, wellknown.PriorityTrain)
	}
	if pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingElastic {
		t.Fatalf("tidal billing-mode = %q, want %q", pod.Labels[wellknown.LabelBillingMode], wellknown.BillingElastic)
	}
	if pod.Spec.TerminationGracePeriodSeconds == nil || *pod.Spec.TerminationGracePeriodSeconds != kubeutil.DefaultTidalGracePeriodSeconds {
		t.Fatalf("TerminationGracePeriodSeconds = %v, want %d", pod.Spec.TerminationGracePeriodSeconds, kubeutil.DefaultTidalGracePeriodSeconds)
	}
	var graceEnv string
	for _, e := range pod.Spec.Containers[0].Env {
		if e.Name == "KP_PREEMPTION_GRACE_SECONDS" {
			graceEnv = e.Value
		}
	}
	if graceEnv != "900" {
		t.Fatalf("KP_PREEMPTION_GRACE_SECONDS = %q, want 900", graceEnv)
	}

	// Explicit grace override applies and updates env var.
	explicitGrace := int64(300)
	job.Spec.TerminationGracePeriodSeconds = &explicitGrace
	podOverride := WorkerWithVolumes(job, tidalPool, testFlavor(), 0, nil)
	if podOverride.Spec.TerminationGracePeriodSeconds == nil || *podOverride.Spec.TerminationGracePeriodSeconds != 300 {
		t.Fatalf("override TerminationGracePeriodSeconds = %v, want 300", podOverride.Spec.TerminationGracePeriodSeconds)
	}
	graceEnv = ""
	for _, e := range podOverride.Spec.Containers[0].Env {
		if e.Name == "KP_PREEMPTION_GRACE_SECONDS" {
			graceEnv = e.Value
		}
	}
	if graceEnv != "300" {
		t.Fatalf("override KP_PREEMPTION_GRACE_SECONDS = %q, want 300", graceEnv)
	}

	// Preemptible (Spot) job inside a Tidal pool still gets spot priority & keeps default tidal grace.
	job = testJob()
	job.Spec.Preemptible = true
	podSpot := WorkerWithVolumes(job, tidalPool, testFlavor(), 0, nil)
	if podSpot.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("spot-in-tidal PriorityClassName = %q, want %q", podSpot.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
	}
	if podSpot.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
		t.Fatalf("spot-in-tidal billing-mode = %q, want %q", podSpot.Labels[wellknown.LabelBillingMode], wellknown.BillingSpot)
	}
	if podSpot.Spec.TerminationGracePeriodSeconds == nil || *podSpot.Spec.TerminationGracePeriodSeconds != kubeutil.DefaultTidalGracePeriodSeconds {
		t.Fatalf("spot-in-tidal grace = %v, want %d", podSpot.Spec.TerminationGracePeriodSeconds, kubeutil.DefaultTidalGracePeriodSeconds)
	}
}

// gatedPod is a pod Kueue has not admitted yet: it exists, but a scheduling
// gate keeps the scheduler from placing it.
func gatedPod() corev1.Pod {
	return corev1.Pod{Status: corev1.PodStatus{
		Phase: corev1.PodPending,
		Conditions: []corev1.PodCondition{{
			Type: corev1.PodScheduled, Status: corev1.ConditionFalse,
			Reason: corev1.PodReasonSchedulingGated,
		}},
	}}
}

// A queued job whose pods are all gated is waiting for admission, not starting:
// no worker is consuming the cluster yet.
func TestPhaseHoldsFullyGatedJobPending(t *testing.T) {
	if got := Phase([]corev1.Pod{gatedPod(), gatedPod()}, 2); got != wellknown.PhasePending {
		t.Fatalf("all gated: Phase = %q, want %q", got, wellknown.PhasePending)
	}
}

// Only a fully gated job is Pending. One released pod means the gang was
// admitted and the job is starting, so the gate must not hold the phase back.
func TestPhaseStartsOnceAnyPodIsReleased(t *testing.T) {
	released := corev1.Pod{Status: corev1.PodStatus{Phase: corev1.PodPending}}
	if got := Phase([]corev1.Pod{gatedPod(), released}, 2); got != wellknown.PhaseStarting {
		t.Fatalf("mixed gated/released: Phase = %q, want %q", got, wellknown.PhaseStarting)
	}
}

// A gated pod that is also running cannot exist, but if status ever reports
// it, the running signal wins over the gate.
func TestPhaseRunningWinsOverGate(t *testing.T) {
	running := gatedPod()
	running.Status.Phase = corev1.PodRunning
	if got := Phase([]corev1.Pod{running}, 1); got != wellknown.PhaseRunning {
		t.Fatalf("Phase = %q, want %q", got, wellknown.PhaseRunning)
	}
}

func TestGatedRequiresSchedulingGateReason(t *testing.T) {
	unschedulable := corev1.Pod{Status: corev1.PodStatus{Conditions: []corev1.PodCondition{{
		Type: corev1.PodScheduled, Status: corev1.ConditionFalse, Reason: corev1.PodReasonUnschedulable,
	}}}}
	if Gated(&unschedulable) {
		t.Fatal("an Unschedulable pod is not admission-gated")
	}
	if !Gated(ptr(gatedPod())) {
		t.Fatal("a SchedulingGated pod must be reported as gated")
	}
}

func ptr[T any](v T) *T { return &v }

// SweepSize is the grid ExpandSweep would build, counted without building it.
// The CRD bounds a sweep to 8 keys of 64 values, but this function is also the
// last line for anything the CRD lets through, so it is measured past that
// bound too: 12 keys of 10 values is 10^12 members and must be counted, not
// materialised.
func TestSweepSizeCountsTheGridWithoutBuildingIt(t *testing.T) {
	sweep := &trainv1alpha1.TrainSweepSpec{Values: map[string][]string{}}
	for i := range 12 {
		k := string(rune('a' + i))
		sweep.EnvKeys = append(sweep.EnvKeys, k)
		sweep.Values[k] = []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	}
	n, over := SweepSize(sweep, 1)
	if over || n != 1_000_000_000_000 {
		t.Fatalf("SweepSize(12x10, 1 job) = %d, over=%v; want 10^12, not over", n, over)
	}
	if n, over := SweepSize(sweep, 3); over || n != 3_000_000_000_000 {
		t.Fatalf("SweepSize(12x10, 3 jobs) = %d, over=%v; want 3*10^12", n, over)
	}

	// A small sweep agrees with the grid ExpandSweep really builds.
	small := &trainv1alpha1.TrainSweepSpec{
		EnvKeys: []string{"LR", "BS"},
		Values:  map[string][]string{"LR": {"1e-4", "1e-5"}, "BS": {"32", "64", "128"}},
	}
	if n, _ := SweepSize(small, 2); n != 2*len(ExpandSweep(small)) || n != 12 {
		t.Fatalf("SweepSize(2x3 grid, 2 jobs) = %d, want 12 and equal to ExpandSweep", n)
	}
}

// Thirty keys of ten values overflow int64. The count must saturate at the
// top of the range and say so; a wrapped product could come back small enough
// to pass a cap and admit a grid nobody can materialise.
func TestSweepSizeSaturatesInsteadOfWrapping(t *testing.T) {
	sweep := &trainv1alpha1.TrainSweepSpec{Values: map[string][]string{}}
	for i := range 30 {
		k := string(rune('a' + i))
		sweep.EnvKeys = append(sweep.EnvKeys, k)
		sweep.Values[k] = []string{"0", "1", "2", "3", "4", "5", "6", "7", "8", "9"}
	}
	n, over := SweepSize(sweep, 1)
	if !over || n != math.MaxInt {
		t.Fatalf("SweepSize(30x10) = %d, over=%v; want MaxInt, over", n, over)
	}

	// The job count alone can overflow when the grid is a single key: a
	// wrapped 2*(MaxInt/2+1) is negative, and would sail past any cap.
	two := &trainv1alpha1.TrainSweepSpec{EnvKeys: []string{"K"}, Values: map[string][]string{"K": {"x", "y"}}}
	if n, over := SweepSize(two, math.MaxInt/2+1); !over || n != math.MaxInt {
		t.Fatalf("SweepSize(2 values, MaxInt/2+1 jobs) = %d, over=%v; want saturated", n, over)
	}
	if n, over := SweepSize(nil, 256); over || n != 256 {
		t.Fatalf("SweepSize(nil, 256) = %d, over=%v; want 256", n, over)
	}
}

// A key with no values is skipped, as ExpandSweep skips it: it does not turn
// the whole grid into zero members.
func TestSweepSizeSkipsAKeyWithNoValues(t *testing.T) {
	sweep := &trainv1alpha1.TrainSweepSpec{
		EnvKeys: []string{"LR", "EMPTY"},
		Values:  map[string][]string{"LR": {"1", "2", "3"}, "EMPTY": nil},
	}
	if n, over := SweepSize(sweep, 1); over || n != 3 {
		t.Fatalf("SweepSize with an empty key = %d, over=%v; want 3", n, over)
	}
}

// A key listed twice would be multiplied into the grid twice; the helper names
// the repeat so the group can refuse it with the key in the message.
func TestDuplicateSweepKeyFindsARepeatedKey(t *testing.T) {
	dup := &trainv1alpha1.TrainSweepSpec{
		EnvKeys: []string{"LR", "BS", "LR"},
		Values:  map[string][]string{"LR": {"1"}, "BS": {"2"}},
	}
	if key, ok := DuplicateSweepKey(dup); !ok || key != "LR" {
		t.Fatalf("DuplicateSweepKey = %q, %v; want LR, true", key, ok)
	}
	distinct := &trainv1alpha1.TrainSweepSpec{EnvKeys: []string{"LR", "BS"}, Values: dup.Values}
	if _, ok := DuplicateSweepKey(distinct); ok {
		t.Fatal("DuplicateSweepKey reported a repeat in distinct keys")
	}
	if _, ok := DuplicateSweepKey(nil); ok {
		t.Fatal("DuplicateSweepKey reported a repeat for no sweep")
	}
}

func TestWorkerWithLogicalQueuePlacementAndSpotClamping(t *testing.T) {
	gpus := int32(8)
	it := &workspacev1alpha1.InstanceTypeSpec{
		GPU:     &gpus,
		GPUType: "NVIDIA H800",
		RDMA:    true,
	}
	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Name: "spot-train", Namespace: "ws-a"},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace:         "ws-a",
			Framework:         trainv1alpha1.FrameworkTorch,
			Image:             "pytorch:2.4",
			InstanceType:      "gpu-h800-8x",
			Workers:           2,
			Queue:             wellknown.QueueSpot,
			Priority:          wellknown.PriorityInferHigh, // attempted privilege escalation
			MaxRuntimeSeconds: 3600,
		},
	}

	pod := WorkerWithVolumes(job, nil, it, 0, nil)
	if pod.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
		t.Fatalf("spot priority = %q, want clamped %s", pod.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
	}
	if pod.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassSpot ||
		pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot ||
		pod.Labels[wellknown.LabelKueueQueueName] != wellknown.QueueSpot ||
		pod.Labels[wellknown.LabelKueueMaxExecTimeSeconds] != "3600" {
		t.Fatalf("unexpected worker labels: %+v", pod.Labels)
	}
	if pod.Spec.NodeSelector[wellknown.LabelGPUModel] != "h800" ||
		pod.Spec.NodeSelector[wellknown.LabelNetworkRDMA] != "true" {
		t.Fatalf("unexpected logical hardware nodeSelector: %+v", pod.Spec.NodeSelector)
	}
	if _, hasProv := pod.Spec.NodeSelector[wellknown.LabelCapacityProvisioning]; hasProv {
		t.Fatalf("TrainJob worker in logical queue must omit capacity.scclabs.dev/provisioning: %+v", pod.Spec.NodeSelector)
	}
}
