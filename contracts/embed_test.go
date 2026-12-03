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

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestLoadCRDsAndOpenAPI31Sanitization(t *testing.T) {
	crds, err := LoadCRDs()
	if err != nil {
		t.Fatalf("LoadCRDs: %v", err)
	}
	if len(crds) < 20 {
		t.Fatalf("loaded %d CRDs, expected full pinned catalog", len(crds))
	}

	var devbox *CRDContract
	for i := range crds {
		if crds[i].Group == "devbox.scclabs.dev" && crds[i].Plural == "devboxes" {
			devbox = &crds[i]
			break
		}
	}
	if devbox == nil {
		t.Fatal("missing devboxes CRD contract")
	}
	if devbox.Kind != "DevBox" || !devbox.Namespaced || devbox.Version != "v1alpha1" {
		t.Fatalf("unexpected devbox metadata: %+v", devbox)
	}
	props, _ := devbox.Schema["properties"].(map[string]any)
	metaRef, _ := props["metadata"].(map[string]any)
	if metaRef["$ref"] != "#/components/schemas/ObjectMeta" {
		t.Fatalf("metadata schema = %+v, want ObjectMeta $ref", metaRef)
	}
	specProps, _ := props["spec"].(map[string]any)["properties"].(map[string]any)
	if _, ok := specProps["resources"]; !ok {
		t.Fatalf("DevBox spec schema missing resources")
	}

	ex := ExampleObject(devbox)
	if ex["apiVersion"] != "devbox.scclabs.dev/v1alpha1" || ex["kind"] != "DevBox" {
		t.Fatalf("unexpected example: %+v", ex)
	}
	// The example must pass the workspace DevBox admission policy.
	labels, _ := ex["metadata"].(map[string]any)["labels"].(map[string]any)
	for _, k := range []string{"workspace.scclabs.dev/instance-type", "kueue.x-k8s.io/queue-name"} {
		if v, _ := labels[k].(string); v == "" {
			t.Errorf("DevBox example metadata.labels[%q] is empty", k)
		}
	}
	if _, ok := ex["spec"].(map[string]any)["resources"]; ok {
		t.Errorf("DevBox example sets spec.resources; the InstanceType supplies them")
	}
}

func TestResourcePolicyMatchesEmbeddedCRDs(t *testing.T) {
	crds, err := LoadCRDs()
	if err != nil {
		t.Fatalf("LoadCRDs: %v", err)
	}
	seenPlural := map[string]bool{}
	for _, p := range Resources() {
		if seenPlural[p.Resource] {
			t.Errorf("duplicate plural resource %q in policy table", p.Resource)
		}
		seenPlural[p.Resource] = true
		if p.Kind == "" || p.Version == "" {
			t.Errorf("policy %+v missing Kind or Version", p)
		}
	}
	for i := range crds {
		crd := &crds[i]
		p, ok := LookupResource(crd.Group, crd.Version, crd.Plural)
		if !ok {
			t.Errorf("embedded CRD %s/%s %s missing from contracts.Resources()", crd.Group, crd.Version, crd.Plural)
			continue
		}
		if p.Kind != crd.Kind {
			t.Errorf("policy %s/%s Kind = %q, CRD Kind = %q", crd.Group, crd.Plural, p.Kind, crd.Kind)
		}
		if p.Namespaced != crd.Namespaced {
			t.Errorf("policy %s/%s Namespaced = %v, CRD Namespaced = %v", crd.Group, crd.Plural, p.Namespaced, crd.Namespaced)
		}
	}
}

func TestAllCuratedExamplesMatchCRDSchemas(t *testing.T) {
	crds, err := LoadCRDs()
	if err != nil {
		t.Fatalf("LoadCRDs: %v", err)
	}
	for i := range crds {
		crd := &crds[i]
		if _, ok := curatedExamples[crd.Plural]; !ok {
			t.Errorf("CRD %s (%s) missing curated example in contracts/examples.go", crd.Plural, crd.Kind)
		}
		ex := ExampleObject(crd)
		raw, err := json.Marshal(ex)
		if err != nil {
			t.Fatalf("marshal example for %s: %v", crd.Plural, err)
		}
		if strings.Contains(string(raw), "<") && strings.Contains(string(raw), ">") {
			t.Errorf("CRD %s example still contains raw angle-bracket placeholder: %s", crd.Plural, raw)
		}
		spec, _ := ex["spec"].(map[string]any)
		specSchema := crdSpecSchema(crd)
		if specSchema == nil {
			continue
		}
		specProps, _ := specSchema["properties"].(map[string]any)
		for k := range spec {
			if len(specProps) > 0 {
				if _, ok := specProps[k]; !ok {
					t.Errorf("CRD %s example spec key %q does not exist in CRD schema", crd.Plural, k)
				}
			}
		}
		if reqRaw, ok := specSchema["required"].([]any); ok {
			for _, r := range reqRaw {
				if reqKey, ok := r.(string); ok {
					if _, present := spec[reqKey]; !present {
						t.Errorf("CRD %s example missing required spec field %q", crd.Plural, reqKey)
					}
				}
			}
		}
	}
}
