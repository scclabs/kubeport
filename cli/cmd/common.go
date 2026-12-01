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

// Package cmd wires the kpctl command tree.
package cmd

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// emit renders v with the active output format.
func emit(a *ui.Attributes, v any) error {
	return ui.Render(os.Stdout, a.Output, v)
}

// noArgs is the cobra positional-argument validator for leaf commands.
func noArgs(_ *cobra.Command, args []string) error {
	if len(args) != 0 {
		return &ui.Error{Code: "BAD_ARGS", Message: "this command takes no positional arguments"}
	}
	return nil
}

// newRunE wraps a function into a cobra RunE that reports structured errors.
func newRunE(a *ui.Attributes, fn func(*cobra.Command) error) func(*cobra.Command, []string) error {
	return func(c *cobra.Command, _ []string) error {
		return ui.Fail(a, fn(c))
	}
}

// newRunEArgs is newRunE for commands that take positional arguments.
func newRunEArgs(a *ui.Attributes, fn func(*cobra.Command, []string) error) func(*cobra.Command, []string) error {
	return func(c *cobra.Command, args []string) error {
		return ui.Fail(a, fn(c, args))
	}
}

func requireNSClient(a *ui.Attributes) (*apiclient.Client, error) {
	cl, err := apiclient.NewClient(a)
	if err != nil {
		return nil, err
	}
	if cl.TargetNamespace() == "" {
		return nil, &ui.Error{
			Code:    "NAMESPACE_REQUIRED",
			Message: "target namespace is required for this command",
			Hint:    "pass -n <namespace> or configure a context via `kpctl config set-context`",
		}
	}
	return cl, nil
}
