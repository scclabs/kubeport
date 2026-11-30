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
	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewClusterCommand builds `kpctl cluster`.
func NewClusterCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "cluster",
		Aliases: []string{"cl"},
		Short:   "Inspect the Kubernetes cluster overview and server version",
	}
	c.AddCommand(newClusterList(a), newClusterStatus(a), newClusterVersion(a))
	return c
}

func newClusterList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "Show the cluster overview (discovered kinds and namespace summary)",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			path := "/v1/overview"
			if cl.TargetNamespace() != "" {
				path = cl.NamespacedPath(true, "overview")
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newClusterStatus(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the cluster overview or target namespace summary",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			path := "/v1/overview"
			if cl.TargetNamespace() != "" {
				path = cl.NamespacedPath(true, "overview")
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newClusterVersion(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Show kp-apiserver version and build metadata",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/version", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
