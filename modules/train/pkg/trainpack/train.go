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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"path"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// MasterPort is the rendezvous port shared by every framework.
const MasterPort = 29500

func boundedDNSName(raw string, maxLen int) string {
	san := wellknown.SanitizeName(raw)
	if len(san) <= maxLen {
		return san
	}
	sum := sha256.Sum256([]byte(raw))
	suffix := "-" + hex.EncodeToString(sum[:4])
	prefixLen := maxLen - len(suffix)
	if prefixLen < 1 {
		return suffix[1:min(len(suffix), maxLen+1)]
	}
	return strings.TrimRight(san[:prefixLen], "-") + suffix
}

// MasterServiceName is the headless service providing stable DNS for rank 0.
func MasterServiceName(job *trainv1alpha1.TrainJob) string {
	return boundedDNSName(job.Name+"-master", 63)
}

// WorkerName is the pod name of one rank.
func WorkerName(job *trainv1alpha1.TrainJob, rank int32) string {
	return boundedDNSName(fmt.Sprintf("%s-%d", job.Name, rank), 63)
}

// PodGroupName is the Kueue pod-group (and Workload) name of one gang attempt.
// Each retry is a new gang, so it gets its own name.
func PodGroupName(job *trainv1alpha1.TrainJob, attempt int32) string {
	if attempt > 0 {
		return fmt.Sprintf("%s-%d", job.Name, attempt)
	}
	return job.Name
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

// DefaultCheckpointRoot is the directory a job's checkpoint lands in when the
// spec leaves path empty; the job name is appended so two jobs on one shared
// volume get distinct directories.
const DefaultCheckpointRoot = "/mnt/shared/checkpoints"

// CheckpointPath is the one place the effective checkpoint directory is
// decided. KP_CHECKPOINT_PATH, the mount point derived from it, and
// status.latestCheckpoint all call it, so they cannot disagree. It returns ""
// only when spec.checkpoint is unset.
func CheckpointPath(job *trainv1alpha1.TrainJob) string {
	cp := job.Spec.Checkpoint
	if cp == nil {
		return ""
	}
	if cp.Path != "" {
		return cp.Path
	}
	return path.Join(DefaultCheckpointRoot, job.Name)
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
		env["KP_CHECKPOINT_PATH"] = CheckpointPath(job)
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
	return WorkerWithVolumes(job, pool, it, rank, nil)
}

// WorkerWithVolumes builds one rank's pod with ResourcePool placement and
// validated SharedVolume policies merged onto mounts.
func WorkerWithVolumes(job *trainv1alpha1.TrainJob, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, rank int32, sharedVolumes map[string]*storagev1alpha1.SharedVolume) *corev1.Pod {
	ns := wellknown.WorkspaceNamespace(job.Spec.Workspace)
	resources := kubeutil.ResourceList(it)
	if job.Spec.RDMA && it != nil && !it.RDMA {
		resources[corev1.ResourceName(kubeutil.ResourceRDMA)] = kubeutil.MustQuantity("1")
	}

	var (
		volumes []corev1.Volume
		mounts  []corev1.VolumeMount
	)
	mountedPaths := map[string]struct{}{}
	ckptMounted := false
	cpVolName := ""
	if job.Spec.Checkpoint != nil {
		cpVolName = job.Spec.Checkpoint.Volume
	}
	for i, v := range job.Spec.Volumes {
		name := fmt.Sprintf("user-%d", i)
		vol, mount := volume(name, v, job.Spec.Workspace, sharedVolumes)
		if vol == nil {
			continue
		}
		volumes = append(volumes, *vol)
		mounts = append(mounts, mount)
		mountedPaths[mount.MountPath] = struct{}{}
		if cpVolName != "" && v.Name == cpVolName {
			ckptMounted = true
		}
	}
	if cp := job.Spec.Checkpoint; cp != nil && cp.Volume != "" && !ckptMounted {
		var sv *storagev1alpha1.SharedVolume
		if sharedVolumes != nil {
			sv = sharedVolumes[cp.Volume]
		}
		ckptPath := "/mnt/shared"
		if dir := path.Dir(CheckpointPath(job)); dir != "" && dir != "." && dir != "/" {
			ckptPath = dir
		}
		if _, exists := mountedPaths[ckptPath]; !exists {
			effMount, effSubPath, effRO := kubeutil.EffectiveSharedVolumeMount(sv, job.Spec.Workspace, cp.Volume, ckptPath, "", false)
			claim := "kp-sharedvolume-" + wellknown.SanitizeName(cp.Volume)
			volumes = append(volumes, corev1.Volume{
				Name: "checkpoint",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: effRO},
				},
			})
			mounts = append(mounts, corev1.VolumeMount{Name: "checkpoint", MountPath: effMount, SubPath: effSubPath, ReadOnly: effRO})
		}
	}

	nodeSelector, tolerations := kubeutil.PlacementForQueue(pool, it, job.Spec.Queue)
	affinity := kubeutil.ExcludeNodesAffinity(nil, job.Status.SuspectedBadNodes)

	labels := Labels(job)
	labels["kubeport.scclabs.dev/rank"] = strconv.Itoa(int(rank))

	grace := kubeutil.EffectiveTerminationGracePeriod(job.Spec.TerminationGracePeriodSeconds, pool)

	env := RendezvousEnv(job, rank)
	env["NNODES"] = strconv.Itoa(int(job.Spec.Workers))
	env["NODE_RANK"] = strconv.Itoa(int(rank))
	if it != nil && it.GPU != nil && *it.GPU > 0 {
		env["NPROC_PER_NODE"] = strconv.Itoa(int(*it.GPU))
	}
	if grace != nil && *grace > 0 {
		env["KP_PREEMPTION_GRACE_SECONDS"] = strconv.FormatInt(*grace, 10)
	}

	workerName := WorkerName(job, rank)
	opts := &kubeutil.PodOptions{
		Name:                          workerName,
		Namespace:                     ns,
		Hostname:                      workerName,
		Subdomain:                     MasterServiceName(job),
		Labels:                        labels,
		Image:                         job.Spec.Image,
		Command:                       job.Spec.Command,
		Args:                          job.Spec.Args,
		Env:                           env,
		Resources:                     resources,
		Ports:                         Ports(),
		Volumes:                       volumes,
		Mounts:                        mounts,
		NodeSelector:                  nodeSelector,
		Tolerations:                   tolerations,
		Affinity:                      affinity,
		TerminationGracePeriodSeconds: grace,
		Owner:                         job,
		// Multi-node collectives need the host network for RDMA and for NCCL
		// to see the same interface names on every host.
		HostNetwork:   job.Spec.RDMA && job.Spec.Workers > 1,
		EnableShm:     true,
		RestartPolicy: corev1.RestartPolicyNever,
	}
	pod := kubeutil.Pod(opts)
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(job.Spec.Workspace)
	if job.Spec.Queue != "" {
		// All workloads (DevBox, InferService, TrainJob) stay on the default
		// kube-scheduler and share one Kueue accounting view. Multi-node jobs
		// declare a Kueue PodGroup so Kueue admits all ranks atomically
		// (all-or-nothing) without introducing a second pod scheduler.
		pod.Labels[wellknown.LabelQueue] = job.Spec.Queue
		pod.Labels[wellknown.LabelKueueQueueName] = job.Spec.Queue
		if job.Spec.MaxRuntimeSeconds > 0 {
			pod.Labels[wellknown.LabelKueueMaxExecTimeSeconds] = strconv.FormatInt(job.Spec.MaxRuntimeSeconds, 10)
		}
		if job.Spec.Workers > 1 {
			if pod.Annotations == nil {
				pod.Annotations = map[string]string{}
			}
			pod.Labels[wellknown.LabelKueuePodGroupName] = PodGroupName(job, job.Status.Attempt)
			pod.Annotations[wellknown.AnnotationKueuePodGroupTotalCount] = strconv.Itoa(int(job.Spec.Workers))
			// kubeport restarts a failed gang itself, so Kueue must not retry
			// individual members: a group with no active pods then finishes and
			// releases its quota.
			pod.Annotations[wellknown.AnnotationKueueRetriableInGroup] = wellknown.KueueUnretriable
		}
	}
	kubeutil.EnforceQueueQoS(pod, pool, job.Spec.Queue, job.Spec.Priority, wellknown.PriorityTrain, job.Spec.Preemptible)
	return pod
}

