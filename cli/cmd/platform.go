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
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

func newKindDeleteCommand(a *ui.Attributes, plural, short string) *cobra.Command {
	return &cobra.Command{
		Use:   "delete NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Delete(cmd.Context(), "/api/v1/"+plural+"/"+url.PathEscape(args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// NewGatewayCommand builds `kpctl gateway`.
func NewGatewayCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "gateway",
		Aliases: []string{"gw", "network"},
		Short:   "SSH and HTTP gateways, L7 routes, and workspace network policies",
	}
	c.AddCommand(
		nouns("ssh-gateway", "sshgateways", "SSH gateways (Shared/Dedicated)",
			simpleList(a, "sshgateways", "", "List SSH gateways"),
			newWorkloadAction(a, "sshgateways", "get")),
		nouns("http-gateway", "httpgateways", "HTTP gateways (Shared/Dedicated)",
			simpleList(a, "httpgateways", "", "List HTTP gateways"),
			newWorkloadAction(a, "httpgateways", "get")),
		nouns("ssh-route", "sshroutes", "SSH routes to DevBoxes",
			simpleList(a, "sshroutes", "", "List SSH routes"),
			newWorkloadAction(a, "sshroutes", "get"),
			newWorkloadAction(a, "sshroutes", "enable"),
			newWorkloadAction(a, "sshroutes", "disable"),
			newKindDeleteCommand(a, "sshroutes", "Delete an SSH route")),
		nouns("route", "gatewayroutes", "HTTP GatewayRoutes",
			simpleList(a, "gatewayroutes", "", "List HTTP gateway routes"),
			newWorkloadAction(a, "gatewayroutes", "get"),
			newWorkloadAction(a, "gatewayroutes", "enable"),
			newWorkloadAction(a, "gatewayroutes", "disable"),
			newKindDeleteCommand(a, "gatewayroutes", "Delete an HTTP gateway route")),
		nouns("policy", "networkaccesspolicies", "workspace NetworkAccessPolicies",
			simpleList(a, "networkaccesspolicies", "", "List network access policies"),
			newWorkloadAction(a, "networkaccesspolicies", "get"),
			newWorkloadAction(a, "networkaccesspolicies", "enable"),
			newWorkloadAction(a, "networkaccesspolicies", "disable"),
			newKindDeleteCommand(a, "networkaccesspolicies", "Delete a network access policy")),
	)
	return c
}

