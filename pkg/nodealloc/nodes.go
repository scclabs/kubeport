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

package nodealloc

import (
	"errors"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// ErrInvalidRequest indicates a malformed node auto-allocation request.
var ErrInvalidRequest = errors.New("invalid node allocation request")

// CapacityError reports that fewer idle nodes match the flavor than requested.
type CapacityError struct {
	Needed int32
	Found  int32
}

func (e *CapacityError) Error() string {
	return fmt.Sprintf("only %d idle node(s) match the flavor, need %d", e.Found, e.Needed)
}

// BusyWorkloadNodes returns the set of node names currently hosting at least one
// non-terminated workload pod or GPU-consuming pod. DaemonSets without GPU
// requests or workspace/workload labels do not mark a node busy.
func BusyWorkloadNodes(pods []corev1.Pod) map[string]bool {
	busy := make(map[string]bool)
	for i := range pods {
		p := &pods[i]
		if p.Spec.NodeName == "" {
			continue
		}
		if p.Status.Phase == corev1.PodSucceeded || p.Status.Phase == corev1.PodFailed {
			continue
		}
		if p.Labels[wellknown.LabelWorkloadKind] != "" ||
			p.Labels[wellknown.LabelWorkspace] != "" ||
			podGPURequest(p) > 0 {
			busy[p.Spec.NodeName] = true
		}
	}
	return busy
}

func podGPURequest(pod *corev1.Pod) int64 {
	var sum int64
	for i := range pod.Spec.Containers {
		if q, ok := pod.Spec.Containers[i].Resources.Requests[nvidiaGPUResource]; ok {
			sum += q.Value()
		}
	}
	var initMax int64
	for i := range pod.Spec.InitContainers {
		if q, ok := pod.Spec.InitContainers[i].Resources.Requests[nvidiaGPUResource]; ok && q.Value() > initMax {
			initMax = q.Value()
		}
	}
	if initMax > sum {
		return initMax
	}
	return sum
}

// SelectIdleNodes picks count eligible idle whole nodes matching it.
// Elastic auto-managed pool nodes are preferred ahead of unlabelled nodes.
func SelectIdleNodes(
	nodes []corev1.Node,
	pods []corev1.Pod,
	pools []workspacev1alpha1.ResourcePool,
	it *workspacev1alpha1.InstanceType,
	count int32,
) ([]string, error) {
	if it == nil {
		return nil, fmt.Errorf("%w: instance type is required", ErrInvalidRequest)
	}
	if count < 1 {
		return nil, fmt.Errorf("%w: node count must be positive", ErrInvalidRequest)
	}
	busy := BusyWorkloadNodes(pods)
	type candidate struct {
		name     string
		autoPool bool
	}
	candidates := make([]candidate, 0, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		if !NodeIdleForAllocation(node, busy, pools, it) {
			continue
		}
		candidates = append(candidates, candidate{
			name:     node.Name,
			autoPool: node.Labels[wellknown.LabelAutoPool] != "",
		})
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].autoPool != candidates[j].autoPool {
			return candidates[i].autoPool
		}
		return candidates[i].name < candidates[j].name
	})
	if int32(len(candidates)) < count {
		return nil, &CapacityError{Needed: count, Found: int32(len(candidates))}
	}
	out := make([]string, 0, count)
	for i := int32(0); i < count; i++ {
		out = append(out, candidates[i].name)
	}
	return out, nil
}

// CountIdleNodes returns how many idle whole nodes currently match it.
func CountIdleNodes(
	nodes []corev1.Node,
	pods []corev1.Pod,
	pools []workspacev1alpha1.ResourcePool,
	it *workspacev1alpha1.InstanceType,
) int32 {
	if it == nil {
		return 0
	}
	busy := BusyWorkloadNodes(pods)
	var count int32
	for i := range nodes {
		if NodeIdleForAllocation(&nodes[i], busy, pools, it) {
			count++
		}
	}
	return count
}

// NodeIdleForAllocation reports whether one node is ready, unowned by any
// manual/dedicated pool, free of active workload pods, and fits flavor it.
func NodeIdleForAllocation(
	node *corev1.Node,
	busy map[string]bool,
	pools []workspacev1alpha1.ResourcePool,
	it *workspacev1alpha1.InstanceType,
) bool {
	if node == nil || it == nil {
		return false
	}
	if !node.DeletionTimestamp.IsZero() || !NodeReady(node) || node.Spec.Unschedulable {
		return false
	}
	if _, ok := node.Labels["node-role.kubernetes.io/control-plane"]; ok {
		return false
	}
	if _, ok := node.Labels["node-role.kubernetes.io/master"]; ok {
		return false
	}
	if node.Labels[wellknown.LabelNodePool] != "" ||
		node.Labels[wellknown.TaintDedicatedPool] != "" ||
		node.Labels[wellknown.TaintTidalPool] != "" ||
		node.Labels[wellknown.LabelNodeLifecycle] == wellknown.NodeLifecycleTidal {
		return false
	}
	if busy[node.Name] {
		return false
	}
	if hasBlockingTaint(node) {
		return false
	}
	if inManualOrDedicatedPool(node, pools) {
		return false
	}
	if len(it.Spec.NodeSelector) > 0 {
		if !labels.SelectorFromSet(it.Spec.NodeSelector).Matches(labels.Set(node.Labels)) {
			return false
		}
	}
	return nodeFitsFlavor(node, it)
}

