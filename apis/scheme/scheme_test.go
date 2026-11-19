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

package scheme_test

import (
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/scheme"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// TestSchemeEncodesListOptions is the regression test for a hub that could
// never list a ManagedCluster.
//
// A typed client encodes *metav1.ListOptions into the body of a list request
// and the receiving group-version converts it back. A scheme that registers
// the CRD kinds but not the group's meta types fails every list with
// "v1.ListOptions is not suitable for converting to <group>", which surfaces
// only as an informer that never syncs and an endpoint that hangs.
func TestSchemeEncodesListOptions(t *testing.T) {
	s := scheme.Scheme()

	gv := clusterv1alpha1.GroupVersion
	obj, err := s.New(gv.WithKind("ListOptions"))
	if err != nil {
		t.Fatalf("ListOptions is not registered for %s: %v", gv, err)
	}
	if _, ok := obj.(*metav1.ListOptions); !ok {
		t.Fatalf("got %T, want *metav1.ListOptions", obj)
	}

	// The conversion is what the informer actually performs; registration
	// alone can still leave it unimplemented.
	target := &metav1.ListOptions{}
	if err := s.Convert(&metav1.ListOptions{Limit: 7}, target, nil); err != nil {
		t.Fatalf("convert ListOptions: %v", err)
	}
	if target.Limit != 7 {
		t.Fatalf("conversion lost the limit: got %d", target.Limit)
	}
}

// TestSchemeEncodesKinds keeps the CRDs themselves registered: the meta types
// above must not have replaced them.
func TestSchemeEncodesKinds(t *testing.T) {
	s := scheme.Scheme()
	obj, err := s.New(clusterv1alpha1.GroupVersion.WithKind("ManagedCluster"))
	if err != nil {
		t.Fatalf("ManagedCluster is not registered: %v", err)
	}
	if _, ok := obj.(*clusterv1alpha1.ManagedCluster); !ok {
		t.Fatalf("got %T, want *clusterv1alpha1.ManagedCluster", obj)
	}
}

// TestAddCoreToSchemeTakesMeta covers the entrypoint the operator binaries use.
//
// The meta types must arrive through the per-group builders, which is what
// makes them available for every group a scheme registers — not through a
// one-off registration of the global "v1" group.
func TestAddCoreToSchemeTakesMeta(t *testing.T) {
	s := runtime.NewScheme()
	if err := scheme.AddCoreToScheme(s); err != nil {
		t.Fatalf("AddCoreToScheme: %v", err)
	}
	for _, gv := range []schema.GroupVersion{
		clusterv1alpha1.GroupVersion,
		workspacev1alpha1.GroupVersion,
	} {
		obj, err := s.New(gv.WithKind("ListOptions"))
		if err != nil {
			t.Fatalf("ListOptions missing after AddCoreToScheme for %s: %v", gv, err)
		}
		if _, ok := obj.(*metav1.ListOptions); !ok {
			t.Fatalf("%s: got %T, want *metav1.ListOptions", gv, obj)
		}
	}
}
