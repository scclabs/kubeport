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

// Package trainpack is the train module's pure layer: pod topology, rendezvous
// environment and gang-scheduling objects for one TrainJob. It holds no
// client, so the topology is unit-testable and identical across the DDP, MPI,
// Ray and Torchrun frameworks — only the launcher command differs.
package trainpack

import (
	"fmt"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// MasterPort is the rendezvous port shared by every framework.
const MasterPort = 29500

// GangGroupGVK is the Volcano PodGroup a distributed run is scheduled through.
var GangGroupGVK = schema.GroupVersionKind{Group: "scheduling.volcano.sh", Version: "v1beta1", Kind: "PodGroup"}

// MasterServiceName is the headless service providing stable DNS for rank 0.
func MasterServiceName(job *trainv1alpha1.TrainJob) string {
	return job.Name + "-master"
}

// WorkerName is the pod name of one rank.
func WorkerName(job *trainv1alpha1.TrainJob, rank int32) string {
	return fmt.Sprintf("%s-%d", job.Name, rank)
}

// Labels are the selector every worker and the gang share.
func Labels(job *trainv1alpha1.TrainJob) map[string]string {
	out := wellknown.WorkloadLabels(job.Spec.Workspace, job.Spec.ResourcePool, job.Spec.InstanceType, "train")
	out["app.kubernetes.io/name"] = "trainjob"
	out["kubeport.scclabs.dev/job"] = job.Name
	return out
}

// MasterAddr is the rendezvous address rank 0 advertises via the headless
// MasterService DNS (<pod-hostname>.<headless-svc>.<ns>.svc:<port>).
func MasterAddr(job *trainv1alpha1.TrainJob) string {
	return fmt.Sprintf("%s.%s.%s.svc:%d", WorkerName(job, 0), MasterServiceName(job), wellknown.WorkspaceNamespace(job.Spec.Workspace), MasterPort)
}

// RendezvousEnv is the framework-agnostic distributed environment.
//
// All four frameworks read world size and rank from environment in kubeport;
// the launcher command supplied by the user does the framework-specific part.
// Keeping the contract here means a PyTorch job, a Ray job and an MPI job all
// agree on who is rank 0.
func RendezvousEnv(job *trainv1alpha1.TrainJob, rank int32) map[string]string {
	env := kubeutil.CopyMap(job.Spec.Env)
	if env == nil {
		env = map[string]string{}
	}
	addr := MasterAddr(job)
	host, port, _ := strings.Cut(addr, ":")
	env["MASTER_ADDR"] = host
	env["MASTER_PORT"] = port
	env["WORLD_SIZE"] = strconv.Itoa(int(job.Spec.Workers))
	env["RANK"] = strconv.Itoa(int(rank))
	env["LOCAL_RANK"] = "0"
	env["KP_TRAIN_FRAMEWORK"] = string(job.Spec.Framework)
	env["KP_TRAIN_JOB"] = job.Name
	if _, exists := env["NCCL_SOCKET_IFNAME"]; !exists {
		env["NCCL_SOCKET_IFNAME"] = "eth0"
	}
	if job.Spec.RDMA {
		if _, exists := env["NCCL_IB_HCA"]; !exists {
			env["NCCL_IB_HCA"] = "mlx5"
		}
	}
	if cp := job.Spec.Checkpoint; cp != nil {
		env["KP_CHECKPOINT_VOLUME"] = cp.Volume
		if cp.Path != "" {
			env["KP_CHECKPOINT_PATH"] = cp.Path
		}
		if cp.IntervalSeconds > 0 {
			env["KP_CHECKPOINT_INTERVAL"] = strconv.Itoa(int(cp.IntervalSeconds))
		}
	}
	return env
}

// Ports are the container ports a worker publishes.
func Ports() []corev1.ContainerPort {
	return []corev1.ContainerPort{kubeutil.HTTPPort("master", MasterPort)}
}

// Worker builds one rank's pod without ResourcePool placement overrides.
func Worker(job *trainv1alpha1.TrainJob, it *workspacev1alpha1.InstanceTypeSpec, rank int32) *corev1.Pod {
	return WorkerWithPool(job, nil, it, rank)
}

// WorkerWithPool builds one rank's pod with ResourcePool placement, headless
// DNS hostname/subdomain, /dev/shm backing, and SuspectedBadNodes exclusion.
func WorkerWithPool(job *trainv1alpha1.TrainJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, rank int32) *corev1.Pod {
	ns := wellknown.WorkspaceNamespace(job.Spec.Workspace)
	resources := kubeutil.ResourceList(it)
	if job.Spec.RDMA && it != nil && !it.RDMA {
		resources[corev1.ResourceName(kubeutil.ResourceRDMA)] = kubeutil.MustQuantity("1")
	}

	var (
		volumes []corev1.Volume
		mounts  []corev1.VolumeMount
	)
	for i, v := range job.Spec.Volumes {
		name := fmt.Sprintf("user-%d", i)
		vol, mount := volume(name, v)
		if vol == nil {
			continue
		}
		volumes = append(volumes, *vol)
		mounts = append(mounts, mount)
	}

	nodeSelector, tolerations := kubeutil.PlacementFor(pool, it)
	affinity := kubeutil.ExcludeNodesAffinity(nil, job.Status.SuspectedBadNodes)

	labels := Labels(job)
	labels["kubeport.scclabs.dev/rank"] = strconv.Itoa(int(rank))

	workerName := WorkerName(job, rank)
	opts := &kubeutil.PodOptions{
		Name:         workerName,
		Namespace:    ns,
		Hostname:     workerName,
		Subdomain:    MasterServiceName(job),
		Labels:       labels,
		Image:        job.Spec.Image,
		Command:      job.Spec.Command,
		Args:         job.Spec.Args,
		Env:          RendezvousEnv(job, rank),
		Resources:    resources,
		Ports:        Ports(),
		Volumes:      volumes,
		Mounts:       mounts,
		NodeSelector: nodeSelector,
		Tolerations:  tolerations,
		Affinity:     affinity,
		Owner:        job,
		// Multi-node collectives need the host network for RDMA and for NCCL
		// to see the same interface names on every host.
		HostNetwork:   job.Spec.RDMA && job.Spec.Workers > 1,
		EnableShm:     true,
		RestartPolicy: corev1.RestartPolicyNever,
	}
	pod := kubeutil.Pod(opts)
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(job.Spec.Workspace)
	if job.Spec.Queue != "" {
		// Kueue admits a job when the label points at a LocalQueue; Volcano
		// uses the PodGroup annotation instead, so both are set.
		pod.Labels["kueue.x-k8s.io/queue-name"] = job.Spec.Queue
	}
	if job.Spec.Priority != "" {
		pod.Spec.PriorityClassName = job.Spec.Priority
	}
	return pod
}

// AttachGang wires a worker pod into the job's Volcano PodGroup.
func AttachGang(pod *corev1.Pod, job *trainv1alpha1.TrainJob) {
	if pod.Annotations == nil {
		pod.Annotations = map[string]string{}
	}
	pod.Annotations["scheduling.k8s.io/group-name"] = job.Name
	pod.Spec.SchedulerName = "volcano"
}

// MasterService is the headless service that gives rank 0 stable DNS.
func MasterService(job *trainv1alpha1.TrainJob) *corev1.Service {
	svc := kubeutil.ServiceFor(
		MasterServiceName(job),
		wellknown.WorkspaceNamespace(job.Spec.Workspace),
		Labels(job),
		[]corev1.ServicePort{kubeutil.ServicePort("master", MasterPort)},
		job,
	)
	svc.Spec.ClusterIP = corev1.ClusterIPNone
	svc.Spec.PublishNotReadyAddresses = true
	return svc
}

// PodGroup is the Volcano gang with fallback minimum resources.
func PodGroup(job *trainv1alpha1.TrainJob) *unstructured.Unstructured {
	return PodGroupWithFlavor(job, nil)
}

// PodGroupWithFlavor is the Volcano gang: all workers are admitted together or
// not at all, sizing minResources to workers * flavor so Volcano reserves the
// true gang footprint (CPU, memory, GPUs, RDMA) before admitting any worker.
func PodGroupWithFlavor(job *trainv1alpha1.TrainJob, it *workspacev1alpha1.InstanceTypeSpec) *unstructured.Unstructured {
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(GangGroupGVK)
	obj.SetName(job.Name)
	obj.SetNamespace(wellknown.WorkspaceNamespace(job.Spec.Workspace))
	obj.SetLabels(Labels(job))

	workers := int64(job.Spec.Workers)
	if workers < 1 {
		workers = 1
	}
	minRes := map[string]any{
		corev1.ResourceCPU.String():    "1",
		corev1.ResourceMemory.String(): "1Gi",
	}
	if it != nil {
		perWorker := kubeutil.ResourceList(it)
		if job.Spec.RDMA && !it.RDMA {
			perWorker[corev1.ResourceName(kubeutil.ResourceRDMA)] = kubeutil.MustQuantity("1")
		}
		if len(perWorker) > 0 {
			minRes = make(map[string]any, len(perWorker))
			for k, q := range perWorker {
				scaled := q.DeepCopy()
				for i := int64(1); i < workers; i++ {
					scaled.Add(q)
				}
				minRes[k.String()] = scaled.String()
			}
		}
	}

	spec := map[string]any{
		"minMember":    workers,
		"minResources": minRes,
	}
	if job.Spec.Priority != "" {
		spec["priorityClassName"] = job.Spec.Priority
	}
	obj.Object["spec"] = spec
	return obj
}

// SuspendAnnotation is set on worker pods while a job is suspended.
const SuspendAnnotation = "kubeport.scclabs.dev/suspend-reason"

// ShouldRun reports whether the job's worker pods should exist.
func ShouldRun(job *trainv1alpha1.TrainJob) bool {
	return !job.Spec.Suspend
}

// Phase projects worker pods onto the job lifecycle.
//
// The rules mirror what an operator actually asks: "is it running, did it
// finish, did it die". A job is Running as soon as any worker is up, because a
// partial start is still consuming the cluster; it is only Succeeded when every
// worker succeeded.
func Phase(workers []corev1.Pod) string {
	if len(workers) == 0 {
		return wellknown.PhasePending
	}
	var running, succeeded, failed int
	for i := range workers {
		switch workers[i].Status.Phase {
		case corev1.PodRunning:
			running++
		case corev1.PodSucceeded:
			succeeded++
		case corev1.PodFailed:
			failed++
		}
	}
	switch {
	case failed > 0:
		return wellknown.PhaseFailed
	case succeeded == len(workers):
		return wellknown.PhaseSucceeded
	case running > 0 || succeeded > 0:
		return wellknown.PhaseRunning
	default:
		return wellknown.PhaseStarting
	}
}

// SortedVolumes returns the volumes in declaration order (already stable).
func SortedVolumes(v []trainv1alpha1.TrainVolume) []trainv1alpha1.TrainVolume { return v }

// volume maps a declarative mount onto a claim the storage module created.
func volume(name string, v trainv1alpha1.TrainVolume) (*corev1.Volume, corev1.VolumeMount) {
	mountPath := v.MountPath
	if mountPath == "" {
		mountPath = "/mnt/" + v.Name
	}
	var claim string
	switch v.Kind {
	case "pvc":
		claim = v.Name
	case "sharedVolume", "cloudDisk", "datasetVersion", "modelVersion":
		claim = "kp-" + strings.ToLower(v.Kind) + "-" + wellknown.SanitizeName(v.Name)
	default:
		return nil, corev1.VolumeMount{}
	}
	vol := &corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: v.ReadOnly},
		},
	}
	return vol, corev1.VolumeMount{Name: name, MountPath: mountPath, SubPath: v.SubPath, ReadOnly: v.ReadOnly}
}

