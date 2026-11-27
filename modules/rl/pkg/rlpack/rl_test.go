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

package rlpack

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	rlv1alpha1 "github.com/scclabs/kubeport/apis/rl/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func testJob() *rlv1alpha1.RLJob {
	return &rlv1alpha1.RLJob{
		ObjectMeta: metav1.ObjectMeta{Name: "grpo-run", Namespace: "ws-demo"},
		Spec: rlv1alpha1.RLJobSpec{
			Workspace:        "demo",
			Framework:        rlv1alpha1.FrameworkVerl,
			Algorithm:        rlv1alpha1.AlgorithmGRPO,
			SharedVolumeName: "rl-shared",
			Rollout: rlv1alpha1.RLRolloutRoleSpec{
				Image:        "vllm/vllm:latest",
				InstanceType: "a100",
				Replicas:     2,
			},
			Trainer: rlv1alpha1.RLTrainerRoleSpec{
				Image:        "verl/verl:latest",
				InstanceType: "a100",
				Nodes:        1,
			},
		},
	}
}

func testFlavor(rdma bool) *workspacev1alpha1.InstanceTypeSpec {
	gpu := int32(8)
	return &workspacev1alpha1.InstanceTypeSpec{CPU: 64, Memory: "512Gi", GPU: &gpu, GPUType: "nvidia", RDMA: rdma}
}

func envOf(pod *corev1.Pod) map[string]string {
	out := map[string]string{}
	for _, e := range pod.Spec.Containers[0].Env {
		out[e.Name] = e.Value
	}
	return out
}

func TestWeightSyncRejectsUnknownMode(t *testing.T) {
	job := testJob()
	job.Spec.Trainer.WeightSync = "carrier-pigeon"
	if _, err := WeightSyncEnv(job); err == nil {
		t.Fatal("an unimplemented weight-sync mode must be an error, not a silent downgrade")
	}
	// Every documented mode must be accepted.
	for _, mode := range WeightSyncModes {
		job.Spec.Trainer.WeightSync = mode
		env, err := WeightSyncEnv(job)
		if err != nil {
			t.Fatalf("mode %s: %v", mode, err)
		}
		if env["KP_RL_WEIGHT_SYNC"] != mode {
			t.Fatalf("mode %s not propagated: %q", mode, env["KP_RL_WEIGHT_SYNC"])
		}
	}
}

func TestWeightSyncContractIsSharedByEveryRole(t *testing.T) {
	job := testJob()
	rollout, err := RolloutPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	trainer, err := TrainerPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	re, te := envOf(rollout), envOf(trainer)
	for _, key := range []string{"KP_RL_JOB", "KP_RL_SYNC_MARKER", "KP_RL_CHECKPOINT", "KP_RL_ROLLOUT_HOST", "KP_RL_WEIGHT_SYNC"} {
		if re[key] == "" || te[key] == "" {
			t.Errorf("%s missing from a role env (rollout=%q trainer=%q)", key, re[key], te[key])
		}
		if re[key] != te[key] {
			t.Errorf("%s disagrees between roles: rollout=%q trainer=%q", key, re[key], te[key])
		}
	}
	if te["KP_RL_TRAINER_RANK"] != "0" || te["KP_RL_TRAINER_NODES"] != "1" {
		t.Fatalf("trainer rank env = %v", te)
	}
}

func TestSharedVolumeMountedInBothRoles(t *testing.T) {
	job := testJob()
	rollout, _ := RolloutPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	trainer, _ := TrainerPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	for name, pod := range map[string]*corev1.Pod{"rollout": rollout, "trainer": trainer} {
		var foundPVC, foundShm bool
		for _, v := range pod.Spec.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ClaimName == "kp-sharedvolume-rl-shared" {
				foundPVC = true
			}
			if v.Name == "dshm" && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory {
				foundShm = true
			}
		}
		if !foundPVC {
			t.Fatalf("%s pod lacks the projected shared PVC: %+v", name, pod.Spec.Volumes)
		}
		if !foundShm {
			t.Fatalf("%s pod lacks /dev/shm volume: %+v", name, pod.Spec.Volumes)
		}
		var foundMount bool
		for _, m := range pod.Spec.Containers[0].VolumeMounts {
			if m.MountPath == SharedVolumeMount {
				foundMount = true
			}
		}
		if !foundMount {
			t.Fatalf("%s pod missing mount path %q", name, SharedVolumeMount)
		}
	}
	if trainer.Spec.Subdomain != TrainerServiceName(job) || trainer.Spec.Hostname != TrainerPodName(job, 0) {
		t.Fatalf("trainer headless DNS fields = %s/%s", trainer.Spec.Hostname, trainer.Spec.Subdomain)
	}
	if got := envOf(trainer)["KP_RL_TRAINER_MASTER"]; got != "grpo-run-trainer-0.grpo-run-trainer.demo.svc" {
		t.Fatalf("KP_RL_TRAINER_MASTER = %q", got)
	}
}

