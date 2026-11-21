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
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// Extended resource names the platform uses for accelerators and fabric.
const (
	// ResourceNVIDIA is the legacy NVIDIA GPU device plugin resource.
	ResourceNVIDIA = "nvidia.com/gpu"
	// ResourceRDMA is the RDMA device plugin resource.
	ResourceRDMA = "rdma/hca"
	// ResourceGPU is the platform-wide alias workloads may request.
	ResourceGPU = "gpu"
)

// GPUResourceName returns the extended resource key for a GPU type.
//
// H800 / A100 / H100 style data-centre cards all register under
// nvidia.com/gpu; AMD and custom device plugins register their own key, which
// the InstanceType carries verbatim via GPUType when it contains a slash.
func GPUResourceName(gpuType string) string {
	if strings.Contains(gpuType, "/") {
		return gpuType
	}
	return ResourceNVIDIA
}

// Quantity parses a Kubernetes quantity, tolerating a bare byte count.
func Quantity(value string) (resource.Quantity, error) {
	if value == "" {
		return resource.Quantity{}, fmt.Errorf("empty quantity")
	}
	q, err := resource.ParseQuantity(value)
	if err != nil {
		return resource.Quantity{}, fmt.Errorf("parse quantity %q: %w", value, err)
	}
	return q, nil
}

// MustQuantity parses a quantity and falls back to zero on error. It exists
// because spec fields already passed CRD validation, so a parse failure is a
// programming error rather than user input.
func MustQuantity(value string) resource.Quantity {
	q, err := Quantity(value)
	if err != nil {
		return *resource.NewQuantity(0, resource.DecimalSI)
	}
	return q
}

// ResourceList converts a platform InstanceType into a Kubernetes resource
// request/limit map.
//
// This is the single conversion point for every workload module: devbox,
// train, infer, rl and sandbox all request capacity the same way, so a flavor
// change never has to be re-implemented five times.
func ResourceList(it *workspacev1alpha1.InstanceTypeSpec) corev1.ResourceList {
	out := corev1.ResourceList{}
	if it == nil {
		return out
	}
	if it.CPU > 0 {
		q := *resource.NewQuantity(int64(it.CPU), resource.DecimalSI)
		out[corev1.ResourceCPU] = q
	}
	if mem, err := Quantity(it.Memory); err == nil {
		out[corev1.ResourceMemory] = mem
	}
	if it.EphemeralStorage != "" {
		if disk, err := Quantity(it.EphemeralStorage); err == nil {
			out[corev1.ResourceEphemeralStorage] = disk
		}
	}
	if it.GPU != nil && *it.GPU > 0 {
		out[corev1.ResourceName(GPUResourceName(it.GPUType))] = *resource.NewQuantity(int64(*it.GPU), resource.DecimalSI)
	}
	if it.RDMA {
		out[corev1.ResourceName(ResourceRDMA)] = *resource.NewQuantity(1, resource.DecimalSI)
	}
	return out
}

// GPUs returns the requested GPU card count of a flavor.
func GPUs(it *workspacev1alpha1.InstanceTypeSpec) int32 {
	if it == nil || it.GPU == nil {
		return 0
	}
	return *it.GPU
}

// Toleration converts a flavor's tolereation into a corev1 toleration.
func Toleration(t *workspacev1alpha1.InstanceTypeToleration) *corev1.Toleration {
	if t == nil {
		return nil
	}
	out := &corev1.Toleration{Key: t.Key, Operator: corev1.TolerationOperator(t.Operator), Value: t.Value, Effect: corev1.TaintEffect(t.Effect)}
	if out.Operator == "" {
		if out.Value != "" {
			out.Operator = corev1.TolerationOpEqual
		} else {
			out.Operator = corev1.TolerationOpExists
		}
	}
	return out
}

// CopyStrings returns a defensive copy of s (nil-safe).
func CopyStrings(s []string) []string {
	if s == nil {
		return nil
	}
	out := make([]string, len(s))
	copy(out, s)
	return out
}

// CopyMap returns a defensive copy of m (nil-safe).
func CopyMap(m map[string]string) map[string]string {
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// MergeMaps overlays src onto dst and returns dst, allocating when needed.
func MergeMaps(dst, src map[string]string) map[string]string {
	// Always return a writable map. Returning dst as-is when src is empty
	// hands back nil for two empty inputs, and every caller that then sets a
	// key of its own — sandboxpack.Pod adding HOME to the pool's env — panics
	// on a nil map at the moment its input is most ordinary.
	if dst == nil {
		dst = make(map[string]string, len(src))
	}
	if len(src) == 0 {
		return dst
	}
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
