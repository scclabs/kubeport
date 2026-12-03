// Copyright 2026 The scclabs Authors.
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//	http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.
package compiler

import (
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// WorkspaceForNamespace returns the Workspace CR that owns namespace ns, or
// nil. A Workspace owns ns when its status.namespace or spec.namespace names
// it; a Workspace that records no namespace at all falls back to its own name.
// An explicit namespace field always wins over a name match, so a Workspace
// called "acme" that provisions "acme-team" never claims namespace "acme".
func WorkspaceForNamespace(ns string, workspaces []unstructured.Unstructured) *unstructured.Unstructured {
	if ns == "" {
		return nil
	}
	var byName *unstructured.Unstructured
	for i := range workspaces {
		ws := &workspaces[i]
		statusNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace")
		specNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace")
		switch {
		case statusNS == ns || specNS == ns:
			return ws
		case statusNS == "" && specNS == "" && ws.GetName() == ns && byName == nil:
			byName = ws
		}
	}
	return byName
}
