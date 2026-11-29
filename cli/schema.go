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
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	kpcli "github.com/scclabs/kubeport/cli/cmd"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
)

// NewSchemaCommand builds `kpctl schema [KIND]`.
//
// When a kp-apiserver endpoint is configured, it queries live discovered
// schemas from /v1/openapi.json (with core schema fallback when offline or
// unconfigured) so agents see dynamically discovered CRDs as well as built-in
// core Kubernetes kinds.
func NewSchemaCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "schema [KIND]",
		Short: "Print discovered OpenAPI v3 schema and example manifest for a kind",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.Resolve(); err != nil {
				return ui.Fail(a, err)
			}
			kindCat, schemaCat := loadEffectiveCatalogs(cmd, a)
			if len(args) == 0 {
				return ui.Fail(a, kpcli.Emit(a, map[string]any{"kinds": schemaCat.Known()}))
			}
			entry, ok := schemaCat.Lookup(args[0], kindCat)
			if !ok {
				return ui.Fail(a, &ui.Error{
					Code:    "UNKNOWN_KIND",
					Message: fmt.Sprintf("no schema known for kind %q", args[0]),
					Hint:    "run `kpctl kinds` or `kpctl schema` to list known kinds",
				})
			}
			return ui.Fail(a, kpcli.Emit(a, entry))
		},
	}
}

// NewKindsCommand builds `kpctl kinds`, listing core and dynamically discovered
// Kubernetes resource kinds from kp-apiserver (or built-in core kinds offline).
func NewKindsCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:     "kinds",
		Aliases: []string{"kind"},
		Short:   "List core and dynamically discovered Kubernetes resource kinds",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := a.Resolve(); err != nil {
				return ui.Fail(a, err)
			}
			if cl, err := apiclient.NewClient(a); err == nil {
				var out any
				if err := cl.Get(cmd.Context(), "/v1/kinds", &out); err == nil {
					return ui.Fail(a, kpcli.Emit(a, out))
				}
			}
			all := kinds.NewCatalog().All()
			return ui.Fail(a, kpcli.Emit(a, map[string]any{"items": all, "total": len(all)}))
		},
	}
}

func loadEffectiveCatalogs(cmd *cobra.Command, a *ui.Attributes) (kindCat *kinds.Catalog, schemaCat *schema.Catalog) {
	kindCat = kinds.NewCatalog()
	schemaCat = schema.NewCatalog()
	cl, err := apiclient.NewClient(a)
	if err != nil {
		return kindCat, schemaCat
	}
	var kindsResp struct {
		Items []kinds.Kind `json:"items"`
	}
	if err := cl.Get(cmd.Context(), "/v1/kinds", &kindsResp); err != nil || len(kindsResp.Items) == 0 {
		return kindCat, schemaCat
	}
	kindCat = kinds.NewCatalog(kindsResp.Items...)

	var oapiDoc struct {
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	_ = cl.Get(cmd.Context(), "/v1/openapi.json", &oapiDoc)

	entries := make([]schema.SchemaEntry, 0, len(kindsResp.Items))
	for i := range kindsResp.Items {
		k := &kindsResp.Items[i]
		rawSchema := oapiDoc.Components.Schemas[k.Kind]
		if rawSchema == nil {
			for name, s := range oapiDoc.Components.Schemas {
				if strings.EqualFold(name, k.Kind) {
					rawSchema = s
					break
				}
			}
		}
		if rawSchema == nil {
			if existing, ok := schemaCat.Lookup(k.Kind, kindCat); ok {
				entries = append(entries, existing)
				continue
			}
		}
		entries = append(entries, schema.FromOpenAPIv3Schema(*k, rawSchema))
	}
	return kindCat, schema.NewCatalog(entries...)
}

// KnownKinds lists core Kubernetes kinds available offline.
func KnownKinds() []string { return schema.Known() }

// ExampleFor returns a minimal example manifest for a known core kind.
func ExampleFor(kind string) (any, bool) { return schema.ExampleFor(kind) }
