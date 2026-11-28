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

package controller

import (
	"fmt"
	"os"

	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/scclabs/kubeport/modules/devbox/pkg/devboxpack"
)

// Kinds is the list of CRDs this module owns.
var Kinds = []string{"DevBox"}

// Register installs every controller owned by the devbox module on mgr.
func Register(mgr ctrl.Manager) error {
	devboxpack.SetInitImage(os.Getenv("KP_DEVBOX_INIT_IMAGE"))
	devboxpack.SetDefaultSystemDiskStorageClass(os.Getenv("KP_DEVBOX_SYSTEM_DISK_STORAGE_CLASS"))
	if err := (&DevBoxReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("register DevBox: %w", err)
	}
	return nil
}
