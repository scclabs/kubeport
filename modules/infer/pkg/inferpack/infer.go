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

// Package inferpack is the infer module's pure layer: replica topology, the
// LeaderWorkerSet shape for multi-node serving, autoscaling targets and
// scale-to-zero arithmetic. It holds no client so the shape is unit-testable.
package inferpack

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// LeaderWorkerSetGVK is the upstream LWS object; it is built as unstructured
// so the module still starts on a cluster that has not installed LWS.
var LeaderWorkerSetGVK = schema.GroupVersionKind{Group: "leaderworkerset.x-k8s.io", Version: "v1", Kind: "LeaderWorkerSet"}

// LabelLWSWorkerIndex is stamped by the upstream LeaderWorkerSet controller on
// every pod in a group; index "0" identifies the serving leader pod.
const LabelLWSWorkerIndex = "leaderworkerset.sigs.k8s.io/worker-index"

// DefaultPort is the serving port when the spec names none.
const DefaultPort int32 = 8000

// DefaultServePath is the readiness endpoint when the spec names none.
const DefaultServePath = "/health"

// DefaultDrainSeconds is the preStop sleep duration allowing load balancers
// to remove the pod endpoint before the model server closes active streams.
const DefaultDrainSeconds int32 = 10

// DrainSeconds returns the effective graceful drain window.
func DrainSeconds(svc *inferv1alpha1.InferService) int32 {
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.DrainSeconds > 0 {
		return svc.Spec.Rollout.DrainSeconds
	}
	return DefaultDrainSeconds
}

// Port returns the effective serving port.
func Port(svc *inferv1alpha1.InferService) int32 {
	if svc.Spec.Port > 0 {
		return svc.Spec.Port
	}
	return DefaultPort
}

// ServePath returns the effective readiness path.
func ServePath(svc *inferv1alpha1.InferService) string {
	if svc.Spec.ServePath != "" {
		return svc.Spec.ServePath
	}
	return DefaultServePath
}

// ServiceName is the stable ClusterIP service in front of every replica.
func ServiceName(svc *inferv1alpha1.InferService) string {
	return svc.Name
}

// StableServiceName is the ClusterIP service backing stable-track pods during canary rollouts.
func StableServiceName(svc *inferv1alpha1.InferService) string {
	return svc.Name + "-stable"
}

// CanaryServiceName is the ClusterIP service backing canary-track pods during canary rollouts.
func CanaryServiceName(svc *inferv1alpha1.InferService) string {
	return svc.Name + "-canary"
}

// DisaggregatedMode reports whether P/D disaggregated serving is enabled on svc.
func DisaggregatedMode(svc *inferv1alpha1.InferService) bool {
	return svc != nil && svc.Spec.Distributed != nil && svc.Spec.Distributed.Mode == "disaggregated"
}

// WideEPMode reports whether wide Expert/Data parallelism is configured on svc.
func WideEPMode(svc *inferv1alpha1.InferService) bool {
	return svc != nil && svc.Spec.Distributed != nil && svc.Spec.Distributed.Mode == "wide-ep"
}

// Labels are the selector every replica pod carries.
func Labels(svc *inferv1alpha1.InferService) map[string]string {
	out := wellknown.WorkloadLabels(svc.Spec.Workspace, svc.Spec.ResourcePool, svc.Spec.InstanceType, wellknown.WorkloadInfer)
	out["app.kubernetes.io/name"] = "inferservice"
	out[wellknown.LabelInferService] = svc.Name
	return out
}

// Replicas returns the replica count the platform should currently run.
//
// A schedule that has scaled the service down wins over the spec, because the
// whole point of the window is to release GPUs outside business hours.
func Replicas(svc *inferv1alpha1.InferService, scaledDown bool) int32 {
	if scaledDown {
		return 0
	}
	if svc.Spec.Autoscaling != nil && svc.Spec.Replicas == 0 {
		return svc.Spec.Autoscaling.MinReplicas
	}
	return svc.Spec.Replicas
}

