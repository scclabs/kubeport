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

// Package controller holds the gateway reconcilers.
package controller

import (
	"fmt"

	ctrl "sigs.k8s.io/controller-runtime"
)

// Kinds reconciled by this module, in registration order.
var Kinds = []string{"SSHGateway", "SSHRoute", "HTTPGateway", "GatewayRoute", "NetworkAccessPolicy"}

// Register installs the gateway controllers on mgr.
func Register(mgr ctrl.Manager) error {
	if err := (&SSHGatewayReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sshgateway controller: %w", err)
	}
	if err := (&SSHRouteReconciler{Client: mgr.GetClient()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("sshroute controller: %w", err)
	}
	if err := (&HTTPGatewayReconciler{Client: mgr.GetClient(), RESTMapper: mgr.GetRESTMapper()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("httpgateway controller: %w", err)
	}
	if err := (&GatewayRouteReconciler{Client: mgr.GetClient(), RESTMapper: mgr.GetRESTMapper()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("gatewayroute controller: %w", err)
	}
	if err := (&NetworkAccessPolicyReconciler{Client: mgr.GetClient(), RESTMapper: mgr.GetRESTMapper()}).SetupWithManager(mgr); err != nil {
		return fmt.Errorf("networkaccesspolicy controller: %w", err)
	}
	return nil
}

// KindList describes the module for kpctl schema and the console.
func KindList() []string {
	out := make([]string, 0, len(Kinds))
	for _, k := range Kinds {
		out = append(out, fmt.Sprintf("gateway.scclabs.dev/v1alpha1/%s", k))
	}
	return out
}
