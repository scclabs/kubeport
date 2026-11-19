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
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewWorkspaceCommand builds `kpctl workspace`.
func NewWorkspaceCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "workspace",
		Aliases: []string{"ws", "tenant"},
		Short:   "Tenant projects, resource pools, queues and instance types",
	}
	c.AddCommand(
		newWorkspaceList(a),
		newWorkspaceOverview(a),
		newWorkspaceQuota(a),
		newPoolList(a, "pools"),
		newPoolList(a, "queues"),
		newInstanceTypeList(a),
	)
	return c
}

func newWorkspaceList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List tenant workspaces",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/workspaces", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newWorkspaceOverview(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "overview [WORKSPACE]",
		Short: "Show a tenant's quota, running workloads and live free capacity",
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			ws := cl.Workspace
			if len(args) == 1 {
				ws = args[0]
			}
			if ws == "" {
				return &ui.Error{Code: "NO_WORKSPACE", Message: "no workspace selected", Hint: "pass WORKSPACE, use --workspace, or set KP_WORKSPACE"}
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/workspaces/"+url.PathEscape(ws)+"/overview", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newWorkspaceQuota(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "quota [WORKSPACE]",
		Short: "Show the quota and current consumption of a tenant",
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			ws := cl.Workspace
			if len(args) == 1 {
				ws = args[0]
			}
			if ws == "" {
				return &ui.Error{
					Code:    "NO_WORKSPACE",
					Message: "no workspace selected",
					Hint:    "pass a workspace name or run `kpctl workspace use <name>`",
				}
			}
			// The quota comes from the Workspace object on the compute cluster,
			// not from the hub's own store. There is no bespoke quota route:
			// reading one Workspace is a CRUD verb, so it goes through the same
			// generic /{kind}/{name} path every other kind uses, with the hub
			// impersonating this caller at the spoke. A tenant's object is named
			// per cluster ("team-a-kp-az1"), because the same tenant can be
			// materialized on several.
			name := ws
			if cl.Cluster != "" && !strings.HasSuffix(ws, "-"+cl.Cluster) {
				name = ws + "-" + cl.Cluster
			}
			var obj map[string]any
			if err := cl.Get(cmd.Context(), "/api/v1/workspaces/"+url.PathEscape(name), &obj); err != nil {
				return err
			}
			out := map[string]any{"workspace": name, "cluster": cl.Cluster}
			if spec, ok := obj["spec"].(map[string]any); ok {
				out["quota"] = spec["quota"]
			}
			if status, ok := obj["status"]; ok {
				out["used"] = status
			}
			return emit(a, out)
		}),
	}
}

// newPoolList serves both `pools` and `queues`: they share one payload shape
// (per-pool aggregates with nested queues), so agents get one schema.
func newPoolList(a *ui.Attributes, which string) *cobra.Command {
	short := "List resource pools with live free GPU capacity"
	if which == "queues" {
		short = "List queues with running, pending and admitted GPU counts"
	}
	return &cobra.Command{
		Use:   which,
		Short: short,
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/"+map[string]string{"pools": "resourcepools", "queues": "resourcepools"}[which], &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newInstanceTypeList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "instancetypes",
		Short: "List instance types with per-cluster startable counts",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/instancetypes", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
