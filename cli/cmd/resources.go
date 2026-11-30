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
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/version"
)

// Emit exports emit for commands living in package cli (schema, kinds).
func Emit(a *ui.Attributes, v any) error { return emit(a, v) }

// NewGetCommand builds `kpctl get <resource> [name]`.
func NewGetCommand(a *ui.Attributes) *cobra.Command {
	var selector string
	var allNamespaces bool
	c := &cobra.Command{
		Use:   "get RESOURCE [NAME]",
		Short: "List or fetch one Kubernetes resource of any core or discovered CRD kind",
		Example: `  kpctl get pods -n acme
  kpctl get devbox my-box -n acme
  kpctl get workspaces
  kpctl get trainjobs --all-namespaces`,
		Args: cobra.RangeArgs(1, 2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			resArg, name, err := parseResourceArgs("", cmd.Flags().Args(), false)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			path := resourceEndpointPath(cl, &k, name, allNamespaces)
			if selector != "" && name == "" {
				path += "?labelSelector=" + url.QueryEscape(selector)
			}
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVarP(&selector, "selector", "l", "", "label selector filter (e.g. app=train)")
	c.Flags().BoolVarP(&allNamespaces, "all-namespaces", "A", false, "list across all permitted namespaces")
	return c
}

// NewDescribeCommand builds `kpctl describe <resource> <name>`.
func NewDescribeCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:     "describe RESOURCE [NAME]",
		Aliases: []string{"desc"},
		Short:   "Show full details of a Kubernetes resource",
		Args:    cobra.RangeArgs(1, 2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			resArg, name, err := parseResourceArgs("", cmd.Flags().Args(), true)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			path := resourceEndpointPath(cl, &k, name, false)
			var out any
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			if a.Output == "" || a.Output == "table" {
				// Describe prints the complete object rather than a one-line table.
				aCopy := *a
				aCopy.Output = "yaml"
				return emit(&aCopy, out)
			}
			return emit(a, out)
		}),
	}
}

// NewDeleteCommand builds `kpctl delete <resource> <name>`.
func NewDeleteCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "delete RESOURCE [NAME]",
		Short: "Delete one Kubernetes resource by kind and name",
		Example: `  kpctl delete devbox my-box -n acme
  kpctl delete pod/worker-0 -n acme`,
		Args: cobra.RangeArgs(1, 2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			resArg, name, err := parseResourceArgs("", cmd.Flags().Args(), true)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			path := resourceEndpointPath(cl, &k, name, false)
			var out any
			if err := cl.Delete(cmd.Context(), path, &out); err != nil {
				return err
			}
			if out == nil {
				out = map[string]any{"deleted": true, "kind": k.Kind, "name": name}
			}
			return emit(a, out)
		}),
	}
}

// NewLogsCommand builds `kpctl logs [resource/]name`.
func NewLogsCommand(a *ui.Attributes) *cobra.Command {
	var kindFlag, container string
	var tailLines int64
	var follow, previous bool
	var rank, replica int
	c := &cobra.Command{
		Use:   "logs [RESOURCE] NAME",
		Short: "Stream or fetch logs from a Pod or higher-level workload resource",
		Example: `  kpctl logs my-pod -n acme
  kpctl logs devbox/my-box -n acme --tail 100
  kpctl logs trainjob job-1 -n acme --rank 0 --follow`,
		Args: cobra.RangeArgs(1, 2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			resArg, name, err := parseResourceArgs(kindFlag, cmd.Flags().Args(), true)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			base := resourceEndpointPath(cl, &k, name, false)
			q := url.Values{}
			if container != "" {
				q.Set("container", container)
			}
			if tailLines > 0 {
				q.Set("tailLines", strconv.FormatInt(tailLines, 10))
			}
			if follow {
				q.Set("follow", "true")
			}
			if previous {
				q.Set("previous", "true")
			}
			if cmd.Flags().Changed("rank") {
				q.Set("rank", strconv.Itoa(rank))
			}
			if cmd.Flags().Changed("replica") {
				q.Set("replica", strconv.Itoa(replica))
			}
			path := base + ":logs"
			if encoded := q.Encode(); encoded != "" {
				path += "?" + encoded
			}
			resp, err := cl.Stream(cmd.Context(), http.MethodGet, path, nil, "")
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()
			_, err = io.Copy(cmd.OutOrStdout(), resp.Body)
			return err
		}),
	}
	c.Flags().StringVarP(&kindFlag, "kind", "k", "pod", "resource kind or plural when passing a bare name")
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().Int64Var(&tailLines, "tail", 0, "lines of recent log output to display")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "stream new log lines")
	c.Flags().BoolVarP(&previous, "previous", "p", false, "print logs for the previous terminated container")
	c.Flags().IntVar(&rank, "rank", 0, "optional worker rank for multi-pod workloads")
	c.Flags().IntVar(&replica, "replica", 0, "optional replica index")
	return c
}

