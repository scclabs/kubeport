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

// Package nodealloc implements pure, cluster-free idle-node eligibility checks
// and hardware flavor derivation for ResourcePool auto-allocation.
package nodealloc

import (
	"fmt"
	"slices"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

const nvidiaGPUResource = corev1.ResourceName("nvidia.com/gpu")
const rdmaResource = corev1.ResourceName("rdma/hca")

// NodeReady reports whether node has Ready=True.
func NodeReady(node *corev1.Node) bool {
	if node == nil {
		return false
	}
	for _, c := range node.Status.Conditions {
		if c.Type == corev1.NodeReady {
			return c.Status == corev1.ConditionTrue
		}
	}
	return false
}

// NodeGPUCount returns the allocatable NVIDIA GPU count (falling back to Capacity).
func NodeGPUCount(node *corev1.Node) int32 {
	if node == nil {
		return 0
	}
	if q, ok := node.Status.Allocatable[nvidiaGPUResource]; ok {
		return int32(q.Value())
	}
	if q, ok := node.Status.Capacity[nvidiaGPUResource]; ok {
		return int32(q.Value())
	}
	return 0
}

// NodeGPUModel reads the canonical GPU product label from a Node.
func NodeGPUModel(node *corev1.Node) string {
	if node == nil {
		return ""
	}
	return FirstNodeLabel(node.Labels,
		"nvidia.com/gpu.product",
		"gpu.nvidia.com/model",
		"accelerator",
		"kubeport.scclabs.dev/gpu-type",
	)
}

// NodeHasRDMA reports whether node advertises RDMA capability via labels or resources.
func NodeHasRDMA(node *corev1.Node) bool {
	if node == nil {
		return false
	}
	if node.Labels["kubeport.scclabs.dev/rdma"] == "true" || node.Labels["feature.node.kubernetes.io/network-rdma.available"] == "true" {
		return true
	}
	if q, ok := node.Status.Allocatable[rdmaResource]; ok && q.Value() > 0 {
		return true
	}
	if q, ok := node.Status.Capacity[rdmaResource]; ok && q.Value() > 0 {
		return true
	}
	return false
}

// NodeResource returns the node's allocatable resource value, falling back to capacity.
func NodeResource(node *corev1.Node, name corev1.ResourceName) int64 {
	if node == nil {
		return 0
	}
	if q, ok := node.Status.Allocatable[name]; ok && q.Value() > 0 {
		return q.Value()
	}
	if q, ok := node.Status.Capacity[name]; ok && q.Value() > 0 {
		return q.Value()
	}
	return 0
}

// FirstNodeLabel returns the first non-empty label value for the candidate keys.
func FirstNodeLabel(nodeLabels map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(nodeLabels[k]); v != "" {
			return v
		}
	}
	return ""
}

// GPUSlug normalizes a GPU model string into a canonical DNS-safe lowercase slug.
func GPUSlug(model string) string {
	up := strings.ToUpper(strings.TrimSpace(model))
	switch {
	case strings.Contains(up, "B300"):
		return "b300"
	case strings.Contains(up, "B200"):
		return "b200"
	case strings.Contains(up, "H200"):
		return "h200"
	case strings.Contains(up, "H100"):
		return "h100"
	case strings.Contains(up, "H800"):
		return "h800"
	case strings.Contains(up, "H20"):
		return "h20"
	case strings.Contains(up, "A100"):
		return "a100"
	case strings.Contains(up, "A800"):
		return "a800"
	case strings.Contains(up, "L40S"):
		return "l40s"
	case strings.Contains(up, "L40"):
		return "l40"
	case strings.Contains(up, "L20"):
		return "l20"
	case strings.Contains(up, "L4"):
		return "l4"
	case strings.Contains(up, "A40"):
		return "a40"
	case strings.Contains(up, "V100"):
		return "v100"
	case strings.Contains(up, "A10"):
		return "a10"
	case strings.Contains(up, "T4"):
		return "t4"
	case strings.Contains(up, "5090"):
		return "5090"
	case strings.Contains(up, "5080"):
		return "5080"
	case strings.Contains(up, "4090"):
		return "4090"
	case strings.Contains(up, "3090"):
		return "3090"
	case strings.Contains(up, "910B"):
		return "910b"
	case strings.Contains(up, "MI300X"):
		return "mi300x"
	}
	if up == "" {
		return "generic"
	}
	var b strings.Builder
	for _, r := range strings.ToLower(up) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
		} else if b.Len() > 0 && b.String()[b.Len()-1] != '-' {
			b.WriteByte('-')
		}
	}
	res := strings.Trim(b.String(), "-")
	if res == "" {
		return "generic"
	}
	return res
}

