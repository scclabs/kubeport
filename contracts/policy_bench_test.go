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

package contracts

import "testing"

func benchLookupResource(b *testing.B, lookups int) {
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for range lookups {
			_, _ = LookupResource("workspace.scclabs.dev", "v1alpha1", "workspaces")
			_, _ = LookupResourceByPlural("workspaces")
		}
	}
}

func BenchmarkLookupResource_Scale100(b *testing.B) {
	benchLookupResource(b, 100)
}

func BenchmarkLookupResource_Scale10000(b *testing.B) {
	benchLookupResource(b, 10000)
}

func BenchmarkExampleObjectAllCRDs(b *testing.B) {
	crds, err := LoadCRDs()
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for i := range crds {
			_ = ExampleObject(&crds[i])
			_ = PatchExampleObject(&crds[i])
		}
	}
}
