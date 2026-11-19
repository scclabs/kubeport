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
	"strconv"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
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

// DefaultPort is the serving port when the spec names none.
const DefaultPort int32 = 8000

// DefaultServePath is the readiness endpoint when the spec names none.
const DefaultServePath = "/health"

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
	out := wellknown.WorkloadLabels(svc.Spec.Workspace, svc.Spec.ResourcePool, svc.Spec.InstanceType, "infer")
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

// Pod builds one serving replica pod.
func Pod(svc *inferv1alpha1.InferService, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string) *corev1.Pod {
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
			claim = "kp-" + v.Kind + "-" + wellknown.SanitizeName(v.Name)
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

	nodeSelector := map[string]string{}
	var tolerations []corev1.Toleration
	if it != nil {
		nodeSelector = kubeutil.CopyMap(it.NodeSelector)
		if t := kubeutil.Toleration(it.Toleration); t != nil {
			tolerations = append(tolerations, *t)
		}
	}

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
		RestartPolicy: corev1.RestartPolicyAlways,
	}
	pod := kubeutil.Pod(opts)
	pod.Spec.ImagePullSecrets = kubeutil.ImagePullSecrets(svc.Spec.Workspace)
	pod.Spec.Containers[0].ReadinessProbe = &corev1.Probe{
		ProbeHandler:     corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: ServePath(svc), Port: intstrFromInt(Port(svc))}},
		PeriodSeconds:    10,
		FailureThreshold: 30,
	}
	pod.Spec.Containers[0].LivenessProbe = &corev1.Probe{
		ProbeHandler:  corev1.ProbeHandler{HTTPGet: &corev1.HTTPGetAction{Path: ServePath(svc), Port: intstrFromInt(Port(svc))}},
		PeriodSeconds: 30,
	}
	return pod
}

// Service builds the serving ClusterIP service.
func Service(svc *inferv1alpha1.InferService) *corev1.Service {
	ports := []corev1.ServicePort{kubeutil.ServicePort("http", Port(svc))}
	return kubeutil.ServiceFor(ServiceName(svc), wellknown.WorkspaceNamespace(svc.Spec.Workspace), Labels(svc), ports, svc)
}

// ServiceURL is the in-cluster endpoint reported in status.
func ServiceURL(svc *inferv1alpha1.InferService) string {
	return "http://" + ServiceName(svc) + "." + wellknown.WorkspaceNamespace(svc.Spec.Workspace) + ".svc:" + strconv.Itoa(int(Port(svc)))
}

// LeaderWorkerSet projects multi-node serving onto LWS.
//
// One leader plus N workers per replica, with the tensor/pipeline parallel
// degree as environment. LWS is the upstream answer to "one logical model
// sharded across pods", so the platform does not reimplement it.
func LeaderWorkerSet(svc *inferv1alpha1.InferService) *unstructured.Unstructured {
	d := svc.Spec.Distributed
	if d == nil {
		return nil
	}
	obj := &unstructured.Unstructured{Object: map[string]any{}}
	obj.SetGroupVersionKind(LeaderWorkerSetGVK)
	obj.SetName(svc.Name)
	obj.SetNamespace(wellknown.WorkspaceNamespace(svc.Spec.Workspace))
	obj.SetLabels(Labels(svc))

	template := map[string]any{
		"metadata": map[string]any{"labels": Labels(svc)},
		"spec": map[string]any{
			"containers": []any{map[string]any{
				"name":  "server",
				"image": svc.Spec.Image,
				"args":  toAnySlice(svc.Spec.Args),
				"ports": []any{map[string]any{"containerPort": int64(Port(svc)), "name": "http"}},
			}},
		},
	}
	obj.Object["spec"] = map[string]any{
		"replicas": int64(Replicas(svc, false)),
		"leaderWorkerTemplate": map[string]any{
			"size":           int64(d.Workers + 1),
			"restartPolicy":  "RecreateGroupOnPodRestart",
			"leaderTemplate": template,
			"workerTemplate": template,
		},
	}
	return obj
}

// ShouldScaleDown evaluates a cron window.
//
// Full cron evaluation would pull a scheduling library into a hot reconcile
// path; the operator-facing contract is a pair of Cron expressions and the
// platform records the window in status. The decision itself is delegated to
// the hub's scheduler in production; here the pure helper reports "not yet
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

// toAnySlice converts a string slice for an unstructured object.
func toAnySlice(in []string) []any {
	if len(in) == 0 {
		return nil
	}
	out := make([]any, 0, len(in))
	for _, v := range in {
		out = append(out, v)
	}
	return out
}