func TestRolloutReplicaGPUsOverrideFlavor(t *testing.T) {
	job := testJob()
	job.Spec.Rollout.GPUsPerReplica = 4
	pod, _ := RolloutPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	req := pod.Spec.Containers[0].Resources.Requests
	if got := req[corev1.ResourceName("nvidia.com/gpu")]; got.Value() != 4 {
		t.Fatalf("gpu request = %s, want 4", got.String())
	}
}

func TestOnlyMultiNodeTrainerUsesHostNetwork(t *testing.T) {
	job := testJob()
	pod, _ := TrainerPodWithVolumes(job, nil, testFlavor(true), 0, nil)
	if pod.Spec.HostNetwork {
		t.Fatal("a single-node trainer must not take the host network")
	}
	job.Spec.Trainer.Nodes = 2
	pod, _ = TrainerPodWithVolumes(job, nil, testFlavor(true), 1, nil)
	if !pod.Spec.HostNetwork {
		t.Fatal("a multi-node trainer needs the host network for NCCL")
	}
	if env := envOf(pod); env["NCCL_IB_HCA"] != "mlx5" {
		t.Fatalf("RDMA flavor should select the IB HCA: %v", env)
	}
}

func TestRolePhase(t *testing.T) {
	readyPod := func(name string) corev1.Pod {
		return corev1.Pod{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Status: corev1.PodStatus{
				Phase:      corev1.PodRunning,
				Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}},
			},
		}
	}
	failedPod := func(name string) corev1.Pod {
		return corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.PodStatus{Phase: corev1.PodFailed}}
	}

	if ready, phase := RolePhase([]corev1.Pod{readyPod("a")}, 1); ready != 1 || phase != "Running" {
		t.Fatalf("all ready = %d/%s", ready, phase)
	}
	if ready, phase := RolePhase([]corev1.Pod{readyPod("a")}, 2); ready != 1 || phase != "Starting" {
		t.Fatalf("partial = %d/%s", ready, phase)
	}
	// Failure wins: a job with one dead trainer node is not progressing, even
	// if other replicas are healthy.
	if _, phase := RolePhase([]corev1.Pod{readyPod("a"), failedPod("b")}, 2); phase != "Failed" {
		t.Fatalf("mixed = %s, want Failed", phase)
	}
	if _, phase := RolePhase(nil, 0); phase != "" {
		t.Fatalf("no expected pods should not report a phase, got %s", phase)
	}
}

func TestReplicasAndNodesDefaultToOne(t *testing.T) {
	job := testJob()
	job.Spec.Rollout.Replicas = 0
	job.Spec.Trainer.Nodes = 0
	if Replicas(job) != 1 || TrainerNodes(job) != 1 {
		t.Fatalf("defaults = %d/%d", Replicas(job), TrainerNodes(job))
	}
}

func TestRolloutHostIsNamespaced(t *testing.T) {
	job := testJob()
	if got := RolloutHost(job); got != "grpo-run-rollout.demo.svc" {
		t.Fatalf("rollout host = %q", got)
	}
}

