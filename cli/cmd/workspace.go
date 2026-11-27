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
	"net/url"
	"strconv"
	"strings"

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
		newWorkspaceCreate(a),
		newWorkspaceDelete(a),
		newWorkspaceSuspend(a),
		newWorkspaceResume(a),
		newWorkspaceOverview(a),
		newWorkspaceQuota(a),
		newWorkspaceSetQuota(a),
		newWorkspaceCapacity(a),
		newPoolList(a, "pools"),
		newPoolList(a, "queues"),
		newInstanceTypeList(a),
	)
	return c
}

func resolveWorkspaceArgOrSelected(cl *apiclient.Client, args []string) (string, error) {
	ws := cl.Workspace
	if len(args) == 1 {
		ws = args[0]
	}
	if ws == "" {
		return "", &ui.Error{
			Code:    "NO_WORKSPACE",
			Message: "no workspace selected",
			Hint:    "pass WORKSPACE, use --workspace, set KP_WORKSPACE, or run `kpctl workspace use <name>`",
		}
	}
	return ws, nil
}

func newWorkspaceCreate(a *ui.Attributes) *cobra.Command {
	var (
		displayName          string
		cohort               string
		managedQueues        = true
		resourcePools        []string
		storagePools         []string
		maxStorageGiB        int64
		maxPods              int32
		maxDedicatedGateways int32
		computeQuotasRaw     []string
	)
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a tenant workspace",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body := map[string]any{"name": args[0]}
			if displayName != "" {
				body["displayName"] = displayName
			}
			if cmd.Flags().Changed("cohort") {
				body["cohort"] = cohort
			}
			if cmd.Flags().Changed("managed-queues") {
				body["managedQueues"] = managedQueues
			}
			if len(resourcePools) > 0 {
				body["resourcePools"] = resourcePools
			}
			if len(storagePools) > 0 {
				body["storagePools"] = storagePools
			}
			quota := map[string]any{}
			if cmd.Flags().Changed("max-storage-gib") {
				if maxStorageGiB < 0 {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "--max-storage-gib must be >= 0"}
				}
				quota["maxStorageGiB"] = maxStorageGiB
			}
			if cmd.Flags().Changed("max-pods") {
				if maxPods < 0 {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "--max-pods must be >= 0"}
				}
				quota["maxPods"] = maxPods
			}
			if cmd.Flags().Changed("max-dedicated-gateways") {
				if maxDedicatedGateways < -1 {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "--max-dedicated-gateways must be >= -1"}
				}
				quota["maxDedicatedGateways"] = maxDedicatedGateways
			}
			if len(quota) > 0 {
				body["quota"] = quota
			}
			if len(computeQuotasRaw) > 0 {
				cqs := make([]map[string]any, 0, len(computeQuotasRaw))
				for _, raw := range computeQuotasRaw {
					parsed, err := parseComputeQuotaSpec(raw)
					if err != nil {
						return &ui.Error{Code: "INVALID_ARGUMENT", Message: err.Error(), Hint: "example: --compute-quota h800:rdma=8,borrow=16,lend=2"}
					}
					cqs = append(cqs, parsed)
				}
				body["computeQuotas"] = cqs
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/workspaces", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	f := c.Flags()
	f.StringVar(&displayName, "display-name", "", "Human-readable workspace display name")
	f.StringVar(&cohort, "cohort", "", "ComputeCohort name (defaults server-side when root-gpu-pool exists)")
	f.BoolVar(&managedQueues, "managed-queues", true, "Materialize default on-demand/spot Queues from ComputeCohort")
	f.StringSliceVar(&resourcePools, "resource-pools", nil, "Allowed ResourcePool names (comma-separated or repeatable)")
	f.StringSliceVar(&storagePools, "storage-pools", nil, "Allowed StorageClass / storage pool names")
	f.Int64Var(&maxStorageGiB, "max-storage-gib", 0, "Storage capacity cap in GiB")
	f.Int32Var(&maxPods, "max-pods", 0, "Maximum concurrent Pods in workspace ResourceQuota")
	f.Int32Var(&maxDedicatedGateways, "max-dedicated-gateways", 0, "Dedicated gateway ceiling (-1 disables dedicated gateways)")
	f.StringArrayVar(&computeQuotasRaw, "compute-quota", nil, "GPU quota entry <gpuModel>[:rdma]=<guaranteed>[,borrow=<n>][,lend=<n>] (repeatable)")
	return c
}

func newWorkspaceDelete(a *ui.Attributes) *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "delete NAME",
		Short: "Delete a tenant workspace",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			path := "/v1/workspaces/" + url.PathEscape(args[0])
			if force {
				path += "?force=true"
			}
			var out any
			if err := cl.Delete(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().BoolVar(&force, "force", false, "Bypass non-empty workspace check and delete even when resources remain")
	return c
}

