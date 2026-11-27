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

package order

import (
	"errors"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func testWholeIT() *workspacev1alpha1.InstanceType {
	g := int32(8)
	return &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h800-8x"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			CPU:            64,
			Memory:         "512Gi",
			GPU:            &g,
			GPUType:        "NVIDIA-H800",
			IsResourceSpec: true,
		},
	}
}

func TestQuoteForAndProratedRefund(t *testing.T) {
	q, err := QuoteFor(testWholeIT(), "gpu-hour", "1.00", "CNY", 2, 1)
	if err != nil {
		t.Fatalf("QuoteFor: %v", err)
	}
	// 1.00 * 8 GPUs * 24h * 1d * 2 nodes = 384.00
	if q.TotalPrice != "384.00" || q.TotalHours != 24 || q.UnitsPerNode != "8" {
		t.Fatalf("unexpected quote: %+v", q)
	}

	refund, err := ProratedRefund("384.00", 24, 18)
	if err != nil || refund != "288.00" {
		t.Fatalf("ProratedRefund(18/24) = %q, %v (want 288.00)", refund, err)
	}

	start := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	exp := start.Add(24 * time.Hour)
	if rem := RemainingWholeHours(&start, &exp, 24, start.Add(6*time.Hour)); rem != 18 {
		t.Fatalf("RemainingWholeHours = %d, want 18", rem)
	}
}

func TestQuoteRejectsSlicedFlavor(t *testing.T) {
	it := testWholeIT()
	it.Spec.IsResourceSpec = false
	if _, err := QuoteFor(it, "gpu-hour", "1.00", "CNY", 1, 1); !errors.Is(err, ErrNotWholeNode) {
		t.Fatalf("expected ErrNotWholeNode, got %v", err)
	}
}

func TestQuoteLogicalQuotaAndOverageGPUHours(t *testing.T) {
	q, err := QuoteLogicalQuota("h800", true, 16, 2, "2.50", "CNY")
	if err != nil {
		t.Fatalf("QuoteLogicalQuota: %v", err)
	}
	// 16 GPUs * 24h * 2d * 2.50 = 1920.00
	if q.TotalPrice != "1920.00" || q.TotalHours != 48 || !q.RDMA {
		t.Fatalf("unexpected LogicalQuotaQuote: %+v", q)
	}

	if _, err := QuoteLogicalQuota("", false, 8, 1, "1.00", "CNY"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest for empty gpuModel, got %v", err)
	}

	overZero, err := ComputeOverageGPUHours("12", 16, "1")
	if err != nil || overZero != "0" {
		t.Fatalf("under-quota overage = %q, %v (want 0)", overZero, err)
	}
	overExact, err := ComputeOverageGPUHours("16.0000", 16, "1")
	if err != nil || overExact != "0" {
		t.Fatalf("exact-quota overage = %q, %v (want 0)", overExact, err)
	}
	overPos, err := ComputeOverageGPUHours("22.5", 16, "1")
	if err != nil || overPos != "6.5" {
		t.Fatalf("positive overage = %q, %v (want 6.5)", overPos, err)
	}
}
