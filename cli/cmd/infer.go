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
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// NewInferCommand builds `kpctl infer` commands.
func NewInferCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "infer",
		Aliases: []string{"inference"},
		Short:   "Deploy and manage 5-in-1 MaaS InferenceServices, routes, rate limits, and LoRAs",
	}
	c.AddCommand(
		newInferDeploy(a),
		newSimpleListCmd(a, "List InferenceServices in the namespace", "inferenceservices"),
		newSimpleGetCmd[domainv1.InferenceView](a, "Get InferenceService aggregated status, URL, rate limit, and LoRAs", "inferenceservices"),
		newSimpleDeleteCmd(a, "Delete an InferenceService (cascades ownerReferenced companions)", "inferenceservices"),
		newInferScale(a),
		newInferRollout(a),
		newNoBodyActionCmd[domainv1.InferenceView](a, "suspend", "Suspend replicas on an InferenceService", "inferenceservices"),
		newNoBodyActionCmd[domainv1.InferenceView](a, "unsuspend", "Resume an InferenceService", "inferenceservices"),
		newInferLogs(a),
		newInferExec(a),
	)
	return c
}

func newInferDeploy(a *ui.Attributes) *cobra.Command {
	var image, engine, instanceType, resourcePool, routeModel, visibility, gatewayName string
	var cpu, memory string
	var replicas, tpSize, rpm, tpm, gpus int
	var volumes, models, loras []string
	var routeEnabled bool

	c := &cobra.Command{
		Use:   "deploy NAME",
		Short: "Deploy an InferenceService plus ModelRoute, TokenRateLimitPolicy, and LoRABindings",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			volSpecs, err := parseVolumeSpecs(volumes)
			if err != nil {
				return err
			}
			modelSpecs, err := parseModelMountSpecs(models)
			if err != nil {
				return err
			}
			var loraSpecs []domainv1.InferenceLoRASpec
			for _, ls := range loras {
				art, exp, ok := strings.Cut(ls, ":")
				if !ok || art == "" || exp == "" {
					return &ui.Error{Code: "INVALID_FLAG", Message: fmt.Sprintf("invalid --lora %q (expected artifactName:exposedModelName)", ls)}
				}
				loraSpecs = append(loraSpecs, domainv1.InferenceLoRASpec{ArtifactName: art, ExposedModelName: exp})
			}

			req := domainv1.InferenceCreateRequest{
				Name:               args[0],
				Engine:             engine,
				Image:              image,
				InstanceType:       instanceType,
				ResourcePool:       resourcePool,
				Replicas:           &replicas,
				TensorParallelSize: tpSize,
				Volumes:            volSpecs,
				ModelMounts:        modelSpecs,
				LoRAAdapters:       loraSpecs,
			}
			if cpu != "" || memory != "" || gpus > 0 {
				req.Resources = &domainv1.ResourceSpec{CPU: cpu, Memory: memory, GPUs: gpus}
			}
			if routeEnabled || routeModel != "" {
				req.Route = &domainv1.InferenceRouteSpec{
					Enabled:     true,
					ModelName:   routeModel,
					Visibility:  visibility,
					GatewayName: gatewayName,
				}
			}
			if rpm > 0 || tpm > 0 {
				req.RateLimit = &domainv1.InferenceRateLimitSpec{
					Enabled:           true,
					RequestsPerMinute: rpm,
					TokensPerMinute:   tpm,
				}
			}
			var out domainv1.InferenceView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "inferenceservices"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&image, "image", "", "serving engine image (required)")
	c.Flags().StringVar(&engine, "engine", "vllm", "inference engine: vllm|sglang|triton")
	c.Flags().StringVar(&instanceType, "instance-type", "", "InstanceType compute flavor")
	c.Flags().StringVar(&resourcePool, "resource-pool", "", "optional ResourcePool")
	c.Flags().StringVar(&cpu, "cpu", "", "explicit CPU per worker fallback")
	c.Flags().StringVar(&memory, "memory", "", "explicit memory per worker fallback")
	c.Flags().IntVar(&gpus, "gpus", 0, "explicit GPUs per worker fallback")
	c.Flags().IntVar(&replicas, "replicas", 1, "replica count")
	c.Flags().IntVar(&tpSize, "tp", 1, "tensor parallel size")
	c.Flags().StringSliceVar(&volumes, "volume", nil, "volume mount name:/mount/path[:ro]")
	c.Flags().StringSliceVar(&models, "model", nil, "model cache mount modelCacheName:/mount/path")
	c.Flags().BoolVar(&routeEnabled, "route", false, "create companion ModelRoute")
	c.Flags().StringVar(&routeModel, "model-name", "", "exposed OpenAI model name on ModelRoute")
	c.Flags().StringVar(&visibility, "visibility", "Public", "route visibility: Public|TenantPrivate")
	c.Flags().StringVar(&gatewayName, "gateway", "", "target gateway name")
	c.Flags().IntVar(&rpm, "rate-limit-rpm", 0, "create TokenRateLimitPolicy requests per minute")
	c.Flags().IntVar(&tpm, "rate-limit-tpm", 0, "create TokenRateLimitPolicy tokens per minute")
	c.Flags().StringSliceVar(&loras, "lora", nil, "LoRA binding artifactName:exposedModelName")
	_ = c.MarkFlagRequired("image")
	return c
}

