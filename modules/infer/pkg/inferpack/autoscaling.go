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
	"fmt"
	"strconv"
	"strings"

	autoscalingv2 "k8s.io/api/autoscaling/v2"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// KEDAScaledObjectGVK is KEDA's ScaledObject resource detected via RESTMapper.
var KEDAScaledObjectGVK = schema.GroupVersionKind{Group: "keda.sh", Version: "v1alpha1", Kind: "ScaledObject"}

// DefaultPrometheusAddress is the in-cluster Prometheus server address used by
// KEDA triggers when InferAutoscalingSpec.PrometheusAddress is omitted.
const DefaultPrometheusAddress = "http://prometheus-operated.monitoring.svc:9090"

// Autoscaler backend identifiers reported on InferServiceStatus.AutoscalerBackend.
const (
	AutoscalerBackendKEDA        = "keda"
	AutoscalerBackendHPA         = "hpa"
	AutoscalerBackendUnavailable = "unavailable"
)

// ResolveAutoscalerBackend chooses the active autoscaler backend for svc given
// whether KEDA ScaledObject CRDs exist in the cluster.
func ResolveAutoscalerBackend(svc *inferv1alpha1.InferService, kedaInstalled bool) (backend, reason string) {
	if svc == nil || svc.Spec.Autoscaling == nil {
		return "", ""
	}
	req := svc.Spec.Autoscaling.Backend
	if req == "" {
		req = "auto"
	}
	metric := svc.Spec.Autoscaling.Metric
	if metric == "" {
		metric = "queue-depth"
	}
	supportsHPA := metric == "cpu" || metric == "memory"

	switch req {
	case AutoscalerBackendKEDA:
		if kedaInstalled {
			return AutoscalerBackendKEDA, ""
		}
		return AutoscalerBackendUnavailable, "KEDANotInstalled"
	case AutoscalerBackendHPA:
		if supportsHPA {
			return AutoscalerBackendHPA, ""
		}
		return AutoscalerBackendUnavailable, "HPAMetricRequiresKEDA"
	default: // "auto"
		if kedaInstalled {
			return AutoscalerBackendKEDA, ""
		}
		if supportsHPA {
			return AutoscalerBackendHPA, ""
		}
		return AutoscalerBackendUnavailable, "KEDANotInstalled"
	}
}

// BuildKEDAScaledObject renders an unstructured keda.sh/v1alpha1 ScaledObject
// targeting svc via its /scale subresource. When svc.Spec.Schedule is present,
// a KEDA cron trigger is attached alongside the metric trigger so schedule windows
// integrate without controller/KEDA replica oscillation.
func BuildKEDAScaledObject(svc *inferv1alpha1.InferService) *unstructured.Unstructured {
	if svc == nil || svc.Spec.Autoscaling == nil {
		return nil
	}
	a := svc.Spec.Autoscaling
	metric := a.Metric
	if metric == "" {
		metric = "queue-depth"
	}
	promAddr := strings.TrimSpace(a.PrometheusAddress)
	if promAddr == "" {
		promAddr = DefaultPrometheusAddress
	}
	polling := int64(15)
	if a.PollingIntervalSeconds > 0 {
		polling = int64(a.PollingIntervalSeconds)
	}
	cooldown := int64(300)
	if a.CooldownSeconds > 0 {
		cooldown = int64(a.CooldownSeconds)
	}
	fallbackReplicas := int64(a.MinReplicas)
	if fallbackReplicas < 1 {
		fallbackReplicas = 1
	}

	var triggers []any
	switch metric {
	case "cpu", "memory":
		target := strings.TrimSpace(a.Target)
		if target == "" {
			if metric == "cpu" {
				target = "70"
			} else {
				target = "80"
			}
		}
		triggers = append(triggers, map[string]any{
			"type":       metric,
			"metricType": "Utilization",
			"metadata": map[string]any{
				"value": target,
			},
		})
	default:
		target := strings.TrimSpace(a.Target)
		var query string
		switch metric {
		case "qps":
			if target == "" {
				target = "5"
			}
			query = fmt.Sprintf("sum(rate(vllm:request_success_total{namespace=%q,service=%q}[2m]))", svc.Namespace, svc.Name)
		case "gpu-cache":
			if target == "" {
				target = "0.8"
			}
			query = fmt.Sprintf("avg(vllm:gpu_cache_usage_perc{namespace=%q,service=%q})", svc.Namespace, svc.Name)
		case "custom":
			if target == "" {
				target = "1"
			}
			query = strings.TrimSpace(a.CustomQuery)
			if query == "" {
				query = fmt.Sprintf("sum(vllm:num_requests_waiting{namespace=%q,service=%q})", svc.Namespace, svc.Name)
			}
		default: // "queue-depth"
			if target == "" {
				target = "4"
			}
			query = fmt.Sprintf("sum(vllm:num_requests_waiting{namespace=%q,service=%q})", svc.Namespace, svc.Name)
		}
		triggers = append(triggers, map[string]any{
			"type": "prometheus",
			"metadata": map[string]any{
				"serverAddress": promAddr,
				"query":         query,
				"threshold":     target,
			},
		})
	}

	if s := svc.Spec.Schedule; s != nil && strings.TrimSpace(s.ScaleUpCron) != "" && strings.TrimSpace(s.ScaleDownCron) != "" {
		tz := strings.TrimSpace(s.Timezone)
		if tz == "" {
			tz = "Asia/Shanghai"
		}
		triggers = append(triggers, map[string]any{
			"type": "cron",
			"metadata": map[string]any{
				"timezone":        tz,
				"start":           s.ScaleUpCron,
				"end":             s.ScaleDownCron,
				"desiredReplicas": strconv.FormatInt(fallbackReplicas, 10),
			},
		})
	}

	spec := map[string]any{
		"scaleTargetRef": map[string]any{
			"apiVersion": inferv1alpha1.GroupVersion.String(),
			"kind":       "InferService",
			"name":       svc.Name,
		},
		"pollingInterval": polling,
		"cooldownPeriod":  cooldown,
		"minReplicaCount": int64(a.MinReplicas),
		"maxReplicaCount": int64(a.MaxReplicas),
		"fallback": map[string]any{
			"failureThreshold": int64(3),
			"replicas":         fallbackReplicas,
		},
		"triggers": triggers,
	}

	behavior := buildHPABehaviorMap(a)
	if len(behavior) > 0 {
		spec["advanced"] = map[string]any{
			"horizontalPodAutoscalerConfig": map[string]any{
				"behavior": behavior,
			},
		}
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      svc.Name,
				"namespace": svc.Namespace,
				"labels":    toAnyMap(Labels(svc)),
			},
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(KEDAScaledObjectGVK)
	return obj
}

