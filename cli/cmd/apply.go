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

package cmd

import (
	"encoding/json"
	"io"
	"net/url"
	"os"

	"github.com/spf13/cobra"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/version"
)

// loadManifest reads a JSON or YAML object from a file ("-" means stdin).
//
// YAML is converted to JSON first so one code path decodes both formats and
// agents can emit either without a flag.
func loadManifest(path string) (map[string]any, error) {
	var raw []byte
	var err error
	if path == "" || path == "-" {
		raw, err = io.ReadAll(io.LimitReader(os.Stdin, 8<<20))
	} else {
		raw, err = os.ReadFile(path) // #nosec G304 -- user-supplied manifest path
	}
	if err != nil {
		return nil, &ui.Error{Code: "READ_FAILED", Message: err.Error()}
	}
	if len(raw) == 0 {
		return nil, &ui.Error{
			Code:    "EMPTY_MANIFEST",
			Message: "manifest is empty",
			Hint:    "pipe a JSON or YAML object, e.g. `kpctl train submit -f job.yaml`",
		}
	}

	jsonRaw := raw
	if !json.Valid(raw) {
		converted, convErr := yaml.YAMLToJSON(raw)
		if convErr != nil {
			return nil, &ui.Error{Code: "INVALID_MANIFEST", Message: convErr.Error()}
		}
		jsonRaw = converted
	}

	var body map[string]any
	if err := json.Unmarshal(jsonRaw, &body); err != nil {
		return nil, &ui.Error{Code: "INVALID_MANIFEST", Message: err.Error()}
	}
	// Extract metadata.name (or top-level name) BEFORE unwrapping spec so a
	// full Kubernetes-style manifest never loses its name.
	var metaName string
	if meta, ok := body["metadata"].(map[string]any); ok {
		if name, ok := meta["name"].(string); ok {
			metaName = name
		}
	}
	if metaName == "" {
		if name, ok := body["name"].(string); ok {
			metaName = name
		}
	}
	// Accept both a bare spec and a full Kubernetes-style object.
	if spec, ok := body["spec"].(map[string]any); ok {
		body = spec
	}
	delete(body, "apiVersion")
	delete(body, "kind")
	delete(body, "metadata")
	if metaName != "" {
		if _, exists := body["name"]; !exists {
			body["name"] = metaName
		}
	}
	return body, nil
}

// newManifestSubmit builds the submit command shared by rl and any future
// module whose create payload is a manifest.
func newManifestSubmit(a *ui.Attributes, command, kind, short string) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "submit [-f FILE]",
		Short: short,
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/"+command+"jobs", body, kind)
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

// NewApplyCommand builds `kpctl apply`.
//
// The cluster comes from the global --cluster (resolved by apiclient.Client), not
// from a private flag: two spellings for the same thing meant `kpctl apply
// --cluster bj` silently applied to the active cluster instead.
func NewApplyCommand(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "apply [-f FILE]",
		Short: "Declaratively apply kubeport resources",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			raw, readErr := readAll(file)
			if readErr != nil {
				return readErr
			}
			var out any
			// Idempotency-Key is sent via X-Kubeport-Idempotency-Key by apiclient.Client.
			body := map[string]any{"manifest": string(raw)}
			if err := cl.Post(cmd.Context(), "/api/v1/apply", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

func readAll(path string) ([]byte, error) {
	if path == "" || path == "-" {
		raw, err := io.ReadAll(io.LimitReader(os.Stdin, 32<<20))
		if err != nil {
			return nil, &ui.Error{Code: "READ_FAILED", Message: err.Error()}
		}
		return raw, nil
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- user-supplied manifest path
	if err != nil {
		return nil, &ui.Error{Code: "READ_FAILED", Message: err.Error()}
	}
	return raw, nil
}

// NewGetCommand builds `kpctl get`.
func NewGetCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "get KIND [NAME]",
		Short: "Query any kubeport resource across clusters",
		Args:  cobra.RangeArgs(1, 2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			path := "/api/v1/" + url.PathEscape(args[0])
			if len(args) == 2 {
				path += "/" + url.PathEscape(args[1])
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// NewVersionCommand builds `kpctl version`.
func NewVersionCommand(attrs ...*ui.Attributes) *cobra.Command {
	var a *ui.Attributes
	if len(attrs) > 0 {
		a = attrs[0]
	}
	return &cobra.Command{
		Use:   "version",
		Short: "Print the kpctl build version",
		Args:  noArgs,
		RunE: func(_ *cobra.Command, _ []string) error {
			v := BuildVersion()
			if a != nil && (a.Agent || (a.Output != "" && a.Output != "table")) {
				return emit(a, map[string]any{
					"version":   v,
					"commit":    version.Commit,
					"buildDate": version.BuildDate,
				})
			}
			_, _ = os.Stdout.WriteString(v + "\n")
			return nil
		},
	}
}

// BuildVersion returns the effective binary version, preferring pkg/version.Version.
func BuildVersion() string {
	if version.Version != "" && version.Version != "dev" {
		return version.Version
	}
	return Version
}

// Version is injected at build time with -ldflags (prefer pkg/version.Version).
var Version = version.Version
