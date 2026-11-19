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

	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewTrainCommand builds `kpctl train`.
func NewTrainCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "train",
		Short: "Distributed training jobs, job groups and scale benchmarks",
	}
	c.AddCommand(
		newTrainSubmit(a),
		simpleList(a, "trainjobs", "", "List training jobs with workers and phase"),
		newTrainAction(a, "get"),
		newTrainAction(a, "logs"),
		newTrainAction(a, "exec"),
		newTrainAction(a, "stop"),
		newBenchmark(a),
	)
	return c
}

func newTrainSubmit(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "submit [-f FILE]",
		Short: "Submit a training job from a manifest or a JSON/YAML body",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/trainjobs", body, "train job")
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

func newTrainAction(a *ui.Attributes, verb string) *cobra.Command {
	short := map[string]string{
		"get":  "Show one training job",
		"logs": "Stream worker logs",
		"exec": "Execute a command inside a worker",
		"stop": "Stop a training job",
	}[verb]
	return &cobra.Command{
		Use:   verb + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if verb == "stop" {
				if err := cl.Post(cmd.Context(), "/api/v1/trainjobs/"+url.PathEscape(args[0])+":stop", nil, &out); err != nil {
					return err
				}
				return emit(a, out)
			}
			if err := cl.Get(cmd.Context(), "/api/v1/trainjobs/"+url.PathEscape(args[0])+"/"+verb, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newBenchmark(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "benchmark [-f FILE]",
		Short: "Run a multi-step scale benchmark (e.g. 8 → 64 → 256 → 1024 cards)",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/benchmarksuites", body, "benchmark")
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

// NewInferCommand builds `kpctl infer`.
func NewInferCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "infer",
		Short: "Model serving: deploy, scale, staged rollout and logs",
	}
	c.AddCommand(
		newInferDeploy(a),
		simpleList(a, "inferservices", "", "List inference services with replicas and URL"),
		newInferScale(a),
		newInferRollout(a),
		newTrainAction(a, "logs"),
	)
	return c
}

func newInferDeploy(a *ui.Attributes) *cobra.Command {
	var file string
	c := &cobra.Command{
		Use:   "deploy [-f FILE]",
		Short: "Deploy a model serving endpoint",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			body, err := loadManifest(file)
			if err != nil {
				return err
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/inferservices", body, "inference service")
		}),
	}
	c.Flags().StringVarP(&file, "file", "f", "-", "manifest path (- for stdin)")
	return c
}

func newInferScale(a *ui.Attributes) *cobra.Command {
	var replicas int32
	c := &cobra.Command{
		Use:   "scale NAME",
		Short: "Set the replica count, including 0 to stop billing",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"replicas": replicas}
			if err := cl.Post(cmd.Context(), "/api/v1/inferservices/"+url.PathEscape(args[0])+":scale", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().Int32Var(&replicas, "replicas", 1, "desired replica count")
	return c
}

func newInferRollout(a *ui.Attributes) *cobra.Command {
	var image, strategy string
	var percent int32
	c := &cobra.Command{
		Use:   "rollout NAME",
		Short: "Start a controlled canary or rolling upgrade",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"image": image, "strategy": strategy, "canaryTrafficPercent": percent}
			if err := cl.Post(cmd.Context(), "/api/v1/inferservices/"+url.PathEscape(args[0])+":rollout", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&image, "image", "", "new image reference")
	c.Flags().StringVar(&strategy, "strategy", "Canary", "Canary | RollingUpdate")
	c.Flags().Int32Var(&percent, "canary-percent", 10, "share of traffic sent to the canary")
	return c
}

// NewRLCommand builds `kpctl rl`.
func NewRLCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "rl",
		Short: "Reinforcement learning jobs (GRPO / PPO / Agentic RL)",
	}
	c.AddCommand(
		newManifestSubmit(a, "rl", "RLJob", "Submit a multi-role RL job"),
		simpleList(a, "rljobs", "", "List RL jobs with step progress and role readiness"),
		newTrainAction(a, "get"),
		newTrainAction(a, "logs"),
		newTrainAction(a, "stop"),
	)
	return c
}

// NewSandboxCommand builds `kpctl sandbox`.
func NewSandboxCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "sandbox",
		Short: "Claim isolated sandboxes for agent execution and RL evaluation",
	}
	c.AddCommand(
		newSandboxClaim(a),
		simpleList(a, "sandboxpools", "", "List sandbox pools with warm and claimed counts"),
		newSandboxExec(a),
		newSandboxTransfer(a, "upload"),
		newSandboxTransfer(a, "download"),
		newSandboxRelease(a),
	)
	return c
}

func newSandboxClaim(a *ui.Attributes) *cobra.Command {
	var (
		pool string
		ttl  int32
		wait bool
	)
	c := &cobra.Command{
		Use:   "claim",
		Short: "Claim a sandbox from a warm pool",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			if !wait && !a.Wait {
				return &ui.Error{
					Code:    "WAIT_REQUIRED",
					Message: "sandbox claims are bound asynchronously",
					Hint:    "pass --wait (recommended) or --no-wait to receive the claim id immediately",
				}
			}
			body := map[string]any{"pool": pool, "ttlSeconds": ttl, "workspace": cl.Workspace}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/sandboxclaims", body, "sandbox claim")
		}),
	}
	c.Flags().StringVar(&pool, "pool", "", "SandboxPool name (required)")
	c.Flags().Int32Var(&ttl, "ttl", 1800, "claim lifetime in seconds")
	c.Flags().BoolVar(&wait, "wait-bound", false, "wait until the claim is bound")
	return c
}

func newSandboxExec(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "exec CLAIM -- COMMAND...",
		Short: "Execute a command inside a claimed sandbox",
		Args:  cobra.MinimumNArgs(2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"command": args[1:]}
			if err := cl.Post(cmd.Context(), "/api/v1/sandboxclaims/"+url.PathEscape(args[0])+":exec", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newSandboxTransfer(a *ui.Attributes, verb string) *cobra.Command {
	return &cobra.Command{
		Use:   verb + " CLAIM LOCAL REMOTE",
		Short: "Move a file in or out of a claimed sandbox",
		Args:  cobra.ExactArgs(3),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]string{"local": args[1], "remote": args[2]}
			if err := cl.Post(cmd.Context(), "/api/v1/sandboxclaims/"+url.PathEscape(args[0])+":"+verb, body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newSandboxRelease(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "release CLAIM",
		Short: "Release a claim back to the pool",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Post(cmd.Context(), "/api/v1/sandboxclaims/"+url.PathEscape(args[0])+":release", nil, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}
