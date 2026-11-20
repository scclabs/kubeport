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

// Package controller holds the rl reconcilers.
package controller

import (
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"RLJob"}

// Register installs the rl controllers on mgr.
//
// It is deliberately the module's only entry point: pkg/install calls it, and
// nothing else may, so a binary composes modules without knowing their
// internals.
func Register(mgr ctrl.Manager) error {
	// Client is passed explicitly: a reconciler built without one holds a nil
	// interface and panics on its first Get, which controller-runtime recovers
	// and retries silently, so the job never leaves Pending and no log says why.
	if err := (&RLJobReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("rl job controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("rl.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
