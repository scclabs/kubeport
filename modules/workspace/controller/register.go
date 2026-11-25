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
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{
	"Workspace", "ResourcePool", "Queue", "InstanceType", "SSHKey",
	"WorkspaceWallet", "WalletTransaction", "ResourcePoolOrder",
}

// Register installs the workspace controllers on mgr.
//
// It is deliberately the module's only entry point: a cmd/ entrypoint calls
// it, and nothing else may, so a binary composes modules without knowing their
// internals.
func Register(mgr ctrl.Manager) error {
	if err := (&WorkspaceReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("workspace controller: %w", err)
	}
	if err := (&ResourcePoolReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("resourcepool controller: %w", err)
	}
	if err := (&QueueReconciler{Client: mgr.GetClient(), RESTMapper: mgr.GetRESTMapper()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("queue controller: %w", err)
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
	if err := (&WalletReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("workspace wallet controller: %w", err)
	}
	if err := (&ResourcePoolOrderReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("resource pool order controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("workspace.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
