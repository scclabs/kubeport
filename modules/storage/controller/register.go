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

// Package controller holds the storage reconcilers.
package controller

import (
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
)

// phaseInvalid is the status of an object whose spec cannot be honored.
const phaseInvalid = "Invalid"

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"SharedVolume", "CloudDisk", "ObjectMount", "PublicData"}

// Register installs the storage controllers on mgr.
func Register(mgr ctrl.Manager) error {
	if err := (&SharedVolumeReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sharedvolume controller: %w", err)
	}
	if err := (&CloudDiskReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("clouddisk controller: %w", err)
	}
	if err := (&ObjectMountReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("objectmount controller: %w", err)
	}
	if err := (&PublicDataReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("publicdata controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("storage.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
