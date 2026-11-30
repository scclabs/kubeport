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

	"github.com/scclabs/kubeport/cli/ui"
)

// NewUsageCommand builds `kpctl usage`.
func NewUsageCommand(a *ui.Attributes) *cobra.Command {
	var from, to, groupBy string
	c := &cobra.Command{
		Use:   "usage",
		Short: "Query aggregated CPU/GPU/memory/storage metering metrics for the namespace",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := requireNSClient(a)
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
			if groupBy != "" {
				q.Set("groupBy", groupBy)
			}
			reqPath := cl.NamespacedPath(true, "usage")
			if enc := q.Encode(); enc != "" {
				reqPath += "?" + enc
			}
			var out any
			if err := cl.Get(cmd.Context(), reqPath, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&from, "from", "", "start timestamp (RFC3339)")
	c.Flags().StringVar(&to, "to", "", "end timestamp (RFC3339)")
	c.Flags().StringVar(&groupBy, "group-by", "workload", "aggregation dimension: workload|kind|instanceType")
	return c
}
