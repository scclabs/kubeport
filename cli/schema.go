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

package cli

import (
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/schema"
)

// NewSchemaCommand builds `kpctl schema`.
//
// It prints the Go-typed JSON Schema of a CRD spec plus a minimal valid
// example, so an agent never has to read prose documentation to author a
// manifest — the single most effective guard against hallucinated fields.
func NewSchemaCommand(attrs ...*ui.Attributes) *cobra.Command {
	var a *ui.Attributes
	if len(attrs) > 0 {
		a = attrs[0]
	}
	var exampleOnly bool
	c := &cobra.Command{
		Use:   "schema KIND",
		Short: "Print the JSON Schema and a minimal example for any kubeport kind",
		Args:  cobra.ExactArgs(1),
		RunE: func(_ *cobra.Command, args []string) error {
			entry, ok := schema.Lookup(args[0])
			if !ok {
				return ui.Fail(a, &ui.Error{
					Code:    "UNKNOWN_KIND",
					Message: "no schema for kind " + args[0],
					Hint:    "known kinds: " + strings.Join(schema.Known(), ", "),
				})
			}
			format := "yaml"
			if a != nil && a.Output != "" && a.Output != "table" {
				format = a.Output
			}
			if exampleOnly {
				return ui.Render(os.Stdout, format, entry.Example)
			}
			return ui.Render(os.Stdout, format, entry)
		},
	}
	c.Flags().BoolVar(&exampleOnly, "example", false, "print only the minimal example")
	return c
}

// SchemaEntry is the catalog's row type, re-exported so the MCP surface and the
// boundary tests keep their existing spelling.
type SchemaEntry = schema.SchemaEntry

// KnownKinds returns the sorted schema keys.
func KnownKinds() []string { return schema.Known() }

// ExampleFor returns the minimal example of a kind, used by MCP tools.
func ExampleFor(kind string) (any, bool) { return schema.ExampleFor(kind) }
