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

package inferpack

import (
	"strconv"
	"strings"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

var (
	// InferencePoolV1GVK is the GAIE v1 InferencePool CRD.
	InferencePoolV1GVK = schema.GroupVersionKind{Group: "inference.networking.k8s.io", Version: "v1", Kind: "InferencePool"}
	// InferencePoolV1Alpha2GVK is the earlier GAIE v1alpha2 InferencePool CRD.
	InferencePoolV1Alpha2GVK = schema.GroupVersionKind{Group: "inference.networking.x-k8s.io", Version: "v1alpha2", Kind: "InferencePool"}
)

const (
	// DefaultEPPImage is the upstream llm-d / GAIE Endpoint Picker image.
	DefaultEPPImage = "ghcr.io/llm-d/llm-d-inference-scheduler:latest"
	// DefaultRoutingSidecarImage is the upstream llm-d decode routing sidecar image.
	DefaultRoutingSidecarImage = "ghcr.io/llm-d/llm-d-routing-sidecar:latest"
	// EPPGRPCPort is the Envoy ext-proc / GAIE gRPC port exposed by EPP.
	EPPGRPCPort int32 = 9002
	// EPPMetricsPort is the Prometheus metrics port exposed by EPP.
	EPPMetricsPort int32 = 9090
)

// InferencePoolName returns the GAIE InferencePool name owned by svc.
func InferencePoolName(svc *inferv1alpha1.InferService) string {
	return svc.Name + "-pool"
}

// EPPName returns the per-service Endpoint Picker Deployment and Service name.
func EPPName(svc *inferv1alpha1.InferService) string {
	return svc.Name + "-epp"
}

// LLMRoutingEnabled reports whether GAIE InferencePool + EPP semantic routing is requested.
func LLMRoutingEnabled(svc *inferv1alpha1.InferService) bool {
	return svc != nil && svc.Spec.LLMRouting != nil && svc.Spec.LLMRouting.Enabled
}

// BuildInferencePool renders an unstructured GAIE InferencePool (v1 or v1alpha2)
// selecting active serving pods and targeting the per-service EPP Service.
func BuildInferencePool(svc *inferv1alpha1.InferService, gvk schema.GroupVersionKind) *unstructured.Unstructured {
	if !LLMRoutingEnabled(svc) {
		return nil
	}
	if gvk.Group == "" {
		gvk = InferencePoolV1GVK
	}
	targetPort := svc.Spec.LLMRouting.TargetPort
	if targetPort <= 0 {
		targetPort = Port(svc)
	}

	matchLabels := map[string]any{
		wellknown.LabelInferService: svc.Name,
		wellknown.LabelInferServing: "true",
	}
	if DisaggregatedMode(svc) {
		matchLabels[wellknown.LabelInferRole] = "decode"
	}

	var spec map[string]any
	if gvk.Version == InferencePoolV1Alpha2GVK.Version && gvk.Group == InferencePoolV1Alpha2GVK.Group {
		spec = map[string]any{
			"selector":         matchLabels,
			"targetPortNumber": int64(targetPort),
			"extensionRef": map[string]any{
				"group":       "",
				"kind":        "Service",
				"name":        EPPName(svc),
				"portNumber":  int64(EPPGRPCPort),
				"failureMode": "FailOpen",
			},
		}
	} else {
		spec = map[string]any{
			"selector": map[string]any{
				"matchLabels": matchLabels,
			},
			"targetPorts": []any{
				map[string]any{"number": int64(targetPort)},
			},
			"endpointPickerRef": map[string]any{
				"group":       "",
				"kind":        "Service",
				"name":        EPPName(svc),
				"port":        map[string]any{"number": int64(EPPGRPCPort)},
				"failureMode": "FailOpen",
			},
		}
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      InferencePoolName(svc),
				"namespace": svc.Namespace,
				"labels":    toAnyMap(Labels(svc)),
			},
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(gvk)
	return obj
}

func eppSelectorLabels(svc *inferv1alpha1.InferService) map[string]string {
	return map[string]string{
		"app.kubernetes.io/name":       "inferservice-epp",
		"app.kubernetes.io/managed-by": "kubeport",
		wellknown.LabelWorkspace:       svc.Spec.Workspace,
		"infer.scclabs.dev/epp-for":    svc.Name,
	}
}

// BuildEPPService creates the ClusterIP Service fronting the per-service EPP Deployment.
func BuildEPPService(svc *inferv1alpha1.InferService) *corev1.Service {
	if !LLMRoutingEnabled(svc) {
		return nil
	}
	sel := eppSelectorLabels(svc)
	ports := []corev1.ServicePort{
		{Name: "grpc", Port: EPPGRPCPort, TargetPort: intstr.FromInt32(EPPGRPCPort), Protocol: corev1.ProtocolTCP},
		{Name: "metrics", Port: EPPMetricsPort, TargetPort: intstr.FromInt32(EPPMetricsPort), Protocol: corev1.ProtocolTCP},
	}
	return &corev1.Service{
		ObjectMeta: metav1.ObjectMeta{
			Name:            EPPName(svc),
			Namespace:       svc.Namespace,
			Labels:          kubeutil.CopyMap(sel),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(svc)},
		},
		Spec: corev1.ServiceSpec{
			Selector: sel,
			Ports:    ports,
		},
	}
}

