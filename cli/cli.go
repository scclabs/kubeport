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
// Package layout: cli/ui holds the shared value types and cli/apiclient the API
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
	if err == nil || errors.Is(err, errHelpJSON) {
		// --help-json already printed its answer; it is not a failure.
		return nil
	}
	var alreadyPrinted *ui.Error
	if !errors.As(err, &alreadyPrinted) || !alreadyPrinted.Printed() {
		err = ui.Fail(attrs, err)
	}
	return err
}

// NewRoot builds the command tree. It is exported so tests can drive it.
func NewRoot(attrs *ui.Attributes) *cobra.Command {
	var helpJSON bool
	root := &cobra.Command{
		Use:   "kpctl",
		Short: "kubeport stateless Kubernetes & AI workload CLI",
		Long: strings.TrimSpace(`
kpctl drives a Kubernetes cluster through kp-apiserver (and switches between
clusters with named contexts) using dynamic CRD + OpenAPI v3 discovery for core
objects and any installed AI/ML operators.

Machine mode: every command accepts -o json|yaml|jsonl and honors KP_AGENT=1,
which disables colour, spinners and every y/N prompt. Failures print a
structured object on stderr: {"code","message","hint","retryable"}.

Schema: 'kpctl kinds' lists core and discovered CRDs, 'kpctl schema KIND' prints
a kind's OpenAPI v3 schema and example manifest, and any command accepts
--help-json to print its exact flag types, defaults, enums and required markers.
`),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(c *cobra.Command, args []string) error {
			// --help-json is answered before anything else: resolving the
			// client config could fail on a machine that never configured
			// kpctl, and an agent reading a schema asks about a command, not
			// an account. The command execution is abandoned either way.
			if helpJSONRequested(c) {
				describeTo(c, args)
				return errHelpJSON
			}
			return attrs.Resolve()
		},
	}

	pf := root.PersistentFlags()
	pf.StringVarP(&attrs.Output, "output", "o", "", "output format: json|yaml|jsonl|table")
	pf.StringVar(&attrs.Context, "context", "", "named config context to use (overrides currentContext)")
	pf.StringVarP(&attrs.Namespace, "namespace", "n", "", "target Kubernetes namespace")
	pf.StringVar(&attrs.Workspace, "workspace", "", "alias for --namespace")
	pf.StringVar(&attrs.ServerURL, "server", "", "kp-apiserver base URL")
	pf.StringVar(&attrs.APIKey, "api-key", "", "API key (kp_sk_...)")
	pf.BoolVar(&attrs.Wait, "wait", false, "block until the resource reaches its terminal state")
	pf.Var(&attrs.Timeout, "timeout", "wait timeout, e.g. 15m (default 15m)")
	pf.StringVar(&attrs.IdempotencyKey, "idempotency-key", "", "make this call idempotent across retries")
	pf.BoolVar(&attrs.NoColor, "no-color", false, "disable ANSI colour")
	pf.BoolVar(&helpJSON, HelpJSONFlag, false, "print this command's machine-readable schema as JSON and exit")

	root.AddCommand(
		cmd.NewCapabilitiesCommand(attrs),
		cmd.NewTypesCommand(attrs),
		cmd.NewVolumeCommand(attrs),
		cmd.NewDevBoxCommand(attrs),
		cmd.NewImageCommand(attrs),
		cmd.NewModelCommand(attrs),
		cmd.NewTrainCommand(attrs),
		cmd.NewInferCommand(attrs),
		cmd.NewUsageCommand(attrs),
		cmd.NewDiagnoseCommand(attrs),
		cmd.NewRawCommand(attrs),
		cmd.NewAuthCommand(attrs),
		cmd.NewConfigCommand(attrs),
		cmd.NewClusterCommand(attrs),
		cmd.NewGetCommand(attrs),
		cmd.NewDescribeCommand(attrs),
		cmd.NewDeleteCommand(attrs),
		cmd.NewApplyCommand(attrs),
		cmd.NewLogsCommand(attrs),
		cmd.NewExecCommand(attrs),
		NewKindsCommand(attrs),
		NewSchemaCommand(attrs),
		NewMCPCommand(attrs),
		cmd.NewVersionCommand(attrs),
	)

	// After the tree is complete: every command, not just the root, gets the
	// --help-json guard, because a command that installs its own help
	// function would otherwise hide the flag. The fallback is cobra's own
	// help, captured from a bare command before anything replaces it.
	installHelpFunc(root, (&cobra.Command{}).HelpFunc())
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
