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

package apiserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/pkg/kinds"
)

// detectedHardwareSpec describes one compute flavor discovered from cluster
// InstanceType CRDs or live Kubernetes Node hardware.
type detectedHardwareSpec struct {
	InstanceType string `json:"instanceType"`
	GPUType      string `json:"gpuType,omitempty"`
	GPUCount     int64  `json:"gpuCount,omitempty"`
	CPUCores     int64  `json:"cpuCores,omitempty"`
	MemoryGiB    int64  `json:"memoryGiB,omitempty"`
	Source       string `json:"source"` // "instancetype" | "node"
}

type volcengineRefPrice struct {
	Metric      string
	UnitPrice   string
	Currency    string
	Description string
}

// volcengineReferencePrice maps detected GPU / CPU hardware to Volcengine
// (火山引擎) MLP / ECS pay-as-you-go reference unit prices (CNY per hour).
// Users can always manually adjust any generated rule via POST /v1/pricing.
func volcengineReferencePrice(spec *detectedHardwareSpec) volcengineRefPrice {
	if spec != nil && (spec.GPUCount > 0 || strings.TrimSpace(spec.GPUType) != "") {
		model := strings.ToUpper(strings.TrimSpace(spec.GPUType))
		if model == "" {
			model = strings.ToUpper(spec.InstanceType)
		}
		switch {
		case strings.Contains(model, "H100") || strings.Contains(model, "H800"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "58.00",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA H800/H100 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "H20"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "32.00",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA H20 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "A100") || strings.Contains(model, "A800"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "28.00",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA A100/A800 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "910B") || strings.Contains(model, "ASCEND"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "26.00",
				Currency:    "CNY",
				Description: "火山引擎参考价 · Ascend 910B 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "L40"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "16.00",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA L40/L40S 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "V100"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "14.00",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA V100 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "L20"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "12.50",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA L20 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "A10"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "9.50",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA A10 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "T4"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "5.80",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA T4 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "4090"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "4.20",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA RTX 4090 按量计费（元/卡·时，可手动调整）",
			}
		case strings.Contains(model, "3090"):
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "2.80",
				Currency:    "CNY",
				Description: "火山引擎参考价 · NVIDIA RTX 3090 按量计费（元/卡·时，可手动调整）",
			}
		default:
			label := strings.TrimSpace(spec.GPUType)
			if label == "" {
				label = "GPU"
			}
			return volcengineRefPrice{
				Metric:      "gpu-hour",
				UnitPrice:   "18.00",
				Currency:    "CNY",
				Description: fmt.Sprintf("火山引擎参考价 · %s 按量计费（元/卡·时，可手动调整）", label),
			}
		}
	}
	return volcengineRefPrice{
		Metric:      "cpu-hour",
		UnitPrice:   "0.25",
		Currency:    "CNY",
		Description: "火山引擎参考价 · 通用计算 CPU 按量计费（元/核·时，可手动调整）",
	}
}

// syncSpecPrices probes cluster hardware (InstanceType CRDs + Kubernetes Nodes),
// generates Volcengine reference pricing rules, and saves them without
// overwriting manually adjusted rules unless overwrite=true is requested.
func (s *Server) syncSpecPrices(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Overwrite bool `json:"overwrite"`
	}
	if r.Body != nil {
		if raw, err := readBody(w, r); err == nil && len(raw) > 0 {
			_ = json.Unmarshal(raw, &req)
		}
	}

	detected := s.probeClusterHardware(r.Context())

	created := 0
	updated := 0
	skipped := 0
	for i := range detected {
		spec := &detected[i]
		ref := volcengineReferencePrice(spec)
		id := SpecPriceID(spec.InstanceType, "", ref.Metric)
		_, exists := s.prices.get(id)
		if exists && !req.Overwrite {
			skipped++
			continue
		}
		rec := &SpecPriceRecord{
			ID:           id,
			InstanceType: spec.InstanceType,
			Metric:       ref.Metric,
			UnitPrice:    ref.UnitPrice,
			Currency:     ref.Currency,
			Description:  ref.Description,
		}
		s.prices.upsert(rec)
		if exists {
			updated++
		} else {
			created++
		}
	}

	// Ensure baseline storage reference rule exists as well.
	storageID := SpecPriceID("*", "", "storage-gib-hour")
	if _, exists := s.prices.get(storageID); !exists || req.Overwrite {
		s.prices.upsert(&SpecPriceRecord{
			ID:           storageID,
			InstanceType: "*",
			Metric:       "storage-gib-hour",
			UnitPrice:    "0.0012",
			Currency:     "CNY",
			Description:  "火山引擎参考价 · 持久化存储卷按量计费（元/GiB·时，可手动调整）",
		})
		if exists {
			updated++
		} else {
			created++
		}
	} else {
		skipped++
	}

	items := s.prices.list(nil)
	writeJSON(w, http.StatusOK, map[string]any{
		"source":   "volcengine-reference",
		"detected": detected,
		"created":  created,
		"updated":  updated,
		"skipped":  skipped,
		"items":    items,
		"total":    len(items),
	})
}