// NewMeteringCommand builds `kpctl metering`.
func NewMeteringCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "metering",
		Short: "Inspect workspace usage totals and raw metering outbox records",
	}
	var from, to string
	summary := &cobra.Command{
		Use:   "summary",
		Short: "Summarize usage totals and reference cost estimates for the workspace",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			q := url.Values{}
			if from != "" {
				q.Set("from", from)
			}
			if to != "" {
				q.Set("to", to)
			}
			path := "/v1/metering"
			if cl.Workspace != "" {
				path = "/v1/workspaces/" + url.PathEscape(cl.Workspace) + "/metering"
			}
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	summary.Flags().StringVar(&from, "from", "", "RFC3339 window start")
	summary.Flags().StringVar(&to, "to", "", "RFC3339 window end")

	var metric, recFrom, recTo, pageToken string
	var pageSize int
	records := &cobra.Command{
		Use:   "records",
		Short: "List paginated raw physical metering records",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			q := url.Values{}
			if metric != "" {
				q.Set("metric", metric)
			}
			if recFrom != "" {
				q.Set("from", recFrom)
			}
			if recTo != "" {
				q.Set("to", recTo)
			}
			if pageSize > 0 {
				q.Set("page_size", strconv.Itoa(pageSize))
			}
			if pageToken != "" {
				q.Set("page_token", pageToken)
			}
			path := "/v1/metering/records"
			if cl.Workspace != "" {
				path = "/v1/workspaces/" + url.PathEscape(cl.Workspace) + "/meteringRecords"
			}
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	records.Flags().StringVar(&metric, "metric", "", "filter by usage metric")
	records.Flags().StringVar(&recFrom, "from", "", "RFC3339 window start")
	records.Flags().StringVar(&recTo, "to", "", "RFC3339 window end")
	records.Flags().IntVar(&pageSize, "page-size", 100, "maximum records per page")
	records.Flags().StringVar(&pageToken, "page-token", "", "cursor from previous page")

	c.AddCommand(summary, records)
	return c
}

// NewPricingCommand builds `kpctl pricing`.
func NewPricingCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "pricing",
		Short: "Manage reference unit prices and public market price sync",
	}

	var instType, pool, metric string
	list := &cobra.Command{
		Use:   "list",
		Short: "List configured per-spec reference unit prices",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			q := url.Values{}
			if instType != "" {
				q.Set("instance_type", instType)
			}
			if pool != "" {
				q.Set("resource_pool", pool)
			}
			if metric != "" {
				q.Set("metric", metric)
			}
			path := "/v1/pricing"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	list.Flags().StringVar(&instType, "instance-type", "", "filter by InstanceType or tier")
	list.Flags().StringVar(&pool, "pool", "", "filter by ResourcePool")
	list.Flags().StringVar(&metric, "metric", "", "filter by usage metric")

	get := &cobra.Command{
		Use:   "get ID",
		Short: "Show one spec price rule",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/pricing/"+url.PathEscape(args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}

	var setInst, setPool, setMetric, unitPrice, currency, desc string
	set := &cobra.Command{
		Use:   "set",
		Short: "Create or update a per-spec reference unit price",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			if strings.TrimSpace(setMetric) == "" || strings.TrimSpace(unitPrice) == "" {
				return &ui.Error{
					Code:    "BAD_ARGS",
					Message: "--metric and --unit-price are required",
					Hint:    "e.g. kpctl pricing set --instance-type h800-8x --metric gpu-hour --unit-price 12.50 --currency USD",
				}
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body := map[string]any{
				"instanceType": setInst,
				"metric":       strings.TrimSpace(setMetric),
				"unitPrice":    strings.TrimSpace(unitPrice),
				"currency":     strings.TrimSpace(currency),
			}
			if setPool != "" {
				body["resourcePool"] = setPool
			}
			if desc != "" {
				body["description"] = desc
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/pricing", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	set.Flags().StringVar(&setInst, "instance-type", "*", "InstanceType name, gateway tier, or *")
	set.Flags().StringVar(&setPool, "pool", "", "optional ResourcePool name")
	set.Flags().StringVar(&setMetric, "metric", "", "usage metric: gpu-hour | cpu-hour | storage-gib-hour | sandbox-second | gateway-hour (required)")
	set.Flags().StringVar(&unitPrice, "unit-price", "", "decimal unit price per metric unit (required)")
	set.Flags().StringVar(&currency, "currency", "USD", "ISO currency code")
	set.Flags().StringVar(&desc, "description", "", "optional rule description")

	syncCmd := &cobra.Command{
		Use:   "sync",
		Short: "Sync live public market reference prices onto InstanceType CRDs",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/pricing?action=sync", map[string]any{}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}

	del := &cobra.Command{
		Use:   "delete ID",
		Short: "Delete one spec price rule",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Delete(cmd.Context(), "/v1/pricing/"+url.PathEscape(args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}

	c.AddCommand(list, get, set, syncCmd, del)
	return c
}

// NewUserCommand builds `kpctl user`.
func NewUserCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "user",
		Short: "Manage platform and workspace user accounts",
	}

	var filterWS, filterRole string
	list := &cobra.Command{
		Use:   "list",
		Short: "List managed users",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			q := url.Values{}
			if filterWS != "" {
				q.Set("workspace", filterWS)
			}
			if filterRole != "" {
				q.Set("role", filterRole)
			}
			path := "/v1/users"
			if enc := q.Encode(); enc != "" {
				path += "?" + enc
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	list.Flags().StringVar(&filterWS, "workspace", "", "filter by workspace membership")
	list.Flags().StringVar(&filterRole, "role", "", "filter by role: user | platform_admin")

	get := &cobra.Command{
		Use:   "get USER",
		Short: "Read one managed user",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/v1/users/"+url.PathEscape(args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}

	var username, displayName, email, role, password string
	var workspaces, groups []string
	create := &cobra.Command{
		Use:   "create",
		Short: "Create a managed user account",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			if strings.TrimSpace(username) == "" {
				return &ui.Error{Code: "BAD_ARGS", Message: "--username is required"}
			}
			pw := password
			if pw == "" {
				readPW, err := readPassword(cmd.InOrStdin())
				if err != nil {
					return &ui.Error{Code: "PASSWORD_REQUIRED", Message: err.Error(), Hint: "pass --password or pipe via stdin"}
				}
				pw = readPW
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body := map[string]any{
				"username": strings.TrimSpace(username),
				"role":     role,
				"password": pw,
			}
			if displayName != "" {
				body["displayName"] = displayName
			}
			if email != "" {
				body["email"] = email
			}
			if len(workspaces) > 0 {
				body["workspaces"] = workspaces
			}
			if len(groups) > 0 {
				body["groups"] = groups
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/users", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	create.Flags().StringVar(&username, "username", "", "login username (required)")
	create.Flags().StringVar(&displayName, "display-name", "", "display name")
	create.Flags().StringVar(&email, "email", "", "email address")
	create.Flags().StringVar(&role, "role", "user", "platform role: user | platform_admin")
	create.Flags().StringSliceVar(&workspaces, "workspace", nil, "assigned workspace(s)")
	create.Flags().StringSliceVar(&groups, "group", nil, "assigned group(s)")
	create.Flags().StringVar(&password, "password", "", "initial password (reads stdin when omitted)")

	userAction := func(action, short string) *cobra.Command {
		return &cobra.Command{
			Use:   action + " USER",
			Short: short,
			Args:  cobra.ExactArgs(1),
			RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
				cl, err := apiclient.NewClient(a)
				if err != nil {
					return err
				}
				var out any
				if err := cl.Post(cmd.Context(), "/v1/users/"+url.PathEscape(args[0])+":"+action, map[string]any{}, &out); err != nil {
					return err
				}
				return emit(a, out)
			}),
		}
	}

	var resetPW string
	resetCmd := &cobra.Command{
		Use:   "reset-password USER",
		Short: "Reset a managed user's password",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			pw := resetPW
			if pw == "" {
				readPW, err := readPassword(cmd.InOrStdin())
				if err != nil {
					return &ui.Error{Code: "PASSWORD_REQUIRED", Message: err.Error(), Hint: "pass --password or pipe via stdin"}
				}
				pw = readPW
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Post(cmd.Context(), "/v1/users/"+url.PathEscape(args[0])+":resetPassword", map[string]any{"password": pw}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	resetCmd.Flags().StringVar(&resetPW, "password", "", "replacement password (reads stdin when omitted)")

	del := &cobra.Command{
		Use:   "delete USER",
		Short: "Delete a managed user",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Delete(cmd.Context(), "/v1/users/"+url.PathEscape(args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}

	c.AddCommand(
		list,
		get,
		create,
		userAction("enable", "Re-enable a disabled user"),
		userAction("disable", "Disable a user and revoke active sessions"),
		resetCmd,
		del,
	)
	return c
}
