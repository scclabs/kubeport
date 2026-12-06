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
	"github.com/scclabs/kubeport/pkg/version"
)

func splitKindName(args []string) (kind, name string) {
	switch len(args) {
	case 2:
		return strings.TrimSpace(args[0]), strings.TrimSpace(args[1])
	case 1:
		k, n, ok := strings.Cut(strings.TrimSpace(args[0]), "/")
		if ok {
			return strings.TrimSpace(k), strings.TrimSpace(n)
		}
	}
	return "", ""
}

// domainKinds is the closed set of higher-level workload resources that expose
// pod log and exec sub-resources. The gateway intentionally has no generic
// collection or bare-Pod routes, so this map is the CLI's only kind registry.
var domainKinds = map[string]domainKind{
	"devbox":            {kind: "DevBox", plural: "devboxes"},
	"devboxes":          {kind: "DevBox", plural: "devboxes"},
	"traintask":         {kind: "TrainTask", plural: "traintasks"},
	"traintasks":        {kind: "TrainTask", plural: "traintasks"},
	"traintaskgroup":    {kind: "TrainTaskGroup", plural: "traintaskgroups"},
	"traintaskgroups":   {kind: "TrainTaskGroup", plural: "traintaskgroups"},
	"benchmark":         {kind: "BenchmarkSuite", plural: "benchmarks"},
	"benchmark suite":   {kind: "BenchmarkSuite", plural: "benchmarks"},
	"benchmarks":        {kind: "BenchmarkSuite", plural: "benchmarks"},
	"benchmarksuite":    {kind: "BenchmarkSuite", plural: "benchmarks"},
	"benchmarksuites":   {kind: "BenchmarkSuite", plural: "benchmarks"},
	"inferenceservice":  {kind: "InferenceService", plural: "inferenceservices"},
	"inferenceservices": {kind: "InferenceService", plural: "inferenceservices"},
	"infer":             {kind: "InferenceService", plural: "inferenceservices"},
	"imagebuild":        {kind: "ImageBuild", plural: "imagebuilds"},
	"imagebuilds":       {kind: "ImageBuild", plural: "imagebuilds"},
}

type domainKind struct {
	kind   string
	plural string
}

func (d domainKind) namespaced() bool { return true }

// NewLogsCommand builds `kpctl logs RESOURCE NAME`.
func NewLogsCommand(a *ui.Attributes) *cobra.Command {
	var container string
	var tailLines int64
	var follow, previous bool
	var rank, replica int
	var pod string
	c := &cobra.Command{
		Use:   "logs RESOURCE [NAME]",
		Short: "Stream or fetch logs from a domain workload's pod",
		Example: `  kpctl logs devbox/my-box -n acme --tail 100
  kpctl logs traintask/job-1 -n acme --rank 0 --follow
  kpctl logs inferenceservice/qwen -n acme --pod qwen-0`,
		Args: cobra.RangeArgs(1, 2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			resArg, name := splitKindName(cmd.Flags().Args())
			if resArg == "" || name == "" {
				return &ui.Error{Code: "INVALID_ARGS", Message: "expected `RESOURCE/NAME` or `RESOURCE NAME`"}
			}
			k, err := resolveDomainKind(resArg)
			if err != nil {
				return err
			}
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			base := resourceEndpointPath(cl, k, name)
			q := url.Values{}
			if container != "" {
				q.Set("container", container)
			}
			if pod != "" {
				q.Set("pod", pod)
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
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().StringVar(&pod, "pod", "", "target a specific pod of the workload")
	c.Flags().Int64Var(&tailLines, "tail", 0, "lines of recent log output to display")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "stream new log lines")
	c.Flags().BoolVarP(&previous, "previous", "p", false, "print logs for the previous terminated container")
	c.Flags().IntVar(&rank, "rank", 0, "optional worker rank for multi-pod workloads")
	c.Flags().IntVar(&replica, "replica", 0, "optional replica index")
	return c
}

// NewExecCommand builds `kpctl exec RESOURCE NAME -- <cmd...>`.
func NewExecCommand(a *ui.Attributes) *cobra.Command {
	var container, pod string
	var execTimeout time.Duration
	var rank, replica int
	c := &cobra.Command{
		Use:   "exec RESOURCE [NAME] -- COMMAND [ARG...]",
		Short: "Execute a non-interactive command inside a domain workload's pod",
		Example: `  kpctl exec devbox/my-box -n acme -- nvidia-smi
  kpctl exec traintask/job-1 -n acme --rank 0 -- ps aux`,
		Args: cobra.MinimumNArgs(2),
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			args := cmd.Flags().Args()
			dashAt := cmd.ArgsLenAtDash()
			var targetArgs, commandArgs []string
			switch {
			case dashAt >= 0:
				targetArgs = args[:dashAt]
				commandArgs = args[dashAt:]
			case strings.Contains(args[0], "/"):
				targetArgs = args[:1]
				commandArgs = args[1:]
			default:
				targetArgs = args[:2]
				commandArgs = args[2:]
			}
			resArg, name := splitKindName(targetArgs)
			if resArg == "" || name == "" || len(commandArgs) == 0 {
				return &ui.Error{
					Code:    "INVALID_ARGS",
					Message: "expected `RESOURCE/NAME -- COMMAND [ARG...]` or `RESOURCE NAME -- COMMAND [ARG...]`",
				}
			}
			k, err := resolveDomainKind(resArg)
			if err != nil {
				return err
			}
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			path := resourceEndpointPath(cl, k, name) + ":exec"
			reqBody := map[string]any{
				"command": commandArgs,
			}
			if container != "" {
				reqBody["container"] = container
			}
			if pod != "" {
				reqBody["pod"] = pod
			}
			ctx := cmd.Context()
			if execTimeout > 0 {
				secs := int(execTimeout.Seconds())
				if secs < 1 {
					secs = 1
				}
				reqBody["timeoutSeconds"] = secs
				var cancel context.CancelFunc
				ctx, cancel = context.WithTimeout(ctx, execTimeout)
				defer cancel()
			}
			if cmd.Flags().Changed("rank") {
				reqBody["rank"] = rank
			}
			if cmd.Flags().Changed("replica") {
				reqBody["replica"] = replica
			}
			var out any
			if err := cl.Post(ctx, path, reqBody, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().StringVar(&pod, "pod", "", "target a specific pod of the workload")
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

func resolveDomainKind(resourceArg string) (domainKind, error) {
	key := strings.ToLower(strings.TrimSpace(resourceArg))
	if k, ok := domainKinds[key]; ok {
		return k, nil
	}
	return domainKind{}, &ui.Error{
		Code:    "UNKNOWN_RESOURCE",
		Message: "unknown workload resource " + resourceArg,
		Hint:    "logs/exec support devbox, traintask, traintaskgroup, benchmark, inferenceservice, and imagebuild",
	}
}

func resourceEndpointPath(cl *apiclient.Client, k domainKind, name string) string {
	if name != "" {
		return cl.NamespacedPath(k.namespaced(), k.plural, name)
	}
	return cl.NamespacedPath(k.namespaced(), k.plural)
}
