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
	// Command overrides the container image entrypoint.
	// +optional
	Command []string `json:"command,omitempty"`
	// Args are server arguments, e.g. --max-model-len 32768.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env is the server environment.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// Port is the primary serving port.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +kubebuilder:default=8000
	// +optional
	Port int32 `json:"port,omitempty"`
	// Ports declares additional container/service ports (and optional Prometheus
	// scrape annotations when a port has metrics=true).
	// +optional
	Ports []InferPort `json:"ports,omitempty"`
	// ServePath is the default HTTP health/ready path.
	// +kubebuilder:default=/health
	// +optional
	ServePath string `json:"servePath,omitempty"`
	// Probes customizes startup, readiness, and liveness probes.
	// +optional
	Probes *InferProbesSpec `json:"probes,omitempty"`
	// AllowPreemptible opts this InferService into Spot/preemptible resource pools.
	// +optional
	AllowPreemptible bool `json:"allowPreemptible,omitempty"`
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
	// LLMRouting enables optional LLM-aware semantic routing via GAIE InferencePool + EPP.
	// +optional
	LLMRouting *InferLLMRoutingSpec `json:"llmRouting,omitempty"`
	// IsolatedPods lists pod names temporarily cordoned out of serving Services
	// (serving=false) without restarting pods; managed via :isolateInstance / :unisolateInstance.
	// +optional
	IsolatedPods []string `json:"isolatedPods,omitempty"`
	// Volumes mounts model versions, shared volumes or object stores.
	// +optional
	Volumes []InferVolume `json:"volumes,omitempty"`
}

// InferPort declares an additional serving or metrics port on the container and Service.
type InferPort struct {
	// Name is the port name (unique within the pod/service).
	// +kubebuilder:validation:MinLength=1
	Name string `json:"name"`
	// Port is the TCP/UDP port number.
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	Port int32 `json:"port"`
	// Protocol is TCP | UDP (defaults to TCP).
	// +kubebuilder:validation:Enum=TCP;UDP
	// +kubebuilder:default=TCP
	// +optional
	Protocol string `json:"protocol,omitempty"`
	// Metrics marks this port as the Prometheus scrape endpoint.
	// +optional
	Metrics bool `json:"metrics,omitempty"`
	// MetricsPath sets the Prometheus scrape path (defaults to "/metrics").
	// +optional
	MetricsPath string `json:"metricsPath,omitempty"`
}

// InferProbesSpec configures startup, readiness, and liveness probes.
type InferProbesSpec struct {
	// Startup overrides the default cold-load startup probe.
	// +optional
	Startup *InferProbeSpec `json:"startup,omitempty"`
	// Readiness overrides the default readiness probe.
	// +optional
	Readiness *InferProbeSpec `json:"readiness,omitempty"`
	// Liveness overrides the default liveness probe.
	// +optional
	Liveness *InferProbeSpec `json:"liveness,omitempty"`
}

// InferProbeSpec configures one Kubernetes container probe.
type InferProbeSpec struct {
	// Path is the HTTPGet path (defaults to spec.servePath).
	// +optional
	Path string `json:"path,omitempty"`
	// Port overrides the probe target port (defaults to spec.port).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	Port int32 `json:"port,omitempty"`
	// Exec runs a command instead of HTTPGet when non-empty.
	// +optional
	Exec []string `json:"exec,omitempty"`
	// TCPSocket probes a TCP port instead of HTTPGet when true.
	// +optional
	TCPSocket bool `json:"tcpSocket,omitempty"`
	// InitialDelaySeconds delays the first probe execution.
	// +kubebuilder:validation:Minimum=0
	// +optional
	InitialDelaySeconds int32 `json:"initialDelaySeconds,omitempty"`
	// PeriodSeconds sets the probe interval.
	// +kubebuilder:validation:Minimum=1
	// +optional
	PeriodSeconds int32 `json:"periodSeconds,omitempty"`
	// TimeoutSeconds sets the probe timeout.
	// +kubebuilder:validation:Minimum=1
	// +optional
	TimeoutSeconds int32 `json:"timeoutSeconds,omitempty"`
	// FailureThreshold sets consecutive failures before unhealthy.
	// +kubebuilder:validation:Minimum=1
	// +optional
	FailureThreshold int32 `json:"failureThreshold,omitempty"`
	// SuccessThreshold sets consecutive successes before healthy.
	// +kubebuilder:validation:Minimum=1
	// +optional
	SuccessThreshold int32 `json:"successThreshold,omitempty"`
	// Disabled omits this probe when true.
	// +optional
	Disabled bool `json:"disabled,omitempty"`
}

