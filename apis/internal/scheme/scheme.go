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

// Package scheme builds the per-group SchemeBuilder every API group's
// groupversion_info.go exposes.
//
// It exists so that apis/ depends on k8s.io/apimachinery and nothing else:
// sigs.k8s.io/controller-runtime/pkg/scheme offers the same typed Register
// convenience, but importing it pulls controller-runtime — and through it
// client-go, apiserver and prometheus — into a module whose whole point is to
// be cheap for an external SDK to depend on. The behaviour matches
// controller-runtime's Builder: the builder owns one group-version, and
// AddToScheme installs every object registered against it.
package scheme

import (
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Builder collects the types of one group-version and turns them into a
// func(*runtime.Scheme) error, which is what api machinery and every
// controller's AddToScheme expect.
type Builder struct {
	groupVersion schema.GroupVersion
	types        []runtime.Object
}

// NewBuilder returns a Builder for gv.
func NewBuilder(gv schema.GroupVersion) *Builder {
	return &Builder{groupVersion: gv}
}

// GroupVersion is the group-version the builder registers under.
func (b *Builder) GroupVersion() schema.GroupVersion { return b.groupVersion }

// Register adds objects to the group-version. It is meant to be called from
// the API package's init, once per kind.
func (b *Builder) Register(objects ...runtime.Object) {
	b.types = append(b.types, objects...)
}

// AddToScheme registers every object the builder knows about on s, together
// with the group-version itself and that group-version's meta types.
// Registering the same type twice is harmless: a scheme tolerates an identical
// re-registration.
func (b *Builder) AddToScheme(s *runtime.Scheme) error {
	s.AddKnownTypes(b.groupVersion, b.types...)
	// The group's own meta types, not only the global "v1" ones. A typed
	// client encodes *metav1.ListOptions into the body of every list request
	// and expects the receiving group-version to convert it back; a group
	// registered without them fails each list with "v1.ListOptions is not
	// suitable for converting to <group>". controller-runtime's Builder does
	// this too, and this package exists to reproduce that Builder's behaviour
	// without importing it.
	metav1.AddToGroupVersion(s, b.groupVersion)
	return nil
}