// EffectivePorts returns container ports starting with the primary serving port
// followed by any distinct extra ports declared in spec.ports.
func EffectivePorts(svc *inferv1alpha1.InferService) []corev1.ContainerPort {
	primary := Port(svc)
	out := []corev1.ContainerPort{kubeutil.HTTPPort("http", primary)}
	seenNum := map[int32]bool{primary: true}
	seenName := map[string]bool{"http": true}
	for _, p := range svc.Spec.Ports {
		if p.Port <= 0 || seenNum[p.Port] {
			continue
		}
		name := strings.TrimSpace(p.Name)
		if name == "" || seenName[name] {
			name = "port-" + strconv.Itoa(int(p.Port))
		}
		proto := corev1.ProtocolTCP
		if strings.EqualFold(p.Protocol, string(corev1.ProtocolUDP)) {
			proto = corev1.ProtocolUDP
		}
		seenNum[p.Port] = true
		seenName[name] = true
		out = append(out, corev1.ContainerPort{Name: name, ContainerPort: p.Port, Protocol: proto})
	}
	return out
}

// ServicePorts returns ServicePorts mirroring EffectivePorts.
func ServicePorts(svc *inferv1alpha1.InferService) []corev1.ServicePort {
	cPorts := EffectivePorts(svc)
	out := make([]corev1.ServicePort, 0, len(cPorts))
	for _, cp := range cPorts {
		sp := kubeutil.ServicePort(cp.Name, cp.ContainerPort)
		sp.Protocol = cp.Protocol
		out = append(out, sp)
	}
	return out
}

// MetricsAnnotations returns Prometheus scrape annotations when any entry in
// spec.ports sets metrics=true.
func MetricsAnnotations(svc *inferv1alpha1.InferService) map[string]string {
	for _, p := range svc.Spec.Ports {
		if !p.Metrics || p.Port <= 0 {
			continue
		}
		mPath := strings.TrimSpace(p.MetricsPath)
		if mPath == "" {
			mPath = "/metrics"
		}
		return map[string]string{
			"prometheus.io/scrape": "true",
			"prometheus.io/port":   strconv.Itoa(int(p.Port)),
			"prometheus.io/path":   mPath,
		}
	}
	return nil
}

// ServerEnv is the model server environment.
func ServerEnv(svc *inferv1alpha1.InferService) map[string]string {
	return serverEnvWithOptions(svc, svc.Spec.ModelVersion, "", nil)
}

func serverEnvWithOptions(svc *inferv1alpha1.InferService, resolvedModelVersion, role string, roleSpec *inferv1alpha1.InferDisaggRoleSpec) map[string]string {
	env := kubeutil.CopyMap(svc.Spec.Env)
	if env == nil {
		env = map[string]string{}
	}
	if roleSpec != nil {
		for k, v := range roleSpec.Env {
			env[k] = v
		}
	}
	if svc.Spec.Model != "" {
		env["KP_MODEL"] = svc.Spec.Model
	}
	mv := resolvedModelVersion
	if mv == "" {
		mv = svc.Spec.ModelVersion
	}
	if mv != "" {
		env["KP_MODEL_VERSION"] = mv
	}
	env["KP_PORT"] = strconv.Itoa(int(Port(svc)))
	if d := svc.Spec.Distributed; d != nil {
		mode := d.Mode
		if mode == "" {
			mode = "standard"
		}
		env["KP_DISTRIBUTED_MODE"] = mode
		env["KP_PARALLELISM"] = d.Parallelism
		if d.TensorParallelSize > 0 {
			env["KP_TENSOR_PARALLEL_SIZE"] = strconv.Itoa(int(d.TensorParallelSize))
		}
		if d.PipelineParallelSize > 0 {
			env["KP_PIPELINE_PARALLEL_SIZE"] = strconv.Itoa(int(d.PipelineParallelSize))
		}
		if d.ExpertParallelSize > 0 {
			env["KP_EXPERT_PARALLEL_SIZE"] = strconv.Itoa(int(d.ExpertParallelSize))
		}
		if d.DataParallelSize > 0 {
			env["KP_DATA_PARALLEL_SIZE"] = strconv.Itoa(int(d.DataParallelSize))
		}
		workers := d.Workers
		if roleSpec != nil {
			workers = roleSpec.Workers
			if roleSpec.TensorParallelSize > 0 {
				env["KP_TENSOR_PARALLEL_SIZE"] = strconv.Itoa(int(roleSpec.TensorParallelSize))
			}
			if roleSpec.PipelineParallelSize > 0 {
				env["KP_PIPELINE_PARALLEL_SIZE"] = strconv.Itoa(int(roleSpec.PipelineParallelSize))
			}
		}
		env["KP_WORKERS"] = strconv.Itoa(int(workers))
		if kv := d.KVTransfer; kv != nil {
			backend := kv.Backend
			if backend == "" {
				backend = "nixl"
			}
			env["KP_KV_TRANSFER_BACKEND"] = backend
			for k, v := range kv.ExtraEnv {
				env[k] = v
			}
		}
	}
	if role != "" {
		env["KP_DISAGG_ROLE"] = role
	}
	return env
}