// GPUSliceCounts returns power-of-two GPU slice sizes up to maxGPU.
func GPUSliceCounts(maxGPU int32) []int32 {
	out := make([]int32, 0, 4)
	for n := int32(1); n < maxGPU; n *= 2 {
		out = append(out, n)
	}
	out = append(out, maxGPU)
	return out
}

// CPUSliceCounts returns standard CPU slice sizes up to maxCPU.
func CPUSliceCounts(maxCPU int32) []int32 {
	presets := []int32{2, 4, 8, 16, 32, 64}
	out := make([]int32, 0, 4)
	for _, c := range presets {
		if c < maxCPU {
			out = append(out, c)
		}
	}
	if len(out) == 0 || out[len(out)-1] != maxCPU {
		out = append(out, maxCPU)
	}
	return out
}

// InstanceTypesForNode derives standard sliced InstanceType specs for node,
// marking the maximum whole-node flavor with IsResourceSpec=true.
func InstanceTypesForNode(node *corev1.Node) []*workspacev1alpha1.InstanceType {
	if node == nil {
		return nil
	}
	cpuCores := max(int32(NodeResource(node, corev1.ResourceCPU)), 1)
	memGiB := max(int32(NodeResource(node, corev1.ResourceMemory)/(1<<30)), 1)
	gpuCount := NodeGPUCount(node)

	if gpuCount > 0 {
		gpuModel := NodeGPUModel(node)
		slug := GPUSlug(gpuModel)
		rdma := NodeHasRDMA(node) || node.Labels[wellknown.LabelNetworkRDMA] == "true"
		gpuSlices := GPUSliceCounts(gpuCount)
		out := make([]*workspacev1alpha1.InstanceType, 0, len(gpuSlices))
		for _, n := range gpuSlices {
			g := n
			sliceCPU := max(cpuCores*n/gpuCount, 1)
			sliceMem := max(memGiB*n/gpuCount, 1)
			displayModel := gpuModel
			if displayModel == "" {
				displayModel = strings.ToUpper(slug)
			}
			name := fmt.Sprintf("gpu-%s-%dx", slug, n)
			display := fmt.Sprintf("%d×%s (%dC / %dGi)", n, displayModel, sliceCPU, sliceMem)
			if rdma {
				name = fmt.Sprintf("gpu-%s-rdma-%dx", slug, n)
				display = fmt.Sprintf("%d×%s RDMA (%dC / %dGi)", n, displayModel, sliceCPU, sliceMem)
			}
			out = append(out, &workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{
					Name: name,
					Annotations: map[string]string{
						wellknown.AnnotationAutoManaged: "true",
					},
				},
				Spec: workspacev1alpha1.InstanceTypeSpec{
					DisplayName:    display,
					CPU:            sliceCPU,
					Memory:         fmt.Sprintf("%dGi", sliceMem),
					GPU:            &g,
					GPUType:        gpuModel,
					RDMA:           rdma,
					IsResourceSpec: n == gpuCount,
				},
			})
		}
		return out
	}

	cpuSlices := CPUSliceCounts(cpuCores)
	out := make([]*workspacev1alpha1.InstanceType, 0, len(cpuSlices))
	for _, c := range cpuSlices {
		sliceMem := max(memGiB*c/cpuCores, 1)
		out = append(out, &workspacev1alpha1.InstanceType{
			ObjectMeta: metav1.ObjectMeta{
				Name: fmt.Sprintf("cpu-%dc%dg", c, sliceMem),
				Annotations: map[string]string{
					wellknown.AnnotationAutoManaged: "true",
				},
			},
			Spec: workspacev1alpha1.InstanceTypeSpec{
				DisplayName:    fmt.Sprintf("CPU %dC / %dGi", c, sliceMem),
				CPU:            c,
				Memory:         fmt.Sprintf("%dGi", sliceMem),
				IsResourceSpec: c == cpuSlices[len(cpuSlices)-1],
			},
		})
	}
	return out
}

// SynthesizeInstanceTypesFromNodes deduplicates and sorts derived InstanceType
// specs across a set of nodes.
func SynthesizeInstanceTypesFromNodes(nodes []*corev1.Node) []*workspacev1alpha1.InstanceType {
	if len(nodes) == 0 {
		return nil
	}
	byName := map[string]*workspacev1alpha1.InstanceType{}
	for _, node := range nodes {
		for _, it := range InstanceTypesForNode(node) {
			if _, exists := byName[it.Name]; !exists {
				byName[it.Name] = it
			}
		}
	}
	out := make([]*workspacev1alpha1.InstanceType, 0, len(byName))
	for _, it := range byName {
		out = append(out, it)
	}
	slices.SortFunc(out, func(a, b *workspacev1alpha1.InstanceType) int {
		return strings.Compare(a.Name, b.Name)
	})
	return out
}
