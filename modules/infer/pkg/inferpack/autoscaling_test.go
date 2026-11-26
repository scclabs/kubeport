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
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
)

func TestResolveAutoscalerBackendAndBuilders(t *testing.T) {
	svc := testService()
	svc.Spec.Autoscaling = &inferv1alpha1.InferAutoscalingSpec{
		MinReplicas:                   1,
		MaxReplicas:                   6,
		Metric:                        "qps",
		Target:                        "10",
		CooldownSeconds:               120,
		PollingIntervalSeconds:        10,
		ScaleDownStabilizationSeconds: 180,
	}
	svc.Spec.Schedule = &inferv1alpha1.InferScheduleSpec{
		Timezone:      "UTC",
		ScaleUpCron:   "0 8 * * *",
		ScaleDownCron: "0 20 * * *",
	}

	if backend, _ := ResolveAutoscalerBackend(svc, true); backend != AutoscalerBackendKEDA {
		t.Fatalf("backend with KEDA = %q, want keda", backend)
	}
	if backend, reason := ResolveAutoscalerBackend(svc, false); backend != AutoscalerBackendUnavailable || reason != "KEDANotInstalled" {
		t.Fatalf("qps without KEDA = (%q,%q)", backend, reason)
	}

	so := BuildKEDAScaledObject(svc)
	if so == nil || so.GroupVersionKind() != KEDAScaledObjectGVK {
		t.Fatalf("unexpected ScaledObject: %v", so)
	}
	triggers, _, _ := unstructured.NestedSlice(so.Object, "spec", "triggers")
	if len(triggers) != 2 {
		t.Fatalf("expected prometheus + cron triggers, got %d: %+v", len(triggers), triggers)
	}
	if triggers[0].(map[string]any)["type"] != "prometheus" || triggers[1].(map[string]any)["type"] != "cron" {
		t.Fatalf("unexpected trigger types: %+v", triggers)
	}
	stabDown, found, _ := unstructured.NestedInt64(so.Object, "spec", "advanced", "horizontalPodAutoscalerConfig", "behavior", "scaleDown", "stabilizationWindowSeconds")
	if !found || stabDown != 180 {
		t.Fatalf("missing KEDA scaleDown stabilization: %v (%v)", stabDown, found)
	}

	// cpu metric falls back cleanly to HPA when KEDA is absent.
	svc.Spec.Autoscaling.Metric = "cpu"
	svc.Spec.Autoscaling.Target = "75"
	if backend, _ := ResolveAutoscalerBackend(svc, false); backend != AutoscalerBackendHPA {
		t.Fatalf("cpu fallback backend = %q, want hpa", backend)
	}
	hpa := BuildHPA(svc)
	if hpa == nil || hpa.Spec.ScaleTargetRef.Kind != "InferService" || *hpa.Spec.MinReplicas != 1 || hpa.Spec.MaxReplicas != 6 {
		t.Fatalf("unexpected HPA: %+v", hpa)
	}
}