// PodBuildOptions customizes Pod construction for canary, P/D disaggregation,
// resolved catalog ModelVersion, and GeeseFS ObjectMounts.
type PodBuildOptions struct {
	Pool                 *workspacev1alpha1.ResourcePoolSpec
	InstanceType         *workspacev1alpha1.InstanceTypeSpec
	Replica              int32
	Revision             string
	Track                string
	Role                 string
	PodName              string
	RoleSpec             *inferv1alpha1.InferDisaggRoleSpec
	SharedVolumes        map[string]*storagev1alpha1.SharedVolume
	ObjectMounts         []ResolvedObjectMount
	ResolvedModelVersion string
}

// Pod builds one serving replica pod without ResourcePool placement overrides.
func Pod(svc *inferv1alpha1.InferService, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string) *corev1.Pod {
	return PodWithPool(svc, nil, it, replica, revision)
}

// PodWithPool builds one serving replica pod with ResourcePool placement,
// /dev/shm backing, StartupProbe for large-model cold loads, and PreStop drain.
func PodWithPool(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string) *corev1.Pod {
	return PodWithVolumes(svc, pool, it, replica, revision, nil)
}

// PodWithVolumes builds one serving replica pod with ResourcePool placement
// and validated SharedVolume policies merged onto mounts.
func PodWithVolumes(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string, sharedVolumes map[string]*storagev1alpha1.SharedVolume) *corev1.Pod {
	return PodWithOptions(svc, &PodBuildOptions{
		Pool:          pool,
		InstanceType:  it,
		Replica:       replica,
		Revision:      revision,
		SharedVolumes: sharedVolumes,
	})
}

