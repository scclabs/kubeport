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
	"os"
	"strconv"
	"strings"

	ctrl "sigs.k8s.io/controller-runtime"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{
	"Workspace", "ResourcePool", "InstanceType", "SSHKey",
}

// Register installs the workspace controllers on mgr.
//
// It is deliberately the module's only entry point: a cmd/ entrypoint calls
// it, and nothing else may, so a binary composes modules without knowing their
// internals.
func Register(mgr ctrl.Manager) error {
	hotSpare := defaultHotSpareNodes()
	if err := (&WorkspaceReconciler{Client: mgr.GetClient(), RESTMapper: mgr.GetRESTMapper(), DefaultHotSpareNodes: hotSpare}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("workspace controller: %w", err)
	}
	if err := (&CohortProjectionReconciler{Client: mgr.GetClient(), RESTMapper: mgr.GetRESTMapper(), DefaultHotSpareNodes: hotSpare}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("cohort projection controller: %w", err)
	}
	if err := (&ResourcePoolReconciler{Client: mgr.GetClient(), DefaultHotSpareNodes: hotSpare}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("resourcepool controller: %w", err)
	}
	if err := (&InstanceTypeReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("instancetype controller: %w", err)
	}
	if err := (&NodeHardwareProbeReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("instancetype hardware probe controller: %w", err)
	}
	if err := (&SSHKeyReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sshkey controller: %w", err)
	}
	return nil
}

func defaultHotSpareNodes() int32 {
	raw := strings.TrimSpace(os.Getenv("KP_DEFAULT_HOT_SPARE_NODES"))
	if raw == "" {
		return 0
	}
	v, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || v < 0 {
		return 0
	}
	return int32(v)
}
