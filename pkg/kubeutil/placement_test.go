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
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func TestPlacementForMergesPoolAndInstanceType(t *testing.T) {
	pool := &workspacev1alpha1.ResourcePoolSpec{
		NodeSelector: map[string]string{"pool": "h800", "zone": "az1"},
		Taints: []workspacev1alpha1.ResourcePoolTaint{
			{Key: "dedicated", Value: "h800", Effect: "NoSchedule"},
		},
	}
	it := &workspacev1alpha1.InstanceTypeSpec{
		NodeSelector: map[string]string{"gpu": "h800"},
		Toleration:   &workspacev1alpha1.InstanceTypeToleration{Key: "nvidia.com/gpu", Operator: "Exists", Effect: "NoSchedule"},
	}

	sel, tols := PlacementFor(pool, it)
	if sel["pool"] != "h800" || sel["zone"] != "az1" || sel["gpu"] != "h800" {
		t.Fatalf("unexpected selector: %v", sel)
	}
	if len(tols) != 2 {
		t.Fatalf("expected 2 tolerations, got %d: %+v", len(tols), tols)
	}
}

func TestValidatePoolAccess(t *testing.T) {
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       workspacev1alpha1.WorkspaceSpec{ResourcePools: []string{"pool-a"}},
	}
	poolA := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "pool-a"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			Mode:                  workspacev1alpha1.ResourcePoolModeSharedDevBox,
			ReservedForWorkspaces: []string{"acme"},
		},
	}
	poolB := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "pool-b"},
		Spec:       workspacev1alpha1.ResourcePoolSpec{ReservedForWorkspaces: []string{"other"}},
	}

	if err := ValidatePoolAccess(ws, poolA, wellknown.WorkloadDevBox); err != nil {
		t.Fatalf("devbox on allowed SharedDevBox pool should pass: %v", err)
	}
	if err := ValidatePoolAccess(ws, poolA, wellknown.WorkloadTrain); err == nil {
		t.Fatal("train on SharedDevBox pool must be rejected")
	}
	if err := ValidatePoolAccess(ws, poolB, wellknown.WorkloadDevBox); err == nil {
		t.Fatal("unauthorized workspace pool must be rejected")
	}
}

func TestPodShmAndDNS(t *testing.T) {
	pod := Pod(&PodOptions{
		Name:      "worker-0",
		Namespace: "acme",
		Image:     "pytorch:2.4",
		Hostname:  "worker-0",
		Subdomain: "job-master",
		EnableShm: true,
		Resources: corev1.ResourceList{
			corev1.ResourceMemory: resource.MustParse("8Gi"),
		},
	})
	if pod.Spec.Hostname != "worker-0" || pod.Spec.Subdomain != "job-master" {
		t.Fatalf("hostname/subdomain not propagated: %s / %s", pod.Spec.Hostname, pod.Spec.Subdomain)
	}
	var foundVol bool
	for _, v := range pod.Spec.Volumes {
		if v.Name == "dshm" && v.EmptyDir != nil && v.EmptyDir.Medium == corev1.StorageMediumMemory {
			if v.EmptyDir.SizeLimit == nil || v.EmptyDir.SizeLimit.Value() != 4<<30 {
				t.Fatalf("expected 4Gi shm sizeLimit, got %v", v.EmptyDir.SizeLimit)
			}
			foundVol = true
		}
	}
	if !foundVol {
		t.Fatal("expected dshm memory emptyDir volume")
	}
	var foundMount bool
	for _, m := range pod.Spec.Containers[0].VolumeMounts {
		if m.Name == "dshm" && m.MountPath == "/dev/shm" {
			foundMount = true
		}
	}
	if !foundMount {
		t.Fatal("expected /dev/shm mount on main container")
	}
}

func TestExcludeNodesAffinity(t *testing.T) {
	aff := ExcludeNodesAffinity(nil, []string{"node-bad-1", "node-bad-2"})
	if aff == nil || aff.NodeAffinity == nil || aff.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution == nil {
		t.Fatal("expected required node affinity")
	}
	terms := aff.NodeAffinity.RequiredDuringSchedulingIgnoredDuringExecution.NodeSelectorTerms
	if len(terms) != 1 || len(terms[0].MatchExpressions) != 1 {
		t.Fatalf("unexpected terms: %+v", terms)
	}
	expr := terms[0].MatchExpressions[0]
	if expr.Key != corev1.LabelHostname || expr.Operator != corev1.NodeSelectorOpNotIn || len(expr.Values) != 2 {
		t.Fatalf("unexpected expr: %+v", expr)
	}
}