func newInferScale(a *ui.Attributes) *cobra.Command {
	var replicas int
	c := &cobra.Command{
		Use:   "scale NAME",
		Short: "Scale an InferenceService replica count",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out domainv1.InferenceView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "inferenceservices", args[0])+":scale", domainv1.InferenceScaleRequest{Replicas: replicas}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().IntVar(&replicas, "replicas", 1, "target replica count")
	return c
}

func newInferRollout(a *ui.Attributes) *cobra.Command {
	var strategy, action, trainTask, policyVer, protocol string
	var canaryWeight int
	c := &cobra.Command{
		Use:   "rollout NAME",
		Short: "Advance canary rollout or RL RolloutChannel sync",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.InferenceRolloutRequest{
				Action:              action,
				Strategy:            strategy,
				TrainTaskName:       trainTask,
				TargetPolicyVersion: policyVer,
				Protocol:            protocol,
			}
			if cmd.Flags().Changed("canary-weight") {
				req.CanaryWeight = &canaryWeight
			}
			var out domainv1.InferenceView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "inferenceservices", args[0])+":rollout", req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&strategy, "strategy", "", "rollout strategy: RollingUpdate|Canary|ManualBatch")
	c.Flags().IntVar(&canaryWeight, "canary-weight", 0, "canary traffic percentage (0-100)")
	c.Flags().StringVar(&action, "action", "", "optional rollout action")
	c.Flags().StringVar(&trainTask, "train-task", "", "source RL TrainTask name for RolloutChannel")
	c.Flags().StringVar(&policyVer, "policy-version", "", "target RL policy version")
	c.Flags().StringVar(&protocol, "protocol", "", "RDMA transport protocol: nccl-rdma|nixl-rdma")
	return c
}

func newInferLogs(a *ui.Attributes) *cobra.Command {
	var container string
	var tail, rank int
	var follow, previous bool
	c := &cobra.Command{
		Use:   "logs NAME",
		Short: "Stream logs from an InferenceService pod",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			return streamResourceLogs(cmd, a, "inferenceservices", args[0], container, tail, follow, previous, rank, cmd.Flags().Changed("rank"))
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().IntVar(&tail, "tail", 200, "trailing log lines")
	c.Flags().IntVar(&rank, "rank", 0, "worker rank index")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow log stream")
	c.Flags().BoolVar(&previous, "previous", false, "read previous crashed container logs")
	return c
}

func newInferExec(a *ui.Attributes) *cobra.Command {
	var container string
	var rank int
	c := &cobra.Command{
		Use:   "exec NAME -- COMMAND...",
		Short: "Execute a non-interactive command inside an InferenceService pod",
		Args:  cobra.MinimumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return &ui.Error{Code: "INVALID_ARGS", Message: "expected `kpctl infer exec NAME -- COMMAND...`"}
			}
			return execResourceCmd(cmd, a, "inferenceservices", args[0], container, rank, cmd.Flags().Changed("rank"), args[1:])
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().IntVar(&rank, "rank", 0, "worker rank index")
	return c
}