// InferLLMRoutingSpec opts the service into Gateway API Inference Extension (GAIE)
// semantic scheduling via an InferencePool and Endpoint Picker (EPP).
type InferLLMRoutingSpec struct {
	// Enabled activates InferencePool + EPP reconciliation when GAIE CRDs exist.
	Enabled bool `json:"enabled"`
	// ModelName sets the logical model name advertised to EPP (defaults to spec.model or service name).
	// +optional
	ModelName string `json:"modelName,omitempty"`
	// EPPImage overrides the default llm-d / GAIE Endpoint Picker container image.
	// +optional
	EPPImage string `json:"eppImage,omitempty"`
	// PrefixCacheAware enables prefix-cache affinity hints on EPP.
	// +optional
	PrefixCacheAware bool `json:"prefixCacheAware,omitempty"`
	// KVCacheAware enables KV-cache utilization weighting on EPP.
	// +optional
	KVCacheAware bool `json:"kvCacheAware,omitempty"`
	// QueueAware enables waiting-queue depth awareness on EPP.
	// +optional
	QueueAware bool `json:"queueAware,omitempty"`
	// TargetPort overrides the backend pod port tracked by InferencePool (defaults to spec.port).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	TargetPort int32 `json:"targetPort,omitempty"`
	// MaxLoRAs configures max LoRA adapters considered by prefix/LoRA-aware EPP.
	// +kubebuilder:validation:Minimum=0
	// +optional
	MaxLoRAs int32 `json:"maxLoRAs,omitempty"`
}

// DistributedInferenceSpec configures multi-node, P/D-disaggregated, or wide-EP serving.
type DistributedInferenceSpec struct {
	// Workers is the number of workers per replica (LeaderWorkerSet size - 1).
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	Workers int32 `json:"workers"`
	// Mode is standard | disaggregated | wide-ep (defaults to standard).
	// +kubebuilder:validation:Enum=standard;disaggregated;wide-ep
	// +kubebuilder:default=standard
	// +optional
	Mode string `json:"mode,omitempty"`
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
	// ExpertParallelSize is the EP degree for wide-ep MoE serving.
	// +optional
	ExpertParallelSize int32 `json:"expertParallelSize,omitempty"`
	// DataParallelSize is the DP degree for wide-ep MoE serving.
	// +optional
	DataParallelSize int32 `json:"dataParallelSize,omitempty"`
	// RDMA requests RDMA devices for KV-cache transfer.
	// +optional
	RDMA bool `json:"rdma,omitempty"`
	// Prefill defines the prefill pool in disaggregated P/D mode.
	// +optional
	Prefill *InferDisaggRoleSpec `json:"prefill,omitempty"`
	// Decode defines the decode pool in disaggregated P/D mode.
	// +optional
	Decode *InferDisaggRoleSpec `json:"decode,omitempty"`
	// KVTransfer configures P/D KV-cache transfer and the decode routing sidecar.
	// +optional
	KVTransfer *InferKVTransferSpec `json:"kvTransfer,omitempty"`
}

// InferDisaggRoleSpec configures one role (prefill or decode) in disaggregated serving.
type InferDisaggRoleSpec struct {
	// Replicas is the replica count for this role.
	// +kubebuilder:default=1
	// +kubebuilder:validation:Minimum=0
	Replicas int32 `json:"replicas,omitempty"`
	// Workers is additional LWS worker pods per role replica (0 means single-pod replica).
	// +kubebuilder:validation:Minimum=0
	// +optional
	Workers int32 `json:"workers,omitempty"`
	// InstanceType optionally overrides spec.instanceType for heterogeneous P/D hardware.
	// +optional
	InstanceType string `json:"instanceType,omitempty"`
	// ResourcePool optionally overrides spec.resourcePool for this role.
	// +optional
	ResourcePool string `json:"resourcePool,omitempty"`
	// Args overrides server args for this role when non-empty.
	// +optional
	Args []string `json:"args,omitempty"`
	// Env merges role-specific environment variables.
	// +optional
	Env map[string]string `json:"env,omitempty"`
	// TensorParallelSize overrides TP degree for this role.
	// +optional
	TensorParallelSize int32 `json:"tensorParallelSize,omitempty"`
	// PipelineParallelSize overrides PP degree for this role.
	// +optional
	PipelineParallelSize int32 `json:"pipelineParallelSize,omitempty"`
	// RDMA requests RDMA for this role (or inherits distributed.rdma).
	// +optional
	RDMA bool `json:"rdma,omitempty"`
}

