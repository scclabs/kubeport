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
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
)

func TestEnvoyAIGatewayBuildersAndTokenRateLimitPolicy(t *testing.T) {
	w80 := int32(80)
	w20 := int32(20)
	w100 := int32(100)

	gw := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default"},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			GatewayClassName: "eg",
			BaseDomain:       "apps.example.com",
		},
	}
	route := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "ai-models", Namespace: "team-a"},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-a",
			TargetKind: "infer",
			TargetName: "qwen-72b",
			AIGateway: &gatewayv1alpha1.GatewayAIRouteSpec{
				Enabled: true,
				Schema:  "OpenAI",
				TokenRateLimit: &gatewayv1alpha1.GatewayTokenRateLimitSpec{
					RequestsPerMinute:     120,
					TokensPerMinute:       200000,
					PromptTokenWeight:     1,
					CompletionTokenWeight: 4,
				},
				Models: []gatewayv1alpha1.GatewayAIModelRule{
					{
						ModelName: "qwen-2.5-72b",
						Backends: []gatewayv1alpha1.GatewayAIModelBackend{
							{Name: "fallback-pool", Kind: "Service", Port: 8000, Priority: 1, Weight: &w100},
							{Name: "qwen-pool", Kind: "InferencePool", Priority: 0, Weight: &w80},
							{Name: "qwen-canary", Kind: "Service", Port: 8000, Priority: 0, Weight: &w20},
						},
					},
				},
			},
		},
	}

	res, err := ResolveGatewayRouteWithInfer(route, gw, nil, nil, &InferRouteTarget{
		InferencePoolName:  "qwen-pool",
		InferencePoolGroup: GAIEInferencePoolV1GVK.Group,
	})
	if err != nil {
		t.Fatalf("ResolveGatewayRouteWithInfer: %v", err)
	}

	backends := BuildEnvoyAIServiceBackends(route, gw, res)
	if len(backends) != 3 {
		t.Fatalf("BuildEnvoyAIServiceBackends count = %d, want 3", len(backends))
	}
	// First backend after Priority sorting should be qwen-pool (InferencePool).
	kind0, _, _ := unstructured.NestedString(backends[0].Object, "spec", "backendRef", "kind")
	name0, _, _ := unstructured.NestedString(backends[0].Object, "spec", "backendRef", "name")
	schemaName, _, _ := unstructured.NestedString(backends[0].Object, "spec", "schema", "name")
	if kind0 != "InferencePool" || name0 != "qwen-pool" || schemaName != "OpenAI" {
		t.Fatalf("unexpected primary AIServiceBackend: kind=%q name=%q schema=%q", kind0, name0, schemaName)
	}

	aiRoute := BuildEnvoyAIGatewayRoute(route, gw, res)
	if aiRoute == nil {
		t.Fatal("expected AIGatewayRoute")
	}
	rules, _, _ := unstructured.NestedSlice(aiRoute.Object, "spec", "rules")
	if len(rules) != 1 {
		t.Fatalf("expected 1 rule in AIGatewayRoute, got %d", len(rules))
	}
	costs, _, _ := unstructured.NestedSlice(aiRoute.Object, "spec", "llmRequestCosts")
	if len(costs) != 5 {
		t.Fatalf("expected 5 llmRequestCosts (including weighted CEL), got %d", len(costs))
	}

	btp := BuildEnvoyBackendTrafficPolicy(route, gw, res)
	if btp == nil {
		t.Fatal("expected BackendTrafficPolicy for tokenRateLimit")
	}
	localRules, found, _ := unstructured.NestedSlice(btp.Object, "spec", "rateLimit", "local", "rules")
	if !found || len(localRules) != 2 {
		t.Fatalf("expected 2 rate limit rules (RPM + TPM), found=%v rules=%v", found, localRules)
	}
	reqTimeout, _, _ := unstructured.NestedString(btp.Object, "spec", "timeout", "http", "requestTimeout")
	if reqTimeout != "0s" {
		t.Fatalf("expected streaming-safe 0s requestTimeout, got %q", reqTimeout)
	}
}

func TestValidateAIGatewayRouteRejectsInvalidSpecs(t *testing.T) {
	route := &gatewayv1alpha1.GatewayRoute{
		ObjectMeta: metav1.ObjectMeta{Name: "bad-ai", Namespace: "team-a"},
		Spec: gatewayv1alpha1.GatewayRouteSpec{
			Workspace:  "team-a",
			Host:       "ai.example.com",
			TargetName: "svc",
			AIGateway: &gatewayv1alpha1.GatewayAIRouteSpec{
				Enabled: true,
				Schema:  "Unsupported",
			},
		},
	}
	if err := ValidateAIGatewayRoute(route); err == nil {
		t.Fatal("expected invalid schema error")
	}

	route.Spec.AIGateway.Schema = "OpenAI"
	route.Spec.AIGateway.Models = []gatewayv1alpha1.GatewayAIModelRule{{ModelName: "m1"}}
	if err := ValidateAIGatewayRoute(route); err == nil {
		t.Fatal("expected empty backends error")
	}
}
