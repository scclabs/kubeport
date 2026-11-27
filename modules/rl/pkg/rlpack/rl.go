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

// Package rlpack is the rl module's pure layer.
//
// An RLJob has three role pools that must agree on one thing — how a rollout
// worker learns that the policy changed. Everything else (replica counts,
// images) comes straight from the spec, so this package exists mainly to keep
// that one contract in one place: the shared-volume layout, the weight-sync
// environment, and the service that names the rollout pool from inside the
// cluster.
package rlpack

import (
	"fmt"
	"path"
	"sort"
	"strconv"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	rlv1alpha1 "github.com/scclabs/kubeport/apis/rl/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// Label role values. They make `kubectl get pods -l kubeport.scclabs.dev/rl-role`
// answer "which part of the job is unhealthy" without a CRD lookup.
const (
	RoleRollout = "rollout"
	RoleTrainer = "trainer"
	RoleEnv     = "environment"
)

// LabelRole selects a role's pods.
const LabelRole = "kubeport.scclabs.dev/rl-role"

// LabelJob names the owning RLJob.
const LabelJob = "kubeport.scclabs.dev/rl-job"

// DefaultWeightSync is what a job with no explicit choice uses.
const DefaultWeightSync = "shared-volume"

// WeightSyncModes lists the modes this module implements.
var WeightSyncModes = []string{"shared-volume", "nccl", "http"}

// SharedVolumeMount is where the shared volume appears in every role.
//
// One path for all three roles means a trainer writes a checkpoint and a
// rollout replica reads it with no configuration; the volume name is still the
// job's choice, because tenants pick their storage class by object name.
const SharedVolumeMount = "/kp-shared"

// Ports inside a role container.
const (
	// RolloutPort is where the OpenAI-compatible generation endpoint listens.
	RolloutPort int32 = 8000
	// TrainerPort is the metric / control port of the trainer.
	TrainerPort int32 = 9090
	// EnvPort is the sandbox runtime's service port.
	EnvPort int32 = 8080
)

// Replicas is the rollout pool size the controller enforces.
//
// The CRD defaults it to 1, but an object created before that default existed
// (or by a client that dropped it) must not produce zero pods.
func Replicas(job *rlv1alpha1.RLJob) int32 {
	if job.Spec.Rollout.Replicas > 0 {
		return job.Spec.Rollout.Replicas
	}
	return 1
}

// TrainerNodes is the trainer node count the controller enforces.
func TrainerNodes(job *rlv1alpha1.RLJob) int32 {
	if job.Spec.Trainer.Nodes > 0 {
		return job.Spec.Trainer.Nodes
	}
	return 1
}

// RolloutServiceName is the service naming the rollout pool.
func RolloutServiceName(job *rlv1alpha1.RLJob) string {
	return wellknown.SanitizeName(job.Name) + "-rollout"
}

// TrainerServiceName is the headless service naming trainer rank pods.
func TrainerServiceName(job *rlv1alpha1.RLJob) string {
	return wellknown.SanitizeName(job.Name) + "-trainer"
}

// RolloutHost is the in-cluster address of the rollout pool.
func RolloutHost(job *rlv1alpha1.RLJob) string {
	return fmt.Sprintf("%s.%s.svc", RolloutServiceName(job), wellknown.WorkspaceNamespace(job.Spec.Workspace))
}

// RolloutPodName is replica i's pod.
func RolloutPodName(job *rlv1alpha1.RLJob, i int32) string {
	return fmt.Sprintf("%s-rollout-%d", wellknown.SanitizeName(job.Name), i)
}

// TrainerPodName is trainer node i's pod.
func TrainerPodName(job *rlv1alpha1.RLJob, i int32) string {
	return fmt.Sprintf("%s-trainer-%d", wellknown.SanitizeName(job.Name), i)
}

// EnvClaimName is the SandboxClaim that evaluates episodes.
func EnvClaimName(job *rlv1alpha1.RLJob) string {
	return wellknown.SanitizeName(job.Name) + "-env"
}

// Labels are the labels every pod of the job carries.
func Labels(job *rlv1alpha1.RLJob, role string) map[string]string {
	out := wellknown.WorkloadLabels(job.Spec.Workspace, "", "", wellknown.WorkloadRL)
	delete(out, wellknown.LabelResourcePool)
	delete(out, wellknown.LabelInstanceType)
	out["app.kubernetes.io/name"] = "rljob"
	out[LabelJob] = job.Name
	out[LabelRole] = role
	return out
}

// RoleSelector returns the stable Service selector for one RL role. It omits
// per-role placement labels (resource-pool, instance-type) so the Service
// always matches its role pods regardless of flavor or pool assignment.
func RoleSelector(job *rlv1alpha1.RLJob, role string) map[string]string {
	return Labels(job, role)
}

// CheckpointDir is the directory under the shared volume holding policy
// checkpoints.
func CheckpointDir() string { return path.Join(SharedVolumeMount, "checkpoints") }

// SyncMarkerPath is where the trainer publishes the step it just saved.
//
// Rollout workers poll this rather than being told: a file is the one channel
// all three frameworks already understand, and it survives a rollout pod
// restart without the trainer needing to know it happened.
func SyncMarkerPath() string { return path.Join(CheckpointDir(), "latest") }

// WeightSyncEnv is the contract every role receives.
//
// All three modes share it so the trainer does not branch on mode when it
// writes a checkpoint; the mode only changes how the rollout side is notified.
// A mode this build does not implement is reported as an error rather than
// silently downgraded — a silent downgrade would let a job train against stale
// weights and look healthy.
func WeightSyncEnv(job *rlv1alpha1.RLJob) (map[string]string, error) {
	mode := job.Spec.Trainer.WeightSync
	if mode == "" {
		mode = DefaultWeightSync
	}
	switch mode {
	case "shared-volume", "nccl", "http":
	default:
		return nil, fmt.Errorf("unsupported weightSync %q (want one of %v)", mode, WeightSyncModes)
	}
	env := map[string]string{
		"KP_RL_JOB":          job.Name,
		"KP_RL_FRAMEWORK":    string(job.Spec.Framework),
		"KP_RL_ALGORITHM":    string(job.Spec.Algorithm),
		"KP_RL_WEIGHT_SYNC":  mode,
		"KP_RL_SHARED_DIR":   SharedVolumeMount,
		"KP_RL_CHECKPOINT":   CheckpointDir(),
		"KP_RL_SYNC_MARKER":  SyncMarkerPath(),
		"KP_RL_ROLLOUT_HOST": RolloutHost(job),
		"KP_RL_ROLLOUT_PORT": strconv.Itoa(int(RolloutPort)),
	}
	if job.Spec.Environment != nil {
		env["KP_RL_ENV_CONCURRENCY"] = strconv.Itoa(int(max(job.Spec.Environment.Concurrency, 1)))
		env["KP_RL_ENV_SANDBOX_POOL"] = job.Spec.Environment.SandboxPool
		env["KP_RL_ENV_MAX_STEPS"] = strconv.Itoa(int(max(job.Spec.Environment.MaxStepsPerEpisode, 1)))
		if job.Spec.Environment.RewardServiceURL != "" {
			env["KP_RL_REWARD_URL"] = job.Spec.Environment.RewardServiceURL
		}
	}
	if job.Spec.DatasetVersion != "" {
		env["KP_RL_DATASET"] = job.Spec.DatasetVersion
	}
	if job.Spec.ModelVersion != "" {
		env["KP_RL_MODEL"] = job.Spec.ModelVersion
	}
	return env, nil
}

// RolloutEnv is the generation pool's environment.
func RolloutEnv(job *rlv1alpha1.RLJob) (map[string]string, error) {
	env, err := WeightSyncEnv(job)
	if err != nil {
		return nil, err
	}
	env["KP_RL_REPLICA"] = strconv.Itoa(int(Replicas(job)))
	return env, nil
}

// SharedVolumeClaimName returns the workspace-projected PVC name provisioned
// by the storage module for a SharedVolume.
func SharedVolumeClaimName(name string) string {
	return "kp-sharedvolume-" + wellknown.SanitizeName(name)
}

// SharedVolumes returns the volume + mount for the job's shared volume.
//
// The volume is provisioned into the workspace namespace by the storage module
// as kp-sharedvolume-<name>; a job that names one that does not exist fails to
// start rather than silently falling back to an emptyDir.
func SharedVolumes(job *rlv1alpha1.RLJob) ([]corev1.Volume, []corev1.VolumeMount) {
	if job.Spec.SharedVolumeName == "" {
		return nil, nil
	}
	vol := corev1.Volume{
		Name: "shared",
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: SharedVolumeClaimName(job.Spec.SharedVolumeName)},
		},
	}
	mount := corev1.VolumeMount{Name: "shared", MountPath: SharedVolumeMount}
	return []corev1.Volume{vol}, []corev1.VolumeMount{mount}
}

