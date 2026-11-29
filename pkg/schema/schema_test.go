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

package schema

import (
	"testing"

	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestFromOpenAPIv3SchemaAndCatalog(t *testing.T) {
	raw := map[string]any{
		"description": "Developer workstation",
		"properties": map[string]any{
			"spec": map[string]any{
				"type":     "object",
				"required": []any{"image"},
				"properties": map[string]any{
					"image": map[string]any{
						"type":        "string",
						"description": "Container image\nExtra details",
					},
					"ports": map[string]any{
						"type":  "array",
						"items": map[string]any{"type": "object"},
					},
					"env": map[string]any{
						"type":                 "object",
						"additionalProperties": map[string]any{"type": "string"},
					},
				},
			},
		},
	}
	k := kinds.Kind{
		Name:       "devbox",
		Kind:       "DevBox",
		Group:      "devbox.scclabs.dev",
		Version:    "v1alpha1",
		Plural:     "devboxes",
		Namespaced: true,
	}
	entry := FromOpenAPIv3Schema(k, raw)
	if entry.APIVersion != "devbox.scclabs.dev/v1alpha1" || entry.Scope != "Namespaced" {
		t.Fatalf("unexpected entry header: %+v", entry)
	}
	if !entry.Spec["image"].Required || entry.Spec["image"].Note != "Container image" {
		t.Fatalf("unexpected image field doc: %+v", entry.Spec["image"])
	}
	if entry.Spec["ports"].Type != "[]object" || entry.Spec["env"].Type != "map[string]string" {
		t.Fatalf("unexpected types: ports=%q env=%q", entry.Spec["ports"].Type, entry.Spec["env"].Type)
	}

	cat := NewCatalog()
	cat.ReplaceDiscovered([]SchemaEntry{entry})
	kindCat := kinds.NewCatalog(k)
	got, ok := cat.Lookup("db", kindCat)
	if !ok {
		// Alias is empty on k unless set; lookup by devboxes/devbox.
		got, ok = cat.Lookup("devboxes", kindCat)
	}
	if !ok || got.Kind != "DevBox" {
		t.Fatalf("Lookup discovered schema failed: (%+v, %v)", got, ok)
	}
	if _, ok := cat.Lookup("pvc", kindCat); !ok {
		t.Fatal("built-in core schema must remain after ReplaceDiscovered")
	}
}