func newWorkspaceSuspend(a *ui.Attributes) *cobra.Command {
	var reason string
	c := &cobra.Command{
		Use:     "suspend [WORKSPACE]",
		Aliases: []string{"freeze"},
		Short:   "Suspend a workspace (sets spec.suspend=true, forces pods=0 while preserving disks)",
		Args:    cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			ws, err := resolveWorkspaceArgOrSelected(cl, args)
			if err != nil {
				return err
			}
			body := map[string]any{}
			if strings.TrimSpace(reason) != "" {
				body["reason"] = strings.TrimSpace(reason)
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws)+":suspend", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&reason, "reason", "", "Optional suspension reason stored on the Workspace annotation")
	return c
}

func newWorkspaceResume(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:     "resume [WORKSPACE]",
		Aliases: []string{"unsuspend", "unfreeze"},
		Short:   "Resume a suspended workspace (sets spec.suspend=false)",
		Args:    cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			ws, err := resolveWorkspaceArgOrSelected(cl, args)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws)+":resume", map[string]any{}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newWorkspaceCapacity(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "capacity [WORKSPACE]",
		Short: "Show logical GPU guarantees joined with backing ComputeCohort headroom",
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			ws, err := resolveWorkspaceArgOrSelected(cl, args)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws)+"/capacity", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newWorkspaceSetQuota(a *ui.Attributes) *cobra.Command {
	var (
		cohort               string
		managedQueues        bool
		resourcePools        []string
		storagePools         []string
		maxStorageGiB        int64
		maxPods              int32
		maxDedicatedGateways int32
		computeQuotasRaw     []string
		clearComputeQuotas   bool
	)
	c := &cobra.Command{
		Use:   "set-quota [WORKSPACE]",
		Short: "Patch quota, computeQuotas, cohort, or pool allowlists on a workspace",
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			ws, err := resolveWorkspaceArgOrSelected(cl, args)
			if err != nil {
				return err
			}
			f := cmd.Flags()
			spec := map[string]any{}
			if f.Changed("cohort") {
				if strings.TrimSpace(cohort) == "" {
					spec["cohort"] = nil
				} else {
					spec["cohort"] = strings.TrimSpace(cohort)
				}
			}
			if f.Changed("managed-queues") {
				spec["managedQueues"] = managedQueues
			}
			if f.Changed("resource-pools") {
				spec["resourcePools"] = resourcePools
			}
			if f.Changed("storage-pools") {
				spec["storagePools"] = storagePools
			}
			quota := map[string]any{}
			if f.Changed("max-storage-gib") {
				if maxStorageGiB < 0 {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "--max-storage-gib must be >= 0"}
				}
				quota["maxStorageGiB"] = maxStorageGiB
			}
			if f.Changed("max-pods") {
				if maxPods < 0 {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "--max-pods must be >= 0"}
				}
				quota["maxPods"] = maxPods
			}
			if f.Changed("max-dedicated-gateways") {
				if maxDedicatedGateways < -1 {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "--max-dedicated-gateways must be >= -1"}
				}
				quota["maxDedicatedGateways"] = maxDedicatedGateways
			}
			if len(quota) > 0 {
				spec["quota"] = quota
			}
			if f.Changed("clear-compute-quotas") && clearComputeQuotas {
				if f.Changed("compute-quota") {
					return &ui.Error{Code: "INVALID_ARGUMENT", Message: "cannot combine --clear-compute-quotas with --compute-quota"}
				}
				spec["computeQuotas"] = []any{}
			} else if f.Changed("compute-quota") {
				cqs := make([]map[string]any, 0, len(computeQuotasRaw))
				for _, raw := range computeQuotasRaw {
					parsed, err := parseComputeQuotaSpec(raw)
					if err != nil {
						return &ui.Error{Code: "INVALID_ARGUMENT", Message: err.Error(), Hint: "example: --compute-quota h800:rdma=8,borrow=16,lend=2"}
					}
					cqs = append(cqs, parsed)
				}
				spec["computeQuotas"] = cqs
			}
			if len(spec) == 0 {
				return &ui.Error{
					Code:    "INVALID_ARGUMENT",
					Message: "no quota or policy fields specified",
					Hint:    "pass at least one flag such as --max-pods, --max-storage-gib, --compute-quota, or --cohort",
				}
			}
			var out any
			if err := cl.Patch(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws), map[string]any{"spec": spec}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	f := c.Flags()
	f.StringVar(&cohort, "cohort", "", "Target ComputeCohort name (pass \"\" to clear)")
	f.BoolVar(&managedQueues, "managed-queues", true, "Materialize default on-demand/spot Queues from ComputeCohort")
	f.StringSliceVar(&resourcePools, "resource-pools", nil, "Replace allowed ResourcePool list")
	f.StringSliceVar(&storagePools, "storage-pools", nil, "Replace allowed StorageClass / storage pool list")
	f.Int64Var(&maxStorageGiB, "max-storage-gib", 0, "Storage capacity cap in GiB")
	f.Int32Var(&maxPods, "max-pods", 0, "Maximum concurrent Pods in workspace ResourceQuota")
	f.Int32Var(&maxDedicatedGateways, "max-dedicated-gateways", 0, "Dedicated gateway ceiling (-1 disables dedicated gateways)")
	f.StringArrayVar(&computeQuotasRaw, "compute-quota", nil, "GPU quota entry <gpuModel>[:rdma]=<guaranteed>[,borrow=<n>][,lend=<n>] (repeatable)")
	f.BoolVar(&clearComputeQuotas, "clear-compute-quotas", false, "Clear all computeQuotas entries")
	return c
}