func (s *Server) probeClusterHardware(ctx context.Context) []detectedHardwareSpec {
	byName := map[string]detectedHardwareSpec{}

	// 1. Probe InstanceType CRDs defined in the cluster.
	if dyn, err := s.localDynClient(); err == nil {
		if k, kErr := kinds.LookupKind("InstanceType"); kErr == nil {
			if list, lErr := dyn.Resource(kinds.GVR(&k)).List(ctx, metav1.ListOptions{}); lErr == nil {
				for i := range list.Items {
					spec := hardwareSpecFromInstanceType(&list.Items[i])
					if spec.InstanceType != "" {
						byName[spec.InstanceType] = spec
					}
				}
			}
		}
	}

	// 2. Probe live Kubernetes Node hardware (GPU product/capacity + CPU/Memory).
	if s.localCfg != nil {
		if cs, err := kubernetes.NewForConfig(s.localCfg); err == nil {
			if nodes, nErr := cs.CoreV1().Nodes().List(ctx, metav1.ListOptions{}); nErr == nil {
				for i := range nodes.Items {
					for _, spec := range hardwareSpecsFromNode(&nodes.Items[i]) {
						if _, exists := byName[spec.InstanceType]; !exists {
							byName[spec.InstanceType] = spec
						}
					}
				}
			}
		}
	}

	// Fallback baseline if cluster has no InstanceTypes and nodes could not be listed.
	if len(byName) == 0 {
		byName["cpu-standard"] = detectedHardwareSpec{
			InstanceType: "cpu-standard",
			CPUCores:     4,
			MemoryGiB:    16,
			Source:       "node",
		}
	}

	out := make([]detectedHardwareSpec, 0, len(byName))
	for _, v := range byName {
		out = append(out, v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InstanceType < out[j].InstanceType })
	return out
}

func hardwareSpecFromInstanceType(u *unstructured.Unstructured) detectedHardwareSpec {
	name := strings.TrimSpace(u.GetName())
	gpuCount, _, _ := unstructured.NestedInt64(u.Object, "spec", "gpu")
	gpuType, _, _ := unstructured.NestedString(u.Object, "spec", "gpuType")
	cpuCores, _, _ := unstructured.NestedInt64(u.Object, "spec", "cpu")
	return detectedHardwareSpec{
		InstanceType: name,
		GPUType:      strings.TrimSpace(gpuType),
		GPUCount:     gpuCount,
		CPUCores:     cpuCores,
		Source:       "instancetype",
	}
}

func hardwareSpecsFromNode(node *corev1.Node) []detectedHardwareSpec {
	if node == nil {
		return nil
	}
	labels := node.Labels
	gpuQty := node.Status.Capacity[corev1.ResourceName("nvidia.com/gpu")]
	gpuCount := gpuQty.Value()
	if gpuCount == 0 {
		if q, ok := node.Status.Capacity[corev1.ResourceName("huawei.com/Ascend910")]; ok {
			gpuCount = q.Value()
		}
	}
	cpuCores := node.Status.Capacity.Cpu().Value()
	memGiB := node.Status.Capacity.Memory().Value() / (1 << 30)

	if gpuCount > 0 {
		gpuModel := firstLabel(labels,
			"nvidia.com/gpu.product",
			"gpu.nvidia.com/model",
			"accelerator",
			"kubeport.scclabs.dev/gpu-type",
		)
		slug := normalizeGPUModelSlug(gpuModel)
		var out []detectedHardwareSpec
		// Generate single-card flavor and full-node flavor when multi-GPU node.
		out = append(out, detectedHardwareSpec{
			InstanceType: fmt.Sprintf("gpu-%s-1x", slug),
			GPUType:      gpuModel,
			GPUCount:     1,
			CPUCores:     max(cpuCores/gpuCount, 1),
			MemoryGiB:    max(memGiB/gpuCount, 1),
			Source:       "node",
		})
		if gpuCount > 1 {
			out = append(out, detectedHardwareSpec{
				InstanceType: fmt.Sprintf("gpu-%s-%dx", slug, gpuCount),
				GPUType:      gpuModel,
				GPUCount:     gpuCount,
				CPUCores:     cpuCores,
				MemoryGiB:    memGiB,
				Source:       "node",
			})
		}
		return out
	}

	// CPU-only node: synthesize a clean standard CPU flavor based on node capacity.
	flavor := "cpu-standard"
	switch {
	case cpuCores >= 32:
		flavor = "cpu-16c32g"
	case cpuCores >= 16:
		flavor = "cpu-8c16g"
	case cpuCores >= 8:
		flavor = "cpu-4c8g"
	}
	return []detectedHardwareSpec{
		{
			InstanceType: flavor,
			CPUCores:     cpuCores,
			MemoryGiB:    memGiB,
			Source:       "node",
		},
	}
}

func firstLabel(labels map[string]string, keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(labels[k]); v != "" {
			return v
		}
	}
	return ""
}

func normalizeGPUModelSlug(model string) string {
	up := strings.ToUpper(strings.TrimSpace(model))
	switch {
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
	case strings.Contains(up, "V100"):
		return "v100"
	case strings.Contains(up, "A10"):
		return "a10"
	case strings.Contains(up, "T4"):
		return "t4"
	case strings.Contains(up, "4090"):
		return "4090"
	case strings.Contains(up, "3090"):
		return "3090"
	case strings.Contains(up, "910B"):
		return "910b"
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
