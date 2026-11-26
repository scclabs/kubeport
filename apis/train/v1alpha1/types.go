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

package v1alpha1

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// +kubebuilder:validation:Enum=DDP;MPI;Ray;Torchrun
type TrainFramework string

const (
	FrameworkDDP   TrainFramework = "DDP"
	FrameworkMPI   TrainFramework = "MPI"
	FrameworkRay   TrainFramework = "Ray"
	FrameworkTorch TrainFramework = "Torchrun"
)

// TrainJobSpec declares one distributed training run.
type TrainJobSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Framework selects the launcher topology.
	Framework TrainFramework `json:"framework"`
	// Image is the training image.
	Image string `json:"image"`
	// ResourcePool is the scheduling pool.
	ResourcePool string `json:"resourcePool"`
	// Queue is the Kueue queue absorbing this job's quota.
	// +optional
	Queue string `json:"queue,omitempty"`
	// InstanceType is the per-worker flavor.
	InstanceType string `json:"instanceType"`
	// Workers is the worker count; one worker means single-node training.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=4096
	Workers int32 `json:"workers"`
	// Command is the launcher command line.
	Command []string `json:"command"`
	// Args are launcher arguments.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env is the environment for every worker.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// RDMA requests RDMA devices for inter-node all-reduce.
	// +optional
	RDMA bool `json:"rdma,omitempty"`
	// Suspend pauses the job's pods while keeping queue position.
	// +optional
	Suspend bool `json:"suspend,omitempty"`
	// Volumes mounts shared volumes, datasets and model versions.
	// +optional
	Volumes []TrainVolume `json:"volumes,omitempty"`
	// Checkpoint configures automatic checkpoint persistence.
	// +optional
	Checkpoint *TrainCheckpoint `json:"checkpoint,omitempty"`
	// MaxRuntimeSeconds hard-stops the job (0 = unlimited).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRuntimeSeconds int64 `json:"maxRuntimeSeconds,omitempty"`
	// MaxRetries restarts the entire gang after a worker failure while
	// anti-affining suspected bad nodes (0 = no automatic retry).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRetries int32 `json:"maxRetries,omitempty"`
	// Priority is the queue priority class name.
	// +optional
	Priority string `json:"priority,omitempty"`
	// Preemptible runs the job as an opportunistic Spot workload on shared
	// elastic or borrowable pools using kp-spot-opportunistic priority and
	// spot billing attribution.
	// +optional
	Preemptible bool `json:"preemptible,omitempty"`
	// TerminationGracePeriodSeconds overrides the worker pod graceful shutdown
	// window (defaults to the tidal pool's gracePeriodSeconds when on a Tidal pool).
	// +kubebuilder:validation:Minimum=0
	// +optional
	TerminationGracePeriodSeconds *int64 `json:"terminationGracePeriodSeconds,omitempty"`
}

// TrainVolume mounts storage into training workers.
type TrainVolume struct {
	// Kind is sharedVolume | datasetVersion | modelVersion | publicData | cloudDisk | pvc.
	// +kubebuilder:validation:Enum=sharedVolume;datasetVersion;modelVersion;publicData;cloudDisk;pvc
	Kind string `json:"kind"`
	// Name is the referenced object.
	Name string `json:"name"`
	// MountPath overrides the conventional mount path.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// SubPath mounts a sub directory.
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// ReadOnly mounts read-only.
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
}

// TrainCheckpoint configures checkpointing to shared storage.
type TrainCheckpoint struct {
	// Volume is the shared volume receiving checkpoints.
	Volume string `json:"volume"`
	// Path is the directory inside that volume. When empty the controller uses
	// /mnt/shared/checkpoints/<job name>, so two jobs on one volume never share
	// a checkpoint directory by accident.
	// +optional
	Path string `json:"path,omitempty"`
	// IntervalSeconds is the periodic save cadence.
	// +kubebuilder:validation:Minimum=0
	// +optional
	IntervalSeconds int32 `json:"intervalSeconds,omitempty"`
}

