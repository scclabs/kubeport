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

// Package controller holds the metering reconcilers.
package controller

import (
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"UsageRecord", "BillingRule"}

// Register installs the metering controllers on mgr.
func Register(mgr ctrl.Manager) error {
	if err := (&UsageRecordReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("usagerecord controller: %w", err)
	}
	if err := (&BillingRuleReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("billingrule controller: %w", err)
	}
	// The collector is the producer the rest of the module consumes: without
	// it there is no UsageRecord to price, so it starts with the reconcilers.
	collector := &Collector{Client: mgr.GetClient()}
	if err := collector.SetupWithManager(mgr); err != nil {
		return fmt.Errorf("usage collector: %w", err)
	}
	if err := (&PodMeterReconciler{Client: mgr.GetClient(), Collector: collector}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("pod meter controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("metering.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