// IsPodPreempted reports whether a worker pod failed or terminated because of
// preemption or quota reclamation rather than a node hardware fault.
func IsPodPreempted(pod *corev1.Pod) bool {
	return kubeutil.IsPodPreempted(pod)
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
func Phase(workers []corev1.Pod, wantWorkers ...int32) string {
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
	want := len(workers)
	if len(wantWorkers) > 0 && wantWorkers[0] > 0 {
		want = int(wantWorkers[0])
	}
	switch {
	case failed > 0:
		return wellknown.PhaseFailed
	case len(workers) >= want && succeeded >= want:
		return wellknown.PhaseSucceeded
	case running > 0 || succeeded > 0:
		return wellknown.PhaseRunning
	case allGated(workers):
		// Every worker is still held by an admission gate, so nothing is
		// consuming the cluster yet: the job is waiting in the queue, not
		// starting. This is read from the pod's own PodScheduled condition, so
		// it holds whichever controller applied the gate.
		return wellknown.PhasePending
	default:
		return wellknown.PhaseStarting
	}
}

// Gated reports whether an admission gate still holds the pod: the scheduler
// has not looked at it because a SchedulingGate is set. Kueue sets these gates
// on pods it manages and removes them on admission.
func Gated(p *corev1.Pod) bool {
	for _, c := range p.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionFalse &&
			c.Reason == corev1.PodReasonSchedulingGated {
			return true
		}
	}
	return false
}