// TrainJobStatus is the job lifecycle and runtime position.
type TrainJobStatus struct {
	// Phase is Pending | Running | Succeeded | Failed | Paused.
	// +optional
	Phase string `json:"phase,omitempty"`
	// Workers is the desired worker count, copied from spec.workers. It is not a
	// readiness count; ActiveWorkers is the number of workers currently running.
	// +optional
	Workers int32 `json:"workers,omitempty"`
	// ActiveWorkers is the number of workers currently running.
	// +optional
	ActiveWorkers int32 `json:"activeWorkers,omitempty"`
	// Attempt counts how many retry attempts have been launched (0 = initial run).
	// +optional
	Attempt int32 `json:"attempt,omitempty"`
	// PreemptionCount tracks quota-preemption restarts separately from failure retries.
	// +optional
	PreemptionCount int32 `json:"preemptionCount,omitempty"`
	// TidalPauseCount tracks graceful day-night tidal pool pause cycles separately from failure retries.
	// +optional
	TidalPauseCount int32 `json:"tidalPauseCount,omitempty"`
	// ActiveRunningSeconds accumulates active Running time across tidal pauses for MaxRuntimeSeconds.
	// +optional
	ActiveRunningSeconds int64 `json:"activeRunningSeconds,omitempty"`
	// ActiveWindowStart marks the start of the current uninterrupted Running window.
	// +optional
	ActiveWindowStart *metav1.Time `json:"activeWindowStart,omitempty"`
	// SuspectedBadNodes lists nodes where a worker failed; subsequent retry
	// attempts exclude these nodes via node anti-affinity.
	// +optional
	SuspectedBadNodes []string `json:"suspectedBadNodes,omitempty"`
	// MasterAddr is the rendezvous address for the launcher.
	// +optional
	MasterAddr string `json:"masterAddr,omitempty"`
	// StartTime / CompletionTime bound the run.
	// +optional
	StartTime *metav1.Time `json:"startTime,omitempty"`
	// +optional
	CompletionTime *metav1.Time `json:"completionTime,omitempty"`
	// LatestCheckpoint is the checkpoint path the job was configured to write
	// to (the effective spec.checkpoint.path), set once the job is Running or
	// Succeeded. It is not a discovered "newest" checkpoint: the platform never
	// reads checkpoint contents.
	// +optional
	LatestCheckpoint string `json:"latestCheckpoint,omitempty"`
	// Metrics are the numbers the workload reported about itself, read out of
	// its own output when the run succeeded.
	//
	// The payload is a third-party binary — nccl-tests, or whatever the image
	// runs — so there is no field for it to write and no API for it to call.
	// Its output is the only channel it has, and this is that channel typed:
	// a benchmark whose number lives only in a log is a benchmark nobody can
	// compare. Empty means the run finished without reporting anything, which
	// is not the same as reporting zero.
	// +listType=map
	// +listMapKey=name
	// +optional
	Metrics []TrainMetric `json:"metrics,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=tj,categories=kubeport
// +kubebuilder:printcolumn:name="Framework",type=string,JSONPath=`.spec.framework`
// +kubebuilder:printcolumn:name="Workers",type=integer,JSONPath=`.spec.workers`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TrainJob is one distributed training run scheduled through kube-scheduler and Kueue.
type TrainJob struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TrainJobSpec   `json:"spec,omitempty"`
	Status TrainJobStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TrainJobList contains a list of TrainJob.
type TrainJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TrainJob `json:"items"`
}

// Group modes. Mode decides what one member's failure means for the members
// that have not started yet; it is not a concurrency limit, which is what
// MaxParallelism is for. The two are separate axes on purpose: three members at
// a time with fail-fast, and three at a time that keep racing after a failure,
// are both answers someone wants.
const (
	// GroupModeSequential stops the group at the first failed member: no member
	// declared after it starts.
	GroupModeSequential = "Sequential"
	// GroupModeParallel is best-effort: a failed member is recorded and the rest
	// of the group still runs.
	GroupModeParallel = "Parallel"
)

// TrainJobGroupSpec declares a batch of training jobs run in order or in parallel.
type TrainJobGroupSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Mode is Sequential | Parallel. It decides what a member's failure means
	// for the members after it, not how many run at once.
	// +kubebuilder:validation:Enum=Sequential;Parallel
	// +kubebuilder:default=Sequential
	Mode string `json:"mode"`
	// MaxParallelism bounds how many members are in flight at once. The window
	// slides: a member starts as soon as a slot frees, and a member frees its
	// slot when it finishes. Omitted or 0 means the mode's own window — one
	// member at a time for Sequential, the whole group for Parallel — so a
	// group that does not set it keeps the shape it had before this field
	// existed. Lowering it under a running group stops new starts; it never
	// stops a member already running.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxParallelism int32 `json:"maxParallelism,omitempty"`
	// Jobs are the member jobs created and tracked by the group.
	// +kubebuilder:validation:MaxItems=256
	Jobs []TrainJobGroupMember `json:"jobs"`
	// Sweep optionally expands the jobs into a parameter grid.
	// +optional
	Sweep *TrainSweepSpec `json:"sweep,omitempty"`
}

// TrainJobGroupMember is one templated job inside a group.
type TrainJobGroupMember struct {
	// Name is the member name.
	Name string `json:"name"`
	// TrainJob is the job template; metadata.name is overridden.
	TrainJob TrainJobSpec `json:"trainJob"`
}

// controller-gen cannot put maxItems on a map's value schema, so the per-key
// bound on Values is a CEL rule: an items: or additionalProperties: marker is
// accepted and silently dropped. This note sits apart from the type's doc
// comment on purpose, so it stays out of the CRD description.

// TrainSweepSpec expands a group over a parameter grid.
type TrainSweepSpec struct {
	// EnvKeys are the environment keys swept; jobs are the Cartesian product.
	// +kubebuilder:validation:MaxItems=8
	EnvKeys []string `json:"envKeys"`
	// Values maps each key to the candidate values.
	// +kubebuilder:validation:MaxProperties=8
	// +kubebuilder:validation:XValidation:rule="self.all(k, size(self[k]) <= 64)",message="each sweep key takes at most 64 values"
	Values map[string][]string `json:"values"`
}

// TrainJobGroupStatus aggregates member states.
type TrainJobGroupStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	TotalJobs int32 `json:"totalJobs,omitempty"`
	// +optional
	SucceededJobs int32 `json:"succeededJobs,omitempty"`
	// +optional
	FailedJobs int32 `json:"failedJobs,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=tjg,categories=kubeport
// +kubebuilder:printcolumn:name="Mode",type=string,JSONPath=`.spec.mode`
// +kubebuilder:printcolumn:name="Succeeded",type=integer,JSONPath=`.status.succeededJobs`
// +kubebuilder:printcolumn:name="Failed",type=integer,JSONPath=`.status.failedJobs`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// TrainJobGroup is a batch of training jobs, optionally expanded as a sweep.
type TrainJobGroup struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   TrainJobGroupSpec   `json:"spec,omitempty"`
	Status TrainJobGroupStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// TrainJobGroupList contains a list of TrainJobGroup.
type TrainJobGroupList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []TrainJobGroup `json:"items"`
}

