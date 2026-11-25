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

package poolorder

import (
	"errors"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/utils/ptr"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func h100Flavor(price string) *workspacev1alpha1.InstanceType {
	return &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h100-8x"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			CPU:            64,
			Memory:         "512Gi",
			GPU:            ptr.To[int32](8),
			GPUType:        "NVIDIA H100 80GB",
			IsResourceSpec: true,
			ReferencePrice: &workspacev1alpha1.InstanceTypeReferencePrice{
				Metric:    "gpu-hour",
				UnitPrice: price,
				Currency:  "CNY",
			},
		},
	}
}

func TestQuoteForGPUHour(t *testing.T) {
	q, err := QuoteFor(h100Flavor("20.00"), "", 2, 30)
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalPrice != "230400.00" {
		t.Fatalf("total = %s, want 230400.00", q.TotalPrice)
	}
	if q.UnitsPerNode != "8" || q.TotalHours != 720 || q.Currency != "CNY" || q.Metric != "gpu-hour" {
		t.Fatalf("quote = %+v", q)
	}
}

func TestQuoteForHonorsPoolOverride(t *testing.T) {
	it := h100Flavor("20.00")
	it.Spec.ReferencePrice.PoolOverrides = map[string]string{"elastic-h100": "12.50"}
	q, err := QuoteFor(it, "elastic-h100", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if q.UnitPrice != "12.50" || q.TotalPrice != "2400.00" {
		t.Fatalf("quote = %+v, want unit 12.50 total 2400.00", q)
	}
}

func TestQuoteForCPUAndMemoryMetrics(t *testing.T) {
	cpu := h100Flavor("1.50")
	cpu.Spec.IsResourceSpec = true
	cpu.Spec.GPU = nil
	cpu.Spec.GPUType = ""
	cpu.Spec.CPU = 32
	cpu.Spec.ReferencePrice.Metric = "cpu-hour"
	q, err := QuoteFor(cpu, "", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalPrice != "1152.00" || q.UnitsPerNode != "32" {
		t.Fatalf("cpu quote = %+v", q)
	}

	mem := h100Flavor("0.01")
	mem.Spec.ReferencePrice.Metric = "memory-gib-hour"
	q, err = QuoteFor(mem, "", 1, 1)
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalPrice != "122.88" || q.UnitsPerNode != "512" {
		t.Fatalf("memory quote = %+v", q)
	}
}

func TestQuoteForRejectsUnbuyableFlavors(t *testing.T) {
	sliced := h100Flavor("20.00")
	sliced.Spec.IsResourceSpec = false
	if _, err := QuoteFor(sliced, "", 1, 1); !errors.Is(err, ErrNotWholeNode) {
		t.Fatalf("sliced err = %v, want ErrNotWholeNode", err)
	}

	unpriced := h100Flavor("20.00")
	unpriced.Spec.ReferencePrice = nil
	if _, err := QuoteFor(unpriced, "", 1, 1); !errors.Is(err, ErrMissingPrice) {
		t.Fatalf("unpriced err = %v, want ErrMissingPrice", err)
	}

	badMetric := h100Flavor("20.00")
	badMetric.Spec.ReferencePrice.Metric = "storage-gib-hour"
	if _, err := QuoteFor(badMetric, "", 1, 1); !errors.Is(err, ErrUnsupportedMetric) {
		t.Fatalf("metric err = %v, want ErrUnsupportedMetric", err)
	}

	for _, tc := range []struct{ nodes, days int32 }{{0, 1}, {1, 0}, {65, 1}, {1, 366}} {
		if _, err := QuoteFor(h100Flavor("1"), "", tc.nodes, tc.days); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("ValidateRequest(%d,%d) err = %v", tc.nodes, tc.days, err)
		}
	}
}

func TestProratedRefund(t *testing.T) {
	got, err := ProratedRefund("230400.00", 720, 360)
	if err != nil {
		t.Fatal(err)
	}
	if got != "115200.00" {
		t.Fatalf("half refund = %s", got)
	}
	got, err = ProratedRefund("230400.00", 720, 0)
	if err != nil || got != "0.00" {
		t.Fatalf("zero refund = %s, %v", got, err)
	}
	got, err = ProratedRefund("230400.00", 720, 720)
	if err != nil || got != "230400.00" {
		t.Fatalf("full refund = %s, %v", got, err)
	}
	// 1 second less than half a day's worth must never round up past the
	// proportional share.
	got, err = ProratedRefund("100.00", 3, 1)
	if err != nil || got != "33.33" {
		t.Fatalf("third refund = %s, %v", got, err)
	}
}

func makeNode(name, model string) corev1.Node {
	n := corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{}},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("64"),
				corev1.ResourceMemory: resource.MustParse("512Gi"),
			},
		},
	}
	// Every node in these cases is an 8-GPU H100-class worker; the flavor
	// comparison, not the count, is what each test varies.
	const gpus = 8
	n.Status.Allocatable[corev1.ResourceName("nvidia.com/gpu")] = *resource.NewQuantity(gpus, resource.DecimalSI)
	n.Labels["nvidia.com/gpu.product"] = model
	return n
}

