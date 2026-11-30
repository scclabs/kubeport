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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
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

func parseVolumeSpecs(specs []string) ([]domainv1.VolumeMountSpec, error) {
	out := make([]domainv1.VolumeMountSpec, 0, len(specs))
	for _, s := range specs {
		parts := strings.Split(s, ":")
		if len(parts) < 2 || parts[0] == "" || parts[1] == "" {
			return nil, &ui.Error{Code: "INVALID_FLAG", Message: fmt.Sprintf("invalid volume spec %q (expected name:/mount/path[:ro])", s)}
		}
		ro := len(parts) >= 3 && strings.EqualFold(parts[2], "ro")
		out = append(out, domainv1.VolumeMountSpec{Name: parts[0], MountPath: parts[1], ReadOnly: ro})
	}
	return out, nil
}

func parseModelMountSpecs(specs []string) ([]domainv1.ModelMountSpec, error) {
	out := make([]domainv1.ModelMountSpec, 0, len(specs))
	for _, s := range specs {
		name, mp, ok := strings.Cut(s, ":")
		if !ok || name == "" || mp == "" {
			return nil, &ui.Error{Code: "INVALID_FLAG", Message: fmt.Sprintf("invalid model mount spec %q (expected modelCacheName:/mount/path)", s)}
		}
		out = append(out, domainv1.ModelMountSpec{ModelCache: name, MountPath: mp})
	}
	return out, nil
}

func parseEnvVarSpecs(specs []string) ([]domainv1.EnvVarSpec, error) {
	out := make([]domainv1.EnvVarSpec, 0, len(specs))
	for _, s := range specs {
		k, v, ok := strings.Cut(s, "=")
		if !ok || k == "" {
			return nil, &ui.Error{Code: "INVALID_FLAG", Message: fmt.Sprintf("invalid env spec %q (expected KEY=VALUE)", s)}
		}
		out = append(out, domainv1.EnvVarSpec{Name: k, Value: v})
	}
	return out, nil
}

func streamResourceLogs(cmd *cobra.Command, a *ui.Attributes, plural, name, container string, tail int, follow, previous bool, rank int, hasRank bool) error {
	cl, err := requireNSClient(a)
	if err != nil {
		return err
	}
	q := url.Values{}
	if container != "" {
		q.Set("container", container)
	}
	if tail > 0 {
		q.Set("tailLines", strconv.Itoa(tail))
	}
	if follow {
		q.Set("follow", "true")
	}
	if previous {
		q.Set("previous", "true")
	}
	if hasRank {
		q.Set("rank", strconv.Itoa(rank))
	}
	p := cl.NamespacedPath(true, plural, name) + ":logs"
	if enc := q.Encode(); enc != "" {
		p += "?" + enc
	}
	resp, err := cl.Stream(cmd.Context(), http.MethodGet, p, nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	_, err = io.Copy(cmd.OutOrStdout(), resp.Body)
	return err
}

func execResourceCmd(cmd *cobra.Command, a *ui.Attributes, plural, name, container string, rank int, hasRank bool, command []string) error {
	if len(command) == 0 {
		return &ui.Error{Code: "INVALID_ARGS", Message: "command arguments after -- are required"}
	}
	cl, err := requireNSClient(a)
	if err != nil {
		return err
	}
	body := map[string]any{"command": command}
	if container != "" {
		body["container"] = container
	}
	if hasRank {
		body["rank"] = rank
	}
	var out any
	if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, plural, name)+":exec", body, &out); err != nil {
		return err
	}
	return emit(a, out)
}

func newSimpleListCmd(a *ui.Attributes, short, plural string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: short,
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), cl.NamespacedPath(true, plural), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newSimpleGetCmd[T any](a *ui.Attributes, short, plural string) *cobra.Command {
	return &cobra.Command{
		Use:   "get NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out T
			if err := cl.Get(cmd.Context(), cl.NamespacedPath(true, plural, args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newSimpleDeleteCmd(a *ui.Attributes, short, plural string) *cobra.Command {
	return &cobra.Command{
		Use:     "delete NAME",
		Aliases: []string{"rm"},
		Short:   short,
		Args:    cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Delete(cmd.Context(), cl.NamespacedPath(true, plural, args[0]), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newNoBodyActionCmd[T any](a *ui.Attributes, action, short, plural string) *cobra.Command {
	return &cobra.Command{
		Use:   action + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out T
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, plural, args[0])+":"+action, map[string]any{}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
