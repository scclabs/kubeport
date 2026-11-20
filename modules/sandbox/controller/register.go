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

// Package controller holds the sandbox reconcilers.
package controller

import (
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"SandboxPool", "Sandbox", "SandboxClaim"}

// Register installs the sandbox controllers on mgr.
//
// It is deliberately the module's only entry point: pkg/install calls it, and
// nothing else may, so a binary composes modules without knowing their
// internals.
func Register(mgr ctrl.Manager) error {
	// Client is passed here rather than inside each SetupWithManager: a
	// reconciler built without one holds a nil interface, and the panic that
	// follows on its first Get is swallowed by controller-runtime's recover
	// and retried forever. The pool simply never warms and no log says why.
	if err := (&PoolReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sandbox pool controller: %w", err)
	}
	if err := (&SandboxReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sandbox controller: %w", err)
	}
	if err := (&ClaimReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sandbox claim controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("sandbox.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
