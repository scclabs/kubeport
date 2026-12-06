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

package k8sproxy

import (
	"encoding/json"
	"fmt"
	"testing"
)

func makeSanitizeListPayload(n int, withStripped bool) []byte {
	items := make([]map[string]any, n)
	for i := range items {
		meta := map[string]any{
			"name":              fmt.Sprintf("box-%d", i),
			"namespace":         "team-a",
			"creationTimestamp": "2026-12-01T00:00:00Z",
		}
		if withStripped {
			meta["managedFields"] = []any{map[string]any{"manager": "kubectl"}}
		}
		items[i] = map[string]any{
			"apiVersion": "devbox.scclabs.dev/v1alpha1",
			"kind":       "DevBox",
			"metadata":   meta,
			"spec":       map[string]any{"image": "nvcr.io/nvidia/pytorch:25.08-py3", "desiredState": "Running"},
		}
	}
	raw, _ := json.Marshal(map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBoxList",
		"items":      items,
	})
	return raw
}

func BenchmarkProcessJSONBody_Clean_Scale100(b *testing.B) {
	raw := makeSanitizeListPayload(100, false)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = sanitizeJSONBody(raw)
	}
}

func BenchmarkProcessJSONBody_Clean_Scale10000(b *testing.B) {
	raw := makeSanitizeListPayload(10000, false)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = sanitizeJSONBody(raw)
	}
}

func BenchmarkProcessJSONBody_Dirty_Scale100(b *testing.B) {
	raw := makeSanitizeListPayload(100, true)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = sanitizeJSONBody(raw)
	}
}
