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

// kp-operator-core is the production control-plane operator bundle:
// workspace + storage + catalog + image + metering + gateway.
package main

import (
	"flag"
	"os"

	catalogcontroller "github.com/scclabs/kubeport/modules/catalog/controller"
	gatewaycontroller "github.com/scclabs/kubeport/modules/gateway/controller"
	imagecontroller "github.com/scclabs/kubeport/modules/image/controller"
	meteringcontroller "github.com/scclabs/kubeport/modules/metering/controller"
	storagecontroller "github.com/scclabs/kubeport/modules/storage/controller"
	workspacecontroller "github.com/scclabs/kubeport/modules/workspace/controller"

	"github.com/scclabs/kubeport/pkg/operators"
)

func main() {
	opts := operators.ParseFlags("kp-operator-core")
	flag.Parse()
	if err := operators.Run(opts, installCore()); err != nil {
		_, _ = os.Stderr.WriteString("kp-operator-core: " + err.Error() + "\n")
		os.Exit(1)
	}
}

// installCore wires the control-plane modules in dependency order.
func installCore() []operators.Installer {
	return []operators.Installer{
		{Module: "workspace", Install: workspacecontroller.Register},
		{Module: "storage", Install: storagecontroller.Register},
		{Module: "catalog", Install: catalogcontroller.Register},
		{Module: "image", Install: imagecontroller.Register},
		{Module: "metering", Install: meteringcontroller.Register},
		{Module: "gateway", Install: gatewaycontroller.Register},
	}
}
