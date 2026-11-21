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
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func TestMergeFromPatchesDelta(t *testing.T) {
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatalf("AddToScheme: %v", err)
	}
	orig := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Name: "cm", Namespace: "default"},
		Data:       map[string]string{"a": "1"},
	}
	c := fake.NewClientBuilder().WithScheme(scheme).WithObjects(orig).Build()

	base := orig.DeepCopy()
	desired := orig.DeepCopy()
	desired.Data["b"] = "2"

	if err := MergeFrom(context.Background(), c, base, desired); err != nil {
		t.Fatalf("MergeFrom: %v", err)
	}
	var got corev1.ConfigMap
	if err := c.Get(context.Background(), types.NamespacedName{Namespace: "default", Name: "cm"}, &got); err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Data["b"] != "2" {
		t.Fatalf("patched data = %v, want b=2", got.Data)
	}
}

func TestTolerationDefaultOperator(t *testing.T) {
	withValue := Toleration(&workspacev1alpha1.InstanceTypeToleration{
		Key:    "nvidia.com/gpu",
		Value:  "h100",
		Effect: "NoSchedule",
	})
	if withValue.Operator != corev1.TolerationOpEqual {
		t.Fatalf("operator with value = %q, want Equal", withValue.Operator)
	}
	withoutValue := Toleration(&workspacev1alpha1.InstanceTypeToleration{
		Key:    "nvidia.com/gpu",
		Effect: "NoSchedule",
	})
	if withoutValue.Operator != corev1.TolerationOpExists {
		t.Fatalf("operator without value = %q, want Exists", withoutValue.Operator)
	}
}

func TestPodHostNetworkSetsDNSPolicy(t *testing.T) {
	p := Pod(&PodOptions{
		Name:        "rdma-pod",
		Namespace:   "acme",
		Image:       "busybox",
		HostNetwork: true,
	})
	if p.Spec.DNSPolicy != corev1.DNSClusterFirstWithHostNet {
		t.Fatalf("DNSPolicy = %q, want %q", p.Spec.DNSPolicy, corev1.DNSClusterFirstWithHostNet)
	}
}