// parseComputeQuotaSpec parses "<gpuModel>[:rdma]=<guaranteed>[,borrow=<n>][,lend=<n>]".
func parseComputeQuotaSpec(raw string) (map[string]any, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty --compute-quota specification")
	}
	parts := strings.Split(raw, ",")
	kv := strings.SplitN(strings.TrimSpace(parts[0]), "=", 2)
	if len(kv) != 2 {
		return nil, fmt.Errorf("invalid --compute-quota %q: expected <gpuModel>[:rdma]=<guaranteed>", raw)
	}
	modelSpec := strings.TrimSpace(kv[0])
	rdma := false
	if idx := strings.LastIndex(modelSpec, ":"); idx >= 0 {
		suffix := strings.TrimSpace(modelSpec[idx+1:])
		if !strings.EqualFold(suffix, "rdma") {
			return nil, fmt.Errorf("invalid --compute-quota %q: unsupported modifier %q (only :rdma is supported)", raw, suffix)
		}
		rdma = true
		modelSpec = strings.TrimSpace(modelSpec[:idx])
	}
	if modelSpec == "" {
		return nil, fmt.Errorf("invalid --compute-quota %q: missing GPU model", raw)
	}
	guaranteed, err := parseNonNegInt32(kv[1], "guaranteedGPUs")
	if err != nil {
		return nil, fmt.Errorf("invalid --compute-quota %q: %w", raw, err)
	}
	out := map[string]any{
		"gpuModel":       modelSpec,
		"guaranteedGPUs": guaranteed,
	}
	if rdma {
		out["rdma"] = true
	}
	for _, opt := range parts[1:] {
		opt = strings.TrimSpace(opt)
		if opt == "" {
			continue
		}
		okv := strings.SplitN(opt, "=", 2)
		if len(okv) != 2 {
			return nil, fmt.Errorf("invalid --compute-quota option %q in %q: expected key=value", opt, raw)
		}
		key := strings.TrimSpace(okv[0])
		switch key {
		case "borrow":
			v, err := parseNonNegInt32(okv[1], "borrow")
			if err != nil {
				return nil, fmt.Errorf("invalid --compute-quota %q: %w", raw, err)
			}
			out["borrowLimitGPUs"] = v
		case "lend":
			v, err := parseNonNegInt32(okv[1], "lend")
			if err != nil {
				return nil, fmt.Errorf("invalid --compute-quota %q: %w", raw, err)
			}
			out["lendingLimitGPUs"] = v
		default:
			return nil, fmt.Errorf("invalid --compute-quota %q: unknown option %q (supported: borrow, lend)", raw, key)
		}
	}
	return out, nil
}

func parseNonNegInt32(raw, field string) (int32, error) {
	v, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 32)
	if err != nil || v < 0 {
		return 0, fmt.Errorf("%s must be a non-negative integer, got %q", field, raw)
	}
	return int32(v), nil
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
	return &cobra.Command{
		Use:   "overview [WORKSPACE]",
		Short: "Show a tenant's quota, running workloads and live free capacity",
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
			if err := cl.Get(cmd.Context(), "/v1/workspaces/"+url.PathEscape(ws)+"/overview", &out); err != nil {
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
				for _, k := range []string{"cohort", "managedQueues", "resourcePools", "storagePools", "quota", "computeQuotas", "spotQuota"} {
					if v, exists := spec[k]; exists {
						out[k] = v
					}
				}
			}
			if status, ok := obj["status"].(map[string]any); ok {
				if v, exists := status["effectiveCohort"]; exists {
					out["effectiveCohort"] = v
				}
				if v, exists := status["managedQueues"]; exists {
					out["managedQueues"] = v
				}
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