// BenchmarkSuiteSpec declares a thousand-card scale benchmark template.
type BenchmarkSuiteSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Pattern is all-reduce | nccl-test | llama-pretrain | resnet | custom.
	// +kubebuilder:validation:Enum=all-reduce;nccl-test;llama-pretrain;resnet;custom
	Pattern string `json:"pattern"`
	// Command is the launcher for pattern "custom", as argv: the container runs
	// it directly, with no shell in between, exactly like TrainJob's own
	// command. It is required for "custom" and refused for the named patterns,
	// which carry a launcher the module owns — a command that was silently
	// dropped would run some other program and still look like it had worked.
	//
	// The rendezvous is injected as environment (WORLD_SIZE, RANK,
	// NPROC_PER_NODE, MASTER_ADDR, MASTER_PORT), and reading environment needs a
	// shell; the argv form states that rather than assuming it, so a launcher
	// that wants them says so: command ["bash","-lc"] with the line in args.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args are the launcher arguments for pattern "custom".
	// +optional
	Args []string `json:"args,omitempty"`
	// Image is the benchmark image.
	Image string `json:"image"`
	// ResourcePool is the scheduling pool.
	ResourcePool string `json:"resourcePool"`
	// Queue is the Kueue queue each ladder step's child job absorbs quota from.
	// Without it a step's workers carry no PodGroup, so a multi-node step is
	// scheduled rank by rank instead of admitted atomically and its footprint
	// stays outside queue accounting — on the largest steps that is the whole
	// cluster. It is optional, like TrainJob's own queue.
	// +optional
	Queue string `json:"queue,omitempty"`
	// InstanceType is the per-worker flavor.
	InstanceType string `json:"instanceType"`
	// Ladder lists the worker counts to sweep, e.g. [8, 64, 256, 1024].
	// +kubebuilder:default={8,64,256}
	// +kubebuilder:validation:MaxItems=32
	// +kubebuilder:validation:items:Minimum=1
	// +kubebuilder:validation:items:Maximum=4096
	Ladder []int32 `json:"ladder"`
	// RDMA enables the RDMA fabric during the run. It defaults to false, like
	// TrainJob's own rdma: a suite that asks for a fabric the cluster does not
	// have is unschedulable, and every ladder step then fails instead of
	// simply running slower.
	// +optional
	RDMA bool `json:"rdma,omitempty"`
	// DurationSeconds bounds each ladder step.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=600
	// +optional
	DurationSeconds int32 `json:"durationSeconds,omitempty"`
	// Preemptible runs each benchmark ladder step as an opportunistic Spot workload.
	// +optional
	Preemptible bool `json:"preemptible,omitempty"`
}

