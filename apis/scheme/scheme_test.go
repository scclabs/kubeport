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

	"github.com/scclabs/kubeport/apis/scheme"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// TestSchemeEncodesListOptions ensures every group registers Kubernetes meta
// types so typed informers and clients can convert ListOptions cleanly.
func TestSchemeEncodesListOptions(t *testing.T) {
	s := scheme.Scheme()

	gv := workspacev1alpha1.GroupVersion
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
	obj, err := s.New(workspacev1alpha1.GroupVersion.WithKind("Workspace"))
	if err != nil {
		t.Fatalf("Workspace is not registered: %v", err)
	}
	if _, ok := obj.(*workspacev1alpha1.Workspace); !ok {
		t.Fatalf("got %T, want *workspacev1alpha1.Workspace", obj)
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
		workspacev1alpha1.GroupVersion,
		storagev1alpha1.GroupVersion,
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
