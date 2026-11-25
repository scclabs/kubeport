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

// Package poolorder implements the pure half of the paid resource-group flow:
// quoting a whole-node reservation and choosing which idle nodes fulfill it.
//
// It is deliberately cluster-free. The controller owns API reads and writes;
// everything that decides "what does this cost" and "which nodes are sellable"
// lives here, where it can be tested without envtest.
package poolorder

import (
	"strings"

	corev1 "k8s.io/api/core/v1"

	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// NodeGPUCount returns a node's allocatable GPU count, falling back to capacity
// when the device plugin publishes no allocatable entry.
func NodeGPUCount(node *corev1.Node) int32 {
	if node == nil {
		return 0
	}
	key := corev1.ResourceName(kubeutil.ResourceNVIDIA)
	if q, ok := node.Status.Allocatable[key]; ok {
		return int32(q.Value())
	}
	if q, ok := node.Status.Capacity[key]; ok {
		return int32(q.Value())
	}
	return 0
}

// NodeGPUModel returns the accelerator model advertised by the node, or "".
func NodeGPUModel(node *corev1.Node) string {
	if node == nil {
		return ""
	}
	for _, k := range []string{
		"nvidia.com/gpu.product",
		"gpu.nvidia.com/model",
		"accelerator",
		"kubeport.scclabs.dev/gpu-type",
	} {
		if v := strings.TrimSpace(node.Labels[k]); v != "" {
			return v
		}
	}
	return ""
}

// GPUSlug normalizes an accelerator model into the short token used in
// InstanceType and ResourcePool names ("NVIDIA H100 80GB" -> "h100").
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

// NodeReady reports whether the kubelet says the node is Ready.
func NodeReady(node *corev1.Node) bool {
	if node == nil {
		return false
	}
	for i := range node.Status.Conditions {
		if node.Status.Conditions[i].Type == corev1.NodeReady {
			return node.Status.Conditions[i].Status == corev1.ConditionTrue
		}
	}
	return false
}
