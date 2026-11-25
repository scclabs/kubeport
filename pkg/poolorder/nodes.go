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
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/labels"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/wallet"
)

// CapacityError reports that fewer sellable nodes exist than the order needs.
type CapacityError struct {
	Needed int32
	Found  int32
}

func (e *CapacityError) Error() string {
	return fmt.Sprintf("only %d sellable node(s) match the flavor, order needs %d", e.Found, e.Needed)
}

// SelectNodes chooses count eligible nodes for a whole-node reservation.
//
// Eligibility is intentionally conservative: a node is sellable only if it is
// Ready, schedulable, not a control-plane, not manually pinned (label
// kubeport.scclabs.dev/pool), not already in a dedicated or manual pool, not
// claimed by another in-flight order, carries no blocking taint, and matches
// the flavor's CPU / memory / GPU shape. Elastic-pool nodes are preferred so a
// purchase carves capacity out of the shared pool rather than taking a node an
// administrator prepared for something else.
//
// claimed maps node name -> order name. The caller builds it from orders that
// are Pending, Provisioning or Active; passing the current order's own name is
// harmless because its nodes are already recorded in its status.
func SelectNodes(
	nodes []corev1.Node,
	pools []workspacev1alpha1.ResourcePool,
	claimed map[string]string,
	it *workspacev1alpha1.InstanceType,
	count int32,
) ([]string, error) {
	if it == nil {
		return nil, fmt.Errorf("%w: instance type is required", ErrInvalidRequest)
	}
	if count < 1 {
		return nil, fmt.Errorf("%w: node count must be positive", ErrInvalidRequest)
	}
	type candidate struct {
		name     string
		autoPool bool
	}
	candidates := make([]candidate, 0, len(nodes))
	for i := range nodes {
		node := &nodes[i]
		if !NodeSellable(node, pools, claimed, it) {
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

// NodeSellable reports whether one node can fulfill the flavor.
func NodeSellable(
	node *corev1.Node,
	pools []workspacev1alpha1.ResourcePool,
	claimed map[string]string,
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
	// A node an administrator pinned by hand is not inventory we may sell.
	if node.Labels[wellknown.LabelNodePool] != "" || node.Labels[wellknown.TaintDedicatedPool] != "" {
		return false
	}
	if _, taken := claimed[node.Name]; taken {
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
		// Device-plugin and node-lifecycle taints are expected on healthy GPU
		// nodes and are already tolerated by kubeport workloads.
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
		// Auto-managed elastic pools are the inventory we are carving from.
		if pool.Annotations[wellknown.AnnotationAutoManaged] == "true" {
			continue
		}
		if len(pool.Spec.NodeSelector) == 0 {
			continue
		}
		if labels.SelectorFromSet(pool.Spec.NodeSelector).Matches(labels.Set(node.Labels)) {
			return true
		}
	}
	return false
}

func nodeFitsFlavor(node *corev1.Node, it *workspacev1alpha1.InstanceType) bool {
	if it.Spec.CPU > 0 {
		cpu := nodeResource(node, corev1.ResourceCPU)
		if cpu.MilliValue() < int64(it.Spec.CPU)*1000 {
			return false
		}
	}
	if strings.TrimSpace(it.Spec.Memory) != "" {
		want, err := resource.ParseQuantity(it.Spec.Memory)
		if err != nil {
			return false
		}
		mem := nodeResource(node, corev1.ResourceMemory)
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
		// A CPU-only whole-node flavor must never consume a GPU node at CPU
		// prices: that is the fastest way to turn a profit into a loss.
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

func nodeResource(node *corev1.Node, name corev1.ResourceName) resource.Quantity {
	if q, ok := node.Status.Allocatable[name]; ok {
		return q
	}
	return node.Status.Capacity[name]
}

// OrderPoolName derives the ResourcePool name for an order. The result is a
// DNS label (max 63 characters) because it becomes the value of
// kubeport.scclabs.dev/pool on every reserved node.
func OrderPoolName(orderName string) string {
	slug := wallet.Slug(orderName)
	if slug == "" {
		slug = "order"
	}
	name := "kp-" + slug
	if len(name) <= 63 {
		return name
	}
	sum := sha256.Sum256([]byte(orderName))
	suffix := hex.EncodeToString(sum[:4])
	cut := 63 - len(suffix) - 1
	if cut < 1 {
		cut = 1
	}
	return strings.Trim(name[:cut], "-") + "-" + suffix
}
