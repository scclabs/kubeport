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

package tenancy

import (
	"errors"
	"testing"

	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/runtime/schema"
)

// kueueMapper serves the three kinds at one Kueue API version.
func kueueMapper(version string) meta.RESTMapper {
	vs := VersionsFor(version)
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: kueueGroup, Version: version}})
	m.Add(vs.ResourceFlavor, meta.RESTScopeRoot)
	m.Add(vs.ClusterQueue, meta.RESTScopeRoot)
	m.Add(vs.LocalQueue, meta.RESTScopeNamespace)
	return m
}

func TestResolveVersionsPicksServedVersion(t *testing.T) {
	for _, v := range []string{"v1beta2", "v1beta1"} {
		got, err := ResolveVersions(kueueMapper(v))
		if err != nil {
			t.Fatalf("%s: ResolveVersions: %v", v, err)
		}
		if got.ClusterQueue.Version != v || got.LocalQueue.Version != v || got.ResourceFlavor.Version != v {
			t.Fatalf("%s: resolved %+v, want every kind at %s", v, got, v)
		}
	}
}

func TestResolveVersionsRejectsUnsupportedCluster(t *testing.T) {
	// A cluster that only serves a version this build does not know about.
	_, err := ResolveVersions(kueueMapper("v1beta3"))
	if !errors.Is(err, ErrKueueNotServed) {
		t.Fatalf("err = %v, want ErrKueueNotServed", err)
	}
}

func TestResolveVersionsRequiresAllThreeKinds(t *testing.T) {
	vs := VersionsFor("v1beta2")
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{{Group: kueueGroup, Version: "v1beta2"}})
	m.Add(vs.ClusterQueue, meta.RESTScopeRoot)
	m.Add(vs.LocalQueue, meta.RESTScopeNamespace)
	if _, err := ResolveVersions(m); !errors.Is(err, ErrKueueNotServed) {
		t.Fatalf("missing ResourceFlavor: err = %v, want ErrKueueNotServed", err)
	}
}

func TestResolveVersionsNilMapper(t *testing.T) {
	if _, err := ResolveVersions(nil); !errors.Is(err, ErrKueueNotServed) {
		t.Fatalf("nil mapper: err = %v, want ErrKueueNotServed", err)
	}
}

func TestResolveVersionsPrefersNewestWhenBothServed(t *testing.T) {
	vs2, vs1 := VersionsFor("v1beta2"), VersionsFor("v1beta1")
	m := meta.NewDefaultRESTMapper([]schema.GroupVersion{
		{Group: kueueGroup, Version: "v1beta1"},
		{Group: kueueGroup, Version: "v1beta2"},
	})
	for _, gvk := range []schema.GroupVersionKind{vs1.ResourceFlavor, vs1.ClusterQueue, vs2.ResourceFlavor, vs2.ClusterQueue} {
		scope := meta.RESTScopeRoot
		m.Add(gvk, scope)
	}
	m.Add(vs1.LocalQueue, meta.RESTScopeNamespace)
	m.Add(vs2.LocalQueue, meta.RESTScopeNamespace)
	got, err := ResolveVersions(m)
	if err != nil {
		t.Fatalf("ResolveVersions: %v", err)
	}
	if got.ClusterQueue.Version != "v1beta2" {
		t.Fatalf("resolved %s, want v1beta2", got.ClusterQueue.Version)
	}
	if got.HasCohort {
		t.Fatalf("expected HasCohort=false when Cohort CRD is not registered")
	}

	m.Add(vs2.Cohort, meta.RESTScopeRoot)
	got, err = ResolveVersions(m)
	if err != nil {
		t.Fatalf("ResolveVersions with Cohort: %v", err)
	}
	if !got.HasCohort || got.Cohort.Version != "v1beta2" {
		t.Fatalf("expected HasCohort=true v1beta2, got %+v", got)
	}
}
