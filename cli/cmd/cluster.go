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
	"net/url"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewClusterCommand builds `kpctl cluster`.
func NewClusterCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "cluster",
		Aliases: []string{"clusters", "cl"},
		Short:   "Inspect compute clusters and availability zones",
	}
	c.AddCommand(newClusterList(a), newClusterUse(a), newClusterStatus(a), newClusterJoin(a))
	return c
}

func newClusterList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List every registered cluster with health and inventory",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/clusters", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newClusterUse(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "use CLUSTER",
		Short: "Set the default target cluster",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			cfg.Cluster = args[0]
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			return emit(a, map[string]any{"cluster": args[0]})
		}),
	}
}

func newClusterStatus(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "status [CLUSTER]",
		Short: "Show one cluster's connection health, inventory and free capacity",
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			name := cl.Cluster
			if len(args) == 1 {
				name = args[0]
			}
			if name == "" {
				return &ui.Error{
					Code:    "NO_CLUSTER",
					Message: "no cluster selected",
					Hint:    "pass a CLUSTER argument, use --cluster, or run `kpctl cluster use <name>`",
				}
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/clusters/"+url.PathEscape(name), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newClusterJoin(a *ui.Attributes) *cobra.Command {
	var clusterName string
	c := &cobra.Command{
		Use:   "join",
		Short: "Print the Helm values that register a compute cluster with the hub",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			path := "/api/v1/clusters/join?name=" + url.PathEscape(clusterName)
			if err := cl.Post(cmd.Context(), path, nil, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&clusterName, "name", "", "cluster name to register")
	return c
}
