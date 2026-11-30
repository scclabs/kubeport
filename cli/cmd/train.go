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

// NewTrainCommand builds `kpctl train` commands.
func NewTrainCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "train",
		Aliases: []string{"traintask"},
		Short:   "Submit distributed TrainTasks, hyperparameter sweeps, and BenchmarkSuites",
	}
	c.AddCommand(
		newTrainSubmit(a),
		newSimpleListCmd(a, "List TrainTasks in the namespace", "traintasks"),
		newSimpleGetCmd[domainv1.TrainTaskView](a, "Get TrainTask status", "traintasks"),
		newSimpleDeleteCmd(a, "Delete a TrainTask", "traintasks"),
		newNoBodyActionCmd[domainv1.TrainTaskView](a, "stop", "Suspend/stop a running TrainTask", "traintasks"),
		newTrainLogs(a),
		newTrainExec(a),
		newTrainGroup(a),
		newTrainBenchmark(a),
	)
	return c
}

func newTrainSubmit(a *ui.Attributes) *cobra.Command {
	var image, instanceType, resourcePool, queueName, workingDir, runtimeName, cpu, memory string
	var workers, gpus, maxRetries int
	var volumes, models, envs []string

	c := &cobra.Command{
		Use:   "submit NAME -- COMMAND...",
		Short: "Submit a distributed TrainTask with InstanceType & ModelCache expansion",
		Args:  cobra.MinimumNArgs(1),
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
			envSpecs, err := parseEnvVarSpecs(envs)
			if err != nil {
				return err
			}
			req := domainv1.TrainTaskCreateRequest{
				Name:         args[0],
				Runtime:      runtimeName,
				Image:        image,
				Command:      args[1:],
				WorkingDir:   workingDir,
				Workers:      workers,
				InstanceType: instanceType,
				ResourcePool: resourcePool,
				QueueName:    queueName,
				Env:          envSpecs,
				Volumes:      volSpecs,
				ModelMounts:  modelSpecs,
			}
			if cmd.Flags().Changed("max-retries") {
				req.MaxRetries = &maxRetries
			}
			if cpu != "" || memory != "" || gpus > 0 {
				req.Resources = &domainv1.ResourceSpec{CPU: cpu, Memory: memory, GPUs: gpus}
			}
			var out domainv1.TrainTaskView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "traintasks"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&image, "image", "", "training container image (required)")
	c.Flags().StringVar(&runtimeName, "runtime", "", "optional TrainingRuntime hint annotation")
	c.Flags().StringVar(&instanceType, "instance-type", "", "InstanceType compute flavor name")
	c.Flags().StringVar(&resourcePool, "resource-pool", "", "optional ResourcePool constraint")
	c.Flags().StringVar(&queueName, "queue", "", "Kueue LocalQueue override")
	c.Flags().StringVar(&workingDir, "working-dir", "", "working directory inside worker containers")
	c.Flags().IntVar(&workers, "workers", 1, "number of training workers")
	c.Flags().StringVar(&cpu, "cpu", "", "explicit CPU per worker fallback")
	c.Flags().StringVar(&memory, "memory", "", "explicit memory per worker fallback")
	c.Flags().IntVar(&gpus, "gpus", 0, "explicit GPUs per worker fallback")
	c.Flags().IntVar(&maxRetries, "max-retries", 0, "maximum fault-tolerance restarts")
	c.Flags().StringSliceVar(&volumes, "volume", nil, "sharedStorage mount name:/mount/path[:ro]")
	c.Flags().StringSliceVar(&models, "model", nil, "model cache mount modelCacheName:/mount/path")
	c.Flags().StringSliceVar(&envs, "env", nil, "environment variable KEY=VALUE")
	_ = c.MarkFlagRequired("image")
	return c
}