// allGated reports whether there is at least one pod and every pod is gated.
func allGated(workers []corev1.Pod) bool {
	if len(workers) == 0 {
		return false
	}
	for i := range workers {
		if !Gated(&workers[i]) {
			return false
		}
	}
	return true
}

// SortedVolumes returns the volumes in declaration order (already stable).
func SortedVolumes(v []trainv1alpha1.TrainVolume) []trainv1alpha1.TrainVolume { return v }

// volume maps a declarative mount onto a claim the storage module created.
func volume(name string, v trainv1alpha1.TrainVolume, workspace string, sharedVolumes map[string]*storagev1alpha1.SharedVolume) (*corev1.Volume, corev1.VolumeMount) {
	mountPath := v.MountPath
	if mountPath == "" {
		mountPath = "/mnt/" + v.Name
	}
	var claim string
	subPath := v.SubPath
	readOnly := v.ReadOnly
	switch v.Kind {
	case "pvc":
		claim = v.Name
	case "sharedVolume":
		claim = "kp-sharedvolume-" + wellknown.SanitizeName(v.Name)
		var sv *storagev1alpha1.SharedVolume
		if sharedVolumes != nil {
			sv = sharedVolumes[v.Name]
		}
		mountPath, subPath, readOnly = kubeutil.EffectiveSharedVolumeMount(sv, workspace, v.Name, v.MountPath, v.SubPath, v.ReadOnly)
	case "publicData", "cloudDisk", "datasetVersion", "modelVersion":
		claim = "kp-" + strings.ToLower(v.Kind) + "-" + wellknown.SanitizeName(v.Name)
	default:
		return nil, corev1.VolumeMount{}
	}
	vol := &corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: readOnly},
		},
	}
	return vol, corev1.VolumeMount{Name: name, MountPath: mountPath, SubPath: subPath, ReadOnly: readOnly}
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

// SweepSize is how many member jobs a group of jobs expands to under sweep: the
// job count times the value count of every swept key, the grid ExpandSweep
// would build. It is computed without building the grid, so a group can be
// refused before a single combination is materialised.
//
// The product saturates rather than wrapping. When it would exceed what an int
// holds, SweepSize returns math.MaxInt and over=true; a wrapped product could
// land back under any cap and admit a grid of a billion jobs.
func SweepSize(sweep *trainv1alpha1.TrainSweepSpec, jobs int) (n int, over bool) {
	n = jobs
	if sweep == nil {
		return n, false
	}
	for _, k := range sweep.EnvKeys {
		factor := len(sweep.Values[k])
		if factor == 0 {
			// ExpandSweep skips a key with no values, so it does not shrink
			// the grid to nothing; mirror that rather than multiply by zero.
			continue
		}
		if n > math.MaxInt/factor {
			return math.MaxInt, true
		}
		n *= factor
	}
	return n, false
}

