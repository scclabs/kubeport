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

package kubeutil

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// An owner reference with an empty apiVersion or kind is rejected by the API
// server at create time ("ownerReferences[0].apiVersion: Required"), which
// looks like a bug in the Namespace/Service being created rather than in the
// reference. OwnerRef resolves the GVK from a scheme instead of TypeMeta, so
// the scheme it uses has to know every kind a controller can own — the
// kubeport CRDs included, not just the client-go globals.
func TestOwnerRefResolvesPlatformKinds(t *testing.T) {
	cases := []struct {
		name       string
		owner      metav1.Object
		apiVersion string
		kind       string
	}{
		{
			name: "kubeport workspace",
			owner: &workspacev1alpha1.Workspace{
				ObjectMeta: metav1.ObjectMeta{Name: "acme", UID: "abc"},
			},
			apiVersion: "workspace.scclabs.dev/v1alpha1",
			kind:       "Workspace",
		},
		{
			name: "core configmap",
			owner: &corev1.ConfigMap{
				ObjectMeta: metav1.ObjectMeta{Name: "settings", UID: "def"},
			},
			apiVersion: "v1",
			kind:       "ConfigMap",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ref := OwnerRef(tc.owner)
			if ref.APIVersion != tc.apiVersion || ref.Kind != tc.kind {
				t.Fatalf("OwnerRef = %s/%s, want %s/%s", ref.APIVersion, ref.Kind, tc.apiVersion, tc.kind)
			}
			if ref.UID != tc.owner.GetUID() {
				t.Fatalf("OwnerRef UID = %q, want %q", ref.UID, tc.owner.GetUID())
			}
			if ref.Controller == nil || !*ref.Controller {
				t.Fatal("OwnerRef did not mark itself as the controller reference")
			}
		})
	}
}