// BuildHPA renders a native autoscaling/v2 HorizontalPodAutoscaler targeting
// svc when spec.autoscaling.metric is cpu or memory.
func BuildHPA(svc *inferv1alpha1.InferService) *autoscalingv2.HorizontalPodAutoscaler {
	if svc == nil || svc.Spec.Autoscaling == nil {
		return nil
	}
	a := svc.Spec.Autoscaling
	metric := a.Metric
	if metric != "cpu" && metric != "memory" {
		return nil
	}
	resName := corev1.ResourceCPU
	defaultTarget := int32(70)
	if metric == "memory" {
		resName = corev1.ResourceMemory
		defaultTarget = 80
	}
	target := parsePercentTarget(a.Target, defaultTarget)
	minReplicas := a.MinReplicas
	if minReplicas < 1 {
		minReplicas = 1
	}

	hpa := &autoscalingv2.HorizontalPodAutoscaler{
		ObjectMeta: metav1.ObjectMeta{
			Name:            svc.Name,
			Namespace:       svc.Namespace,
			Labels:          Labels(svc),
			OwnerReferences: []metav1.OwnerReference{kubeutil.OwnerRef(svc)},
		},
		Spec: autoscalingv2.HorizontalPodAutoscalerSpec{
			ScaleTargetRef: autoscalingv2.CrossVersionObjectReference{
				APIVersion: inferv1alpha1.GroupVersion.String(),
				Kind:       "InferService",
				Name:       svc.Name,
			},
			MinReplicas: kubeutil.PtrTo(minReplicas),
			MaxReplicas: a.MaxReplicas,
			Metrics: []autoscalingv2.MetricSpec{{
				Type: autoscalingv2.ResourceMetricSourceType,
				Resource: &autoscalingv2.ResourceMetricSource{
					Name: resName,
					Target: autoscalingv2.MetricTarget{
						Type:               autoscalingv2.UtilizationMetricType,
						AverageUtilization: kubeutil.PtrTo(target),
					},
				},
			}},
		},
	}

	if a.ScaleUpStabilizationSeconds > 0 || a.ScaleDownStabilizationSeconds > 0 {
		beh := &autoscalingv2.HorizontalPodAutoscalerBehavior{}
		if a.ScaleUpStabilizationSeconds > 0 {
			beh.ScaleUp = &autoscalingv2.HPAScalingRules{
				StabilizationWindowSeconds: kubeutil.PtrTo(a.ScaleUpStabilizationSeconds),
			}
		}
		if a.ScaleDownStabilizationSeconds > 0 {
			beh.ScaleDown = &autoscalingv2.HPAScalingRules{
				StabilizationWindowSeconds: kubeutil.PtrTo(a.ScaleDownStabilizationSeconds),
			}
		}
		hpa.Spec.Behavior = beh
	}
	return hpa
}

func buildHPABehaviorMap(a *inferv1alpha1.InferAutoscalingSpec) map[string]any {
	if a == nil || (a.ScaleUpStabilizationSeconds <= 0 && a.ScaleDownStabilizationSeconds <= 0) {
		return nil
	}
	behavior := map[string]any{}
	if a.ScaleUpStabilizationSeconds > 0 {
		behavior["scaleUp"] = map[string]any{
			"stabilizationWindowSeconds": int64(a.ScaleUpStabilizationSeconds),
		}
	}
	if a.ScaleDownStabilizationSeconds > 0 {
		behavior["scaleDown"] = map[string]any{
			"stabilizationWindowSeconds": int64(a.ScaleDownStabilizationSeconds),
		}
	}
	return behavior
}

func parsePercentTarget(raw string, def int32) int32 {
	s := strings.TrimSpace(strings.TrimSuffix(raw, "%"))
	if s == "" {
		return def
	}
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil || n < 1 || n > 100 {
		return def
	}
	return int32(n)
}
