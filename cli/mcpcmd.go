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

package cli

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/mcp"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewMCPCommand builds `kpctl mcp`.
//
// `kpctl mcp serve` exposes the platform's controls as strongly typed MCP
// tools over stdio, so Claude Code, Cursor or any MCP host gains cluster
// inventory, job submission, log inspection and sandbox execution without a
// Python or Node glue layer. The server itself lives in cli/mcp.
func NewMCPCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "mcp",
		Short: "Model Context Protocol server for AI agents",
	}
	c.AddCommand(&cobra.Command{
		Use:   "serve",
		Short: "Serve MCP over stdio (JSON-RPC 2.0)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return mcp.Serve(cmd, a, os.Stdin, os.Stdout)
		},
	})
	return c
}
