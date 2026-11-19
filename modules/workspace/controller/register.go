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

// Package controller holds the workspace reconcilers.
package controller

import (
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"Workspace", "ResourcePool", "Queue", "InstanceType"}

// Register installs the workspace controllers on mgr.
//
// It is deliberately the module's only entry point: pkg/install calls it, and
// nothing else may, so a binary composes modules without knowing their
// internals.
func Register(mgr ctrl.Manager) error {
	_ = mgr
	// Reconcilers land in migration stage 2. Until then the module is
	// a compilable skeleton that owns its API group and its test harness.
	return nil
}

// scheme is referenced so the import is meaningful before reconcilers land.
var _ = workspacev1alpha1.GroupVersion

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("workspace.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
