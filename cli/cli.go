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
package cli

import (
	"errors"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/cmd"
	"github.com/scclabs/kubeport/cli/ui"
)

// Execute runs the root command.
func Execute() error {
	attrs := &ui.Attributes{}
	root := NewRoot(attrs)
	err := root.Execute()
	if err == nil || errors.Is(err, errHelpJSON) {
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
		Short: "kubeport stateless cluster management, auth & troubleshooting CLI",
		Long: strings.TrimSpace(`
kpctl drives a Kubernetes cluster through kp-apiserver's stateless management,
authentication, catalog, metering, and troubleshooting gateway (and switches
between clusters with named contexts). Workload CRUD uses native Kubernetes
CRDs via kubectl or /v1/k8s/...

Machine mode: every command accepts -o json|yaml|jsonl and honors KP_AGENT=1,
which disables colour, spinners and every y/N prompt. Failures print a
structured object on stderr: {"code","message","hint","retryable"}.

Every command accepts --help-json to print its exact flag types, defaults,
enums and required markers.
`),
		SilenceUsage:  true,
		SilenceErrors: true,
		PersistentPreRunE: func(c *cobra.Command, args []string) error {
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
	pf.BoolVar(&attrs.Wait, "wait", false, "block until the operation finishes")
	pf.Var(&attrs.Timeout, "timeout", "request or wait timeout, e.g. 15m")
	pf.BoolVar(&attrs.NoColor, "no-color", false, "disable ANSI colour")
	pf.BoolVar(&helpJSON, HelpJSONFlag, false, "print this command's machine-readable schema as JSON and exit")

	root.AddCommand(
		cmd.NewCapabilitiesCommand(attrs),
		cmd.NewTypesCommand(attrs),
		cmd.NewStorageClassCommand(attrs),
		cmd.NewVolumeCommand(attrs),
		cmd.NewUsageCommand(attrs),
		cmd.NewDiagnoseCommand(attrs),
		cmd.NewAuthCommand(attrs),
		cmd.NewConfigCommand(attrs),
		cmd.NewClusterCommand(attrs),
		cmd.NewLogsCommand(attrs),
		cmd.NewExecCommand(attrs),
		NewMCPCommand(attrs),
		cmd.NewVersionCommand(attrs),
	)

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
