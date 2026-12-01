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

// Package kinds holds the lightweight catalog of built-in core Kubernetes
// resources and dynamically discovered operator CRDs used by kp-apiserver for
// /v1/capabilities probing, Informer subscription, and owner-graph resolution.
package kinds

import (
	"fmt"
	"slices"
	"sort"
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/runtime/schema"
)

// Kind describes one built-in core resource or dynamically discovered CRD.
type Kind struct {
	Name       string   `json:"name"`
	Kind       string   `json:"kind"`
	Group      string   `json:"group"`
	Version    string   `json:"version"`
	Plural     string   `json:"plural"`
	Namespaced bool     `json:"namespaced"`
	Aliases    []string `json:"aliases,omitempty"`
	BuiltIn    bool     `json:"builtIn,omitempty"`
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

// CoreKinds returns the safe built-in Kubernetes core kinds always present in
// the internal catalog.
func CoreKinds() []Kind {
	return []Kind{
		{Name: "namespace", Kind: "Namespace", Version: "v1", Plural: "namespaces", Aliases: []string{"ns"}, BuiltIn: true},
		{Name: "persistentvolumeclaim", Kind: "PersistentVolumeClaim", Version: "v1", Plural: "persistentvolumeclaims", Namespaced: true, Aliases: []string{"pvc", "pvcs"}, BuiltIn: true},
		{Name: "service", Kind: "Service", Version: "v1", Plural: "services", Namespaced: true, Aliases: []string{"svc", "svcs"}, BuiltIn: true},
		{Name: "pod", Kind: "Pod", Version: "v1", Plural: "pods", Namespaced: true, Aliases: []string{"po"}, BuiltIn: true},
		{Name: "event", Kind: "Event", Version: "v1", Plural: "events", Namespaced: true, Aliases: []string{"ev"}, BuiltIn: true},
	}
}

// DefaultCoreCatalog is the process-wide default catalog holding CoreKinds.
var DefaultCoreCatalog = NewCatalog()

// Catalog is a concurrency-safe registry of built-in and dynamically discovered kinds.
type Catalog struct {
	mu    sync.RWMutex
	items []Kind
}

// NewCatalog builds a Catalog initialized with CoreKinds plus optional extra kinds.
func NewCatalog(extra ...Kind) *Catalog {
	c := &Catalog{items: CoreKinds()}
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
		if idx := c.indexOfLocked(k.Group, k.Plural); idx >= 0 {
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
		if !slices.ContainsFunc(kept, func(existing Kind) bool {
			return strings.EqualFold(existing.Group, k.Group) && strings.EqualFold(existing.Plural, k.Plural)
		}) {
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

	if res, grp, ok := strings.Cut(needle, "."); ok && strings.Contains(grp, ".") {
		for i := range c.items {
			k := &c.items[i]
			if strings.EqualFold(k.Group, grp) && matchesKind(k, res) {
				return *k, true
			}
		}
	}
	if grp, res, ok := strings.Cut(needle, "/"); ok {
		for i := range c.items {
			k := &c.items[i]
			if strings.EqualFold(k.Group, grp) && matchesKind(k, res) {
				return *k, true
			}
		}
	}
	for i := range c.items {
		k := &c.items[i]
		if strings.EqualFold(k.Plural, needle) || strings.EqualFold(k.Name, needle) || strings.EqualFold(k.Kind, needle) {
			return *k, true
		}
	}
	for i := range c.items {
		k := &c.items[i]
		if containsFold(k.Aliases, needle) {
			return *k, true
		}
	}
	return Kind{}, false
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

func (c *Catalog) indexOfLocked(group, plural string) int {
	for i := range c.items {
		if strings.EqualFold(c.items[i].Group, group) && strings.EqualFold(c.items[i].Plural, plural) {
			return i
		}
	}
	return -1
}

func matchesKind(k *Kind, target string) bool {
	return strings.EqualFold(k.Plural, target) ||
		strings.EqualFold(k.Name, target) ||
		strings.EqualFold(k.Kind, target) ||
		containsFold(k.Aliases, target)
}

func normalizeKind(src *Kind) Kind {
	k := *src
	if k.Name == "" {
		k.Name = strings.ToLower(k.Kind)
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
