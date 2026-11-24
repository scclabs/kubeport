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

// InferServiceSpec declares a model serving deployment.
type InferServiceSpec struct {
	// Workspace is the owning tenant.
	Workspace string `json:"workspace"`
	// DisplayName is the console label.
	// +optional
	DisplayName string `json:"displayName,omitempty"`
	// Image is the inference server image (vLLM / SGLang / Triton).
	Image string `json:"image"`
	// Model is the catalogue model version mounted at /mnt/models.
	// +optional
	Model string `json:"model,omitempty"`
	// ModelVersion pins a specific ModelVersion object.
	// +optional
	ModelVersion string `json:"modelVersion,omitempty"`
	// ResourcePool is the scheduling pool.
	ResourcePool string `json:"resourcePool"`
	// Queue is the optional Kueue LocalQueue absorbing this service's quota
	// when sharing a physical GPU pool with devboxes and training jobs.
	// +optional
	Queue string `json:"queue,omitempty"`
	// InstanceType is the serving flavor (one replica per instance).
	InstanceType string `json:"instanceType"`
	// Priority is the optional Kubernetes PriorityClassName for mixed-workload
	// preemption ordering (typically infer > devbox > train).
	// +optional
	Priority string `json:"priority,omitempty"`
	// Replicas is the desired replica count.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	Replicas int32 `json:"replicas"`
	// Distributed enables cross-node tensor/pipeline parallelism through
	// LeaderWorkerSet (one leader plus N workers per replica).
	// +optional
	Distributed *DistributedInferenceSpec `json:"distributed,omitempty"`
	// Args are server arguments, e.g. --max-model-len 32768.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env is the server environment.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// Port is the server port.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=8000
	// +optional
	Port int32 `json:"port,omitempty"`
	// ServePath is the health/ready HTTP path.
	// +kubebuilder:default=/health
	// +optional
	ServePath string `json:"servePath,omitempty"`
	// Autoscaling optionally scales replicas on load.
	// +optional
	Autoscaling *InferAutoscalingSpec `json:"autoscaling,omitempty"`
	// Schedule optionally scales to zero outside business hours.
	// +optional
	Schedule *InferScheduleSpec `json:"schedule,omitempty"`
	// Rollout controls canary / batch upgrades.
	// +optional
	Rollout *InferRolloutSpec `json:"rollout,omitempty"`
	// Paused halts an in-flight rollout (e.g. ManualBatch gate or :pause action).
	// +optional
	Paused bool `json:"paused,omitempty"`
	// Volumes mounts model versions, shared volumes or object stores.
	// +optional
	Volumes []InferVolume `json:"volumes,omitempty"`
	// SSHPublicKeys injects debugging access into the leader.
	// +optional
	SSHPublicKeys []string `json:"sshPublicKeys,omitempty"`
}

// DistributedInferenceSpec configures multi-node serving.
type DistributedInferenceSpec struct {
	// Workers is the number of workers per replica (LeaderWorkerSet size - 1).
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=1
	Workers int32 `json:"workers"`
	// Parallelism selects tensor | pipeline | expert | data.
	// +kubebuilder:validation:Enum=tensor;pipeline;expert;data
	// +kubebuilder:default=tensor
	Parallelism string `json:"parallelism,omitempty"`
	// TensorParallelSize is the TP degree.
	// +optional
	TensorParallelSize int32 `json:"tensorParallelSize,omitempty"`
	// PipelineParallelSize is the PP degree.
	// +optional
	PipelineParallelSize int32 `json:"pipelineParallelSize,omitempty"`
	// RDMA requests RDMA devices for KV-cache transfer.
	// +optional
	RDMA bool `json:"rdma,omitempty"`
}

// InferAutoscalingSpec is the HPA/KEDA-equivalent contract.
type InferAutoscalingSpec struct {
	// MinReplicas / MaxReplicas bound the replica range.
	// +kubebuilder:validation:Minimum=0
	MinReplicas int32 `json:"minReplicas"`
	// +kubebuilder:validation:Minimum=1
	MaxReplicas int32 `json:"maxReplicas"`
	// Metric is qps | gpu-cache | queue-depth | custom.
	// +kubebuilder:validation:Enum=qps;gpu-cache;queue-depth;custom
	// +kubebuilder:default=queue-depth
	Metric string `json:"metric,omitempty"`
	// Target is the metric target, e.g. "5" QPS per replica.
	// +optional
	Target string `json:"target,omitempty"`
}

