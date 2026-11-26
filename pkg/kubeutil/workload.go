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

package kubeutil

import (
	"fmt"
	"sort"
	"sync"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/controller-runtime/pkg/client/apiutil"

	apischeme "github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/apis/wellknown"
)

// PodOptions is the module-agnostic description of one runner pod.
//
// devbox, train, infer, rl and sandbox all need the same fields arranged
// slightly differently; keeping the assembly here means a change to (say) the
// SSH key mount or the image pull secret is made once rather than five times.
type PodOptions struct {
	// Name / Namespace identify the pod.
	Name      string
	Namespace string
	// Labels are attached to the pod and used as its selector prefix.
	Labels map[string]string
	// Annotations are copied verbatim.
	Annotations map[string]string

	// Image is the container image.
	Image string
	// Command / Args override and append the image entrypoint.
	Command []string
	Args    []string
	// Env is rendered as sorted KEY=value pairs.
	Env map[string]string
	// EnvFrom pulls additional variables from config maps / secrets.
	EnvFrom []corev1.EnvFromSource

	// Resources are both the request and the limit map of the container.
	Resources corev1.ResourceList
	// Ports are the declared container ports.
	Ports []corev1.ContainerPort
	// Volumes / Mounts are paired by name; callers build both.
	Volumes []corev1.Volume
	Mounts  []corev1.VolumeMount
	// InitContainers run before the primary container.
	InitContainers []corev1.Container

	// ServiceAccount runs the pod (empty uses the namespace default).
	ServiceAccount string
	// NodeSelector / Tolerations / Affinity steer scheduling.
	NodeSelector map[string]string
	Tolerations  []corev1.Toleration
	Affinity     *corev1.Affinity
	// RuntimeClassName selects gVisor / Kata for sandbox workloads.
	RuntimeClassName *string
	// PriorityClassName orders preemption among workloads.
	PriorityClassName string
	// Hostname / Subdomain set stable headless DNS identity (e.g. {job}-0.{job}-master.{ns}.svc).
	Hostname  string
	Subdomain string
	// EnableShm mounts a memory-backed EmptyDir at /dev/shm so PyTorch
	// DataLoader, NCCL intra-node SHM, and vLLM IPC never hit the 64MiB default ceiling.
	EnableShm bool
	// ShmSizeLimit bounds /dev/shm; when nil and EnableShm is true, defaults to 50% of memory request.
	ShmSizeLimit *resource.Quantity
	// HostNetwork / HostPID relax isolation for RDMA and legacy MPI runs.
	HostNetwork bool
	HostPID     bool
	// ShareProcessNamespace lets the commit sidecar see the app process.
	ShareProcessNamespace bool
	// TerminationGracePeriodSeconds bounds shutdown.
	TerminationGracePeriodSeconds *int64
	// Owner wires the controller reference.
	Owner metav1.Object
	// RestartPolicy defaults to Never: a runner pod is a job, not a service.
	RestartPolicy corev1.RestartPolicy
}

// ShmSizeForMemory returns 50% of the memory quantity for /dev/shm, with a
// 64MiB floor when mem is positive, or nil if mem is zero.
func ShmSizeForMemory(mem resource.Quantity) *resource.Quantity {
	bytes := mem.Value()
	if bytes <= 0 {
		return nil
	}
	half := bytes / 2
	const minShm int64 = 64 << 20
	if half < minShm {
		half = minShm
	}
	return resource.NewQuantity(half, resource.BinarySI)
}