// BuildEPPDeployment creates the Endpoint Picker Deployment for llm-d / GAIE scheduling.
func BuildEPPDeployment(svc *inferv1alpha1.InferService) *appsv1.Deployment {
	if !LLMRoutingEnabled(svc) {
		return nil
	}
	lr := svc.Spec.LLMRouting
	img := strings.TrimSpace(lr.EPPImage)
	if img == "" {
		img = DefaultEPPImage
	}
	modelName := strings.TrimSpace(lr.ModelName)
	if modelName == "" {
		modelName = strings.TrimSpace(svc.Spec.Model)
	}
	if modelName == "" {
		modelName = svc.Name
	}

	sel := eppSelectorLabels(svc)
	envMap := map[string]string{
		"KP_INFER_SERVICE":   svc.Name,
		"KP_INFER_POOL":      InferencePoolName(svc),
		"KP_MODEL_NAME":      modelName,
		"PREFIX_CACHE_AWARE": strconv.FormatBool(lr.PrefixCacheAware),
		"KV_CACHE_AWARE":     strconv.FormatBool(lr.KVCacheAware),
		"QUEUE_AWARE":        strconv.FormatBool(lr.QueueAware),
		"DISAGGREGATED_MODE": strconv.FormatBool(DisaggregatedMode(svc)),
	}
	if lr.MaxLoRAs > 0 {
		envMap["MAX_LORAS"] = strconv.Itoa(int(lr.MaxLoRAs))
	}

	args := []string{
		"--poolName=" + InferencePoolName(svc),
		"--poolNamespace=" + svc.Namespace,
		"--grpcPort=" + strconv.Itoa(int(EPPGRPCPort)),
		"--grpcHealthPort=" + strconv.Itoa(int(EPPGRPCPort)),
	}

	return &appsv1.Deployment{
		ObjectMeta: metav1.ObjectMeta{
			Name:            EPPName(svc),
			Namespace:       svc.Namespace,
			Labels:          kubeutil.CopyMap(sel),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(svc)},
		},
		Spec: appsv1.DeploymentSpec{
			Replicas: kubeutil.PtrTo(int32(1)),
			Selector: &metav1.LabelSelector{MatchLabels: sel},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: kubeutil.CopyMap(sel)},
				Spec: corev1.PodSpec{
					ImagePullSecrets: kubeutil.ImagePullSecrets(svc.Spec.Workspace),
					Containers: []corev1.Container{{
						Name:            "epp",
						Image:           img,
						ImagePullPolicy: corev1.PullIfNotPresent,
						Args:            args,
						Env:             kubeutil.EnvVars(envMap),
						Ports: []corev1.ContainerPort{
							{Name: "grpc", ContainerPort: EPPGRPCPort, Protocol: corev1.ProtocolTCP},
							{Name: "metrics", ContainerPort: EPPMetricsPort, Protocol: corev1.ProtocolTCP},
						},
						ReadinessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(EPPGRPCPort)},
							},
							PeriodSeconds:    10,
							FailureThreshold: 3,
						},
						LivenessProbe: &corev1.Probe{
							ProbeHandler: corev1.ProbeHandler{
								TCPSocket: &corev1.TCPSocketAction{Port: intstr.FromInt32(EPPGRPCPort)},
							},
							PeriodSeconds:    20,
							FailureThreshold: 3,
						},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("100m"),
								corev1.ResourceMemory: resource.MustParse("256Mi"),
							},
							Limits: corev1.ResourceList{
								corev1.ResourceCPU:    resource.MustParse("1"),
								corev1.ResourceMemory: resource.MustParse("1Gi"),
							},
						},
					}},
				},
			},
		},
	}
}
