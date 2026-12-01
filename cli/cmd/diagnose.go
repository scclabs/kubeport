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
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

// NewDiagnoseCommand builds `kpctl diagnose KIND/NAME | KIND NAME`.
func NewDiagnoseCommand(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:     "diagnose KIND/NAME",
		Aliases: []string{"diag"},
		Short:   "Aggregate 4-dimensional diagnostics (status, Kueue admission, pods/logs, warning events)",
		Example: `  kpctl diagnose devbox/pt-dev -n team-a
  kpctl diagnose traintask run-1 -n team-a
  kpctl diagnose inferenceservice qwen -n team-a`,
		Args: cobra.RangeArgs(1, 2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			resArg, name := "", ""
			if len(args) == 2 {
				resArg, name = args[0], args[1]
			} else if kind, n, ok := strings.Cut(strings.TrimSpace(args[0]), "/"); ok {
				resArg, name = kind, n
			}
			if resArg == "" || name == "" {
				return &ui.Error{Code: "INVALID_ARGS", Message: "use `kpctl diagnose KIND/NAME` or `kpctl diagnose KIND NAME`"}
			}
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			plural := resolveDiagnosePlural(resArg)
			var out any
			if err := cl.Get(cmd.Context(), cl.NamespacedPath(true, plural, name)+":diagnose", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func resolveDiagnosePlural(kindArg string) string {
	switch strings.ToLower(strings.TrimSpace(kindArg)) {
	case "db", "devbox", "devboxes":
		return "devboxes"
	case "tt", "traintask", "traintasks", "train":
		return "traintasks"
	case "inf", "infer", "inferenceservice", "inferenceservices":
		return "inferenceservices"
	case "ib", "image", "imagebuild", "imagebuilds":
		return "imagebuilds"
	case "ttg", "traintaskgroup", "traintaskgroups", "group":
		return "traintaskgroups"
	case "bench", "benchmark", "benchmarks", "benchmarksuite", "benchmarksuites":
		return "benchmarks"
	case "vol", "volume", "volumes", "pvc", "persistentvolumeclaim":
		return "volumes"
	default:
		k := strings.ToLower(strings.TrimSpace(kindArg))
		if !strings.HasSuffix(k, "s") {
			return k + "s"
		}
		return k
	}
}
