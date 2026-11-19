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
	"sort"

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
	c.AddCommand(newClusterList(a), newClusterUse(a), newClusterStatus(a), newClusterCapacity(a), newClusterJoin(a))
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

// newClusterCapacity reports the per-flavor startable count the scheduler and
// the console use to answer "where can this job start right now".
//
// It reads the hub's inventory cache (a cross-cluster SharedInformer), not the
// clusters themselves: the answer is meant to be cheap enough to poll, and a
// fleet-wide fan-out per poll would not be.
func newClusterCapacity(a *ui.Attributes) *cobra.Command {
	var gpuType string
	var minStartable int32
	c := &cobra.Command{
		Use:   "capacity [CLUSTER]",
		Short: "Show per-flavor startable capacity, across clusters or for one",
		Long: "Show how many more instances of each flavor can start right now.\n\n" +
			"With no argument the answer spans every cluster (sorted so the\n" +
			"largest cluster first); with a CLUSTER argument it covers only that one.",
		Args: cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			path := "/api/v1/inventory"
			if len(args) == 1 {
				path = "/api/v1/clusters/" + url.PathEscape(args[0]) + "/inventory"
			} else if cl.Cluster != "" {
				path = "/api/v1/clusters/" + url.PathEscape(cl.Cluster) + "/inventory"
			}

			var raw struct {
				Clusters []capacityCluster `json:"clusters"`
			}
			one := capacityCluster{}
			if len(args) == 1 || cl.Cluster != "" {
				if err := cl.Get(cmd.Context(), path, &one); err != nil {
					return err
				}
				raw.Clusters = []capacityCluster{one}
			} else if err := cl.Get(cmd.Context(), path, &raw); err != nil {
				return err
			}

			rows := make([]capacityRow, 0, 16)
			for _, cluster := range raw.Clusters {
				for _, av := range cluster.Availability {
					if gpuType != "" && av.GPUType != gpuType {
						continue
					}
					if minStartable > 0 && av.Startable < minStartable {
						continue
					}
					rows = append(rows, capacityRow{
						Cluster: cluster.Cluster, Pool: av.Pool, Flavor: av.Flavor,
						GPUType: av.GPUType, GPUs: av.GPUs, FreeGPU: av.FreeGPU,
						Startable: av.Startable, Synced: cluster.Synced,
					})
				}
			}
			// Most startable first: the question is "where do I put this",
			// and the answer should be the first line of output.
			sort.Slice(rows, func(i, j int) bool {
				if rows[i].Startable != rows[j].Startable {
					return rows[i].Startable > rows[j].Startable
				}
				if rows[i].GPUType != rows[j].GPUType {
					return rows[i].GPUType > rows[j].GPUType
				}
				return rows[i].Flavor < rows[j].Flavor
			})
			return emit(a, map[string]any{"items": rows, "total": len(rows)})
		}),
	}
	c.Flags().StringVar(&gpuType, "gpu-type", "", "only flavors with this accelerator type")
	c.Flags().Int32Var(&minStartable, "min-startable", 0, "only flavors that can start at least this many")
	return c
}

// capacityCluster mirrors the hub's per-cluster inventory response.
type capacityCluster struct {
	Cluster      string `json:"cluster"`
	Synced       bool   `json:"synced"`
	Error        string `json:"error,omitempty"`
	Availability []struct {
		Pool      string `json:"pool"`
		Flavor    string `json:"flavor"`
		GPUs      int32  `json:"gpus,omitempty"`
		GPUType   string `json:"gpuType,omitempty"`
		FreeGPU   int32  `json:"freeGPU"`
		Startable int32  `json:"startable"`
	} `json:"availability"`
}

// capacityRow is the flattened table row.
type capacityRow struct {
	Cluster   string `json:"cluster"`
	Pool      string `json:"pool"`
	Flavor    string `json:"flavor"`
	GPUType   string `json:"gpuType,omitempty"`
	GPUs      int32  `json:"gpus,omitempty"`
	FreeGPU   int32  `json:"freeGPU"`
	Startable int32  `json:"startable"`
	// Synced is carried per row so a table renderer can mark "0" as "unknown"
	// instead of "none": scheduling on a cold cache is how a job lands on a
	// cluster that had no room all along.
	Synced bool `json:"synced"`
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