// PodWithOptions builds one serving replica pod applying full container/storage/
// canary/P/D options.
func PodWithOptions(svc *inferv1alpha1.InferService, opts *PodBuildOptions) *corev1.Pod {
	if opts == nil {
		opts = &PodBuildOptions{}
	}
	ns := wellknown.WorkspaceNamespace(svc.Spec.Workspace)
	track := opts.Track
	if track == "" {
		track = "stable"
	}

	labels := Labels(svc)
	labels[wellknown.LabelInferReplica] = strconv.Itoa(int(opts.Replica))
	labels[wellknown.LabelInferServing] = "true"
	labels[wellknown.LabelInferTrack] = track
	if opts.Revision != "" {
		labels[wellknown.LabelInferRevision] = opts.Revision
	}
	if opts.Role != "" {
		labels[wellknown.LabelInferRole] = opts.Role
	}

	var (
		volumes []corev1.Volume
		mounts  []corev1.VolumeMount
	)
	modelVer := opts.ResolvedModelVersion
	if modelVer == "" {
		modelVer = svc.Spec.ModelVersion
	}
	if modelVer != "" {
		claim := "kp-modelversion-" + wellknown.SanitizeName(modelVer)
		volumes = append(volumes, corev1.Volume{
			Name: "model",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: true},
			},
		})
		mounts = append(mounts, corev1.VolumeMount{Name: "model", MountPath: "/mnt/models", ReadOnly: true})
	}
	for i, v := range svc.Spec.Volumes {
		if v.Kind == "objectMount" {
			continue
		}
		name := "user-" + strconv.Itoa(i)
		mountPath := v.MountPath
		if mountPath == "" {
			mountPath = "/mnt/" + v.Name
		}
		subPath := v.SubPath
		readOnly := v.ReadOnly
		var claim string
		switch v.Kind {
		case "pvc":
			claim = v.Name
		case "sharedVolume":
			claim = "kp-sharedvolume-" + wellknown.SanitizeName(v.Name)
			var sv *storagev1alpha1.SharedVolume
			if opts.SharedVolumes != nil {
				sv = opts.SharedVolumes[v.Name]
			}
			mountPath, subPath, readOnly = kubeutil.EffectiveSharedVolumeMount(sv, svc.Spec.Workspace, v.Name, v.MountPath, v.SubPath, v.ReadOnly)
		default:
			claim = "kp-" + strings.ToLower(v.Kind) + "-" + wellknown.SanitizeName(v.Name)
		}
		volumes = append(volumes, corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: readOnly},
			},
		})
		mounts = append(mounts, corev1.VolumeMount{Name: name, MountPath: mountPath, SubPath: subPath, ReadOnly: readOnly})
	}

	resources := kubeutil.ResourceList(opts.InstanceType)
	needRDMA := svc.Spec.Distributed != nil && svc.Spec.Distributed.RDMA
	if opts.RoleSpec != nil && opts.RoleSpec.RDMA {
		needRDMA = true
	}
	if needRDMA {
		resources[corev1.ResourceName(kubeutil.ResourceRDMA)] = kubeutil.MustQuantity("1")
	}

	nodeSelector, tolerations := kubeutil.PlacementFor(opts.Pool, opts.InstanceType)

	podName := opts.PodName
	if podName == "" {
		switch {
		case opts.Role != "":
			podName = svc.Name + "-" + opts.Role + "-" + strconv.Itoa(int(opts.Replica))
		case track == "canary":
			podName = svc.Name + "-canary-" + strconv.Itoa(int(opts.Replica))
		default:
			podName = svc.Name + "-" + strconv.Itoa(int(opts.Replica))
		}
	}

	args := slices.Clone(svc.Spec.Args)
	if opts.RoleSpec != nil && len(opts.RoleSpec.Args) > 0 {
		args = slices.Clone(opts.RoleSpec.Args)
	}

	podOpts := &kubeutil.PodOptions{
		Name:          podName,
		Namespace:     ns,
		Labels:        labels,
		Annotations:   MetricsAnnotations(svc),
		Image:         svc.Spec.Image,
		Command:       slices.Clone(svc.Spec.Command),
		Args:          args,
		Env:           serverEnvWithOptions(svc, modelVer, opts.Role, opts.RoleSpec),
		Resources:     resources,
		Ports:         EffectivePorts(svc),
		Volumes:       volumes,
		Mounts:        mounts,
		NodeSelector:  nodeSelector,
		Tolerations:   tolerations,
		Owner:         svc,
		EnableShm:     true,
		RestartPolicy: corev1.RestartPolicyAlways,
	}
	pod := kubeutil.Pod(podOpts)
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(svc.Spec.Workspace)
	if svc.Spec.Queue != "" {
		pod.Labels[wellknown.LabelQueue] = svc.Spec.Queue
		pod.Labels[wellknown.LabelKueueQueueName] = svc.Spec.Queue
	}
	kubeutil.ApplyWorkloadQoSWithDefault(pod, opts.Pool, svc.Spec.Priority, wellknown.PriorityInferHigh, svc.Spec.AllowPreemptible)
	applyProbes(pod, svc)

	drain := DrainSeconds(svc)
	pod.Spec.Containers[0].Lifecycle = &corev1.Lifecycle{
		PreStop: &corev1.LifecycleHandler{
			Exec: &corev1.ExecAction{
				Command: []string{"/bin/sh", "-c", fmt.Sprintf("sleep %d", drain)},
			},
		},
	}
	grace := int64(drain) + 110
	if grace < 120 {
		grace = 120
	}
	pod.Spec.TerminationGracePeriodSeconds = &grace

	if len(opts.ObjectMounts) > 0 {
		ApplyObjectMounts(pod, opts.ObjectMounts)
	}
	if opts.Role == "decode" {
		attachRoutingSidecar(pod, svc)
	}
	return pod
}

func applyProbes(pod *corev1.Pod, svc *inferv1alpha1.InferService) {
	defPort := Port(svc)
	defPath := ServePath(svc)
	var pSpec *inferv1alpha1.InferProbesSpec
	if svc.Spec.Probes != nil {
		pSpec = svc.Spec.Probes
	}

	var startupCfg, readyCfg, liveCfg *inferv1alpha1.InferProbeSpec
	if pSpec != nil {
		startupCfg = pSpec.Startup
		readyCfg = pSpec.Readiness
		liveCfg = pSpec.Liveness
	}

	pod.Spec.Containers[0].StartupProbe = buildProbe(startupCfg, defPort, defPath, 1, 5, 360)
	pod.Spec.Containers[0].ReadinessProbe = buildProbe(readyCfg, defPort, defPath, 0, 10, 3)
	pod.Spec.Containers[0].LivenessProbe = buildProbe(liveCfg, defPort, defPath, 0, 30, 3)
}

