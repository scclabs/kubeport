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
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/scclabs/kubeport/apis/scheme"
	"github.com/scclabs/kubeport/cli"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/schema"
)

// TestSchemasCoverEveryGroup keeps `kpctl schema` honest as modules land: an
// agent that cannot introspect a kind will hallucinate its fields.
func TestSchemasCoverEveryGroup(t *testing.T) {
	kinds := cli.KnownKinds()
	if len(kinds) != 30 {
		t.Fatalf("schema catalog covers %d kinds (%v), want 30 single-cluster CRDs", len(kinds), kinds)
	}
	for _, kind := range kinds {
		ex, ok := cli.ExampleFor(kind)
		if !ok || ex == nil {
			t.Errorf("known kind %q has no example: `kpctl schema %s --example` would return null", kind, kind)
			continue
		}
		m, ok := ex.(map[string]any)
		if !ok {
			t.Errorf("example for %q has type %T, want map[string]any", kind, ex)
			continue
		}
		for _, field := range []string{"apiVersion", "kind", "metadata", "spec"} {
			if _, exists := m[field]; !exists {
				t.Errorf("example for %q missing %q field", kind, field)
			}
		}
	}
}

// TestSpecFieldParity asserts every JSON-tagged field of every <Kind>Spec struct
// matches pkg/schema's catalog entry 1:1 so OpenAPI, MCP, and `kpctl schema`
// never silently drop or invent CRD spec fields.
func TestSpecFieldParity(t *testing.T) {
	s := scheme.Scheme()
	seen := map[string]bool{}
	for gvk, typ := range s.AllKnownTypes() {
		if typ.Kind() != reflect.Struct {
			continue
		}
		key := strings.ToLower(gvk.Kind)
		if _, ok := schema.SpecTypes[key]; !ok {
			continue
		}
		seen[key] = true
		specField, ok := typ.FieldByName("Spec")
		if !ok {
			t.Errorf("%s: struct %s has no Spec field", key, typ.Name())
			continue
		}
		want := specJSONFields(specField.Type)
		entry, ok := schema.Lookup(key)
		if !ok {
			t.Errorf("%s: missing from schema.Lookup", key)
			continue
		}
		for field := range want {
			if _, exists := entry.Spec[field]; !exists {
				t.Errorf("%s: Go spec field %q missing from pkg/schema", key, field)
			}
		}
		for field := range entry.Spec {
			if !want[field] {
				t.Errorf("%s: pkg/schema field %q does not exist on %s", key, field, specField.Type.Name())
			}
		}
	}
	for key := range schema.SpecTypes {
		if !seen[key] {
			t.Errorf("schema.SpecTypes key %q not matched in scheme.AllKnownTypes()", key)
		}
	}
}

func specJSONFields(t reflect.Type) map[string]bool {
	out := map[string]bool{}
	for i := 0; i < t.NumField(); i++ {
		f := t.Field(i)
		if f.PkgPath != "" {
			continue
		}
		tag := f.Tag.Get("json")
		if tag == "-" {
			continue
		}
		parts := strings.Split(tag, ",")
		name := parts[0]
		if f.Anonymous && (name == "" || (len(parts) > 1 && parts[1] == "inline")) {
			for k := range specJSONFields(f.Type) {
				out[k] = true
			}
			continue
		}
		if name != "" {
			out[name] = true
		}
	}
	return out
}

// TestErrorContract pins the machine-mode error shape. AGENTS.md and the
// web console both parse it, so a rename is a breaking change.
func TestErrorContract(t *testing.T) {
	err := &ui.Error{Code: "WAIT_TIMEOUT", Message: "too slow", Hint: "raise --timeout", Retryable: true}
	if got := err.Error(); got != "WAIT_TIMEOUT: too slow (hint: raise --timeout)" {
		t.Errorf("unexpected Error() string: %q", got)
	}

	var target *ui.Error
	if !ui.AsError(fmt.Errorf("wrapped: %w", err), &target) {
		t.Fatal("AsError did not unwrap a wrapped *ui.Error")
	}
	if target.Code != "WAIT_TIMEOUT" || !target.Retryable {
		t.Errorf("AsError lost fields: %+v", target)
	}
}

// TestAgentModeDefaults asserts the machine-mode guarantee: KP_AGENT=1
// implies JSON output, because an agent cannot parse a table.
func TestAgentModeDefaults(t *testing.T) {
	t.Setenv(ui.EnvAgent, "1")
	a := &ui.Attributes{}
	if err := a.Resolve(); err != nil {
		t.Fatalf("resolve: %v", err)
	}
	if !a.Agent {
		t.Error("KP_AGENT=1 did not enable agent mode")
	}
	if a.Output != "json" {
		t.Errorf("agent mode output = %q, want json", a.Output)
	}
	if a.Timeout.Duration <= 0 {
		t.Error("wait timeout was not defaulted")
	}
}
