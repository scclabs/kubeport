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

// Package controller holds the training reconcilers.
package controller

import (
	"fmt"

	"k8s.io/client-go/kubernetes"
	ctrl "sigs.k8s.io/controller-runtime"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"TrainJob", "TrainJobGroup", "BenchmarkSuite"}

// Register installs the training controllers on mgr.
func Register(mgr ctrl.Manager) error {
	// A job's measurement is reported by the workload in its own output, so the
	// reconciler needs a log reader. Left nil — which is how it shipped — every
	// benchmark step recorded no measurement, and a scale-out ladder reported
	// nothing about the scale-out it exists to measure.
	clientset, err := kubernetes.NewForConfig(mgr.GetConfig())
	if err != nil {
		return fmt.Errorf("worker log reader: %w", err)
	}
	recorder := mgr.GetEventRecorderFor("trainjob-controller")
	if err := (&TrainJobReconciler{Client: mgr.GetClient(), Logs: podLogTail(clientset), Recorder: recorder, APIReader: mgr.GetAPIReader()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("trainjob controller: %w", err)
	}
	if err := (&TrainJobGroupReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("trainjobgroup controller: %w", err)
	}
	if err := (&BenchmarkSuiteReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("benchmarksuite controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("train.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