func buildProbe(spec *inferv1alpha1.InferProbeSpec, defPort int32, defPath string, defInit, defPeriod, defFail int32) *corev1.Probe {
	if spec != nil && spec.Disabled {
		return nil
	}
	port := defPort
	path := defPath
	initDelay := defInit
	period := defPeriod
	failThresh := defFail
	var timeout, successThresh int32

	if spec != nil {
		if spec.Port > 0 {
			port = spec.Port
		}
		if spec.Path != "" {
			path = spec.Path
		}
		if spec.InitialDelaySeconds > 0 {
			initDelay = spec.InitialDelaySeconds
		}
		if spec.PeriodSeconds > 0 {
			period = spec.PeriodSeconds
		}
		if spec.FailureThreshold > 0 {
			failThresh = spec.FailureThreshold
		}
		timeout = spec.TimeoutSeconds
		successThresh = spec.SuccessThreshold
	}

	var handler corev1.ProbeHandler
	switch {
	case spec != nil && len(spec.Exec) > 0:
		handler = corev1.ProbeHandler{Exec: &corev1.ExecAction{Command: slices.Clone(spec.Exec)}}
	case spec != nil && spec.TCPSocket:
		handler = corev1.ProbeHandler{TCPSocket: &corev1.TCPSocketAction{Port: intstrFromInt(port)}}
	default:
		handler = corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: path, Port: intstrFromInt(port)}}
	}

	return &corev1.Probe{
		ProbeHandler:        handler,
		InitialDelaySeconds: initDelay,
		PeriodSeconds:       period,
		TimeoutSeconds:      timeout,
		FailureThreshold:    failThresh,
		SuccessThreshold:    successThresh,
	}
}

func attachRoutingSidecar(pod *corev1.Pod, svc *inferv1alpha1.InferService) {
	if pod == nil || svc == nil || svc.Spec.Distributed == nil {
		return
	}
	img := DefaultRoutingSidecarImage
	enginePort := int32(8200)
	backend := "nixl"
	if kv := svc.Spec.Distributed.KVTransfer; kv != nil {
		if strings.TrimSpace(kv.SidecarImage) != "" {
			img = strings.TrimSpace(kv.SidecarImage)
		}
		if kv.EnginePort > 0 {
			enginePort = kv.EnginePort
		}
		if kv.Backend != "" {
			backend = kv.Backend
		}
	}
	restartAlways := corev1.ContainerRestartPolicyAlways
	pod.Spec.InitContainers = append(pod.Spec.InitContainers, corev1.Container{
		Name:            "routing-sidecar",
		Image:           img,
		ImagePullPolicy: corev1.PullIfNotPresent,
		RestartPolicy:   &restartAlways,
		Args: []string{
			"--port=" + strconv.Itoa(int(Port(svc))),
			"--vllm-port=" + strconv.Itoa(int(enginePort)),
			"--kv-connector=" + backend,
		},
		Ports: []corev1.ContainerPort{
			{Name: "proxy", ContainerPort: Port(svc), Protocol: corev1.ProtocolTCP},
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("128Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("500m"),
				corev1.ResourceMemory: resource.MustParse("512Mi"),
			},
		},
	})
}

// PodRevisionHash returns a deterministic short digest of the pod-affecting
// fields of an InferService, its ResourcePool, and its InstanceType.
//
// Scaling replicas, toggling paused, isolating pods, or adjusting autoscaling /
// rollout / schedule / llmRouting settings leaves this hash unchanged so healthy
// GPU pods are not needlessly restarted.
func PodRevisionHash(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec) string {
	return PodRevisionHashWithOptions(svc, pool, it, nil, nil, "")
}

// PodRevisionHashWithOptions computes the template revision digest including
// resolved SharedVolumes, GeeseFS ObjectMounts, and catalog ModelVersion.
func PodRevisionHashWithOptions(
	svc *inferv1alpha1.InferService,
	pool *workspacev1alpha1.ResourcePoolSpec,
	it *workspacev1alpha1.InstanceTypeSpec,
	sharedVolumes map[string]*storagev1alpha1.SharedVolume,
	objectMounts []ResolvedObjectMount,
	resolvedModelVersion string,
) string {
	norm := svc.DeepCopy()
	norm.Spec.Replicas = 1
	norm.Spec.Autoscaling = nil
	norm.Spec.Schedule = nil
	norm.Spec.Rollout = nil
	norm.Spec.Paused = false
	norm.Spec.LLMRouting = nil
	norm.Spec.IsolatedPods = nil
	norm.Spec.DisplayName = ""

	pod := PodWithOptions(norm, &PodBuildOptions{
		Pool:                 pool,
		InstanceType:         it,
		Replica:              0,
		SharedVolumes:        sharedVolumes,
		ObjectMounts:         objectMounts,
		ResolvedModelVersion: resolvedModelVersion,
	})
	payload := struct {
		Queue        string            `json:"queue,omitempty"`
		BillingMode  string            `json:"billingMode,omitempty"`
		ModelVersion string            `json:"modelVersion,omitempty"`
		Annotations  map[string]string `json:"annotations,omitempty"`
		Spec         corev1.PodSpec    `json:"spec"`
	}{
		Queue:        pod.Labels[wellknown.LabelKueueQueueName],
		BillingMode:  pod.Labels[wellknown.LabelBillingMode],
		ModelVersion: resolvedModelVersion,
		Annotations:  pod.Annotations,
		Spec:         pod.Spec,
	}
	raw, _ := json.Marshal(payload)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6])
}