// InferScheduleSpec scales a service down outside an active window.
type InferScheduleSpec struct {
	// Timezone is an IANA zone applied to Cron expressions.
	// +kubebuilder:default=Asia/Shanghai
	// +optional
	Timezone string `json:"timezone,omitempty"`
	// ScaleUpCron brings the service back to its desired replicas.
	ScaleUpCron string `json:"scaleUpCron"`
	// ScaleDownCron scales the service to zero.
	ScaleDownCron string `json:"scaleDownCron"`
}

// InferRolloutSpec controls staged upgrades.
type InferRolloutSpec struct {
	// Strategy is RollingUpdate | Canary | ManualBatch.
	// +kubebuilder:validation:Enum=RollingUpdate;Canary;ManualBatch
	// +kubebuilder:default=Canary
	Strategy string `json:"strategy,omitempty"`
	// MaxUnavailable bounds how many replicas may go down at once.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=1
	// +optional
	MaxUnavailable int32 `json:"maxUnavailable,omitempty"`
	// DrainSeconds is the preStop sleep duration allowing in-flight SSE/HTTP streams to finish.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=10
	// +optional
	DrainSeconds int32 `json:"drainSeconds,omitempty"`
	// CanaryReplicas is the initial canary size.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:default=1
	// +optional
	CanaryReplicas int32 `json:"canaryReplicas,omitempty"`
	// CanaryTrafficPercent routes a share of traffic to the canary step.
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	CanaryTrafficPercent int32 `json:"canaryTrafficPercent,omitempty"`
}

// InferVolume mounts storage into serving replicas.
type InferVolume struct {
	// Kind is modelVersion | sharedVolume | cloudDisk | pvc | objectMount.
	// +kubebuilder:validation:Enum=modelVersion;sharedVolume;cloudDisk;pvc;objectMount
	Kind string `json:"kind"`
	// Name is the referenced object.
	Name string `json:"name"`
	// MountPath overrides the conventional mount path.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
}

// InferServiceStatus is the serving lifecycle and endpoints.
type InferServiceStatus struct {
	// Phase is Deploying | Running | Degraded | Stopped | Failed.
	// +optional
	Phase string `json:"phase,omitempty"`
	// URL is the public service endpoint.
	// +optional
	URL string `json:"url,omitempty"`
	// +optional
	ReadyReplicas int32 `json:"readyReplicas,omitempty"`
	// +optional
	TotalReplicas int32 `json:"totalReplicas,omitempty"`
	// +optional
	UpdatedReplicas int32 `json:"updatedReplicas,omitempty"`
	// CurrentRevision / TargetRevision track an in-flight rollout.
	// +optional
	CurrentRevision string `json:"currentRevision,omitempty"`
	// +optional
	TargetRevision string `json:"targetRevision,omitempty"`
	// ScaledDown reports that schedule-driven scale-to-zero is active.
	// +optional
	ScaledDown bool `json:"scaledDown,omitempty"`
	// +listType=map
	// +listMapKey=type
	// +optional
	Conditions []metav1.Condition `json:"conditions,omitempty"`
	// +optional
	ObservedGeneration int64 `json:"observedGeneration,omitempty"`
}

// +kubebuilder:object:root=true
// +kubebuilder:subresource:status
// +kubebuilder:resource:shortName=isvc,categories=kubeport
// +kubebuilder:printcolumn:name="Replicas",type=integer,JSONPath=`.status.readyReplicas`
// +kubebuilder:printcolumn:name="Phase",type=string,JSONPath=`.status.phase`
// +kubebuilder:printcolumn:name="URL",type=string,JSONPath=`.status.url`
// +kubebuilder:printcolumn:name="Age",type=date,JSONPath=`.metadata.creationTimestamp`

// InferService is one model serving deployment with staged upgrades.
type InferService struct {
	metav1.TypeMeta   `json:",inline"`
	metav1.ObjectMeta `json:"metadata,omitempty"`

	Spec   InferServiceSpec   `json:"spec,omitempty"`
	Status InferServiceStatus `json:"status,omitempty"`
}

// +kubebuilder:object:root=true

// InferServiceList contains a list of InferService.
type InferServiceList struct {
	metav1.TypeMeta `json:",inline"`
	metav1.ListMeta `json:"metadata,omitempty"`
	Items           []InferService `json:"items"`
}

func init() {
	SchemeBuilder.Register(&InferService{}, &InferServiceList{})
}
