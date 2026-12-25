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

package domain

import (
	"fmt"
	"testing"
)

func makeBenchPoolsAndTypes(numTypes, numNodes int) ([]ParsedInstanceType, []ParsedResourcePool) {
	types := make([]ParsedInstanceType, numTypes)
	for i := range types {
		types[i] = ParsedInstanceType{
			Name:        fmt.Sprintf("gpu-type-%d", i),
			DisplayName: fmt.Sprintf("GPU Type %d", i),
			CPU:         8,
			CPUString:   "8",
			CPUMillis:   8000,
			Memory:      "32Gi",
			MemoryBytes: 32 * 1024 * 1024 * 1024,
			GPUs:        1,
			GPUModel:    "5090",
		}
	}
	slots := make([]NodeSlotSnapshot, numNodes)
	for i := range slots {
		slots[i] = NodeSlotSnapshot{
			Node:          fmt.Sprintf("node-%d", i),
			FreeCPU:       48,
			FreeMemoryGiB: 192,
			FreeGPU:       4,
		}
	}
	pools := []ParsedResourcePool{{
		Name:      "pool-5090",
		GPUModel:  "5090",
		NodeSlots: slots,
	}}
	return types, pools
}

func BenchmarkProjectInstanceTypes_Scale100(b *testing.B) {
	types, pools := makeBenchPoolsAndTypes(50, 10)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for i := range types {
			_ = ProjectInstanceTypeView(&types[i], pools, false)
		}
	}
}

func BenchmarkProjectInstanceTypes_Scale10000(b *testing.B) {
	types, pools := makeBenchPoolsAndTypes(100, 500)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for i := range types {
			_ = ProjectInstanceTypeView(&types[i], pools, false)
		}
	}
}

func BenchmarkCatalogLookup_Scale10000(b *testing.B) {
	cat := NewCatalog(
		Kind{Name: "devbox", Kind: "DevBox", Group: "devbox.scclabs.dev", Version: "v1alpha1", Plural: "devboxes", Namespaced: true},
		Kind{Name: "traintask", Kind: "TrainTask", Group: "training.scclabs.dev", Version: "v1alpha1", Plural: "traintasks", Namespaced: true},
	)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for range 10000 {
			_, _ = cat.Lookup("devboxes.devbox.scclabs.dev")
		}
	}
}
