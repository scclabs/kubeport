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

package kinds

import (
	"fmt"
	"testing"
)

func benchCatalogLookup(b *testing.B, extraKinds, lookups int) {
	extra := make([]Kind, extraKinds)
	for i := range extra {
		extra[i] = Kind{
			Name:       fmt.Sprintf("kind%d", i),
			Kind:       fmt.Sprintf("Kind%d", i),
			Group:      fmt.Sprintf("grp%d.scclabs.dev", i%12),
			Version:    "v1alpha1",
			Plural:     fmt.Sprintf("kinds%d", i),
			Namespaced: true,
			Aliases:    []string{fmt.Sprintf("k%d", i)},
		}
	}
	cat := NewCatalog(extra...)
	target := fmt.Sprintf("kinds%d.grp%d.scclabs.dev", extraKinds-1, (extraKinds-1)%12)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		for range lookups {
			_, _ = cat.Lookup(target)
		}
	}
}

func BenchmarkCatalogLookup_Scale100(b *testing.B) {
	benchCatalogLookup(b, 40, 100)
}

func BenchmarkCatalogLookup_Scale10000(b *testing.B) {
	benchCatalogLookup(b, 200, 10000)
}