// Service builds the serving ClusterIP service for standalone replica pods.
func Service(svc *inferv1alpha1.InferService) *corev1.Service {
	return ServiceFor(svc, false)
}

// ServiceFor builds the primary serving ClusterIP service selecting healthy
// serving=true pods (LWS leader index "0" when lwsManaged, decode role when
// disaggregated).
func ServiceFor(svc *inferv1alpha1.InferService, lwsManaged bool) *corev1.Service {
	labels := Labels(svc)
	selector := kubeutil.CopyMap(labels)
	selector[wellknown.LabelInferServing] = "true"
	if lwsManaged {
		selector[LabelLWSWorkerIndex] = "0"
	}
	if DisaggregatedMode(svc) {
		selector[wellknown.LabelInferRole] = "decode"
	}
	ports := ServicePorts(svc)
	out := kubeutil.ServiceFor(ServiceName(svc), wellknown.WorkspaceNamespace(svc.Spec.Workspace), labels, ports, svc)
	out.Spec.Selector = selector
	return out
}

// StableServiceFor builds the stable-track ClusterIP service used during Canary rollouts.
func StableServiceFor(svc *inferv1alpha1.InferService, lwsManaged bool) *corev1.Service {
	return trackServiceFor(svc, StableServiceName(svc), "stable", lwsManaged)
}

// CanaryServiceFor builds the canary-track ClusterIP service used during Canary rollouts.
func CanaryServiceFor(svc *inferv1alpha1.InferService, lwsManaged bool) *corev1.Service {
	return trackServiceFor(svc, CanaryServiceName(svc), "canary", lwsManaged)
}

func trackServiceFor(svc *inferv1alpha1.InferService, name, track string, lwsManaged bool) *corev1.Service {
	labels := Labels(svc)
	labels[wellknown.LabelInferTrack] = track
	selector := kubeutil.CopyMap(labels)
	selector[wellknown.LabelInferServing] = "true"
	if lwsManaged {
		selector[LabelLWSWorkerIndex] = "0"
	}
	if DisaggregatedMode(svc) {
		selector[wellknown.LabelInferRole] = "decode"
	}
	ports := ServicePorts(svc)
	out := kubeutil.ServiceFor(name, wellknown.WorkspaceNamespace(svc.Spec.Workspace), labels, ports, svc)
	out.Spec.Selector = selector
	return out
}

// ServiceURL is the in-cluster endpoint reported in status.
func ServiceURL(svc *inferv1alpha1.InferService) string {
	return "http://" + ServiceName(svc) + "." + wellknown.WorkspaceNamespace(svc.Spec.Workspace) + ".svc:" + strconv.Itoa(int(Port(svc)))
}

// LeaderWorkerSet projects multi-node serving onto LWS with default placement.
func LeaderWorkerSet(svc *inferv1alpha1.InferService) *unstructured.Unstructured {
	return LeaderWorkerSetWithPool(svc, nil, nil, false, "")
}

// LeaderWorkerSetWithPool projects multi-node serving onto LWS using the full
// serving PodSpec.
func LeaderWorkerSetWithPool(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, scaledDown bool, revision string) *unstructured.Unstructured {
	return LeaderWorkerSetWithVolumes(svc, pool, it, scaledDown, revision, nil)
}

// LeaderWorkerSetWithVolumes projects multi-node serving onto LWS with
// validated SharedVolume policies applied to mounts.
func LeaderWorkerSetWithVolumes(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, scaledDown bool, revision string, sharedVolumes map[string]*storagev1alpha1.SharedVolume) *unstructured.Unstructured {
	return LeaderWorkerSetWithOptions(svc, &PodBuildOptions{
		Pool:          pool,
		InstanceType:  it,
		Revision:      revision,
		SharedVolumes: sharedVolumes,
	}, scaledDown)
}

