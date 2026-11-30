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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewRawCommand builds `kpctl raw` for cluster-admin dynamic CRD escape-hatch operations.
func NewRawCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "raw",
		Short: "Cluster-admin raw Kubernetes CRD passthrough (/v1/raw/...)",
	}
	c.AddCommand(
		newRawGet(a, false),
		newRawGet(a, true),
		newRawDelete(a),
		newRawApply(a),
	)
	return c
}

func rawEndpointPath(cl *apiclient.Client, namespaced bool, segs ...string) string {
	p := cl.NamespacedPath(namespaced, segs...)
	return "/v1/raw" + strings.TrimPrefix(p, "/v1")
}

func newRawGet(a *ui.Attributes, describe bool) *cobra.Command {
	use, verb := "get RESOURCE [NAME]", "List or fetch one raw Kubernetes resource"
	argsRule := cobra.RangeArgs(1, 2)
	if describe {
		use, verb = "describe RESOURCE [NAME]", "Describe one raw Kubernetes resource as YAML"
	}
	var selector string
	var allNS bool
	c := &cobra.Command{
		Use:   use,
		Short: verb,
		Args:  argsRule,
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			resArg, name, err := parseResourceArgs("", args, describe)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			segs := []string{k.Plural}
			if name != "" {
				segs = append(segs, name)
			}
			reqPath := rawEndpointPath(cl, k.Namespaced && !allNS, segs...)
			if selector != "" && name == "" {
				reqPath += "?labelSelector=" + url.QueryEscape(selector)
			}
			var out any
			if err := cl.Get(cmd.Context(), reqPath, &out); err != nil {
				return err
			}
			if describe && (a.Output == "" || a.Output == "table") {
				aCopy := *a
				aCopy.Output = "yaml"
				return emit(&aCopy, out)
			}
			return emit(a, out)
		}),
	}
	if !describe {
		c.Flags().StringVarP(&selector, "selector", "l", "", "label selector")
		c.Flags().BoolVarP(&allNS, "all-namespaces", "A", false, "list across all namespaces")
	}
	return c
}

func newRawDelete(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "delete RESOURCE [NAME]",
		Short: "Delete one raw Kubernetes resource via /v1/raw",
		Args:  cobra.RangeArgs(1, 2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			resArg, name, err := parseResourceArgs("", args, true)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			reqPath := rawEndpointPath(cl, k.Namespaced, k.Plural, name)
			var out any
			if err := cl.Delete(cmd.Context(), reqPath, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newRawApply(a *ui.Attributes) *cobra.Command {
	var files []string
	c := &cobra.Command{
		Use:   "apply",
		Short: "Apply raw YAML/JSON manifests via /v1/raw/apply",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			if len(files) == 0 {
				return &ui.Error{Code: "MISSING_FILE", Message: "-f / --file is required"}
			}
			var combined []byte
			for _, fpath := range files {
				var chunk []byte
				var err error
				if fpath == "-" {
					chunk, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), 16<<20))
				} else {
					chunk, err = os.ReadFile(fpath)
				}
				if err != nil {
					return &ui.Error{Code: "READ_FAILED", Message: fmt.Sprintf("read %s: %v", fpath, err)}
				}
				if len(combined) > 0 {
					combined = append(combined, []byte("\n---\n")...)
				}
				combined = append(combined, chunk...)
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			reqPath := "/v1/raw/apply"
			if cl.TargetNamespace() != "" {
				reqPath = rawEndpointPath(cl, true, "apply")
			}
			var out any
			if err := cl.DoRaw(cmd.Context(), http.MethodPost, reqPath, combined, "application/yaml", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringSliceVarP(&files, "file", "f", nil, "YAML or JSON manifest path (- for stdin)")
	return c
}