// NewExecCommand builds `kpctl exec [resource/]name -- <cmd...>`.
func NewExecCommand(a *ui.Attributes) *cobra.Command {
	var kindFlag, container string
	var execTimeout time.Duration
	var rank, replica int
	c := &cobra.Command{
		Use:   "exec [RESOURCE] NAME -- COMMAND [ARG...]",
		Short: "Execute a non-interactive command inside a Pod or workload container",
		Example: `  kpctl exec my-pod -n acme -- ls -la
  kpctl exec devbox/my-box -n acme -- nvidia-smi
  kpctl exec trainjob job-1 -n acme --rank 0 -- ps aux`,
		Args: cobra.MinimumNArgs(2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			args := cmd.Flags().Args()
			dashAt := cmd.ArgsLenAtDash()
			var targetArgs, commandArgs []string
			if dashAt >= 0 {
				targetArgs = args[:dashAt]
				commandArgs = args[dashAt:]
			} else {
				targetArgs = args[:1]
				commandArgs = args[1:]
			}
			if len(targetArgs) == 0 || len(targetArgs) > 2 || len(commandArgs) == 0 {
				return &ui.Error{
					Code:    "INVALID_ARGS",
					Message: "expected `[RESOURCE] NAME -- COMMAND [ARG...]`",
				}
			}
			resArg, name, err := parseResourceArgs(kindFlag, targetArgs, true)
			if err != nil {
				return err
			}
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			k := resolveResourceKind(cmd.Context(), cl, resArg)
			path := resourceEndpointPath(cl, &k, name, false) + ":exec"
			reqBody := map[string]any{
				"command": commandArgs,
			}
			if container != "" {
				reqBody["container"] = container
			}
			if execTimeout > 0 {
				reqBody["timeoutSeconds"] = int(execTimeout.Seconds())
			}
			if cmd.Flags().Changed("rank") {
				reqBody["rank"] = rank
			}
			if cmd.Flags().Changed("replica") {
				reqBody["replica"] = replica
			}
			var out any
			if err := cl.Post(cmd.Context(), path, reqBody, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVarP(&kindFlag, "kind", "k", "pod", "resource kind or plural when passing a bare name")
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().DurationVar(&execTimeout, "exec-timeout", 0, "command execution timeout")
	c.Flags().IntVar(&rank, "rank", 0, "optional worker rank for multi-pod workloads")
	c.Flags().IntVar(&replica, "replica", 0, "optional replica index")
	return c
}

// NewVersionCommand builds `kpctl version`.
func NewVersionCommand(a *ui.Attributes) *cobra.Command {
	var clientOnly bool
	c := &cobra.Command{
		Use:   "version",
		Short: "Show kpctl client and optional kp-apiserver version information",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			info := map[string]any{
				"client": map[string]any{
					"version":   version.Version,
					"commit":    version.Commit,
					"buildDate": version.BuildDate,
				},
			}
			if !clientOnly {
				if cl, err := apiclient.NewClient(a); err == nil {
					var srv any
					if err := cl.Get(cmd.Context(), "/v1/version", &srv); err == nil {
						info["server"] = srv
					}
				}
			}
			return emit(a, info)
		}),
	}
	c.Flags().BoolVar(&clientOnly, "client", false, "show client version only without contacting kp-apiserver")
	return c
}

func parseResourceArgs(defaultKind string, args []string, requireName bool) (resource, name string, err error) {
	if len(args) == 0 {
		return "", "", &ui.Error{Code: "INVALID_ARGS", Message: "resource argument is required"}
	}
	switch len(args) {
	case 1:
		switch {
		case strings.Contains(args[0], "/"):
			parts := strings.SplitN(args[0], "/", 2)
			resource = strings.TrimSpace(parts[0])
			name = strings.TrimSpace(parts[1])
		case defaultKind != "":
			resource = defaultKind
			name = strings.TrimSpace(args[0])
		default:
			resource = strings.TrimSpace(args[0])
		}
	default:
		resource = strings.TrimSpace(args[0])
		name = strings.TrimSpace(args[1])
	}
	if resource == "" {
		return "", "", &ui.Error{Code: "INVALID_ARGS", Message: "resource kind is required"}
	}
	if requireName && name == "" {
		return "", "", &ui.Error{Code: "INVALID_ARGS", Message: "resource name is required"}
	}
	return resource, name, nil
}

func fetchKindCatalog(ctx context.Context, cl *apiclient.Client) *kinds.Catalog {
	cat := kinds.NewCatalog()
	if cl == nil {
		return cat
	}
	var resp struct {
		Items []kinds.Kind `json:"items"`
	}
	if err := cl.Get(ctx, "/v1/kinds", &resp); err == nil && len(resp.Items) > 0 {
		return kinds.NewCatalog(resp.Items...)
	}
	return cat
}

func resolveResourceKind(ctx context.Context, cl *apiclient.Client, resourceArg string) kinds.Kind {
	cat := fetchKindCatalog(ctx, cl)
	if k, ok := cat.Lookup(resourceArg); ok {
		return k
	}
	lower := strings.ToLower(strings.TrimSpace(resourceArg))
	plural := lower
	if !strings.HasSuffix(plural, "s") {
		plural += "s"
	}
	namespaced := plural != "workspaces" && plural != "namespaces" && plural != "nodes" && plural != "persistentvolumes" && plural != "storageclasses"
	return kinds.Kind{
		Kind:       resourceArg,
		Plural:     plural,
		Namespaced: namespaced,
	}
}

func resourceEndpointPath(cl *apiclient.Client, k *kinds.Kind, name string, allNamespaces bool) string {
	useNS := k.Namespaced && !allNamespaces
	if name != "" {
		return cl.NamespacedPath(useNS, k.Plural, name)
	}
	return cl.NamespacedPath(useNS, k.Plural)
}
