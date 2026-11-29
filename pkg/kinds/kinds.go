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

// Package kinds holds the Kubernetes resource catalog shared by kp-apiserver,
// OpenAPI generation, and kpctl.
//
// Built-in safe core Kubernetes resources are always available, while installed
// CustomResourceDefinitions are discovered dynamically from the cluster at
// runtime and registered into a Catalog.
package kinds

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Kind describes one addressable Kubernetes API resource (built-in core resource
// or dynamically discovered CRD).
type Kind struct {
	// Name is the lowercase singular key, e.g. "devbox" or "persistentvolumeclaim".
	Name string `json:"name"`
	// Kind is the Kubernetes API kind, e.g. "DevBox" or "Namespace".
	Kind string `json:"kind"`
	// Group is the API group (empty for core/v1 resources).
	Group string `json:"group"`
	// Version is the preferred API version, e.g. "v1alpha1" or "v1".
	Version string `json:"version"`
	// Plural is the REST resource plural used in URLs, e.g. "devboxes" or "namespaces".
	Plural string `json:"plural"`
	// Category groups resources logically (e.g. "core", "workload", or the CRD group).
	Category string `json:"category,omitempty"`
	// Categories holds the CRD categories or resource tags.
	Categories []string `json:"categories,omitempty"`
	// Namespaced is true for resources living in a Kubernetes namespace.
	Namespaced bool `json:"namespaced"`
	// ClusterScoped is the logical inverse of Namespaced kept for JSON wire compatibility.
	ClusterScoped bool `json:"clusterScoped"`
	// Aliases are alternative short names accepted by Lookup, e.g. ["ns"] or ["pvc"].
	Aliases []string `json:"aliases,omitempty"`
	// Verbs lists supported API verbs when reported by discovery (e.g. get, list, create).
	Verbs []string `json:"verbs,omitempty"`
	// ReadOnly refuses mutating REST operations (POST/PATCH/DELETE/apply) on this kind.
	ReadOnly bool `json:"readOnly,omitempty"`
	// BuiltIn marks static core resources preserved across dynamic discovery refreshes.
	BuiltIn bool `json:"builtIn,omitempty"`
}

// APIVersion returns the Kubernetes apiVersion string ("v1" or "<group>/<version>").
func (k *Kind) APIVersion() string {
	if k == nil {
		return ""
	}
	if k.Group == "" {
		return k.Version
	}
	return k.Group + "/" + k.Version
}

// APIResource returns the slash-separated apiVersion/plural reference.
func (k *Kind) APIResource() string {
	if k == nil {
		return ""
	}
	if k.Group == "" {
		return k.Version + "/" + k.Plural
	}
	return k.Group + "/" + k.Version + "/" + k.Plural
}

// CoreKinds returns the safe built-in Kubernetes core kinds that are always
// addressable even before any CRD operators are installed.
func CoreKinds() []Kind {
	return []Kind{
		{
			Name:          "namespace",
			Kind:          "Namespace",
			Group:         "",
			Version:       "v1",
			Plural:        "namespaces",
			Category:      "core",
			Categories:    []string{"core"},
			Namespaced:    false,
			ClusterScoped: true,
			Aliases:       []string{"ns"},
			Verbs:         []string{"get", "list", "watch", "create", "patch", "delete"},
			BuiltIn:       true,
		},
		{
			Name:          "persistentvolumeclaim",
			Kind:          "PersistentVolumeClaim",
			Group:         "",
			Version:       "v1",
			Plural:        "persistentvolumeclaims",
			Category:      "storage",
			Categories:    []string{"core", "storage"},
			Namespaced:    true,
			ClusterScoped: false,
			Aliases:       []string{"pvc", "pvcs"},
			Verbs:         []string{"get", "list", "watch", "create", "patch", "delete"},
			BuiltIn:       true,
		},
		{
			Name:          "service",
			Kind:          "Service",
			Group:         "",
			Version:       "v1",
			Plural:        "services",
			Category:      "network",
			Categories:    []string{"core"},
			Namespaced:    true,
			ClusterScoped: false,
			Aliases:       []string{"svc", "svcs"},
			Verbs:         []string{"get", "list", "watch", "create", "patch", "delete"},
			BuiltIn:       true,
		},
		{
			Name:          "pod",
			Kind:          "Pod",
			Group:         "",
			Version:       "v1",
			Plural:        "pods",
			Category:      "workload",
			Categories:    []string{"core"},
			Namespaced:    true,
			ClusterScoped: false,
			Aliases:       []string{"po"},
			Verbs:         []string{"get", "list", "watch"},
			BuiltIn:       true,
		},
		{
			Name:          "event",
			Kind:          "Event",
			Group:         "",
			Version:       "v1",
			Plural:        "events",
			Category:      "core",
			Categories:    []string{"core"},
			Namespaced:    true,
			ClusterScoped: false,
			Aliases:       []string{"ev"},
			Verbs:         []string{"get", "list", "watch"},
			ReadOnly:      true,
			BuiltIn:       true,
		},
	}
}

// DefaultCoreCatalog is the process-wide default catalog holding CoreKinds.
// Live kp-apiserver instances maintain their own Catalog populated by discovery.
var DefaultCoreCatalog = NewCatalog()

// Catalog is a concurrency-safe registry of built-in and dynamically discovered kinds.
type Catalog struct {
	mu    sync.RWMutex
	items []Kind
}

// NewCatalog builds a Catalog initialized with CoreKinds plus optional extra kinds.
func NewCatalog(extra ...Kind) *Catalog {
	c := &Catalog{}
	c.items = append(c.items, CoreKinds()...)
	if len(extra) > 0 {
		c.Register(extra...)
	}
	return c
}

// Register merges or updates kinds in the catalog.
func (c *Catalog) Register(add ...Kind) {
	if len(add) == 0 {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for i := range add {
		k := normalizeKind(&add[i])
		idx := c.indexOfLocked(k.Group, k.Plural)
		if idx >= 0 {
			c.items[idx] = k
		} else {
			c.items = append(c.items, k)
		}
	}
	sortKindsLocked(c.items)
}

// ReplaceDiscovered replaces all non-BuiltIn entries with discovered while
// preserving built-in kinds.
func (c *Catalog) ReplaceDiscovered(discovered []Kind) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := make([]Kind, 0, len(c.items)+len(discovered))
	for i := range c.items {
		if c.items[i].BuiltIn {
			kept = append(kept, c.items[i])
		}
	}
	for i := range discovered {
		k := normalizeKind(&discovered[i])
		k.BuiltIn = false
		exists := false
		for j := range kept {
			if strings.EqualFold(kept[j].Group, k.Group) && strings.EqualFold(kept[j].Plural, k.Plural) {
				exists = true
				break
			}
		}
		if !exists {
			kept = append(kept, k)
		}
	}
	sortKindsLocked(kept)
	c.items = kept
}

// All returns a snapshot slice of every registered Kind.
func (c *Catalog) All() []Kind {
	if c == nil {
		return CoreKinds()
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]Kind, len(c.items))
	copy(out, c.items)
	return out
}