// Pod builds a single-container pod from opts.
func Pod(opts *PodOptions) *corev1.Pod {
	labels := opts.Labels
	if labels == nil {
		labels = map[string]string{}
	}
	restart := opts.RestartPolicy
	if restart == "" {
		restart = corev1.RestartPolicyNever
	}
	share := opts.ShareProcessNamespace

	volumes := append([]corev1.Volume(nil), opts.Volumes...)
	mounts := append([]corev1.VolumeMount(nil), opts.Mounts...)
	if opts.EnableShm {
		limit := opts.ShmSizeLimit
		if limit == nil {
			if mem, ok := opts.Resources[corev1.ResourceMemory]; ok {
				limit = ShmSizeForMemory(mem)
			}
		}
		volumes = append(volumes, corev1.Volume{
			Name: "dshm",
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					Medium:    corev1.StorageMediumMemory,
					SizeLimit: limit,
				},
			},
		})
		mounts = append(mounts, corev1.VolumeMount{
			Name:      "dshm",
			MountPath: "/dev/shm",
		})
	}

	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        opts.Name,
			Namespace:   opts.Namespace,
			Labels:      labels,
			Annotations: opts.Annotations,
		},
		Spec: corev1.PodSpec{
			RestartPolicy:                 restart,
			Hostname:                      opts.Hostname,
			Subdomain:                     opts.Subdomain,
			ServiceAccountName:            opts.ServiceAccount,
			NodeSelector:                  opts.NodeSelector,
			Tolerations:                   opts.Tolerations,
			Affinity:                      opts.Affinity,
			RuntimeClassName:              opts.RuntimeClassName,
			PriorityClassName:             opts.PriorityClassName,
			HostNetwork:                   opts.HostNetwork,
			HostPID:                       opts.HostPID,
			ShareProcessNamespace:         &share,
			TerminationGracePeriodSeconds: opts.TerminationGracePeriodSeconds,
			Volumes:                       volumes,
			InitContainers:                opts.InitContainers,
			Containers: []corev1.Container{{
				Name:            "main",
				Image:           opts.Image,
				Command:         opts.Command,
				Args:            opts.Args,
				Env:             EnvVars(opts.Env),
				EnvFrom:         opts.EnvFrom,
				Resources:       corev1.ResourceRequirements{Limits: opts.Resources, Requests: opts.Resources},
				Ports:           opts.Ports,
				VolumeMounts:    mounts,
				ImagePullPolicy: corev1.PullIfNotPresent,
			}},
		},
	}
	if opts.HostNetwork {
		pod.Spec.DNSPolicy = corev1.DNSClusterFirstWithHostNet
	}
	if opts.Owner != nil {
		pod.OwnerReferences = []metav1.OwnerReference{OwnerRef(opts.Owner)}
	}
	return pod
}

// EnvVars converts a map into deterministically ordered env vars.
//
// Ordering matters: an unstable env order makes every reconcile produce a
// different pod spec, which turns a no-op into a rolling restart.
func EnvVars(env map[string]string) []corev1.EnvVar {
	if len(env) == 0 {
		return nil
	}
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]corev1.EnvVar, 0, len(keys))
	for _, k := range keys {
		out = append(out, corev1.EnvVar{Name: k, Value: env[k]})
	}
	return out
}

// OwnerRef builds the controller owner reference for an object.
//
// The GVK is resolved through the platform scheme rather than read from
// TypeMeta: controller-runtime clears TypeMeta on objects it decodes, so a
// TypeMeta-based owner reference silently produces an empty apiVersion.
func OwnerRef(owner metav1.Object) metav1.OwnerReference {
	isController := true
	ref := metav1.OwnerReference{
		Name:       owner.GetName(),
		UID:        owner.GetUID(),
		Controller: &isController,
	}
	if obj, ok := owner.(runtime.Object); ok {
		if gvk, err := apiutil.GVKForObject(obj, platformScheme()); err == nil {
			ref.APIVersion, ref.Kind = gvk.GroupVersion().String(), gvk.Kind
		}
	}
	return ref
}

// GVKOf resolves the group/version/kind of a typed platform object.
func GVKOf(obj runtime.Object) (schema.GroupVersionKind, error) {
	return apiutil.GVKForObject(obj, platformScheme())
}

// platformScheme is the scheme OwnerRef and GVKOf resolve against.
//
// It cannot be client-go's global scheme: the owners these helpers receive are
// kubeport kinds (*workspacev1alpha1.Workspace, *devboxv1alpha1.DevBox, ...)
// and the global scheme has never heard of them. Asking it returns an error,
// OwnerRef swallows that and hands back an empty apiVersion and kind, and the
// API server rejects the create with "ownerReferences[0].apiVersion: Required"
// — a failure that points at the Namespace rather than at the reference.
//
// Registered once, on first use, from the two groups every owner can belong
// to; a second registration of the same type is a no-op for the rest of the
// process.
var platformSchemeOnce sync.Once

var platformSchemeCache *runtime.Scheme

func platformScheme() *runtime.Scheme {
	platformSchemeOnce.Do(func() {
		s := runtime.NewScheme()
		// Client-go's global scheme is already fully populated and is not
		// owned by this package, so adopting it is safe — but registering the
		// core groups into a private copy is cheaper to reason about.
		if err := clientgoscheme.AddToScheme(s); err != nil {
			panic(fmt.Sprintf("kubeutil: register built-in kinds: %v", err))
		}
		if err := apischeme.AddToScheme(s); err != nil {
			panic(fmt.Sprintf("kubeutil: register platform kinds: %v", err))
		}
		platformSchemeCache = s
	})
	return platformSchemeCache
}

// EnvFromSecret turns a secret name into an envFrom source.
func EnvFromSecret(name string) corev1.EnvFromSource {
	return corev1.EnvFromSource{
		SecretRef: &corev1.SecretEnvSource{
			LocalObjectReference: corev1.LocalObjectReference{Name: name},
		},
	}
}

