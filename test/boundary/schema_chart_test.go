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

package boundary

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
)

// typeMeta is the slice of a CustomResourceDefinition this test reads.
//
// It is decoded with sigs.k8s.io/yaml rather than a YAML library because that
// one goes through encoding/json, so `apiVersion`, `kind` and `spec.names.kind`
// land in the same case-insensitive way the API server sees them. Anything
// stricter would make the test disagree with the chart about a capital letter.
type typeMeta struct {
	Spec struct {
		Group string `json:"group"`
		Names struct {
			Kind       string   `json:"kind"`
			Plural     string   `json:"plural"`
			ShortNames []string `json:"shortNames"`
		} `json:"names"`
		Scope string `json:"scope"`
	} `json:"spec"`
}

// TestSchemaCatalogCoversTheChart asserts that every kind the chart installs
// has a schema entry and a matching pkg/kinds registration.
//
// The catalog started as the dozen kinds an agent reaches for first, and the
// chart shipped thirty-two — so `kpctl schema clouddisk` answered "unknown kind"
// for an object the operator reconciles, and an agent that cannot introspect a
// kind invents its fields. The chart's CRDs are the definition of "a kind this
// product has", which makes them the right thing to hold both pkg/schema and
// pkg/kinds against: adding or renaming a CRD without updating them fails here
// rather than in a tenant's manifest or a 404 from a spoke API server.
func TestSchemaCatalogCoversTheChart(t *testing.T) {
	root := repoRoot(t)
	crds, err := filepath.Glob(filepath.Join(root, "charts", "kp-cluster", "crds", "*.yaml"))
	if err != nil {
		t.Fatalf("glob CRDs: %v", err)
	}
	if len(crds) == 0 {
		t.Fatal("no CRDs found in charts/kp-cluster/crds — the chart layout changed")
	}

	seen := map[string]bool{}
	for _, path := range crds {
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", filepath.Base(path), err)
		}
		var meta typeMeta
		if err := yaml.Unmarshal(raw, &meta); err != nil {
			t.Fatalf("decode %s: %v", filepath.Base(path), err)
		}
		kind := meta.Spec.Names.Kind
		if kind == "" {
			t.Fatalf("%s has no spec.names.kind", filepath.Base(path))
		}
		seen[strings.ToLower(kind)] = true

		key := strings.ToLower(kind)
		entry, ok := schema.Lookup(key)
		if !ok {
			t.Errorf("%s: no schema entry for kind %q (key %q) — `kpctl schema %s` would say it is unknown",
				filepath.Base(path), kind, key, key)
			continue
		}
		if entry.Kind != kind {
			t.Errorf("%s: schema entry %q names kind %q, chart says %q", filepath.Base(path), key, entry.Kind, kind)
		}
		if want := meta.Spec.Group + "/v1alpha1"; entry.APIVersion != want {
			t.Errorf("%s: schema entry %q apiVersion = %q, want %q", filepath.Base(path), key, entry.APIVersion, want)
		}
		if entry.Scope != "" && entry.Scope != meta.Spec.Scope {
			t.Errorf("%s: schema entry %q scope = %q, chart says %q", filepath.Base(path), key, entry.Scope, meta.Spec.Scope)
		}
		if len(entry.Spec) == 0 {
			t.Errorf("%s: schema entry %q documents no fields", filepath.Base(path), key)
		}

		// Verify pkg/kinds.Kinds parity with the chart CRD.
		k, err := kinds.LookupKind(kind)
		if err != nil {
			t.Errorf("%s: kind %q missing from pkg/kinds.Kinds: %v", filepath.Base(path), kind, err)
			continue
		}
		if k.Group != meta.Spec.Group {
			t.Errorf("%s: pkg/kinds %q group = %q, chart says %q", filepath.Base(path), kind, k.Group, meta.Spec.Group)
		}
		if k.Plural != meta.Spec.Names.Plural {
			t.Errorf("%s: pkg/kinds %q plural = %q, chart says %q", filepath.Base(path), kind, k.Plural, meta.Spec.Names.Plural)
		}
		wantNamespaced := meta.Spec.Scope == "Namespaced"
		if k.Namespaced != wantNamespaced || k.ClusterScoped == wantNamespaced {
			t.Errorf("%s: pkg/kinds %q scope (Namespaced=%v, ClusterScoped=%v) disagrees with chart scope %q",
				filepath.Base(path), kind, k.Namespaced, k.ClusterScoped, meta.Spec.Scope)
		}
		for _, short := range meta.Spec.Names.ShortNames {
			got, err := kinds.LookupKind(short)
			if err != nil {
				t.Errorf("%s: CRD shortName %q for %q is not resolvable via kinds.LookupKind: %v", filepath.Base(path), short, kind, err)
			} else if got.Kind != kind {
				t.Errorf("%s: CRD shortName %q resolved to %q, want %q", filepath.Base(path), short, got.Kind, kind)
			}
		}
	}

	// The other direction: a catalog entry with no CRD is a kind an agent can
	// write and the API server will reject. Same rule, and it catches a CRD that
	// was renamed or dropped without the catalog following.
	for _, key := range schema.Known() {
		if !seen[key] {
			t.Errorf("schema entry %q has no CRD in charts/kp-cluster/crds — `kpctl schema %s` documents a kind that cannot be created",
				key, key)
		}
	}
	for i := range kinds.Kinds {
		k := &kinds.Kinds[i]
		if !seen[strings.ToLower(k.Kind)] {
			t.Errorf("pkg/kinds entry %q (%s) has no CRD in charts/kp-cluster/crds", k.Name, k.Kind)
		}
	}

	// SpecTypes is the other half of the contract: it names the Go struct each
	// entry describes, and a key present here but absent from the catalog means
	// the two drifted.
	for key, spec := range schema.SpecTypes {
		if !seen[key] {
			t.Errorf("SpecTypes key %q (%s) has no CRD", key, spec)
		}
		if _, ok := schema.Lookup(key); !ok {
			t.Errorf("SpecTypes key %q (%s) has no schema entry", key, spec)
		}
	}
	for _, key := range schema.Known() {
		if _, ok := schema.SpecTypes[key]; !ok {
			t.Errorf("schema entry %q is missing from SpecTypes", key)
		}
	}
}