// LeaderWorkerSetWithOptions projects standard/wide-ep multi-node serving onto LWS.
// Disaggregated mode uses DisaggregatedLWS per role instead.
func LeaderWorkerSetWithOptions(svc *inferv1alpha1.InferService, opts *PodBuildOptions, scaledDown bool) *unstructured.Unstructured {
	d := svc.Spec.Distributed
	if d == nil || DisaggregatedMode(svc) || d.Workers <= 0 {
		return nil
	}
	return buildLWSObject(svc, svc.Name, d.Workers, Replicas(svc, scaledDown), opts)
}

// DisaggregatedLWS builds a role-scoped LeaderWorkerSet when roleSpec.Workers > 0
// in disaggregated P/D mode.
func DisaggregatedLWS(svc *inferv1alpha1.InferService, role string, roleSpec *inferv1alpha1.InferDisaggRoleSpec, opts *PodBuildOptions, desiredReplicas int32) *unstructured.Unstructured {
	if svc == nil || roleSpec == nil || roleSpec.Workers <= 0 {
		return nil
	}
	roleOpts := &PodBuildOptions{}
	if opts != nil {
		*roleOpts = *opts
	}
	roleOpts.Role = role
	roleOpts.RoleSpec = roleSpec
	return buildLWSObject(svc, svc.Name+"-"+role, roleSpec.Workers, desiredReplicas, roleOpts)
}

func buildLWSObject(svc *inferv1alpha1.InferService, lwsName string, workers, replicas int32, opts *PodBuildOptions) *unstructured.Unstructured {
	if opts == nil {
		opts = &PodBuildOptions{}
	}
	buildOpts := *opts
	buildOpts.Replica = 0
	pod := PodWithOptions(svc, &buildOpts)
	podSpec, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&pod.Spec)
	workerPod := pod.DeepCopy()
	for i := range workerPod.Spec.Containers {
		workerPod.Spec.Containers[i].StartupProbe = nil
		workerPod.Spec.Containers[i].ReadinessProbe = nil
		workerPod.Spec.Containers[i].LivenessProbe = nil
		workerPod.Spec.Containers[i].Ports = nil
	}
	workerSpec, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&workerPod.Spec)

	tplLabels := Labels(svc)
	tplLabels[wellknown.LabelInferServing] = "true"
	tplLabels[wellknown.LabelInferTrack] = "stable"
	if opts.Role != "" {
		tplLabels[wellknown.LabelInferRole] = opts.Role
	}
	if bm := pod.Labels[wellknown.LabelBillingMode]; bm != "" {
		tplLabels[wellknown.LabelBillingMode] = bm
	}
	if opts.Revision != "" {
		tplLabels[wellknown.LabelInferRevision] = opts.Revision
	}

	lwsLabels := Labels(svc)
	if opts.Role != "" {
		lwsLabels[wellknown.LabelInferRole] = opts.Role
	}
	if svc.Spec.Queue != "" {
		lwsLabels[wellknown.LabelQueue] = svc.Spec.Queue
		lwsLabels[wellknown.LabelKueueQueueName] = svc.Spec.Queue
	}

	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(LeaderWorkerSetGVK)
	obj.SetName(lwsName)
	obj.SetNamespace(wellknown.WorkspaceNamespace(svc.Spec.Workspace))
	obj.SetLabels(lwsLabels)
	if opts.Revision != "" {
		obj.SetAnnotations(map[string]string{wellknown.AnnotationPodSpecHash: opts.Revision})
	}

	leaderMeta := map[string]any{"labels": toAnyMap(tplLabels)}
	if len(pod.Annotations) > 0 {
		leaderMeta["annotations"] = toAnyMap(pod.Annotations)
	}
	leaderTemplate := map[string]any{
		"metadata": leaderMeta,
		"spec":     podSpec,
	}
	workerTemplate := map[string]any{
		"metadata": map[string]any{"labels": toAnyMap(tplLabels)},
		"spec":     workerSpec,
	}

	maxUnavail := int32(1)
	if svc.Spec.Rollout != nil && svc.Spec.Rollout.MaxUnavailable > 0 {
		maxUnavail = svc.Spec.Rollout.MaxUnavailable
	}
	specMap := map[string]any{
		"replicas": int64(replicas),
		"rolloutStrategy": map[string]any{
			"type": "RollingUpdate",
			"rollingUpdateConfiguration": map[string]any{
				"maxUnavailable": int64(maxUnavail),
			},
		},
		"leaderWorkerTemplate": map[string]any{
			"size":           int64(workers + 1),
			"restartPolicy":  "RecreateGroupOnPodRestart",
			"leaderTemplate": leaderTemplate,
			"workerTemplate": workerTemplate,
		},
	}
	obj.Object["spec"] = specMap
	return obj
}

