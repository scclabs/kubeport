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

package gatewaypack

import (
	"fmt"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

const (
	// AIGatewayModeEnvoy reports that Envoy AI Gateway AIGatewayRoute + AIServiceBackend objects were materialized.
	AIGatewayModeEnvoy = "envoy-ai-gateway"
	// AIGatewayModeFallback reports that aiGateway was requested but CRDs are not installed, falling back to HTTPRoute.
	AIGatewayModeFallback = "standard-fallback"
	// LabelAIServiceBackend links generated AIServiceBackends to their parent GatewayRoute for pruning.
	LabelAIServiceBackend = "gateway.scclabs.dev/ai-route"
)

var (
	// EnvoyAIGatewayRouteGVK is Envoy AI Gateway's AIGatewayRoute CRD detected via RESTMapper.
	EnvoyAIGatewayRouteGVK = schema.GroupVersionKind{Group: "aigateway.envoyproxy.io", Version: "v1alpha1", Kind: "AIGatewayRoute"}
	// EnvoyAIServiceBackendGVK is Envoy AI Gateway's AIServiceBackend CRD detected via RESTMapper.
	EnvoyAIServiceBackendGVK = schema.GroupVersionKind{Group: "aigateway.envoyproxy.io", Version: "v1alpha1", Kind: "AIServiceBackend"}
)

// AIGatewayEnabled reports whether route opts into Envoy AI Gateway reconciliation.
func AIGatewayEnabled(route *gatewayv1alpha1.GatewayRoute) bool {
	return route != nil && route.Spec.AIGateway != nil && route.Spec.AIGateway.Enabled
}

// AIGatewayRouteObjectName returns the deterministic AIGatewayRoute name owned by route.
func AIGatewayRouteObjectName(route *gatewayv1alpha1.GatewayRoute) string {
	base := "kp-ai-" + wellknown.SanitizeName(route.Name)
	if len(base) > 63 {
		base = strings.TrimRight(base[:63], "-")
	}
	return base
}

// AIServiceBackendObjectName returns a deterministic DNS-safe AIServiceBackend name.
func AIServiceBackendObjectName(route *gatewayv1alpha1.GatewayRoute, idx int) string {
	suffix := fmt.Sprintf("-%d", idx)
	prefix := "kp-aib-" + wellknown.SanitizeName(route.Name)
	maxPrefix := 63 - len(suffix)
	if len(prefix) > maxPrefix {
		prefix = strings.TrimRight(prefix[:maxPrefix], "-")
	}
	return prefix + suffix
}

// ValidateAIGatewayRoute checks optional spec.aiGateway fields.
func ValidateAIGatewayRoute(route *gatewayv1alpha1.GatewayRoute) error {
	if !AIGatewayEnabled(route) {
		return nil
	}
	ai := route.Spec.AIGateway
	switch ai.Schema {
	case "", "OpenAI", "Anthropic":
	default:
		return fmt.Errorf("spec.aiGateway.schema %q must be OpenAI or Anthropic", ai.Schema)
	}
	if trl := ai.TokenRateLimit; trl != nil {
		if trl.TokensPerMinute < 0 || trl.RequestsPerMinute < 0 {
			return fmt.Errorf("spec.aiGateway.tokenRateLimit limits must be non-negative")
		}
		if trl.PromptTokenWeight < 0 || trl.CompletionTokenWeight < 0 {
			return fmt.Errorf("spec.aiGateway.tokenRateLimit weights must be non-negative")
		}
	}
	for i, m := range ai.Models {
		if strings.TrimSpace(m.ModelName) == "" {
			return fmt.Errorf("spec.aiGateway.models[%d].modelName is required", i)
		}
		if len(m.Backends) == 0 {
			return fmt.Errorf("spec.aiGateway.models[%d].backends must be non-empty", i)
		}
		for j, b := range m.Backends {
			if strings.TrimSpace(b.Name) == "" {
				return fmt.Errorf("spec.aiGateway.models[%d].backends[%d].name is required", i, j)
			}
			kind := b.Kind
			if kind == "" {
				kind = "Service"
			}
			switch kind {
			case "Service", "InferencePool":
			default:
				return fmt.Errorf("spec.aiGateway.models[%d].backends[%d].kind %q must be Service or InferencePool", i, j, b.Kind)
			}
			if kind == "Service" && b.Port != 0 && (b.Port < 1 || b.Port > 65535) {
				return fmt.Errorf("spec.aiGateway.models[%d].backends[%d].port %d out of range 1-65535", i, j, b.Port)
			}
			if b.Weight != nil && (*b.Weight < 0 || *b.Weight > 1000) {
				return fmt.Errorf("spec.aiGateway.models[%d].backends[%d].weight %d out of range 0-1000", i, j, *b.Weight)
			}
			if b.Priority < 0 {
				return fmt.Errorf("spec.aiGateway.models[%d].backends[%d].priority must be >= 0", i, j)
			}
		}
	}
	return nil
}

type aiBackendKey struct {
	Kind string
	Name string
	Port int32
}

type aiBackendBinding struct {
	Key        aiBackendKey
	ObjectName string
}

// EffectiveAIModelRules expands spec.aiGateway.models or synthesizes a default rule
// from spec.targetName / resolved GAIE InferencePool or Canary services.
func EffectiveAIModelRules(route *gatewayv1alpha1.GatewayRoute, res *ResolvedGatewayRoute) []gatewayv1alpha1.GatewayAIModelRule {
	if !AIGatewayEnabled(route) || res == nil {
		return nil
	}
	ai := route.Spec.AIGateway
	if len(ai.Models) > 0 {
		out := make([]gatewayv1alpha1.GatewayAIModelRule, 0, len(ai.Models))
		for _, m := range ai.Models {
			backends := make([]gatewayv1alpha1.GatewayAIModelBackend, len(m.Backends))
			copy(backends, m.Backends)
			for i := range backends {
				if backends[i].Kind == "" {
					backends[i].Kind = "Service"
				}
				if backends[i].Kind == "Service" && backends[i].Port == 0 {
					backends[i].Port = res.TargetPort
				}
			}
			sort.SliceStable(backends, func(i, j int) bool {
				return backends[i].Priority < backends[j].Priority
			})
			out = append(out, gatewayv1alpha1.GatewayAIModelRule{
				ModelName: strings.TrimSpace(m.ModelName),
				Backends:  backends,
			})
		}
		return out
	}

	modelName := strings.TrimSpace(ai.ModelName)
	if modelName == "" {
		modelName = res.TargetName
	}
	var backends []gatewayv1alpha1.GatewayAIModelBackend
	switch {
	case res.InferTarget != nil && res.InferTarget.CanaryActive &&
		res.InferTarget.StableService != "" && res.InferTarget.CanaryService != "":
		wCanary := max(int32(0), min(int32(100), res.InferTarget.CanaryWeight))
		wStable := 100 - wCanary
		backends = []gatewayv1alpha1.GatewayAIModelBackend{
			{Name: res.InferTarget.StableService, Kind: "Service", Port: res.TargetPort, Weight: &wStable, Priority: 0},
			{Name: res.InferTarget.CanaryService, Kind: "Service", Port: res.TargetPort, Weight: &wCanary, Priority: 0},
		}
	case res.InferTarget != nil && res.InferTarget.InferencePoolName != "":
		backends = []gatewayv1alpha1.GatewayAIModelBackend{
			{Name: res.InferTarget.InferencePoolName, Kind: "InferencePool", Priority: 0},
		}
	default:
		backends = []gatewayv1alpha1.GatewayAIModelBackend{
			{Name: res.TargetName, Kind: "Service", Port: res.TargetPort, Priority: 0},
		}
	}
	return []gatewayv1alpha1.GatewayAIModelRule{
		{ModelName: modelName, Backends: backends},
	}
}

func collectAIBackendBindings(route *gatewayv1alpha1.GatewayRoute, res *ResolvedGatewayRoute) (bindings []aiBackendBinding, byKey map[aiBackendKey]string) {
	rules := EffectiveAIModelRules(route, res)
	index := make(map[aiBackendKey]string)
	var list []aiBackendBinding
	for _, r := range rules {
		for _, b := range r.Backends {
			key := aiBackendKey{Kind: b.Kind, Name: strings.TrimSpace(b.Name), Port: b.Port}
			if key.Kind != "Service" {
				key.Port = 0
			}
			if _, ok := index[key]; ok {
				continue
			}
			objName := AIServiceBackendObjectName(route, len(list))
			index[key] = objName
			list = append(list, aiBackendBinding{Key: key, ObjectName: objName})
		}
	}
	return list, index
}

// BuildEnvoyAIServiceBackends renders aigateway.envoyproxy.io/v1alpha1 AIServiceBackend
// objects backing every unique backend referenced in spec.aiGateway.
func BuildEnvoyAIServiceBackends(
	route *gatewayv1alpha1.GatewayRoute,
	_ *gatewayv1alpha1.HTTPGateway,
	res *ResolvedGatewayRoute,
) []*unstructured.Unstructured {
	if !AIGatewayEnabled(route) || res == nil {
		return nil
	}
	schemaName := "OpenAI"
	if strings.TrimSpace(route.Spec.AIGateway.Schema) != "" {
		schemaName = route.Spec.AIGateway.Schema
	}
	bindings, _ := collectAIBackendBindings(route, res)
	out := make([]*unstructured.Unstructured, 0, len(bindings))
	for _, binding := range bindings {
		backendRef := map[string]any{
			"name": binding.Key.Name,
		}
		if binding.Key.Kind == "InferencePool" {
			grp := GAIEInferencePoolV1GVK.Group
			if res.InferTarget != nil && res.InferTarget.InferencePoolGroup != "" {
				grp = res.InferTarget.InferencePoolGroup
			}
			backendRef["group"] = grp
			backendRef["kind"] = "InferencePool"
		} else {
			backendRef["port"] = int64(binding.Key.Port)
		}

		obj := &unstructured.Unstructured{
			Object: map[string]any{
				"metadata": map[string]any{
					"name":      binding.ObjectName,
					"namespace": route.Namespace,
					"labels": map[string]any{
						wellknown.LabelWorkspace:       route.Spec.Workspace,
						"app.kubernetes.io/managed-by": "kubeport",
						"app.kubernetes.io/part-of":    "kubeport",
						LabelGatewayRoute:              route.Name,
						LabelAIServiceBackend:          route.Name,
					},
				},
				"spec": map[string]any{
					"schema": map[string]any{
						"name": schemaName,
					},
					"backendRef": backendRef,
				},
			},
		}
		obj.SetGroupVersionKind(EnvoyAIServiceBackendGVK)
		out = append(out, obj)
	}
	return out
}

// BuildEnvoyAIGatewayRoute renders an aigateway.envoyproxy.io/v1alpha1 AIGatewayRoute
// expressing model header matching, weighted/priority backends, and token cost accounting.
func BuildEnvoyAIGatewayRoute(
	route *gatewayv1alpha1.GatewayRoute,
	_ *gatewayv1alpha1.HTTPGateway,
	res *ResolvedGatewayRoute,
) *unstructured.Unstructured {
	if !AIGatewayEnabled(route) || res == nil {
		return nil
	}
	modelRules := EffectiveAIModelRules(route, res)
	_, bindingIndex := collectAIBackendBindings(route, res)

	rules := make([]any, 0, len(modelRules))
	for _, mr := range modelRules {
		backendRefs := make([]any, 0, len(mr.Backends))
		for _, b := range mr.Backends {
			key := aiBackendKey{Kind: b.Kind, Name: strings.TrimSpace(b.Name), Port: b.Port}
			if key.Kind != "Service" {
				key.Port = 0
			}
			ref := map[string]any{
				"name": bindingIndex[key],
			}
			if b.Weight != nil {
				ref["weight"] = int64(*b.Weight)
			} else {
				ref["weight"] = int64(1)
			}
			if b.Priority > 0 {
				ref["priority"] = int64(b.Priority)
			}
			backendRefs = append(backendRefs, ref)
		}
		rules = append(rules, map[string]any{
			"matches": []any{
				map[string]any{
					"headers": []any{
						map[string]any{
							"type":  "Exact",
							"name":  "x-ai-eg-model",
							"value": mr.ModelName,
						},
					},
				},
			},
			"backendRefs": backendRefs,
		})
	}

	parentRef := map[string]any{
		"name":      res.GatewayName,
		"namespace": res.GatewayNamespace,
		"kind":      "Gateway",
		"group":     "gateway.networking.k8s.io",
	}
	if res.SectionName != "" {
		parentRef["sectionName"] = res.SectionName
	}

	costs := []any{
		map[string]any{
			"metadataKey": "llm_input_token",
			"type":        "InputToken",
		},
		map[string]any{
			"metadataKey": "llm_cached_input_token",
			"type":        "CachedInputToken",
		},
		map[string]any{
			"metadataKey": "llm_output_token",
			"type":        "OutputToken",
		},
		map[string]any{
			"metadataKey": "llm_total_token",
			"type":        "TotalToken",
		},
	}
	if trl := route.Spec.AIGateway.TokenRateLimit; trl != nil && (trl.PromptTokenWeight > 0 || trl.CompletionTokenWeight > 0) {
		pWeight := max(int32(1), trl.PromptTokenWeight)
		cWeight := max(int32(1), trl.CompletionTokenWeight)
		costs = append(costs, map[string]any{
			"metadataKey": "llm_weighted_token",
			"type":        "CEL",
			"cel":         fmt.Sprintf("input_tokens * %d + output_tokens * %d", pWeight, cWeight),
		})
	}

	spec := map[string]any{
		"parentRefs":      []any{parentRef},
		"rules":           rules,
		"llmRequestCosts": costs,
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":      AIGatewayRouteObjectName(route),
				"namespace": route.Namespace,
				"labels": map[string]any{
					wellknown.LabelWorkspace:       route.Spec.Workspace,
					"app.kubernetes.io/managed-by": "kubeport",
					"app.kubernetes.io/part-of":    "kubeport",
					LabelGatewayRoute:              route.Name,
				},
			},
			"spec": spec,
		},
	}
	obj.SetGroupVersionKind(EnvoyAIGatewayRouteGVK)
	return obj
}