// SharedVolumesWithPolicy returns the volume + mount for the job's shared
// volume with SharedVolume cluster constraints (ReadOnly, SubPathTemplate, MountPath).
func SharedVolumesWithPolicy(job *rlv1alpha1.RLJob, sharedVolumes map[string]*storagev1alpha1.SharedVolume) ([]corev1.Volume, []corev1.VolumeMount) {
	if job.Spec.SharedVolumeName == "" {
		return nil, nil
	}
	var sv *storagev1alpha1.SharedVolume
	if sharedVolumes != nil {
		sv = sharedVolumes[job.Spec.SharedVolumeName]
	}
	mountPath, subPath, readOnly := kubeutil.EffectiveSharedVolumeMount(sv, job.Spec.Workspace, job.Spec.SharedVolumeName, SharedVolumeMount, "", false)
	vol := corev1.Volume{
		Name: "shared",
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: SharedVolumeClaimName(job.Spec.SharedVolumeName), ReadOnly: readOnly},
		},
	}
	mount := corev1.VolumeMount{Name: "shared", MountPath: mountPath, SubPath: subPath, ReadOnly: readOnly}
	return []corev1.Volume{vol}, []corev1.VolumeMount{mount}
}

// RolloutPod builds generation replica i without ResourcePool overrides.
func RolloutPod(job *rlv1alpha1.RLJob, it *workspacev1alpha1.InstanceTypeSpec, i int32) (*corev1.Pod, error) {
	return RolloutPodWithPool(job, nil, it, i)
}