func newTrainLogs(a *ui.Attributes) *cobra.Command {
	var container string
	var tail, rank int
	var follow, previous bool
	c := &cobra.Command{
		Use:   "logs NAME",
		Short: "Stream logs from a TrainTask worker resolved across multi-hop TrainJob/JobSet/Job",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			return streamResourceLogs(cmd, a, "traintasks", args[0], container, tail, follow, previous, rank, cmd.Flags().Changed("rank"))
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().IntVar(&tail, "tail", 200, "trailing log lines")
	c.Flags().IntVar(&rank, "rank", 0, "worker rank index")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow log stream")
	c.Flags().BoolVar(&previous, "previous", false, "read previous crashed container logs")
	return c
}

func newTrainExec(a *ui.Attributes) *cobra.Command {
	var container string
	var rank int
	c := &cobra.Command{
		Use:   "exec NAME -- COMMAND...",
		Short: "Execute a diagnostic command inside a TrainTask worker pod",
		Args:  cobra.MinimumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return &ui.Error{Code: "INVALID_ARGS", Message: "expected `kpctl train exec NAME -- COMMAND...`"}
			}
			return execResourceCmd(cmd, a, "traintasks", args[0], container, rank, cmd.Flags().Changed("rank"), args[1:])
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().IntVar(&rank, "rank", 0, "worker rank index")
	return c
}

func newTrainGroup(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "group",
		Short: "List or submit TrainTaskGroups",
	}
	var image, instanceType string
	var workers, maxParallel int
	var sweepEnv []string
	submit := &cobra.Command{
		Use:   "submit NAME -- COMMAND...",
		Short: "Submit a hyperparameter sweep TrainTaskGroup",
		Args:  cobra.MinimumNArgs(2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			envKeys := make([]string, 0, len(sweepEnv))
			vals := map[string][]string{}
			for _, s := range sweepEnv {
				k, rawVals, ok := strings.Cut(s, "=")
				if !ok || k == "" || rawVals == "" {
					return &ui.Error{Code: "INVALID_FLAG", Message: fmt.Sprintf("invalid --sweep %q (expected KEY=v1,v2)", s)}
				}
				envKeys = append(envKeys, k)
				vals[k] = strings.Split(rawVals, ",")
			}
			req := domainv1.TrainTaskGroupCreateRequest{
				Name:           args[0],
				MaxParallelism: maxParallel,
				Template: &domainv1.TrainTaskCreateRequest{
					Image:        image,
					Command:      args[1:],
					Workers:      workers,
					InstanceType: instanceType,
				},
			}
			if len(envKeys) > 0 {
				req.Sweep = &domainv1.SweepSpec{Strategy: "Grid", EnvKeys: envKeys, Values: vals}
			}
			var out domainv1.TrainTaskGroupView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "traintaskgroups"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	submit.Flags().StringVar(&image, "image", "", "training image (required)")
	submit.Flags().StringVar(&instanceType, "instance-type", "", "InstanceType compute flavor")
	submit.Flags().IntVar(&workers, "workers", 1, "workers per trial")
	submit.Flags().IntVar(&maxParallel, "max-parallel", 2, "maximum concurrent trials")
	submit.Flags().StringSliceVar(&sweepEnv, "sweep", nil, "grid sweep variable KEY=v1,v2")
	_ = submit.MarkFlagRequired("image")

	c.AddCommand(submit, newSimpleListCmd(a, "List TrainTaskGroups", "traintaskgroups"))
	return c
}

func newTrainBenchmark(a *ui.Attributes) *cobra.Command {
	var preset, instanceType, image string
	var nodes int
	c := &cobra.Command{
		Use:   "benchmark NAME",
		Short: "Run a BenchmarkSuite (preset nccl or storage)",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.BenchmarkCreateRequest{
				Name:         args[0],
				Preset:       preset,
				Nodes:        nodes,
				InstanceType: instanceType,
				Image:        image,
			}
			var out domainv1.BenchmarkView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "benchmarks"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&preset, "preset", "nccl", "benchmark preset: nccl|storage")
	c.Flags().IntVar(&nodes, "nodes", 1, "worker count to benchmark")
	c.Flags().StringVar(&instanceType, "instance-type", "", "InstanceType compute flavor")
	c.Flags().StringVar(&image, "image", "", "optional image override")
	return c
}
