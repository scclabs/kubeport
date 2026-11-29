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

import "testing"

func TestCatalogCoreAndDynamicLookup(t *testing.T) {
	cat := NewCatalog()

	for _, alias := range []string{"ns", "namespaces", "pvc", "pvcs", "svc", "pod", "ev"} {
		if _, ok := cat.Lookup(alias); !ok {
			t.Fatalf("expected core alias %q in catalog", alias)
		}
	}
	ns, ok := cat.Lookup("namespace")
	if !ok || ns.APIVersion() != "v1" || !ns.ClusterScoped || ns.Namespaced {
		t.Fatalf("unexpected Namespace entry: %+v", ns)
	}

	devbox := Kind{
		Name:       "devbox",
		Kind:       "DevBox",
		Group:      "devbox.scclabs.dev",
		Version:    "v1alpha1",
		Plural:     "devboxes",
		Namespaced: true,
		Aliases:    []string{"db", "box"},
	}
	cat.ReplaceDiscovered([]Kind{devbox})

	if _, ok := cat.Lookup("ns"); !ok {
		t.Fatal("ReplaceDiscovered dropped built-in core kind")
	}
	for _, query := range []string{"devbox", "devboxes", "db", "devboxes.devbox.scclabs.dev", "devbox.scclabs.dev/devbox"} {
		got, found := cat.Lookup(query)
		if !found || got.Kind != "DevBox" || got.APIVersion() != "devbox.scclabs.dev/v1alpha1" {
			t.Fatalf("Lookup(%q) = (%+v, %v)", query, got, found)
		}
	}

	// Replacing again removes old CRDs while preserving built-ins.
	cat.ReplaceDiscovered(nil)
	if _, ok := cat.Lookup("devbox"); ok {
		t.Fatal("expected discovered DevBox cleared when discovery returns none")
	}
	if _, ok := cat.Lookup("pvc"); !ok {
		t.Fatal("built-in PVC must survive empty discovery refresh")
	}
}
