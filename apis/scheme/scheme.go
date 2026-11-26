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

// Package scheme is the single registration point every binary uses.
//
// Shared tooling (operators.Run, testenv, apiserver, kpctl) uses AddToScheme /
// Scheme to install all 11 kubeport API groups so cross-module reads and watches
// work identically in split and all-in-one deployments. AddCoreToScheme and
// AddWorkloadToScheme additionally include the cross-referenced groups read by
// each binary's reconcilers.
package scheme

import (
	"fmt"

	runtime "k8s.io/apimachinery/pkg/runtime"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	rlv1alpha1 "github.com/scclabs/kubeport/apis/rl/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// GroupVersions is every CRD group-version the platform serves.
var GroupVersions = []func(*runtime.Scheme) error{
	workspacev1alpha1.AddToScheme,
	imagev1alpha1.AddToScheme,
	storagev1alpha1.AddToScheme,
	catalogv1alpha1.AddToScheme,
	devboxv1alpha1.AddToScheme,
	trainv1alpha1.AddToScheme,
	inferv1alpha1.AddToScheme,
	rlv1alpha1.AddToScheme,
	sandboxv1alpha1.AddToScheme,
	gatewayv1alpha1.AddToScheme,
	meteringv1alpha1.AddToScheme,
}

// CoreGroupVersions are the control-plane groups plus cross-referenced
// devbox/sandbox schemas inspected by metering and image/gateway controllers.
var CoreGroupVersions = []func(*runtime.Scheme) error{
	workspacev1alpha1.AddToScheme,
	imagev1alpha1.AddToScheme,
	storagev1alpha1.AddToScheme,
	catalogv1alpha1.AddToScheme,
	meteringv1alpha1.AddToScheme,
	gatewayv1alpha1.AddToScheme,
	inferv1alpha1.AddToScheme,
	devboxv1alpha1.AddToScheme,
	sandboxv1alpha1.AddToScheme,
}

// WorkloadGroupVersions are the workload groups plus cross-referenced
// workspace/storage/catalog schemas read by workload controllers.
var WorkloadGroupVersions = []func(*runtime.Scheme) error{
	devboxv1alpha1.AddToScheme,
	trainv1alpha1.AddToScheme,
	inferv1alpha1.AddToScheme,
	rlv1alpha1.AddToScheme,
	sandboxv1alpha1.AddToScheme,
	workspacev1alpha1.AddToScheme,
	storagev1alpha1.AddToScheme,
	catalogv1alpha1.AddToScheme,
}

// AddToScheme registers every kubeport API group on s.
func AddToScheme(s *runtime.Scheme) error {
	return add(s, GroupVersions)
}

// AddCoreToScheme registers the control-plane groups on s.
func AddCoreToScheme(s *runtime.Scheme) error {
	return add(s, CoreGroupVersions)
}

// AddWorkloadToScheme registers the workload groups on s.
func AddWorkloadToScheme(s *runtime.Scheme) error {
	return add(s, WorkloadGroupVersions)
}

// Scheme returns a fresh scheme with every kubeport group registered.
func Scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	if err := AddToScheme(s); err != nil {
		panic(fmt.Sprintf("apis/scheme: register %v: %v", GroupVersions, err))
	}
	return s
}

func add(s *runtime.Scheme, fns []func(*runtime.Scheme) error) error {
	for _, fn := range fns {
		if err := fn(s); err != nil {
			return err
		}
	}
	return nil
}