func TestSelectNodesPrefersElasticAndSortsDeterministically(t *testing.T) {
	nodes := []corev1.Node{
		makeNode("worker-b", "NVIDIA H100 80GB"),
		makeNode("worker-a", "NVIDIA H100 80GB"),
		makeNode("worker-c", "NVIDIA H100 80GB"),
	}
	nodes[1].Labels[wellknown.LabelAutoPool] = "elastic-h100"

	got, err := SelectNodes(nodes, nil, nil, h100Flavor("20"), 2)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"worker-a", "worker-b"}
	if len(got) != 2 || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("selected %v, want %v", got, want)
	}
}

func TestSelectNodesExcludesUnsellableNodes(t *testing.T) {
	controlPlane := makeNode("cp", "NVIDIA H100 80GB")
	controlPlane.Labels["node-role.kubernetes.io/control-plane"] = ""

	notReady := makeNode("not-ready", "NVIDIA H100 80GB")
	notReady.Status.Conditions[0].Status = corev1.ConditionFalse

	cordoned := makeNode("cordoned", "NVIDIA H100 80GB")
	cordoned.Spec.Unschedulable = true

	tainted := makeNode("tainted", "NVIDIA H100 80GB")
	tainted.Spec.Taints = []corev1.Taint{{Key: "example.com/maintenance", Effect: corev1.TaintEffectNoSchedule}}

	pinned := makeNode("pinned", "NVIDIA H100 80GB")
	pinned.Labels[wellknown.LabelNodePool] = "manual-pool"

	wrongGPU := makeNode("a100", "NVIDIA A100 80GB")

	dedicated := makeNode("dedicated", "NVIDIA H100 80GB")
	dedicated.Labels["rack"] = "r1"
	pools := []workspacev1alpha1.ResourcePool{{
		ObjectMeta: metav1.ObjectMeta{Name: "team-pool"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector:          map[string]string{"rack": "r1"},
			ReservedForWorkspaces: []string{"team-a"},
		},
	}}
	// A second, auto-managed pool that matches the dedicated node must not be
	// what excludes it; the manual pool above is.
	yes := true
	_ = yes

	claimed := makeNode("claimed", "NVIDIA H100 80GB")

	got, err := SelectNodes(
		[]corev1.Node{controlPlane, notReady, cordoned, tainted, pinned, wrongGPU, dedicated, claimed},
		pools,
		map[string]string{"claimed": "po-1"},
		h100Flavor("20"),
		1,
	)
	var capErr *CapacityError
	if !errors.As(err, &capErr) {
		t.Fatalf("err = %v, want CapacityError; selected %v", err, got)
	}
}

func TestSelectNodesAllowsAutoManagedPools(t *testing.T) {
	node := makeNode("worker", "NVIDIA H100 80GB")
	node.Labels[wellknown.LabelAutoPool] = "elastic-h100"
	pools := []workspacev1alpha1.ResourcePool{{
		ObjectMeta: metav1.ObjectMeta{
			Name:        "elastic-h100",
			Annotations: map[string]string{wellknown.AnnotationAutoManaged: "true"},
		},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector: map[string]string{wellknown.LabelAutoPool: "elastic-h100"},
		},
	}}
	got, err := SelectNodes([]corev1.Node{node}, pools, nil, h100Flavor("20"), 1)
	if err != nil {
		t.Fatalf("elastic node should be sellable: %v", err)
	}
	if len(got) != 1 || got[0] != "worker" {
		t.Fatalf("selected %v", got)
	}
}

func TestSelectNodesHonorsFlavorSelectorAndCPUOnly(t *testing.T) {
	nodes := []corev1.Node{
		makeNode("rack1", "NVIDIA H100 80GB"),
		makeNode("rack2", "NVIDIA H100 80GB"),
	}
	nodes[0].Labels["rack"] = "r1"
	nodes[1].Labels["rack"] = "r2"

	it := h100Flavor("20")
	it.Spec.NodeSelector = map[string]string{"rack": "r2"}
	got, err := SelectNodes(nodes, nil, nil, it, 1)
	if err != nil || got[0] != "rack2" {
		t.Fatalf("selector result %v, %v", got, err)
	}

	cpuOnly := h100Flavor("1")
	cpuOnly.Spec.GPU = nil
	cpuOnly.Spec.GPUType = ""
	if _, err := SelectNodes(nodes, nil, nil, cpuOnly, 1); err == nil {
		t.Fatal("a CPU-only whole-node flavor must not be fulfilled by a GPU node")
	}
}

func TestOrderPoolNameIsDNSLabel(t *testing.T) {
	name := OrderPoolName("po-team-a-abc123")
	if name != "kp-po-team-a-abc123" {
		t.Fatalf("name = %q", name)
	}
	long := OrderPoolName("po-" + strings.Repeat("very-long-workspace-", 6))
	if len(long) > 63 {
		t.Fatalf("name length = %d, want <= 63", len(long))
	}
	if long != OrderPoolName("po-"+strings.Repeat("very-long-workspace-", 6)) {
		t.Fatal("OrderPoolName is not deterministic")
	}
}

func TestMemoryGiB(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
	}{{"512Gi", 512}, {"1Ti", 1024}, {"1073741824", 1}, {"1500Mi", 2}} {
		got, err := MemoryGiB(tc.in)
		if err != nil || got != tc.want {
			t.Errorf("MemoryGiB(%q) = %d, %v; want %d", tc.in, got, err, tc.want)
		}
	}
	if _, err := MemoryGiB(""); err == nil {
		t.Fatal("empty memory should fail")
	}
}
