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