// Lookup resolves a kind by "plural.group", "group/kind", lowercase name, Kind,
// plural, or alias.
func (c *Catalog) Lookup(name string) (Kind, bool) {
	if c == nil {
		return DefaultCoreCatalog.Lookup(name)
	}
	needle := strings.ToLower(strings.TrimSpace(name))
	if needle == "" {
		return Kind{}, false
	}
	c.mu.RLock()
	defer c.mu.RUnlock()

	// Exact group-qualified forms: "devboxes.devbox.scclabs.dev" or "devbox.scclabs.dev/devbox".
	if res, grp, ok := strings.Cut(needle, "."); ok && strings.Contains(grp, ".") {
		for i := range c.items {
			k := &c.items[i]
			if strings.EqualFold(k.Group, grp) &&
				(strings.EqualFold(k.Plural, res) || strings.EqualFold(k.Name, res) || strings.EqualFold(k.Kind, res) || containsFold(k.Aliases, res)) {
				return *k, true
			}
		}
	}
	if grp, res, ok := strings.Cut(needle, "/"); ok {
		for i := range c.items {
			k := &c.items[i]
			if strings.EqualFold(k.Group, grp) &&
				(strings.EqualFold(k.Kind, res) || strings.EqualFold(k.Name, res) || strings.EqualFold(k.Plural, res) || containsFold(k.Aliases, res)) {
				return *k, true
			}
		}
	}

	// Exact canonical plural / name / kind match across items.
	for i := range c.items {
		k := &c.items[i]
		if strings.EqualFold(k.Plural, needle) || strings.EqualFold(k.Name, needle) || strings.EqualFold(k.Kind, needle) {
			return *k, true
		}
	}
	// Alias match.
	for i := range c.items {
		k := &c.items[i]
		if containsFold(k.Aliases, needle) {
			return *k, true
		}
	}
	return Kind{}, false
}

func (c *Catalog) indexOfLocked(group, plural string) int {
	for i := range c.items {
		if strings.EqualFold(c.items[i].Group, group) && strings.EqualFold(c.items[i].Plural, plural) {
			return i
		}
	}
	return -1
}

// LookupCoreKind resolves one of the built-in CoreKinds.
func LookupCoreKind(name string) (Kind, error) {
	if k, ok := DefaultCoreCatalog.Lookup(name); ok {
		return k, nil
	}
	return Kind{}, fmt.Errorf("unknown kind %q", name)
}

// GVR returns the GroupVersionResource of k.
func GVR(k *Kind) schema.GroupVersionResource {
	return schema.GroupVersionResource{Group: k.Group, Version: k.Version, Resource: k.Plural}
}

// GVK returns the GroupVersionKind of k.
func GVK(k *Kind) schema.GroupVersionKind {
	return schema.GroupVersionKind{Group: k.Group, Version: k.Version, Kind: k.Kind}
}

func normalizeKind(src *Kind) Kind {
	k := *src
	if k.Name == "" {
		k.Name = strings.ToLower(k.Kind)
	}
	if k.Namespaced {
		k.ClusterScoped = false
	} else {
		k.ClusterScoped = true
	}
	if k.Category == "" {
		if k.Group == "" {
			k.Category = "core"
		} else {
			k.Category = strings.SplitN(k.Group, ".", 2)[0]
		}
	}
	return k
}

func sortKindsLocked(items []Kind) {
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].BuiltIn != items[j].BuiltIn {
			return items[i].BuiltIn
		}
		if items[i].Group != items[j].Group {
			return items[i].Group < items[j].Group
		}
		return items[i].Kind < items[j].Kind
	})
}

func containsFold(list []string, target string) bool {
	return slices.ContainsFunc(list, func(s string) bool {
		return strings.EqualFold(s, target)
	})
}
