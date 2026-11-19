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

// kp-all-in-one runs every kubeport data-plane module in one process for
// local Kind development, CI end-to-end runs and ultra-light edge clusters.
package main

import (
	"flag"
	"os"

	catalogcontroller "github.com/scclabs/kubeport/modules/catalog/controller"
	devboxcontroller "github.com/scclabs/kubeport/modules/devbox/controller"
	gatewaycontroller "github.com/scclabs/kubeport/modules/gateway/controller"
	imagecontroller "github.com/scclabs/kubeport/modules/image/controller"
	infercontroller "github.com/scclabs/kubeport/modules/infer/controller"
	meteringcontroller "github.com/scclabs/kubeport/modules/metering/controller"
	rlcontroller "github.com/scclabs/kubeport/modules/rl/controller"
	sandboxcontroller "github.com/scclabs/kubeport/modules/sandbox/controller"
	storagecontroller "github.com/scclabs/kubeport/modules/storage/controller"
	traincontroller "github.com/scclabs/kubeport/modules/train/controller"
	workspacecontroller "github.com/scclabs/kubeport/modules/workspace/controller"

	"github.com/scclabs/kubeport/pkg/operators"
)

func main() {
	opts := operators.ParseFlags("kp-all-in-one")
	flag.Parse()
	if err := operators.Run(opts, installAll()); err != nil {
		_, _ = os.Stderr.WriteString("kp-all-in-one: " + err.Error() + "\n")
		os.Exit(1)
	}
}

// installAll runs every module in one manager: control plane first, then
// workloads, so a single-process deployment converges deterministically.
func installAll() []operators.Installer {
	return append(coreInstallers(), workloadInstallers()...)
}

func coreInstallers() []operators.Installer {
	return []operators.Installer{
		{Module: "workspace", Install: workspacecontroller.Register},
		{Module: "storage", Install: storagecontroller.Register},
		{Module: "catalog", Install: catalogcontroller.Register},
		{Module: "image", Install: imagecontroller.Register},
		{Module: "metering", Install: meteringcontroller.Register},
		{Module: "gateway", Install: gatewaycontroller.Register},
	}
}

func workloadInstallers() []operators.Installer {
	return []operators.Installer{
		{Module: "devbox", Install: devboxcontroller.Register},
		{Module: "train", Install: traincontroller.Register},
		{Module: "infer", Install: infercontroller.Register},
		{Module: "rl", Install: rlcontroller.Register},
		{Module: "sandbox", Install: sandboxcontroller.Register},
	}
}