// RolloutPodWithPool builds generation replica i with ResourcePool placement.
func RolloutPodWithPool(job *rlv1alpha1.RLJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, i int32) (*corev1.Pod, error) {
	return RolloutPodWithVolumes(job, pool, it, i, nil)
}

// RolloutPodWithVolumes builds generation replica i with ResourcePool placement
// and SharedVolume policy constraints applied.
func RolloutPodWithVolumes(job *rlv1alpha1.RLJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, i int32, sharedVolumes map[string]*storagev1alpha1.SharedVolume) (*corev1.Pod, error) {
	env, err := RolloutEnv(job)
	if err != nil {
		return nil, err
	}
	grace := kubeutil.EffectiveTerminationGracePeriod(job.Spec.TerminationGracePeriodSeconds, pool)
	if grace != nil && *grace > 0 {
		env["KP_PREEMPTION_GRACE_SECONDS"] = strconv.FormatInt(*grace, 10)
	}
	volumes, mounts := SharedVolumesWithPolicy(job, sharedVolumes)
	labels := Labels(job, RoleRollout)
	labels["statefulset.kubernetes.io/pod-name"] = RolloutPodName(job, i)
	if job.Spec.Queue != "" {
		labels[wellknown.LabelQueue] = job.Spec.Queue
		labels[wellknown.LabelKueueQueueName] = job.Spec.Queue
		if job.Spec.MaxRuntimeSeconds > 0 {
			labels[wellknown.LabelKueueMaxExecTimeSeconds] = strconv.FormatInt(job.Spec.MaxRuntimeSeconds, 10)
		}
	}
	if job.Spec.Rollout.ResourcePool != "" {
		labels[wellknown.LabelResourcePool] = job.Spec.Rollout.ResourcePool
	}
	if job.Spec.Rollout.InstanceType != "" {
		labels[wellknown.LabelInstanceType] = job.Spec.Rollout.InstanceType
	}
	selector, tols := kubeutil.PlacementForQueue(pool, it, job.Spec.Queue)
	var shmLimit *resource.Quantity
	if it != nil && it.Memory != "" {
		if q, err := kubeutil.Quantity(it.Memory); err == nil {
			shmLimit = kubeutil.ShmSizeForMemory(q)
		}
	}

	pod := kubeutil.Pod(&kubeutil.PodOptions{
		Name:                          RolloutPodName(job, i),
		Namespace:                     wellknown.WorkspaceNamespace(job.Spec.Workspace),
		Labels:                        labels,
		Image:                         job.Spec.Rollout.Image,
		Args:                          job.Spec.Rollout.Args,
		Env:                           env,
		Resources:                     rolloutResources(job, it),
		Ports:                         []corev1.ContainerPort{kubeutil.HTTPPort("http", RolloutPort)},
		Volumes:                       volumes,
		Mounts:                        mounts,
		NodeSelector:                  selector,
		Tolerations:                   tols,
		TerminationGracePeriodSeconds: grace,
		EnableShm:                     true,
		ShmSizeLimit:                  shmLimit,
		// A rollout pod is a service, not a one-shot job: it must come back
		// after a node drain without the trainer noticing.
		RestartPolicy: corev1.RestartPolicyAlways,
		Owner:         job,
	})
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(job.Spec.Workspace)
	kubeutil.EnforceQueueQoS(pod, pool, job.Spec.Queue, "", wellknown.PriorityTrain, job.Spec.Preemptible)
	return pod, nil
}

