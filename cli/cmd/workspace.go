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

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewWorkspaceCommand builds `kpctl workspace`.
func NewWorkspaceCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "workspace",
		Aliases: []string{"ws"},
		Short:   "Workspaces, resource pools, queues and instance types",
	}
	c.AddCommand(
		newWorkspaceList(a),
		newWorkspaceUse(a),
		newWorkspaceOverview(a),
		newWorkspaceCapacity(a),
		newWorkspaceQuota(a),
		newPoolList(a, "pools"),
		newPoolList(a, "queues"),
		newInstanceTypeList(a),
	)
	return c
}

func newWorkspaceUse(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "use WORKSPACE",
		Short: "Set the default target workspace",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(_ *cobra.Command, args []string) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			ctxName, entry, err := a.ResolveContext(cfg)
			if err != nil {
				return err
			}
			if entry != nil {
				entry.Workspace = args[0]
			} else {
				cfg.Workspace = args[0]
			}
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			out := map[string]any{"workspace": args[0]}
			if ctxName != "" {
				out["context"] = ctxName
			}
			return emit(a, out)
		}),
	}
}

func newWorkspaceList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: "List tenant workspaces",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/workspaces", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newWorkspaceOverview(a *ui.Attributes) *cobra.Command {
	return newWorkspaceSubresourceCmd(
		a,
		"overview [WORKSPACE]",
		"Show a tenant's quota, running workloads and live free capacity",
		"/overview",
	)
}

func newWorkspaceCapacity(a *ui.Attributes) *cobra.Command {
	return newWorkspaceSubresourceCmd(
		a,
		"capacity [WORKSPACE]",
		"Show a workspace's logical GPU quota headroom and startable InstanceType capacity",
		"/capacity",
	)
}

func newWorkspaceSubresourceCmd(a *ui.Attributes, use, short, suffix string) *cobra.Command {
	return &cobra.Command{
		Use:   use,
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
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
			if err := cl.Get(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws)+suffix, &out); err != nil {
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
			cl, err := apiclient.NewClient(a)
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
			var obj map[string]any
			if err := cl.Get(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws), &obj); err != nil {
				return err
			}
			out := map[string]any{"workspace": ws}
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
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/"+map[string]string{"pools": "resourcepools", "queues": "queues"}[which], &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newInstanceTypeList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "instancetypes",
		Short: "List instance types with startable counts",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/instancetypes", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
