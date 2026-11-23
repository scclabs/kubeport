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
	"testing"

	"github.com/scclabs/kubeport/cli"
	"github.com/scclabs/kubeport/cli/ui"
)

// TestSchemasCoverEveryGroup keeps `kpctl schema` honest as modules land: an
// agent that cannot introspect a kind will hallucinate its fields.
func TestSchemasCoverEveryGroup(t *testing.T) {
	kinds := cli.KnownKinds()
	if len(kinds) < 30 {
		t.Fatalf("schema catalog covers only %d kinds: %v", len(kinds), kinds)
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