// TrainerPod builds trainer node i without ResourcePool overrides.
func TrainerPod(job *rlv1alpha1.RLJob, it *workspacev1alpha1.InstanceTypeSpec, i int32) (*corev1.Pod, error) {
	return TrainerPodWithPool(job, nil, it, i)
}

// TrainerPodWithPool builds trainer node i with ResourcePool placement and
// headless-service DNS for multi-node rendezvous.
func TrainerPodWithPool(job *rlv1alpha1.RLJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, i int32) (*corev1.Pod, error) {
	return TrainerPodWithVolumes(job, pool, it, i, nil)
}

// TrainerPodWithVolumes builds trainer node i with ResourcePool placement and
// SharedVolume policy constraints applied.
func TrainerPodWithVolumes(job *rlv1alpha1.RLJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, i int32, sharedVolumes map[string]*storagev1alpha1.SharedVolume) (*corev1.Pod, error) {
	env, err := WeightSyncEnv(job)
	if err != nil {
		return nil, err
	}
	grace := kubeutil.EffectiveTerminationGracePeriod(job.Spec.TerminationGracePeriodSeconds, pool)
	if grace != nil && *grace > 0 {
		env["KP_PREEMPTION_GRACE_SECONDS"] = strconv.FormatInt(*grace, 10)
	}
	ns := wellknown.WorkspaceNamespace(job.Spec.Workspace)
	trainerSvc := TrainerServiceName(job)
	env["KP_RL_TRAINER_NODES"] = strconv.Itoa(int(TrainerNodes(job)))
	env["KP_RL_TRAINER_RANK"] = strconv.Itoa(int(i))
	env["KP_RL_TRAINER_MASTER"] = fmt.Sprintf("%s.%s.%s.svc", TrainerPodName(job, 0), trainerSvc, ns)
	env["NCCL_SOCKET_IFNAME"] = "eth0"
	if it != nil && it.RDMA {
		env["NCCL_IB_HCA"] = "mlx5"
	}

	volumes, mounts := SharedVolumesWithPolicy(job, sharedVolumes)
	command := job.Spec.Trainer.Command
	if len(command) == 0 {
		// The framework images all ship an entrypoint that reads these
		// variables; an empty command means "use it", not "run nothing".
		command = nil
	}
	labels := Labels(job, RoleTrainer)
	if job.Spec.Queue != "" {
		labels[wellknown.LabelQueue] = job.Spec.Queue
		labels[wellknown.LabelKueueQueueName] = job.Spec.Queue
		if job.Spec.MaxRuntimeSeconds > 0 {
			labels[wellknown.LabelKueueMaxExecTimeSeconds] = strconv.FormatInt(job.Spec.MaxRuntimeSeconds, 10)
		}
	}
	if job.Spec.Trainer.ResourcePool != "" {
		labels[wellknown.LabelResourcePool] = job.Spec.Trainer.ResourcePool
	}
	if job.Spec.Trainer.InstanceType != "" {
		labels[wellknown.LabelInstanceType] = job.Spec.Trainer.InstanceType
	}
	selector, tols := kubeutil.PlacementForQueue(pool, it, job.Spec.Queue)
	var shmLimit *resource.Quantity
	if it != nil && it.Memory != "" {
		if q, err := kubeutil.Quantity(it.Memory); err == nil {
			shmLimit = kubeutil.ShmSizeForMemory(q)
		}
	}

	pod := kubeutil.Pod(&kubeutil.PodOptions{
		Name:                          TrainerPodName(job, i),
		Namespace:                     ns,
		Labels:                        labels,
		Image:                         job.Spec.Trainer.Image,
		Command:                       command,
		Args:                          job.Spec.Trainer.Args,
		Env:                           env,
		Resources:                     kubeutil.ResourceList(it),
		Ports:                         []corev1.ContainerPort{kubeutil.HTTPPort("metrics", TrainerPort)},
		Volumes:                       volumes,
		Mounts:                        mounts,
		NodeSelector:                  selector,
		Tolerations:                   tols,
		Hostname:                      TrainerPodName(job, i),
		Subdomain:                     trainerSvc,
		TerminationGracePeriodSeconds: grace,
		EnableShm:                     true,
		ShmSizeLimit:                  shmLimit,
		// Multi-node NCCL and RDMA need the host network, exactly as the
		// train module's workers do.
		HostNetwork:   job.Spec.Trainer.Nodes > 1,
		RestartPolicy: corev1.RestartPolicyNever,
		Owner:         job,
	})
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(job.Spec.Workspace)
	kubeutil.EnforceQueueQoS(pod, pool, job.Spec.Queue, "", wellknown.PriorityTrain, job.Spec.Preemptible)
	return pod, nil
}