// InferKVTransferSpec configures KV-cache transfer between prefill and decode pools.
type InferKVTransferSpec struct {
	// Backend is nixl | mooncake | lmcache (defaults to nixl).
	// +kubebuilder:validation:Enum=nixl;mooncake;lmcache
	// +kubebuilder:default=nixl
	// +optional
	Backend string `json:"backend,omitempty"`
	// SidecarImage overrides the routing sidecar image attached to decode pods.
	// +optional
	SidecarImage string `json:"sidecarImage,omitempty"`
	// EnginePort is the local inference engine port behind the decode routing sidecar (defaults to 8200).
	// +kubebuilder:validation:Minimum=1
	// +kubebuilder:validation:Maximum=65535
	// +optional
	EnginePort int32 `json:"enginePort,omitempty"`
	// ExtraEnv injects backend-specific environment variables into both prefill and decode pods.
	// +optional
	ExtraEnv map[string]string `json:"extraEnv,omitempty"`
}

// InferAutoscalingSpec is the HPA/KEDA-equivalent contract.
type InferAutoscalingSpec struct {
	// MinReplicas / MaxReplicas bound the replica range.
	// +kubebuilder:validation:Minimum=0
	MinReplicas int32 `json:"minReplicas"`
	// +kubebuilder:validation:Minimum=1
	MaxReplicas int32 `json:"maxReplicas"`
	// Metric is qps | gpu-cache | queue-depth | cpu | memory | custom.
	// +kubebuilder:validation:Enum=qps;gpu-cache;queue-depth;cpu;memory;custom
	// +kubebuilder:default=queue-depth
	Metric string `json:"metric,omitempty"`
	// Target is the metric target, e.g. "5" QPS per replica.
	// +optional
	Target string `json:"target,omitempty"`
	// Backend selects auto | keda | hpa (defaults to auto).
	// +kubebuilder:validation:Enum=auto;keda;hpa
	// +kubebuilder:default=auto
	// +optional
	Backend string `json:"backend,omitempty"`
	// PrometheusAddress overrides the Prometheus server URL used by KEDA triggers.
	// +optional
	PrometheusAddress string `json:"prometheusAddress,omitempty"`
	// CustomQuery sets the PromQL query when metric=custom.
	// +optional
	CustomQuery string `json:"customQuery,omitempty"`
	// CooldownSeconds sets the KEDA scale-to-zero / cooldown period.
	// +kubebuilder:validation:Minimum=0
	// +optional
	CooldownSeconds int32 `json:"cooldownSeconds,omitempty"`
	// PollingIntervalSeconds sets how often KEDA polls metrics.
	// +kubebuilder:validation:Minimum=0
	// +optional
	PollingIntervalSeconds int32 `json:"pollingIntervalSeconds,omitempty"`
	// ScaleUpStabilizationSeconds configures HPA behavior stabilization window on scale-up.
	// +kubebuilder:validation:Minimum=0
	// +optional
	ScaleUpStabilizationSeconds int32 `json:"scaleUpStabilizationSeconds,omitempty"`
	// ScaleDownStabilizationSeconds configures HPA behavior stabilization window on scale-down.
	// +kubebuilder:validation:Minimum=0
	// +optional
	ScaleDownStabilizationSeconds int32 `json:"scaleDownStabilizationSeconds,omitempty"`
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
	// CanaryTrafficPercent records the declarative canary traffic weight exposed
	// in status (traffic splitting on a shared Service stays equal by pod count
	// unless an L7 HTTPRoute / GatewayRoute splits weights).
	// +kubebuilder:validation:Minimum=0
	// +kubebuilder:validation:Maximum=100
	// +optional
	CanaryTrafficPercent int32 `json:"canaryTrafficPercent,omitempty"`
	// RevisionHistoryLimit bounds retained ControllerRevisions (defaults to 10).
	// +kubebuilder:validation:Minimum=1
	// +optional
	RevisionHistoryLimit *int32 `json:"revisionHistoryLimit,omitempty"`
	// BatchSize bounds replicas updated per ManualBatch step before pausing (defaults to maxUnavailable or 1).
	// +kubebuilder:validation:Minimum=0
	// +optional
	BatchSize int32 `json:"batchSize,omitempty"`
}

