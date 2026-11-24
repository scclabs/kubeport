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

package controller

import (
	"context"
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// NodeHardwareProbeReconciler watches cluster Nodes directly so InstanceType
// CRDs are synthesized automatically from hardware capabilities even when no
// ResourcePool has been created yet.
type NodeHardwareProbeReconciler struct {
	client.Client
}

// SetupWithManager registers the node-level hardware probe controller.
func (r *NodeHardwareProbeReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Node{}).
		Named("instancetype-hardware-probe").
		Complete(r)
}

// Reconcile ensures sliced InstanceType CRDs exist for the reconciled Node.
func (r *NodeHardwareProbeReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var node corev1.Node
	if err := r.Get(ctx, req.NamespacedName, &node); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	ensureHardwareInstanceTypes(ctx, r.Client, []*corev1.Node{&node})
	return ctrl.Result{}, nil
}

// ensureHardwareInstanceTypes probes the given nodes' physical hardware and
// creates missing sliced InstanceType CRDs (marking the whole-node maximum
// flavor with IsResourceSpec=true). Existing InstanceTypes are never
// overwritten so manual administrator adjustments are always preserved.
func ensureHardwareInstanceTypes(ctx context.Context, c client.Client, nodes []*corev1.Node) {
	candidates := synthesizeInstanceTypesFromNodes(nodes)
	for _, it := range candidates {
		var existing workspacev1alpha1.InstanceType
		err := c.Get(ctx, client.ObjectKey{Name: it.Name}, &existing)
		if err == nil {
			continue
		}
		if !apierrors.IsNotFound(err) {
			continue
		}
		_ = c.Create(ctx, it)
	}
}

func (r *ResourcePoolReconciler) ensureHardwareInstanceTypes(ctx context.Context, nodes []*corev1.Node) {
	ensureHardwareInstanceTypes(ctx, r.Client, nodes)
}

// synthesizeInstanceTypesFromNodes derives standard sliced InstanceType specs
// from live node hardware, marking the maximum whole-node flavor as
// IsResourceSpec=true for ResourcePool governance.
func synthesizeInstanceTypesFromNodes(nodes []*corev1.Node) []*workspacev1alpha1.InstanceType {
	if len(nodes) == 0 {
		return nil
	}
	byName := map[string]*workspacev1alpha1.InstanceType{}
	for _, node := range nodes {
		for _, it := range instanceTypesForNode(node) {
			if _, exists := byName[it.Name]; !exists {
				byName[it.Name] = it
			}
		}
	}
	out := make([]*workspacev1alpha1.InstanceType, 0, len(byName))
	for _, it := range byName {
		out = append(out, it)
	}
	return out
}

func instanceTypesForNode(node *corev1.Node) []*workspacev1alpha1.InstanceType {
	if node == nil {
		return nil
	}
	cpuCores := int32(node.Status.Capacity.Cpu().Value())
	if cpuCores < 1 {
		cpuCores = 1
	}
	memGiB := int32(node.Status.Capacity.Memory().Value() / (1 << 30))
	if memGiB < 1 {
		memGiB = 1
	}
	gpuCount := nodeGPUCount(node)

	if gpuCount > 0 {
		gpuModel := firstNodeLabel(node.Labels,
			"nvidia.com/gpu.product",
			"gpu.nvidia.com/model",
			"accelerator",
			"kubeport.scclabs.dev/gpu-type",
		)
		slug := gpuModelSlug(gpuModel)
		slices := gpuSliceCounts(gpuCount)
		out := make([]*workspacev1alpha1.InstanceType, 0, len(slices))
		for _, n := range slices {
			g := n
			sliceCPU := max(cpuCores*n/gpuCount, 1)
			sliceMem := max(memGiB*n/gpuCount, 1)
			displayModel := gpuModel
			if displayModel == "" {
				displayModel = strings.ToUpper(slug)
			}
			out = append(out, &workspacev1alpha1.InstanceType{
				ObjectMeta: metav1.ObjectMeta{
					Name: fmt.Sprintf("gpu-%s-%dx", slug, n),
					Annotations: map[string]string{
						wellknown.AnnotationAutoManaged: "true",
					},
				},
				Spec: workspacev1alpha1.InstanceTypeSpec{
					DisplayName:    fmt.Sprintf("%d×%s (%dC / %dGi)", n, displayModel, sliceCPU, sliceMem),
					CPU:            sliceCPU,
					Memory:         fmt.Sprintf("%dGi", sliceMem),
					GPU:            &g,
					GPUType:        gpuModel,
					IsResourceSpec: n == gpuCount,
				},
			})
		}
		return out
	}

	// CPU-only node: synthesize power-of-two slices up to the node's CPU capacity.
	cpuSlices := cpuSliceCounts(cpuCores)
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

func gpuSliceCounts(maxGPU int32) []int32 {
	out := make([]int32, 0, 4)
	for n := int32(1); n < maxGPU; n *= 2 {
		out = append(out, n)
	}
	out = append(out, maxGPU)
	return out
}

func cpuSliceCounts(maxCPU int32) []int32 {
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

func firstNodeLabel(labels map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(labels[k]); v != "" {
			return v
		}
	}
	return ""
}

func gpuModelSlug(model string) string {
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