func TestPreemptibleRLJobSetsSpotPriorityAndBillingMode(t *testing.T) {
	job := testJob()
	job.Spec.Preemptible = true
	pool := &workspacev1alpha1.ResourcePoolSpec{Provisioning: wellknown.ProvisioningOnDemand}
	rollout, err := RolloutPodWithVolumes(job, pool, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	trainer, err := TrainerPodWithVolumes(job, pool, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, pod := range map[string]*corev1.Pod{"rollout": rollout, "trainer": trainer} {
		if pod.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
			t.Fatalf("%s PriorityClassName = %q, want %q", name, pod.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
		}
		if pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot {
			t.Fatalf("%s billing-mode = %q, want %q", name, pod.Labels[wellknown.LabelBillingMode], wellknown.BillingSpot)
		}
	}
}

func TestRLPodsPropagateQueueAndTidalGracePeriod(t *testing.T) {
	job := testJob()
	job.Spec.Queue = "q-rl"
	tidalPool := &workspacev1alpha1.ResourcePoolSpec{
		Provisioning: wellknown.ProvisioningTidal,
		Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
			Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal,
		},
	}

	rollout, err := RolloutPodWithVolumes(job, tidalPool, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	trainer, err := TrainerPodWithVolumes(job, tidalPool, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, pod := range map[string]*corev1.Pod{"rollout": rollout, "trainer": trainer} {
		if pod.Labels[wellknown.LabelQueue] != "q-rl" || pod.Labels[wellknown.LabelKueueQueueName] != "q-rl" {
			t.Fatalf("%s queue labels missing: %+v", name, pod.Labels)
		}
		if pod.Spec.PriorityClassName != wellknown.PriorityTrain {
			t.Fatalf("%s PriorityClassName = %q, want %q", name, pod.Spec.PriorityClassName, wellknown.PriorityTrain)
		}
		if pod.Spec.TerminationGracePeriodSeconds == nil || *pod.Spec.TerminationGracePeriodSeconds != kubeutil.DefaultTidalGracePeriodSeconds {
			t.Fatalf("%s TerminationGracePeriodSeconds = %v, want %d", name, pod.Spec.TerminationGracePeriodSeconds, kubeutil.DefaultTidalGracePeriodSeconds)
		}
		if envOf(pod)["KP_PREEMPTION_GRACE_SECONDS"] != "900" {
			t.Fatalf("%s KP_PREEMPTION_GRACE_SECONDS = %q, want 900", name, envOf(pod)["KP_PREEMPTION_GRACE_SECONDS"])
		}
	}

	explicit := int64(240)
	job.Spec.TerminationGracePeriodSeconds = &explicit
	trainerOverride, err := TrainerPodWithVolumes(job, tidalPool, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if trainerOverride.Spec.TerminationGracePeriodSeconds == nil || *trainerOverride.Spec.TerminationGracePeriodSeconds != 240 {
		t.Fatalf("override grace = %v, want 240", trainerOverride.Spec.TerminationGracePeriodSeconds)
	}
	if envOf(trainerOverride)["KP_PREEMPTION_GRACE_SECONDS"] != "240" {
		t.Fatalf("override KP_PREEMPTION_GRACE_SECONDS = %q, want 240", envOf(trainerOverride)["KP_PREEMPTION_GRACE_SECONDS"])
	}
}

func TestRLPodsLogicalQueuePlacementAndSpotClamping(t *testing.T) {
	job := testJob()
	job.Spec.Queue = wellknown.QueueSpot
	job.Spec.Rollout.ResourcePool = ""
	job.Spec.Trainer.ResourcePool = ""
	job.Spec.MaxRuntimeSeconds = 7200

	flavor := testFlavor(true)
	rollout, err := RolloutPodWithVolumes(job, nil, flavor, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	trainer, err := TrainerPodWithVolumes(job, nil, flavor, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, pod := range map[string]*corev1.Pod{"rollout": rollout, "trainer": trainer} {
		if pod.Spec.PriorityClassName != wellknown.PrioritySpotOpportunistic {
			t.Fatalf("%s PriorityClassName = %q, want %s", name, pod.Spec.PriorityClassName, wellknown.PrioritySpotOpportunistic)
		}
		if pod.Labels[wellknown.LabelQueueClass] != wellknown.QueueClassSpot ||
			pod.Labels[wellknown.LabelBillingMode] != wellknown.BillingSpot ||
			pod.Labels[wellknown.LabelKueueMaxExecTimeSeconds] != "7200" {
			t.Fatalf("%s unexpected spot labels: %+v", name, pod.Labels)
		}
		if pod.Spec.NodeSelector[wellknown.LabelGPUModel] != "nvidia" || pod.Spec.NodeSelector[wellknown.LabelNetworkRDMA] != "true" {
			t.Fatalf("%s unexpected logical hardware nodeSelector: %+v", name, pod.Spec.NodeSelector)
		}
		if _, hasProv := pod.Spec.NodeSelector[wellknown.LabelCapacityProvisioning]; hasProv {
			t.Fatalf("%s must omit capacity.scclabs.dev/provisioning: %+v", name, pod.Spec.NodeSelector)
		}
	}
}

func TestDatasetAndModelVersionPVCMounts(t *testing.T) {
	job := testJob()
	job.Spec.ModelVersion = "qwen/v1"
	job.Spec.DatasetVersion = "gsm8k/v2"
	rollout, err := RolloutPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	trainer, err := TrainerPodWithVolumes(job, nil, testFlavor(false), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name, pod := range map[string]*corev1.Pod{"rollout": rollout, "trainer": trainer} {
		vols := map[string]string{}
		for _, v := range pod.Spec.Volumes {
			if v.PersistentVolumeClaim != nil && v.PersistentVolumeClaim.ReadOnly {
				vols[v.Name] = v.PersistentVolumeClaim.ClaimName
			}
		}
		if vols["model"] != "kp-modelversion-qwen-v1" || vols["dataset"] != "kp-datasetversion-gsm8k-v2" {
			t.Fatalf("%s missing catalog readonly PVCs: %+v", name, vols)
		}
		mounts := map[string]string{}
		for _, m := range pod.Spec.Containers[0].VolumeMounts {
			if m.ReadOnly {
				mounts[m.Name] = m.MountPath
			}
		}
		if mounts["model"] != "/mnt/models" || mounts["dataset"] != "/mnt/datasets" {
			t.Fatalf("%s missing catalog readonly mounts: %+v", name, mounts)
		}
	}
}