// rolloutResources is the rollout replica's resource request.
//
// The rollout pool often runs an inference-optimized flavor (more GPUs per
// replica for tensor parallelism) that differs from the trainer's; when it
// does, the replica's GPU count wins over the flavor's default.
func rolloutResources(job *rlv1alpha1.RLJob, it *workspacev1alpha1.InstanceTypeSpec) corev1.ResourceList {
	out := kubeutil.ResourceList(it)
	if job.Spec.Rollout.GPUsPerReplica > 0 {
		gpuKey := kubeutil.ResourceNVIDIA
		if it != nil {
			gpuKey = kubeutil.GPUResourceName(it.GPUType)
		}
		out[corev1.ResourceName(gpuKey)] = kubeutil.MustQuantity(strconv.Itoa(int(job.Spec.Rollout.GPUsPerReplica)))
	}
	return out
}

// RolloutService is the ClusterIP service that gives the rollout pool stable DNS.
func RolloutService(job *rlv1alpha1.RLJob) *corev1.Service {
	sel := RoleSelector(job, RoleRollout)
	svc := kubeutil.ServiceFor(
		RolloutServiceName(job),
		wellknown.WorkspaceNamespace(job.Spec.Workspace),
		sel,
		[]corev1.ServicePort{kubeutil.ServicePort("http", RolloutPort)},
		job,
	)
	svc.Spec.Selector = sel
	return svc
}

// TrainerService is the headless service that gives each trainer rank pod
// addressable DNS (<pod>.<job>-trainer.<ns>.svc) for distributed rendezvous.
func TrainerService(job *rlv1alpha1.RLJob) *corev1.Service {
	sel := RoleSelector(job, RoleTrainer)
	svc := kubeutil.ServiceFor(
		TrainerServiceName(job),
		wellknown.WorkspaceNamespace(job.Spec.Workspace),
		sel,
		[]corev1.ServicePort{kubeutil.ServicePort("metrics", TrainerPort)},
		job,
	)
	svc.Spec.Selector = sel
	svc.Spec.ClusterIP = corev1.ClusterIPNone
	svc.Spec.PublishNotReadyAddresses = true
	return svc
}

// RolePhase aggregates one role's pods into a phase.
//
// A role is Ready only when every expected pod is ready; Failed wins over
// Running because a job with one dead trainer node is not progressing even if
// its rollout replicas look fine. When every expected pod completes with
// PodSucceeded, RolePhase reports PhaseSucceeded.
func RolePhase(pods []corev1.Pod, want int32) (ready int32, phase string) {
	if want <= 0 {
		return 0, ""
	}
	var succeeded int32
	failed := false
	for i := range pods {
		p := &pods[i]
		switch {
		case kubeutil.PodReady(p):
			ready++
		case p.Status.Phase == corev1.PodSucceeded:
			succeeded++
		case p.Status.Phase == corev1.PodFailed:
			failed = true
		}
	}
	switch {
	case failed:
		return ready, wellknown.PhaseFailed
	case succeeded >= want:
		return ready, wellknown.PhaseSucceeded
	case ready >= want:
		return ready, wellknown.PhaseRunning
	default:
		return ready, wellknown.PhaseStarting
	}
}

// SortedPods is a stable ordering for status messages and tests.
func SortedPods(pods []corev1.Pod) []corev1.Pod {
	out := make([]corev1.Pod, len(pods))
	copy(out, pods)
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}