// InferVolume mounts storage into serving replicas.
type InferVolume struct {
	// Kind is modelVersion | sharedVolume | cloudDisk | pvc | objectMount.
	// +kubebuilder:validation:Enum=modelVersion;sharedVolume;cloudDisk;pvc;objectMount
	Kind string `json:"kind"`
	// Name is the referenced object.
	Name string `json:"name"`
	// MountPath overrides the conventional mount path. For kind=objectMount,
	// KP_OBJECT_MOUNT_<NAME> always exposes the mounted staging path, while
	// creating the mountPath symlink inside the container requires spec.command.
	// +optional
	MountPath string `json:"mountPath,omitempty"`
	// +optional
	SubPath string `json:"subPath,omitempty"`
	// +optional
	ReadOnly bool `json:"readOnly,omitempty"`
}

// InferRevisionSummary records one ControllerRevision snapshot retained in status.
type InferRevisionSummary struct {
	// Revision is the pod-spec hash key for this revision.
	Revision string `json:"revision"`
	// Number is the monotonic ControllerRevision number.
	Number int64 `json:"number"`
	// Image is the model server image captured in this revision.
	// +optional
	Image string `json:"image,omitempty"`
	// ModelVersion is the resolved model version captured in this revision.
	// +optional
	ModelVersion string `json:"modelVersion,omitempty"`
	// CreatedAt is when this revision was first recorded.
	// +optional
	CreatedAt metav1.Time `json:"createdAt,omitempty"`
}

// InferServiceStatus is the serving lifecycle and endpoints.
type InferServiceStatus struct {
	// Phase is Deploying | Running | Degraded | Stopped | Failed | Paused.
	// +optional
	Phase string `json:"phase,omitempty"`
	// URL is the public service endpoint.
	// +optional
	URL string `json:"url,omitempty"`
	// Selector is the label selector string advertised to /scale subresource clients.
	// +optional
	Selector string `json:"selector,omitempty"`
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
	// RolloutState reports Idle | Canary | Rolling | Paused.
	// +optional
	RolloutState string `json:"rolloutState,omitempty"`
	// CanaryReplicas / CanaryReadyReplicas / CanaryTrafficPercent report active canary capacity.
	// +optional
	CanaryReplicas int32 `json:"canaryReplicas,omitempty"`
	// +optional
	CanaryReadyReplicas int32 `json:"canaryReadyReplicas,omitempty"`
	// +optional
	CanaryTrafficPercent int32 `json:"canaryTrafficPercent,omitempty"`
	// StableService / CanaryService name the split Services when Canary rollout is active.
	// +optional
	StableService string `json:"stableService,omitempty"`
	// +optional
	CanaryService string `json:"canaryService,omitempty"`
	// ResolvedModelVersion records the ModelVersion auto-resolved from spec.model.
	// +optional
	ResolvedModelVersion string `json:"resolvedModelVersion,omitempty"`
	// Revisions lists retained ControllerRevision snapshots newest first.
	// +optional
	Revisions []InferRevisionSummary `json:"revisions,omitempty"`
	// AutoscalerBackend reports keda | hpa | unavailable.
	// +optional
	AutoscalerBackend string `json:"autoscalerBackend,omitempty"`
	// InferencePoolName / EPPServiceName report GAIE llm-d objects when enabled.
	// +optional
	InferencePoolName string `json:"inferencePoolName,omitempty"`
	// +optional
	EPPServiceName string `json:"eppServiceName,omitempty"`
	// IsolatedReplicas counts pods currently marked serving=false via isolatedPods.
	// +optional
	IsolatedReplicas int32 `json:"isolatedReplicas,omitempty"`
	// PrefillReadyReplicas / DecodeReadyReplicas report disaggregated P/D pool readiness.
	// +optional
	PrefillReadyReplicas int32 `json:"prefillReadyReplicas,omitempty"`
	// +optional
	DecodeReadyReplicas int32 `json:"decodeReadyReplicas,omitempty"`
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
// +kubebuilder:subresource:scale:specpath=.spec.replicas,statuspath=.status.readyReplicas,selectorpath=.status.selector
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