// ShouldScaleDown reports whether now falls within the configured scaleDown ->
// scaleUp cron window in sched.Timezone (default UTC).
func ShouldScaleDown(sched *inferv1alpha1.InferScheduleSpec, now time.Time) bool {
	if sched == nil || strings.TrimSpace(sched.ScaleDownCron) == "" || strings.TrimSpace(sched.ScaleUpCron) == "" {
		return false
	}
	down, ok := parseCron(sched.ScaleDownCron)
	if !ok {
		return false
	}
	up, ok := parseCron(sched.ScaleUpCron)
	if !ok {
		return false
	}
	loc := time.UTC
	if sched.Timezone != "" {
		if loaded, err := time.LoadLocation(sched.Timezone); err == nil {
			loc = loaded
		}
	}
	cur := now.In(loc).Truncate(time.Minute)
	const maxLookbackMinutes = 7 * 24 * 60
	for offset := 0; offset <= maxLookbackMinutes; offset++ {
		t := cur.Add(-time.Duration(offset) * time.Minute)
		downHit := down.matches(t)
		upHit := up.matches(t)
		if downHit && !upHit {
			return true
		}
		if upHit && !downHit {
			return false
		}
	}
	return false
}

type cronExpr struct {
	min   map[int]bool
	hour  map[int]bool
	dom   map[int]bool
	month map[int]bool
	dow   map[int]bool
}

func (c cronExpr) matches(t time.Time) bool {
	return c.min[t.Minute()] &&
		c.hour[t.Hour()] &&
		c.dom[t.Day()] &&
		c.month[int(t.Month())] &&
		c.dow[int(t.Weekday())]
}

func parseCron(expr string) (cronExpr, bool) {
	fields := strings.Fields(expr)
	if len(fields) != 5 {
		return cronExpr{}, false
	}
	minSet, ok := parseCronField(fields[0], 0, 59, false)
	if !ok {
		return cronExpr{}, false
	}
	hourSet, ok := parseCronField(fields[1], 0, 23, false)
	if !ok {
		return cronExpr{}, false
	}
	domSet, ok := parseCronField(fields[2], 1, 31, false)
	if !ok {
		return cronExpr{}, false
	}
	monthSet, ok := parseCronField(fields[3], 1, 12, false)
	if !ok {
		return cronExpr{}, false
	}
	dowSet, ok := parseCronField(fields[4], 0, 6, true)
	if !ok {
		return cronExpr{}, false
	}
	return cronExpr{min: minSet, hour: hourSet, dom: domSet, month: monthSet, dow: dowSet}, true
}

func parseCronField(field string, minVal, maxVal int, isDOW bool) (map[int]bool, bool) {
	out := make(map[int]bool)
	for _, part := range strings.Split(field, ",") {
		base, stepStr, hasStep := strings.Cut(part, "/")
		step := 1
		if hasStep {
			n, err := strconv.Atoi(stepStr)
			if err != nil || n <= 0 {
				return nil, false
			}
			step = n
		}
		start, end := minVal, maxVal
		if base != "*" {
			if aStr, bStr, isRange := strings.Cut(base, "-"); isRange {
				a, errA := strconv.Atoi(aStr)
				b, errB := strconv.Atoi(bStr)
				if errA != nil || errB != nil || a > b {
					return nil, false
				}
				start, end = a, b
			} else {
				v, err := strconv.Atoi(base)
				if err != nil {
					return nil, false
				}
				start, end = v, v
			}
		}
		for v := start; v <= end; v += step {
			val := v
			if isDOW && val == 7 {
				val = 0
			}
			if val < minVal || val > maxVal {
				return nil, false
			}
			out[val] = true
		}
	}
	return out, len(out) > 0
}

// Phase projects replica readiness onto the serving lifecycle.
func Phase(desired, ready, total int32) string {
	switch {
	case desired == 0:
		return wellknown.PhaseStopped
	case total == 0:
		return "Deploying"
	case ready == desired:
		return wellknown.PhaseRunning
	case ready > 0:
		return "Degraded"
	default:
		return "Deploying"
	}
}

func intstrFromInt(v int32) intstr.IntOrString { return intstr.FromInt32(v) }

func toAnyMap(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
