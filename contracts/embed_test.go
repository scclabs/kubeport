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
	if _, ok := specProps["instanceTypeRef"]; !ok {
		t.Fatalf("DevBox spec schema missing instanceTypeRef")
	}

	ex := ExampleObject(devbox)
	if ex["apiVersion"] != "devbox.scclabs.dev/v1alpha1" || ex["kind"] != "DevBox" {
		t.Fatalf("unexpected example: %+v", ex)
	}
}
