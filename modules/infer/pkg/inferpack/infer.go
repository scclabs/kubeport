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
	return PodWithVolumes(svc, pool, it, replica, revision, nil)
}

// PodWithVolumes builds one serving replica pod with ResourcePool placement
// and validated SharedVolume policies merged onto mounts.
func PodWithVolumes(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, replica int32, revision string, sharedVolumes map[string]*storagev1alpha1.SharedVolume) *corev1.Pod {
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
		subPath := v.SubPath
		readOnly := v.ReadOnly
		var claim string
		switch v.Kind {
		case "pvc":
			claim = v.Name
		case "sharedVolume":
			claim = "kp-sharedvolume-" + wellknown.SanitizeName(v.Name)
			var sv *storagev1alpha1.SharedVolume
			if sharedVolumes != nil {
				sv = sharedVolumes[v.Name]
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
	kubeutil.ApplyWorkloadQoSWithDefault(pod, pool, svc.Spec.Priority, wellknown.PriorityInferHigh, false)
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
	payload := struct {
		Queue       string         `json:"queue,omitempty"`
		BillingMode string         `json:"billingMode,omitempty"`
		Spec        corev1.PodSpec `json:"spec"`
	}{
		Queue:       pod.Labels[wellknown.LabelKueueQueueName],
		BillingMode: pod.Labels[wellknown.LabelBillingMode],
		Spec:        pod.Spec,
	}
	raw, _ := json.Marshal(payload)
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
	return LeaderWorkerSetWithVolumes(svc, pool, it, scaledDown, revision, nil)
}

// LeaderWorkerSetWithVolumes projects multi-node serving onto LWS with
// validated SharedVolume policies applied to mounts. Headless worker containers
// have leader HTTP probes and serving ports stripped so LWS workers do not fail
// HTTP health checks.
func LeaderWorkerSetWithVolumes(svc *inferv1alpha1.InferService, pool *workspacev1alpha1.ResourcePoolSpec, it *workspacev1alpha1.InstanceTypeSpec, scaledDown bool, revision string, sharedVolumes map[string]*storagev1alpha1.SharedVolume) *unstructured.Unstructured {
	d := svc.Spec.Distributed
	if d == nil {
		return nil
	}
	pod := PodWithVolumes(svc, pool, it, 0, revision, sharedVolumes)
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
