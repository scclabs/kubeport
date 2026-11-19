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

// Package cli implements kpctl: one binary that serves humans at a terminal
// and AI agents through structured output, self-healing errors, schema
// introspection and a built-in MCP server.
//
// Package layout: cli/ui holds the shared value types and cli/hubapi the API
// client, so this package and cli/cmd can both depend on them.
package cli

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/cmd"
	"github.com/scclabs/kubeport/cli/ui"
)

// Execute runs the root command.
//
// The error is printed here, once, and not by cobra: the root sets
// SilenceErrors so that arg/flag/pre-run failures — which never reach a RunE
// and therefore never pass through ui.Fail — still produce a message instead
// of exiting silently. RunE failures arrive already printed by ui.Fail and are
// recognised as such.
func Execute() error {
	attrs := &ui.Attributes{}
	root := NewRoot(attrs)
	err := root.Execute()
	if err != nil {
		var alreadyPrinted *ui.Error
		if !errors.As(err, &alreadyPrinted) {
			err = ui.Fail(attrs, err)
		}
	}
	return err
}

// NewRoot builds the command tree. It is exported so tests can drive it.
func NewRoot(attrs *ui.Attributes) *cobra.Command {
	root := &cobra.Command{
		Use:   "kpctl",
		Short: "kubeport multi-cluster AI compute control client",
		Long: strings.TrimSpace(`
kpctl drives every kubeport compute cluster from one endpoint: tenant
workspaces, images, storage, catalog, devboxes, training, inference,
reinforcement learning and sandboxes.

Machine mode: every command accepts -o json|yaml|jsonl and honors KP_AGENT=1,
which disables colour, spinners and every y/N prompt. Failures print a
structured object on stderr: {"code","message","hint","retryable"}.
`),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(_ *cobra.Command, _ []string) error {
			return attrs.Resolve()
		},
	}

	pf := root.PersistentFlags()
	pf.StringVarP(&attrs.Output, "output", "o", "", "output format: json|yaml|jsonl|table")
	pf.StringVar(&attrs.Cluster, "cluster", "", "target compute cluster (overrides the active one)")
	pf.StringVar(&attrs.Workspace, "workspace", "", "target tenant workspace")
	pf.StringVar(&attrs.HubURL, "hub", "", "kp-hub base URL")
	pf.StringVar(&attrs.APIKey, "api-key", "", "API key (kp_sk_...)")
	pf.BoolVar(&attrs.Wait, "wait", false, "block until the resource reaches its terminal state")
	pf.Var(&attrs.Timeout, "timeout", "wait timeout, e.g. 15m (default 15m)")
	pf.StringVar(&attrs.IdempotencyKey, "idempotency-key", "", "make this call idempotent across retries")
	pf.BoolVar(&attrs.NoColor, "no-color", false, "disable ANSI colour")

	root.AddCommand(
		cmd.NewAuthCommand(attrs),
		cmd.NewClusterCommand(attrs),
		cmd.NewWorkspaceCommand(attrs),
		cmd.NewImageCommand(attrs),
		cmd.NewStorageCommand(attrs),
		cmd.NewCatalogCommand(attrs),
		cmd.NewDevboxCommand(attrs),
		cmd.NewTrainCommand(attrs),
		cmd.NewInferCommand(attrs),
		cmd.NewRLCommand(attrs),
		cmd.NewSandboxCommand(attrs),
		cmd.NewApplyCommand(attrs),
		cmd.NewGetCommand(attrs),
		NewSchemaCommand(),
		NewMCPCommand(attrs),
		cmd.NewVersionCommand(),
	)
	return root
}

// ExitCode maps an error onto a process exit code.
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	var e *ui.Error
	if errors.As(err, &e) && e.Retryable {
		return 75 // EX_TEMPFAIL
	}
	return 1
}
