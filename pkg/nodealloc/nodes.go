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
	corev1 "k8s.io/api/core/v1"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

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
