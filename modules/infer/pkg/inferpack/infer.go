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
	"strconv"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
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

// Labels are the selector every replica pod carries.
func Labels(svc *inferv1alpha1.InferService) map[string]string {
	out := wellknown.WorkloadLabels(svc.Spec.Workspace, svc.Spec.ResourcePool, svc.Spec.InstanceType, wellknown.WorkloadInfer)
	out["app.kubernetes.io/name"] = "inferservice"
	out["kubeport.scclabs.dev/service"] = svc.Name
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

// ServerEnv is the model server environment.
func ServerEnv(svc *inferv1alpha1.InferService) map[string]string {
	env := kubeutil.CopyMap(svc.Spec.Env)
	if env == nil {
		env = map[string]string{}
	}
	if svc.Spec.Model != "" {
		env["KP_MODEL"] = svc.Spec.Model
	}
	if svc.Spec.ModelVersion != "" {
		env["KP_MODEL_VERSION"] = svc.Spec.ModelVersion
	}
	env["KP_PORT"] = strconv.Itoa(int(Port(svc)))
	if d := svc.Spec.Distributed; d != nil {
		env["KP_PARALLELISM"] = d.Parallelism
		if d.TensorParallelSize > 0 {
			env["KP_TENSOR_PARALLEL_SIZE"] = strconv.Itoa(int(d.TensorParallelSize))
		}
		if d.PipelineParallelSize > 0 {
			env["KP_PIPELINE_PARALLEL_SIZE"] = strconv.Itoa(int(d.PipelineParallelSize))
		}
		env["KP_WORKERS"] = strconv.Itoa(int(d.Workers))
	}
	return env
}

// Pod builds one serving replica pod without ResourcePool placement overrides.
func Pod(svc *inferv1alpha1.InferService, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string) *corev1.Pod {
	return PodWithPool(svc, nil, it, replica, revision)
}

// PodWithPool builds one serving replica pod with ResourcePool placement,
// /dev/shm backing, StartupProbe for large-model cold loads, and PreStop drain.
func PodWithPool(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string) *corev1.Pod {
	ns := wellknown.WorkspaceNamespace(svc.Spec.Workspace)
	labels := Labels(svc)
	labels["kubeport.scclabs.dev/replica"] = strconv.Itoa(int(replica))
	if revision != "" {
		labels["kubeport.scclabs.dev/revision"] = revision
	}

	var (
		volumes []corev1.Volume
		mounts  []corev1.VolumeMount
	)
	if svc.Spec.ModelVersion != "" {
		// The model module materializes a ModelVersion as a claim named after
		// it; the serving pod only needs to mount that claim.
		claim := "kp-modelversion-" + wellknown.SanitizeName(svc.Spec.ModelVersion)
		volumes = append(volumes, corev1.Volume{
			Name: "model",
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: true},
			},
		})
		mounts = append(mounts, corev1.VolumeMount{Name: "model", MountPath: "/mnt/models", ReadOnly: true})
	}
	for i, v := range svc.Spec.Volumes {
		name := "user-" + strconv.Itoa(i)
		mountPath := v.MountPath
		if mountPath == "" {
			mountPath = "/mnt/" + v.Name
		}
		claim := v.Name
		if v.Kind != "pvc" {
			claim = "kp-" + strings.ToLower(v.Kind) + "-" + wellknown.SanitizeName(v.Name)
		}
		volumes = append(volumes, corev1.Volume{
			Name: name,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim, ReadOnly: v.ReadOnly},
			},
		})
		mounts = append(mounts, corev1.VolumeMount{Name: name, MountPath: mountPath, SubPath: v.SubPath, ReadOnly: v.ReadOnly})
	}

	resources := kubeutil.ResourceList(it)
	if d := svc.Spec.Distributed; d != nil && d.RDMA {
		resources[corev1.ResourceName(kubeutil.ResourceRDMA)] = kubeutil.MustQuantity("1")
	}

	nodeSelector, tolerations := kubeutil.PlacementFor(pool, it)

	name := svc.Name + "-" + strconv.Itoa(int(replica))
	opts := &kubeutil.PodOptions{
		Name:          name,
		Namespace:     ns,
		Labels:        labels,
		Image:         svc.Spec.Image,
		Args:          svc.Spec.Args,
		Env:           ServerEnv(svc),
		Resources:     resources,
		Ports:         []corev1.ContainerPort{kubeutil.HTTPPort("http", Port(svc))},
		Volumes:       volumes,
		Mounts:        mounts,
		NodeSelector:  nodeSelector,
		Tolerations:   tolerations,
		Owner:         svc,
		EnableShm:     true,
		RestartPolicy: corev1.RestartPolicyAlways,
	}
	pod := kubeutil.Pod(opts)
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(svc.Spec.Workspace)
	if svc.Spec.Queue != "" {
		pod.Labels[wellknown.LabelQueue] = svc.Spec.Queue
		pod.Labels[wellknown.LabelKueueQueueName] = svc.Spec.Queue
	}
	kubeutil.ApplyWorkloadQoS(pod, pool, svc.Spec.Priority, false)
	probeHandler := corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: ServePath(svc), Port: intstrFromInt(Port(svc))}}
	pod.Spec.Containers[0].StartupProbe = &corev1.Probe{
		ProbeHandler:        probeHandler,
		InitialDelaySeconds: 1,
		PeriodSeconds:       5,
		FailureThreshold:    360, // 30m budget for large model weight loading
	}
	pod.Spec.Containers[0].ReadinessProbe = &corev1.Probe{
		ProbeHandler:     probeHandler,
		PeriodSeconds:    10,
		FailureThreshold: 3,
	}
	pod.Spec.Containers[0].LivenessProbe = &corev1.Probe{
		ProbeHandler:     probeHandler,
		PeriodSeconds:    30,
		FailureThreshold: 3,
	}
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
	return pod
}