func hasBlockingTaint(node *corev1.Node) bool {
	for _, t := range node.Spec.Taints {
		if t.Effect != corev1.TaintEffectNoSchedule && t.Effect != corev1.TaintEffectNoExecute {
			continue
		}
		if strings.HasPrefix(t.Key, "nvidia.com/") || strings.HasPrefix(t.Key, "node.kubernetes.io/") {
			continue
		}
		return true
	}
	return false
}

func inManualOrDedicatedPool(node *corev1.Node, pools []workspacev1alpha1.ResourcePool) bool {
	for i := range pools {
		pool := &pools[i]
		if len(pool.Spec.NodeSelector) == 0 {
			continue
		}
		if !labels.SelectorFromSet(pool.Spec.NodeSelector).Matches(labels.Set(node.Labels)) {
			continue
		}
		if pool.Annotations[wellknown.AnnotationAutoManaged] != "true" {
			return true
		}
		if poolBlocksAutoAllocate(pool) {
			return true
		}
	}
	return false
}

func poolBlocksAutoAllocate(pool *workspacev1alpha1.ResourcePool) bool {
	if pool == nil {
		return false
	}
	if pool.Spec.Availability != nil && pool.Spec.Availability.AllowAutoAllocate != nil {
		return !*pool.Spec.Availability.AllowAutoAllocate
	}
	if pool.Spec.Availability != nil && pool.Spec.Availability.Kind == workspacev1alpha1.ResourcePoolAvailabilityTidal {
		return true
	}
	return pool.Spec.BillingMode == wellknown.BillingSpot
}

// NodeHasTaintKey reports whether node currently carries a taint with key.
func NodeHasTaintKey(node *corev1.Node, key string) bool {
	if node == nil || key == "" {
		return false
	}
	for _, t := range node.Spec.Taints {
		if t.Key == key {
			return true
		}
	}
	return false
}

// NodeWarmingReady reports whether a newly joined node has passed readiness
// and hardware capability checks (GPU device plugin & RDMA HCA when required).
func NodeWarmingReady(node *corev1.Node, pool *workspacev1alpha1.ResourcePool) bool {
	if !NodeReady(node) || node.Spec.Unschedulable {
		return false
	}
	if pool != nil && pool.Spec.RDMAEnabled && !NodeHasRDMA(node) {
		return false
	}
	if (NodeGPUModel(node) != "" || node.Labels["gpu.nvidia.com/class"] != "") && NodeGPUCount(node) <= 0 {
		return false
	}
	return true
}

func nodeFitsFlavor(node *corev1.Node, it *workspacev1alpha1.InstanceType) bool {
	if it.Spec.CPU > 0 {
		cpu := nodeResourceQuantity(node, corev1.ResourceCPU)
		if cpu.MilliValue() < int64(it.Spec.CPU)*1000 {
			return false
		}
	}
	if strings.TrimSpace(it.Spec.Memory) != "" {
		want, err := resource.ParseQuantity(it.Spec.Memory)
		if err != nil {
			return false
		}
		mem := nodeResourceQuantity(node, corev1.ResourceMemory)
		if mem.Cmp(want) < 0 {
			return false
		}
	}
	gpus := NodeGPUCount(node)
	wantGPU := int32(0)
	if it.Spec.GPU != nil {
		wantGPU = *it.Spec.GPU
	}
	if wantGPU == 0 {
		if gpus > 0 {
			return false
		}
	} else if gpus < wantGPU {
		return false
	}
	if gpus > 0 && strings.TrimSpace(it.Spec.GPUType) != "" {
		want := GPUSlug(it.Spec.GPUType)
		have := GPUSlug(NodeGPUModel(node))
		if want != have {
			return false
		}
	}
	return true
}

func nodeResourceQuantity(node *corev1.Node, name corev1.ResourceName) resource.Quantity {
	if q, ok := node.Status.Allocatable[name]; ok {
		return q
	}
	return node.Status.Capacity[name]
}