// ExpandSweep returns every parameter combination of a sweep spec.
//
// The order is stable (first key varies slowest) so a resumed group creates
// exactly the same job names it created before a crash.
func ExpandSweep(sweep *trainv1alpha1.TrainSweepSpec) []map[string]string {
	if sweep == nil || len(sweep.EnvKeys) == 0 {
		return nil
	}
	keys := append([]string(nil), sweep.EnvKeys...)
	sort.Strings(keys)
	combos := []map[string]string{{}}
	for _, k := range keys {
		values := sweep.Values[k]
		if len(values) == 0 {
			continue
		}
		next := make([]map[string]string, 0, len(combos)*len(values))
		for _, base := range combos {
			for _, v := range values {
				cp := make(map[string]string, len(base)+1)
				for bk, bv := range base {
					cp[bk] = bv
				}
				cp[k] = v
				next = append(next, cp)
			}
		}
		combos = next
	}
	return combos
}

// SweepJobName is the deterministic name of one sweep member.
func SweepJobName(group, member string, combo map[string]string) string {
	keys := make([]string, 0, len(combo))
	for k := range combo {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	suffix := ""
	for _, k := range keys {
		suffix += "-" + wellknown.SanitizeName(k) + "-" + wellknown.SanitizeName(combo[k])
	}
	return wellknown.SanitizeName(group + "-" + member + suffix)
}

// GroupPhase aggregates member job phases.
func GroupPhase(members int, succeeded, failed int32) string {
	switch {
	case failed > 0:
		return wellknown.PhaseFailed
	case succeeded == int32(members) && members > 0:
		return wellknown.PhaseSucceeded
	case succeeded > 0 || failed > 0:
		return wellknown.PhaseRunning
	default:
		return wellknown.PhasePending
	}
}

// BenchmarkPatterns maps a benchmark pattern to its launcher command.
func BenchmarkPatterns(pattern string, workers int32) ([]string, error) {
	switch pattern {
	case "all-reduce", "nccl-test":
		return []string{"all_reduce_perf", "-b", "8", "-e", "8G", "-f", "2", "-g", "1", "-n", "100"}, nil
	case "llama-pretrain":
		return []string{"torchrun", "--nnodes", strconv.Itoa(int(workers)), "train.py", "--model", "llama-7b", "--steps", "100"}, nil
	case "resnet":
		return []string{"torchrun", "--nnodes", strconv.Itoa(int(workers)), "train.py", "--model", "resnet50", "--steps", "500"}, nil
	case "custom":
		return nil, nil
	default:
		return nil, fmt.Errorf("unsupported benchmark pattern %q", pattern)
	}
}

// BenchmarkJobName names one ladder step.
func BenchmarkJobName(suite metav1.Object, workers int32) string {
	return wellknown.SanitizeName(fmt.Sprintf("%s-%d", suite.GetName(), workers))
}
