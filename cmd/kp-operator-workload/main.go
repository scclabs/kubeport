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

// kp-operator-workload is the production workload operator bundle:
// devbox + train + infer + rl + sandbox.
package main

import (
	"flag"
	"os"

	devboxcontroller "github.com/scclabs/kubeport/modules/devbox/controller"
	infercontroller "github.com/scclabs/kubeport/modules/infer/controller"
	rlcontroller "github.com/scclabs/kubeport/modules/rl/controller"
	sandboxcontroller "github.com/scclabs/kubeport/modules/sandbox/controller"
	traincontroller "github.com/scclabs/kubeport/modules/train/controller"

	"github.com/scclabs/kubeport/pkg/operators"
)

func main() {
	opts := operators.ParseFlags("kp-operator-workload")
	flag.Parse()
	if err := operators.Run(opts, installWorkload()); err != nil {
		_, _ = os.Stderr.WriteString("kp-operator-workload: " + err.Error() + "\n")
		os.Exit(1)
	}
}

// installWorkload wires the workload modules in dependency order.
func installWorkload() []operators.Installer {
	return []operators.Installer{
		{Module: "devbox", Install: devboxcontroller.Register},
		{Module: "train", Install: traincontroller.Register},
		{Module: "infer", Install: infercontroller.Register},
		{Module: "rl", Install: rlcontroller.Register},
		{Module: "sandbox", Install: sandboxcontroller.Register},
	}
}
