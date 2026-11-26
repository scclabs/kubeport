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

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func TestBuildInferencePoolAndEPPAndDisaggregatedPods(t *testing.T) {
	svc := testService()
	svc.Spec.LLMRouting = &inferv1alpha1.InferLLMRoutingSpec{
		Enabled:          true,
		PrefixCacheAware: true,
		KVCacheAware:     true,
		QueueAware:       true,
		MaxLoRAs:         8,
	}
	svc.Spec.Distributed = &inferv1alpha1.DistributedInferenceSpec{
		Mode: "disaggregated",
		Prefill: &inferv1alpha1.InferDisaggRoleSpec{
			Replicas: 1,
		},
		Decode: &inferv1alpha1.InferDisaggRoleSpec{
			Replicas: 2,
		},
		KVTransfer: &inferv1alpha1.InferKVTransferSpec{
			Backend:    "nixl",
			EnginePort: 8200,
		},
	}

	poolV1 := BuildInferencePool(svc, InferencePoolV1GVK)
	if poolV1 == nil || poolV1.GetName() != "qwen-pool" {
		t.Fatalf("unexpected InferencePool v1: %v", poolV1)
	}
	roleSel, _, _ := unstructured.NestedString(poolV1.Object, "spec", "selector", "matchLabels", wellknown.LabelInferRole)
	if roleSel != "decode" {
		t.Fatalf("disaggregated InferencePool must select decode pods, got %q", roleSel)
	}

	poolA2 := BuildInferencePool(svc, InferencePoolV1Alpha2GVK)
	if portNum, _, _ := unstructured.NestedInt64(poolA2.Object, "spec", "extensionRef", "portNumber"); portNum != int64(EPPGRPCPort) {
		t.Fatalf("unexpected v1alpha2 extensionRef port: %d", portNum)
	}

	eppDep := BuildEPPDeployment(svc)
	eppSvc := BuildEPPService(svc)
	if eppDep == nil || eppSvc == nil || eppDep.Name != "qwen-epp" || eppSvc.Name != "qwen-epp" {
		t.Fatalf("unexpected EPP objects")
	}

	decodePod := PodWithOptions(svc, &PodBuildOptions{
		InstanceType: testFlavor(),
		Replica:      0,
		Role:         "decode",
		RoleSpec:     svc.Spec.Distributed.Decode,
	})
	if decodePod.Name != "qwen-decode-0" || decodePod.Labels[wellknown.LabelInferRole] != "decode" {
		t.Fatalf("unexpected decode pod metadata: %s %v", decodePod.Name, decodePod.Labels)
	}
	if len(decodePod.Spec.InitContainers) != 1 || decodePod.Spec.InitContainers[0].Name != "routing-sidecar" {
		t.Fatalf("decode pod missing llm-d routing-sidecar: %+v", decodePod.Spec.InitContainers)
	}
	if decodePod.Spec.InitContainers[0].RestartPolicy == nil || *decodePod.Spec.InitContainers[0].RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Fatal("routing-sidecar must have RestartPolicy=Always")
	}

	ksvc := ServiceFor(svc, false)
	if ksvc.Spec.Selector[wellknown.LabelInferRole] != "decode" || ksvc.Spec.Selector[wellknown.LabelInferServing] != "true" {
		t.Fatalf("disaggregated Service selector = %v", ksvc.Spec.Selector)
	}
}
