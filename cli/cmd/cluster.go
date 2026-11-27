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
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewClusterCommand builds `kpctl cluster`.
func NewClusterCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "cluster",
		Aliases: []string{"clusters", "cl"},
		Short:   "Inspect the compute cluster and startable capacity",
	}
	c.AddCommand(newClusterList(a), newClusterStatus(a), newClusterCapacity(a))
	return c
}

func newClusterList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "Show the local cluster with health and inventory",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/overview", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newClusterStatus(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "status",
		Short: "Show the cluster's connection health, inventory and free capacity",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/overview", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// newClusterCapacity reports the per-flavor startable count the scheduler and
// the console use to answer "where can this job start right now".
//
// It reads kp-apiserver's inventory cache (SharedInformers), rather than
// re-listing all cluster objects on every poll.
func newClusterCapacity(a *ui.Attributes) *cobra.Command {
	var gpuType string
	var minStartable int32
	var pool string
	var workspace string
	c := &cobra.Command{
		Use:   "capacity",
		Short: "Show per-flavor startable capacity for the cluster",
		Long: "Show how many more instances of each flavor can start right now\n" +
			"in the target cluster (or intersected with a workspace's logical quota when --workspace is set).",
		Args: noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			path := "/v1/inventory"
			params := url.Values{}
			targetPool := strings.TrimSpace(pool)
			if targetPool != "" {
				params.Set("resourcePool", targetPool)
			}
			targetWS := strings.TrimSpace(workspace)
			if targetWS != "" {
				params.Set("workspace", targetWS)
			}
			if encoded := params.Encode(); encoded != "" {
				path += "?" + encoded
			}
			var clusterInv capacityCluster
			if err := cl.Get(cmd.Context(), path, &clusterInv); err != nil {
				return err
			}

			if targetWS != "" && len(clusterInv.InstanceTypes) > 0 {
				rows := make([]instanceCapacityRow, 0, len(clusterInv.InstanceTypes))
				for i := range clusterInv.InstanceTypes {
					it := &clusterInv.InstanceTypes[i]
					if gpuType != "" && it.GPUType != gpuType {
						continue
					}
					if minStartable > 0 && it.Startable < minStartable {
						continue
					}
					rows = append(rows, instanceCapacityRow{
						Cluster:              it.Cluster,
						Workspace:            targetWS,
						Flavor:               it.Flavor,
						HardwareFamily:       it.HardwareFamily,
						GPUType:              it.GPUType,
						GPUs:                 it.GPUs,
						RDMA:                 it.RDMA,
						FreeGPU:              it.FreeGPU,
						ReclaimableSpotGPU:   it.ReclaimableSpotGPU,
						PhysicalStartable:    it.PhysicalStartable,
						ReclaimableStartable: it.ReclaimableStartable,
						QuotaRemainingGPUs:   it.QuotaRemainingGPUs,
						Startable:            it.Startable,
						State:                it.State,
						Reason:               it.Reason,
						Synced:               clusterInv.Synced,
					})
				}
				sort.Slice(rows, func(i, j int) bool {
					if (rows[i].State == "exceeds_quota") != (rows[j].State == "exceeds_quota") {
						return rows[i].State != "exceeds_quota"
					}
					if rows[i].Startable != rows[j].Startable {
						return rows[i].Startable > rows[j].Startable
					}
					if rows[i].GPUType != rows[j].GPUType {
						return rows[i].GPUType > rows[j].GPUType
					}
					return rows[i].Flavor < rows[j].Flavor
				})
				return emit(a, map[string]any{"items": rows, "total": len(rows)})
			}

			rows := make([]capacityRow, 0, len(clusterInv.Availability))
			for _, av := range clusterInv.Availability {
				if targetPool != "" && av.Pool != targetPool {
					continue
				}
				if gpuType != "" && av.GPUType != gpuType {
					continue
				}
				if minStartable > 0 && av.Startable < minStartable {
					continue
				}
				rows = append(rows, capacityRow{
					Cluster: clusterInv.Cluster, Pool: av.Pool, Flavor: av.Flavor,
					GPUType: av.GPUType, GPUs: av.GPUs, FreeGPU: av.FreeGPU,
					Startable: av.Startable, Synced: clusterInv.Synced,
				})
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
	c.Flags().StringVar(&pool, "pool", "", "only flavors in this resource pool")
	c.Flags().StringVarP(&workspace, "workspace", "w", "", "intersect startable capacity with this workspace's quota headroom")
	c.Flags().StringVar(&gpuType, "gpu-type", "", "only flavors with this accelerator type")
	c.Flags().Int32Var(&minStartable, "min-startable", 0, "only flavors that can start at least this many")
	return c
}

// capacityCluster mirrors kp-apiserver's per-cluster inventory response.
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
	InstanceTypes []capacityInstanceType `json:"instanceTypes,omitempty"`
}

type capacityInstanceType struct {
	Cluster              string `json:"cluster,omitempty"`
	Flavor               string `json:"flavor"`
	HardwareFamily       string `json:"hardwareFamily"`
	GPUs                 int32  `json:"gpus,omitempty"`
	GPUType              string `json:"gpuType,omitempty"`
	RDMA                 bool   `json:"rdma,omitempty"`
	FreeGPU              int32  `json:"freeGPU"`
	ReclaimableSpotGPU   int32  `json:"reclaimableSpotGPU,omitempty"`
	PhysicalStartable    int32  `json:"physicalStartable"`
	ReclaimableStartable int32  `json:"reclaimableStartable,omitempty"`
	QuotaRemainingGPUs   *int32 `json:"quotaRemainingGPUs,omitempty"`
	Startable            int32  `json:"startable"`
	State                string `json:"state"`
	Reason               string `json:"reason,omitempty"`
}

type instanceCapacityRow struct {
	Cluster              string `json:"cluster,omitempty"`
	Workspace            string `json:"workspace"`
	Flavor               string `json:"flavor"`
	HardwareFamily       string `json:"hardwareFamily"`
	GPUType              string `json:"gpuType,omitempty"`
	GPUs                 int32  `json:"gpus,omitempty"`
	RDMA                 bool   `json:"rdma,omitempty"`
	FreeGPU              int32  `json:"freeGPU"`
	ReclaimableSpotGPU   int32  `json:"reclaimableSpotGPU,omitempty"`
	PhysicalStartable    int32  `json:"physicalStartable"`
	ReclaimableStartable int32  `json:"reclaimableStartable,omitempty"`
	QuotaRemainingGPUs   *int32 `json:"quotaRemainingGPUs,omitempty"`
	Startable            int32  `json:"startable"`
	State                string `json:"state"`
	Reason               string `json:"reason,omitempty"`
	Synced               bool   `json:"synced"`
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