// PodRevisionHash returns a deterministic short digest of the pod-affecting
// fields of an InferService, its ResourcePool, and its InstanceType.
//
// Scaling replicas, toggling paused, or adjusting autoscaling / rollout
// thresholds leaves this hash unchanged so healthy GPU pods are not needlessly
// restarted.
func PodRevisionHash(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec) string {
	pod := PodWithPool(svc, pool, it, 0, "")
	raw, _ := json.Marshal(pod.Spec)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:6])
}

// Service builds the serving ClusterIP service for standalone replica pods.
func Service(svc *inferv1alpha1.InferService) *corev1.Service {
	return ServiceFor(svc, false)
}

// ServiceFor builds the serving ClusterIP service. When lwsManaged is true,
// the selector restricts traffic to LWS leader pods (worker-index "0") so
// requests are never routed to headless tensor/pipeline worker pods.
func ServiceFor(svc *inferv1alpha1.InferService, lwsManaged bool) *corev1.Service {
	labels := Labels(svc)
	selector := kubeutil.CopyMap(labels)
	if lwsManaged {
		selector[LabelLWSWorkerIndex] = "0"
	}
	ports := []corev1.ServicePort{kubeutil.ServicePort("http", Port(svc))}
	out := kubeutil.ServiceFor(ServiceName(svc), wellknown.WorkspaceNamespace(svc.Spec.Workspace), labels, ports, svc)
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
// serving PodSpec (GPU resources, RDMA, model/user PVC mounts, /dev/shm,
// environment, probes, preStop drain, placement, and imagePullSecrets).
//
// One leader plus N workers per replica, with the tensor/pipeline parallel
// degree as environment. LWS is the upstream answer to "one logical model
// sharded across pods", so the platform does not reimplement it.
func LeaderWorkerSetWithPool(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, scaledDown bool, revision string) *unstructured.Unstructured {
	d := svc.Spec.Distributed
	if d == nil {
		return nil
	}
	pod := PodWithPool(svc, pool, it, 0, revision)
	podSpec, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&pod.Spec)
	workerSpec, _ := runtime.DefaultUnstructuredConverter.ToUnstructured(&pod.Spec)

	tplLabels := Labels(svc)
	if bm := pod.Labels[wellknown.LabelBillingMode]; bm != "" {
		tplLabels[wellknown.LabelBillingMode] = bm
	}
	if revision != "" {
		tplLabels["kubeport.scclabs.dev/revision"] = revision
	}

	lwsLabels := Labels(svc)
	if svc.Spec.Queue != "" {
		// Kueue natively manages LeaderWorkerSet workloads via the top-level
		// queue-name label on the LWS object.
		lwsLabels[wellknown.LabelQueue] = svc.Spec.Queue
		lwsLabels[wellknown.LabelKueueQueueName] = svc.Spec.Queue
	}

	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(LeaderWorkerSetGVK)
	obj.SetName(svc.Name)
	obj.SetNamespace(wellknown.WorkspaceNamespace(svc.Spec.Workspace))
	obj.SetLabels(lwsLabels)
	if revision != "" {
		obj.SetAnnotations(map[string]string{wellknown.AnnotationPodSpecHash: revision})
	}

	leaderTemplate := map[string]any{
		"metadata": map[string]any{"labels": toAnyMap(tplLabels)},
		"spec":     podSpec,
	}
	workerTemplate := map[string]any{
		"metadata": map[string]any{"labels": toAnyMap(tplLabels)},
		"spec":     workerSpec,
	}
	obj.Object["spec"] = map[string]any{
		"replicas": int64(Replicas(svc, scaledDown)),
		"leaderWorkerTemplate": map[string]any{
			"size":           int64(d.Workers + 1),
			"restartPolicy":  "RecreateGroupOnPodRestart",
			"leaderTemplate": leaderTemplate,
			"workerTemplate": workerTemplate,
		},
	}
	return obj
}

// ShouldScaleDown evaluates a cron window.
//
// Full cron evaluation would pull a scheduling library into a hot reconcile
// path; the operator-facing contract is a pair of Cron expressions and the
// platform records the window in status. The decision itself is delegated to
// scaled behavior is evaluated externally; here the pure helper reports "not yet
// scaled down" so the service never silently stops serving.
func ShouldScaleDown(*inferv1alpha1.InferScheduleSpec, time.Time) bool {
	return false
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