// DuplicateSweepKey returns the first environment key listed twice in a sweep.
// ExpandSweep multiplies a repeated key into the grid once per listing, so a
// spec that repeats one is refused rather than expanded into the wrong grid.
func DuplicateSweepKey(sweep *trainv1alpha1.TrainSweepSpec) (string, bool) {
	if sweep == nil {
		return "", false
	}
	seen := make(map[string]struct{}, len(sweep.EnvKeys))
	for _, k := range sweep.EnvKeys {
		if _, dup := seen[k]; dup {
			return k, true
		}
		seen[k] = struct{}{}
	}
	return "", false
}

// SweepJobName is the deterministic name of one sweep member, hashing the raw
// parameter assignments so visually similar unsanitized values ("0.001" vs
// "0-001") cannot collide and bounding length to keep "<job>-master" <= 63 chars.
func SweepJobName(group, member string, combo map[string]string) string {
	keys := make([]string, 0, len(combo))
	for k := range combo {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	var rawBuf strings.Builder
	rawBuf.WriteString(group)
	rawBuf.WriteByte('\x00')
	rawBuf.WriteString(member)
	suffix := ""
	for _, k := range keys {
		rawBuf.WriteByte('\x00')
		rawBuf.WriteString(k)
		rawBuf.WriteByte('=')
		rawBuf.WriteString(combo[k])
		suffix += "-" + wellknown.SanitizeName(k) + "-" + wellknown.SanitizeName(combo[k])
	}
	sum := sha256.Sum256([]byte(rawBuf.String()))
	hashSuffix := hex.EncodeToString(sum[:4])
	return boundedDNSName(group+"-"+member+suffix+"-"+hashSuffix, 55)
}

// GroupMemberState is one group member's observed state, in declaration order.
type GroupMemberState struct {
	// Exists is true when the member's TrainJob is already in the cluster.
	Exists bool
	// Phase is the member's status.phase. It means something only when Exists.
	Phase string
}

// GroupWindow resolves how many members of a group may be in flight at once.
// A window of 0 means unbounded: the whole group runs at once.
//
// An explicit MaxParallelism wins. Left at 0 it falls back to the mode's own
// window, which is what makes the field additive — a group created before it
// existed keeps the shape it was created with, one member at a time for
// Sequential and everything at once for Parallel. An unrecognised mode is
// treated as Sequential for the same reason the CRD defaults to it.
func GroupWindow(mode string, maxParallelism int32) int32 {
	switch {
	case maxParallelism > 0:
		return maxParallelism
	case mode == trainv1alpha1.GroupModeParallel:
		return 0
	default:
		return 1
	}
}

// GroupSchedule returns how many leading members may be ensured to exist, out
// of the members observed in declaration order. The answer is always a prefix:
// members start in declaration order, so whatever stops the group at index i
// stops every member after it as well.
//
// Two things stop it. A member that failed ends the run in fail-fast mode
// (Sequential): the members after it do not start, and the failed member itself
// is left where it is. And the window: a member whose TrainJob does not exist
// yet may start only while fewer than GroupWindow members are in flight.
//
// "In flight" is a member that exists and has not reached a terminal phase.
// A finished member frees its slot, which is what makes the window slide; under
// Parallel a failed member frees its slot too, and the rest of the group keeps
// racing.
func GroupSchedule(mode string, maxParallelism int32, members []GroupMemberState) int {
	window := GroupWindow(mode, maxParallelism)
	var inFlight int32
	for i := range members {
		m := members[i]
		if !m.Exists {
			if window > 0 && inFlight >= window {
				return i
			}
			inFlight++
			continue
		}
		switch m.Phase {
		case wellknown.PhaseSucceeded:
			// Done; its slot is free.
		case wellknown.PhaseFailed:
			if mode != trainv1alpha1.GroupModeParallel {
				return i + 1
			}
		default:
			inFlight++
			// A window lowered under a running group evicts nobody; it only
			// stops the next start.
			if window > 0 && inFlight > window {
				return i + 1
			}
		}
	}
	return len(members)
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

// PatternCustom is the benchmark pattern whose launcher the caller supplies.
// The others name a launcher this module owns.
const PatternCustom = "custom"

// Condition reasons a suite can fail to resolve its launcher with. They are
// distinguished because the three faults have three different fixes, and a
// status that calls all of them InvalidPattern tells the caller nothing.
const (
	ReasonInvalidPattern    = "InvalidPattern"
	ReasonMissingCommand    = "MissingCommand"
	ReasonCommandNotAllowed = "CommandNotAllowed"
)

// LauncherError is a launcher-resolution failure with the condition reason that
// names it.
type LauncherError struct {
	Reason  string
	Message string
}

func (e *LauncherError) Error() string { return e.Message }

// BenchmarkLauncher resolves a suite's pattern, and the caller's own command
// when it has one, into the launcher one ladder step runs.
//
// A pattern names a launcher this module owns; "custom" means the launcher is
// the caller's. The two cannot be mixed in either direction, and neither
// failure is quiet: "custom" with no command has nothing to run, and a command
// beside a named pattern would be dropped — which runs some other program and
// still looks like it had worked, the same rule :exec applies to a rank on a
// sandbox claim. This is the entry point; BenchmarkPatterns is the table it
// reaches for the named patterns.
func BenchmarkLauncher(pattern string, workers int32, command, args []string) (cmd, cmdArgs []string, err error) {
	if pattern == PatternCustom {
		if len(command) == 0 {
			return nil, nil, &LauncherError{
				Reason:  ReasonMissingCommand,
				Message: `pattern "custom" needs spec.command: a suite with no launcher has nothing to run, and a ladder of nothing measures nothing`,
			}
		}
		return command, args, nil
	}
	if len(command) > 0 || len(args) > 0 {
		return nil, nil, &LauncherError{
			Reason:  ReasonCommandNotAllowed,
			Message: fmt.Sprintf("pattern %q carries its own launcher; spec.command and spec.args are for pattern %q only", pattern, PatternCustom),
		}
	}
	cmd, err = BenchmarkPatterns(pattern, workers)
	if err != nil {
		return nil, nil, &LauncherError{Reason: ReasonInvalidPattern, Message: err.Error()}
	}
	return cmd, nil, nil
}

// BenchmarkPatterns maps a named benchmark pattern to its launcher command.
//
// The custom pattern is not here: its launcher is the caller's, so there is no
// command this table could return for it, and the empty answer it used to give
// was the placeholder the suite then ran as if it were a benchmark.
func BenchmarkPatterns(pattern string, workers int32) ([]string, error) {
	switch pattern {
	case "all-reduce", "nccl-test":
		return []string{"all_reduce_perf", "-b", "8", "-e", "8G", "-f", "2", "-g", "1", "-n", "100"}, nil
	case "llama-pretrain":
		return []string{"torchrun", "--nnodes", strconv.Itoa(int(workers)), "--rdzv_backend=c10d", "--rdzv_endpoint=$(MASTER_ADDR):$(MASTER_PORT)", "train.py", "--model", "llama-7b", "--steps", "100"}, nil
	case "resnet":
		return []string{"torchrun", "--nnodes", strconv.Itoa(int(workers)), "--rdzv_backend=c10d", "--rdzv_endpoint=$(MASTER_ADDR):$(MASTER_PORT)", "train.py", "--model", "resnet50", "--steps", "500"}, nil
	case PatternCustom:
		return nil, fmt.Errorf("pattern %q has no built-in launcher; BenchmarkLauncher is the entry point that knows whose launcher it is", pattern)
	default:
		return nil, fmt.Errorf("unsupported benchmark pattern %q", pattern)
	}
}

// BenchmarkJobName names one ladder step uniquely across duplicate counts.
func BenchmarkJobName(suite metav1.Object, step int, workers int32) string {
	return boundedDNSName(fmt.Sprintf("%s-s%d-%d", suite.GetName(), step, workers), 55)
}