// BenchmarkSuiteStatus reports the ladder progress and the best result.
type BenchmarkSuiteStatus struct {
	// +optional
	Phase string `json:"phase,omitempty"`
	// +optional
	CurrentStep int32 `json:"currentStep,omitempty"`
	// BestMetric is the highest value measured so far, and the workers that
	// reached it. It is a whole result rather than a bare value because a
	// number without its worker count and unit answers no question: 312 GB/s
	// at 8 workers and at 256 are different findings.
	// +optional
	BestMetric *BenchmarkResult `json:"bestMetric,omitempty"`
	// +optional
	Results []BenchmarkResult `json:"results,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// Metric names and units a workload reports. They are the wire contract
// between the payload that measures and every reader of the number, so they
// live here rather than in a helper.
const (
	// MetricBusBandwidth is nccl-tests' average bus bandwidth, the number a
	// scale-out ladder is actually comparing across worker counts.
	MetricBusBandwidth = "bus-bandwidth"
	// UnitGigabytesPerSecond is the unit of MetricBusBandwidth, and of the
	// `-b/-e`-sized per-message rows nccl-tests prints beside it.
	UnitGigabytesPerSecond = "GB/s"
)

// TrainMetric is one number a workload measured about itself.
//
// It is a value, not a formatted string, because a formatted string cannot be
// compared across ladder steps — which is the entire point of a ladder — and
// because the unit is then unverifiable: "312.45" and "312 TFLOPS/GPU" are the
// same field today and mean different things.
type TrainMetric struct {
	// Name identifies the measurement, e.g. bus-bandwidth.
	Name string `json:"name"`
	// Value is the measurement, expressed in Unit.
	Value float64 `json:"value"`
	// Unit is the unit Value is expressed in, e.g. GB/s.
	// +optional
	Unit string `json:"unit,omitempty"`
}

// BenchmarkResult is one ladder step's outcome.
type BenchmarkResult struct {
	// Workers is the step's worker count.
	Workers int32 `json:"workers"`
	// Metric is what the step measured. It is absent when the step ran and
	// reported nothing, which is why Passed is false then: a benchmark that
	// produced no number did not pass, it merely finished.
	// +optional
	Metric *TrainMetric `json:"metric,omitempty"`
	// ScalingEfficiency compares the step's metric with the first ladder step's:
	// 1 is the baseline, and below it is the loss this ladder exists to find.
	// It is reported only for a metric whose scaling law the platform owns — bus
	// bandwidth, which nccl-tests already normalises by rank, so a flat line is
	// a healthy fabric. A metric a payload reported in its own marker is left
	// unset, and that is not a gap: whether such a number should stay flat or
	// climb with workers is the payload's to state, and guessing from its name
	// would publish a number whose meaning changes with the workload.
	//
	// The first step is 1 by construction. A step whose baseline reported no
	// number has none, because the ladder's baseline is its first step and a
	// baseline without a number answers nothing.
	// +optional
	ScalingEfficiency *float64 `json:"scalingEfficiency,omitempty"`
	// Passed indicates the step met its correctness/latency gate.
	Passed bool `json:"passed"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=bs,categories=kubeport
// +kubebuilder:printcolumn:name="Pattern",type=string,JSONPath=`.spec.pattern`
// +kubebuilder:printcolumn:name="Step",type=integer,JSONPath=`.status.currentStep`
// +kubebuilder:printcolumn:name="Metric",type=number,JSONPath=`.status.bestMetric.metric.value`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// BenchmarkSuite is a multi-step scale-out validation template.
type BenchmarkSuite struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   BenchmarkSuiteSpec   `json:"spec,omitempty"`
	Status BenchmarkSuiteStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// BenchmarkSuiteList contains a list of BenchmarkSuite.
type BenchmarkSuiteList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []BenchmarkSuite `json:"items"`
}

func init() {
	SchemeBuilder.Register(
		&TrainJob{}, &TrainJobList{},
		&TrainJobGroup{}, &TrainJobGroupList{},
		&BenchmarkSuite{}, &BenchmarkSuiteList{},
	)
}
