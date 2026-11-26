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

// +kubebuilder:validation:Enum=verl;openrlhf;custom-ray
type RLFramework string

const (
	// FrameworkVerl is the verl hybrid-controller framework.
	FrameworkVerl RLFramework = "verl"
	// FrameworkOpenRLHF is OpenRLHF.
	FrameworkOpenRLHF RLFramework = "openrlhf"
	// FrameworkCustomRay is a user-supplied Ray driver.
	FrameworkCustomRay RLFramework = "custom-ray"
)

// +kubebuilder:validation:Enum=grpo;ppo;dpo;agentic
type RLAlgorithm string

const (
	AlgorithmGRPO    RLAlgorithm = "grpo"
	AlgorithmPPO     RLAlgorithm = "ppo"
	AlgorithmDPO     RLAlgorithm = "dpo"
	AlgorithmAgentic RLAlgorithm = "agentic"
)

// RLJobSpec declares one multi-role reinforcement learning job.
type RLJobSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Framework selects the training framework.
	Framework RLFramework `json:"framework"`
	// Algorithm selects the policy-optimization objective.
	// +kubebuilder:default=grpo
	Algorithm RLAlgorithm `json:"algorithm,omitempty"`
	// Rollout is the sampling / generation role pool.
	Rollout RLRolloutRoleSpec `json:"rollout"`
	// Environment is the optional interactive evaluation pool (sandbox based).
	// +optional
	Environment *RLEnvRoleSpec `json:"environment,omitempty"`
	// Trainer is the policy-update role pool.
	Trainer RLTrainerRoleSpec `json:"trainer"`
	// SharedVolumeName is the shared storage mounted for checkpoints and trajectories.
	// +optional
	SharedVolumeName string `json:"sharedVolumeName,omitempty"`
	// DatasetVersion is the prompt / trajectory corpus version.
	// +optional
	DatasetVersion string `json:"datasetVersion,omitempty"`
	// ModelVersion is the initial policy checkpoint.
	// +optional
	ModelVersion string `json:"modelVersion,omitempty"`
	// MaxRuntimeSeconds hard-stops the job (0 = unlimited).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRuntimeSeconds int64 `json:"maxRuntimeSeconds,omitempty"`
	// Suspend pauses the job while keeping queue position.
	// +optional
	Suspend bool `json:"suspend,omitempty"`
	// Preemptible runs the RL job as an opportunistic Spot workload on shared
	// elastic or borrowable pools using kp-spot-opportunistic priority and
	// spot billing attribution.
	// +optional
	Preemptible bool `json:"preemptible,omitempty"`
	// Queue is the optional Kueue LocalQueue absorbing this RL job's quota.
	// +optional
	Queue string `json:"queue,omitempty"`
	// MaxRetries restarts the job after non-preemption failures (0 = no automatic failure retry).
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxRetries int32 `json:"maxRetries,omitempty"`
	// TerminationGracePeriodSeconds overrides the graceful shutdown window on role pods.
	// +kubebuilder:validation:Minimum=0
	// +optional
	TerminationGracePeriodSeconds *int64 `json:"terminationGracePeriodSeconds,omitempty"`
}

// RLRolloutRoleSpec is the inference generation pool.
type RLRolloutRoleSpec struct {
	// Image is the rollout server image (vLLM / SGLang).
	Image string `json:"image"`
	// ResourcePool is the scheduling pool (may be an elastic inference pool).
	ResourcePool string `json:"resourcePool"`
	// InstanceType is the per-replica flavor.
	InstanceType string `json:"instanceType"`
	// Replicas is the generation replica count.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	Replicas int32 `json:"replicas"`
	// GPUsPerReplica is used for cross-node tensor parallelism.
	// +kubebuilder:validation:Minimum=0
	// +optional
	GPUsPerReplica int32 `json:"gpusPerReplica,omitempty"`
	// Args are server arguments.
	// +optional
	Args []string `json:"args,omitempty"`
}

// RLEnvRoleSpec is the interactive environment evaluation pool.
type RLEnvRoleSpec struct {
	// SandboxPool is the SandboxPool serving environment evaluations.
	SandboxPool string `json:"sandboxPool"`
	// Concurrency is the simultaneous sandbox claims.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=32
	// +optional
	Concurrency int32 `json:"concurrency,omitempty"`
	// RewardServiceURL optionally forwards traces to an external reward model.
	// +optional
	RewardServiceURL string `json:"rewardServiceURL,omitempty"`
	// MaxStepsPerEpisode bounds tool-call turns.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=16
	// +optional
	MaxStepsPerEpisode int32 `json:"maxStepsPerEpisode,omitempty"`
}

// RLTrainerRoleSpec is the gradient-update pool.
type RLTrainerRoleSpec struct {
	// Image is the trainer image.
	Image string `json:"image"`
	// ResourcePool is the RDMA training pool.
	ResourcePool string `json:"resourcePool"`
	// InstanceType is the per-node flavor (typically 8-GPU RDMA).
	InstanceType string `json:"instanceType"`
	// Nodes is the trainer node count.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	Nodes int32 `json:"nodes"`
	// Command overrides the trainer entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args are trainer arguments.
	// +optional
	Args []string `json:"args,omitempty"`
	// WeightSync selects how weights reach the rollout pool.
	// +kubebuilder:validation:Enum=shared-volume;nccl;http
	// +kubebuilder:default=shared-volume
	// +optional
	WeightSync string `json:"weightSync,omitempty"`
}

// RLJobStatus tracks the synchronized role lifecycle.
type RLJobStatus struct {
	// Phase is Pending | Running | Succeeded | Failed | Paused | Suspended.
	// +optional
	Phase string `json:"phase,omitempty"`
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
	// Step is the current optimization step.
	// +optional
	Step int64 `json:"step,omitempty"`
	// TotalSteps is the planned step count.
	// +optional
	TotalSteps int64 `json:"totalSteps,omitempty"`
	// RolloutReady / TrainerReady / EnvReady report role readiness.
	// +optional
	RolloutReady bool `json:"rolloutReady,omitempty"`
	// +optional
	TrainerReady bool `json:"trainerReady,omitempty"`
	// +optional
	EnvReady bool `json:"envReady,omitempty"`
	// LastWeightSyncTime records the most recent rollout weight refresh.
	// +optional
	LastWeightSyncTime *metav1.Time `json:"lastWeightSyncTime,omitempty"`
	// LatestCheckpoint is the newest persisted policy checkpoint.
	// +optional
	LatestCheckpoint string `json:"latestCheckpoint,omitempty"`
	// Metrics are the latest reward / KL / throughput values surfaced to the console.
	// +optional
	Metrics map[string]string `json:"metrics,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=rlj,categories=kubeport
// +kubebuilder:printcolumn:name="Algorithm",type=string,JSONPath=`.spec.algorithm`
// +kubebuilder:printcolumn:name="Step",type=integer,JSONPath=`.status.step`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// RLJob coordinates Rollout, Environment and Trainer role pools.
type RLJob struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   RLJobSpec   `json:"spec,omitempty"`
	Status RLJobStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// RLJobList contains a list of RLJob.
type RLJobList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []RLJob `json:"items"`
}

func init() {
	SchemeBuilder.Register(&RLJob{}, &RLJobList{})
}
