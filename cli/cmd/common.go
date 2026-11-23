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
//
// Every subcommand follows one shape: build a request through apiclient.Client,
// render the structured result through ui.Render, and return a *ui.Error
// on failure. Commands never prompt when ui.AgentMode is on.
package cmd

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

// waitFor polls a predicate until it holds or the timeout elapses.
//
// It exists so agents never hand-roll `sleep`/`while` Bash loops: --wait is
// the supported, bounded way to block on a terminal state.
func waitFor(ctx context.Context, timeout time.Duration, describe string, probe func(context.Context) (done bool, state any, err error)) (any, error) {
	deadline := time.Now().Add(timeout)
	ctx, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()

	interval := 500 * time.Millisecond
	for {
		done, state, err := probe(ctx)
		if err != nil {
			return state, err
		}
		if done {
			return state, nil
		}
		select {
		case <-ctx.Done():
			return state, &ui.Error{
				Code:    "WAIT_TIMEOUT",
				Message: fmt.Sprintf("timed out waiting for %s after %s", describe, timeout),
				Hint:    "increase --timeout or check `kpctl` against the cluster directly",
			}
		case <-time.After(interval):
		}
		if interval < 3*time.Second {
			interval *= 2
		}
	}
}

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
//
// Wrapping is what guarantees every failure — including ones a subcommand
// forgot to convert — leaves as {"code","message","hint","retryable"}.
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