// SecretVolume mounts a secret at path.
func SecretVolume(name, secretName, mountPath string) (corev1.Volume, corev1.VolumeMount) {
	vol := corev1.Volume{
		Name: name,
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{SecretName: secretName},
		},
	}
	return vol, corev1.VolumeMount{Name: name, MountPath: mountPath, ReadOnly: true}
}

// HTTPPort builds a named TCP container port.
func HTTPPort(name string, port int32) corev1.ContainerPort {
	return corev1.ContainerPort{Name: name, ContainerPort: port, Protocol: corev1.ProtocolTCP}
}

// ServiceFor builds a ClusterIP service selecting the given labels.
func ServiceFor(name, namespace string, selector map[string]string, ports []corev1.ServicePort, owner metav1.Object) *corev1.Service {
	svc := &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: selector},
		Spec: corev1.ServiceSpec{
			Selector: selector,
			Ports:    ports,
		},
	}
	if owner != nil {
		svc.OwnerReferences = []metav1.OwnerReference{OwnerRef(owner)}
	}
	return svc
}

// ServicePort builds a named TCP service port targeting a container port.
func ServicePort(name string, port int32) corev1.ServicePort {
	return corev1.ServicePort{
		Name:       name,
		Port:       port,
		TargetPort: intstr.FromInt32(port),
		Protocol:   corev1.ProtocolTCP,
	}
}

// SSHKeyVolume mounts the workspace authorized_keys secret read-only.
func SSHKeyVolume(secretName string) (corev1.Volume, corev1.VolumeMount) {
	vol := corev1.Volume{
		Name: "authorized-keys",
		VolumeSource: corev1.VolumeSource{
			Secret: &corev1.SecretVolumeSource{
				SecretName: secretName,
				Optional:   ptrTo(true),
			},
		},
	}
	mount := corev1.VolumeMount{
		Name:      "authorized-keys",
		MountPath: "/etc/kubeport/ssh",
		ReadOnly:  true,
	}
	return vol, mount
}

// ImagePullSecrets returns the tenant pull secret reference for a workspace.
func ImagePullSecrets(workspace string) []corev1.LocalObjectReference {
	if workspace == "" {
		return nil
	}
	return []corev1.LocalObjectReference{{Name: wellknown.ImagePullSecretRef(workspace)}}
}

// PodPhase maps a pod phase onto the platform lifecycle vocabulary.
func PodPhase(p *corev1.Pod) string {
	if p == nil {
		return wellknown.PhasePending
	}
	switch p.Status.Phase {
	case corev1.PodRunning:
		return wellknown.PhaseRunning
	case corev1.PodPending:
		return wellknown.PhaseStarting
	case corev1.PodSucceeded:
		return wellknown.PhaseSucceeded
	case corev1.PodFailed:
		return wellknown.PhaseFailed
	default:
		return wellknown.PhasePending
	}
}

// PodReady reports whether every container in the pod is ready.
func PodReady(p *corev1.Pod) bool {
	if p == nil {
		return false
	}
	for i := range p.Status.Conditions {
		if p.Status.Conditions[i].Type == corev1.PodReady {
			return p.Status.Conditions[i].Status == corev1.ConditionTrue
		}
	}
	return false
}

// PodTerminated reports whether the pod reached a terminal phase.
func PodTerminated(p *corev1.Pod) bool {
	return p != nil && (p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed)
}

// IsPodPreempted reports whether a pod failed or was terminated due to quota
// preemption or cluster disruption rather than an application/node fault.
func IsPodPreempted(p *corev1.Pod) bool {
	if p == nil {
		return false
	}
	if p.Status.Reason == "Preempting" || p.Status.Reason == "Evicted" {
		return true
	}
	for i := range p.Status.Conditions {
		c := &p.Status.Conditions[i]
		if c.Type == corev1.DisruptionTarget && c.Status == corev1.ConditionTrue {
			return true
		}
	}
	return false
}

// ContainerExitCode returns the exit code of the "main" container.
func ContainerExitCode(p *corev1.Pod) int32 {
	if p == nil {
		return 0
	}
	for i := range p.Status.ContainerStatuses {
		cs := &p.Status.ContainerStatuses[i]
		if cs.Name != "main" || cs.State.Terminated == nil {
			continue
		}
		return cs.State.Terminated.ExitCode
	}
	return 0
}

// RequireName fails fast on an empty required identifier.
func RequireName(kind, field, value string) error {
	if value == "" {
		return fmt.Errorf("%s: %s is required", kind, field)
	}
	return nil
}

// PtrTo returns a pointer to v; controllers need addresses for optional
// kubebuilder fields and there is no generic helper in the stdlib.
func PtrTo[T any](v T) *T { return &v }

// ptrTo is the unexported alias used inside this package.
func ptrTo[T any](v T) *T { return &v }
