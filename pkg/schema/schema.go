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

// Package schema turns Kubernetes OpenAPI v3 schemas and built-in core resource
// definitions into machine-readable descriptions for kpctl schema and OpenAPI 3.1.
package schema

import (
	"maps"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/scclabs/kubeport/pkg/kinds"
)

// SchemaEntry documents one Kubernetes kind for agents, kpctl schema, and OpenAPI.
type SchemaEntry struct {
	Kind        string              `json:"kind" yaml:"kind"`
	APIVersion  string              `json:"apiVersion" yaml:"apiVersion"`
	Group       string              `json:"group,omitempty" yaml:"group,omitempty"`
	Version     string              `json:"version,omitempty" yaml:"version,omitempty"`
	Plural      string              `json:"plural,omitempty" yaml:"plural,omitempty"`
	Scope       string              `json:"scope" yaml:"scope"`
	Description string              `json:"description,omitempty" yaml:"description,omitempty"`
	Spec        map[string]FieldDoc `json:"spec" yaml:"spec"`
	RawSchema   map[string]any      `json:"-" yaml:"-"`
	BuiltIn     bool                `json:"builtIn,omitempty" yaml:"builtIn,omitempty"`
	Example     any                 `json:"example,omitempty" yaml:"example,omitempty"`
}

// FieldDoc is one top-level spec field's documentation row.
type FieldDoc struct {
	Type     string   `json:"type" yaml:"type"`
	Required bool     `json:"required,omitempty" yaml:"required,omitempty"`
	Enum     []string `json:"enum,omitempty" yaml:"enum,omitempty"`
	Note     string   `json:"note,omitempty" yaml:"note,omitempty"`
}

// CoreSchemas returns built-in schema documentation for the core Kubernetes kinds.
func CoreSchemas() map[string]SchemaEntry {
	return map[string]SchemaEntry{
		"namespace": {
			Kind:       "Namespace",
			APIVersion: "v1",
			Version:    "v1",
			Plural:     "namespaces",
			Scope:      "Cluster",
			BuiltIn:    true,
			Spec: map[string]FieldDoc{
				"finalizers": {Type: "[]string", Note: "optional opaque finalizer names"},
			},
			Example: map[string]any{
				"apiVersion": "v1",
				"kind":       "Namespace",
				"metadata": map[string]any{
					"name": "team-a",
				},
			},
		},
		"persistentvolumeclaim": {
			Kind:       "PersistentVolumeClaim",
			APIVersion: "v1",
			Version:    "v1",
			Plural:     "persistentvolumeclaims",
			Scope:      "Namespaced",
			BuiltIn:    true,
			Spec: map[string]FieldDoc{
				"accessModes":      {Type: "[]string", Required: true, Enum: []string{"ReadWriteOnce", "ReadOnlyMany", "ReadWriteMany", "ReadWriteOncePod"}},
				"resources":        {Type: "object", Required: true, Note: "storage request, e.g. {requests: {storage: \"100Gi\"}}"},
				"storageClassName": {Type: "string"},
				"volumeMode":       {Type: "string", Enum: []string{"Filesystem", "Block"}},
			},
			Example: map[string]any{
				"apiVersion": "v1",
				"kind":       "PersistentVolumeClaim",
				"metadata": map[string]any{
					"name":      "data-pvc",
					"namespace": "default",
				},
				"spec": map[string]any{
					"accessModes": []string{"ReadWriteOnce"},
					"resources":   map[string]any{"requests": map[string]any{"storage": "100Gi"}},
				},
			},
		},
		"service": {
			Kind:       "Service",
			APIVersion: "v1",
			Version:    "v1",
			Plural:     "services",
			Scope:      "Namespaced",
			BuiltIn:    true,
			Spec: map[string]FieldDoc{
				"type":     {Type: "string", Enum: []string{"ClusterIP", "NodePort", "LoadBalancer"}},
				"selector": {Type: "map[string]string"},
				"ports":    {Type: "[]object", Required: true},
			},
			Example: map[string]any{
				"apiVersion": "v1",
				"kind":       "Service",
				"metadata": map[string]any{
					"name":      "example-svc",
					"namespace": "default",
				},
				"spec": map[string]any{
					"ports": []map[string]any{{"port": 80, "targetPort": 8080}},
				},
			},
		},
		"pod": {
			Kind:       "Pod",
			APIVersion: "v1",
			Version:    "v1",
			Plural:     "pods",
			Scope:      "Namespaced",
			BuiltIn:    true,
			Spec: map[string]FieldDoc{
				"containers":    {Type: "[]object", Required: true},
				"restartPolicy": {Type: "string", Enum: []string{"Always", "OnFailure", "Never"}},
				"nodeSelector":  {Type: "map[string]string"},
			},
			Example: map[string]any{
				"apiVersion": "v1",
				"kind":       "Pod",
				"metadata": map[string]any{
					"name":      "example-pod",
					"namespace": "default",
				},
				"spec": map[string]any{
					"containers": []map[string]any{{"name": "app", "image": "busybox"}},
				},
			},
		},
		"event": {
			Kind:       "Event",
			APIVersion: "v1",
			Version:    "v1",
			Plural:     "events",
			Scope:      "Namespaced",
			BuiltIn:    true,
			Spec: map[string]FieldDoc{
				"reason":  {Type: "string"},
				"message": {Type: "string"},
				"type":    {Type: "string", Enum: []string{"Normal", "Warning"}},
			},
			Example: map[string]any{
				"apiVersion": "v1",
				"kind":       "Event",
				"metadata": map[string]any{
					"name":      "example-event",
					"namespace": "default",
				},
			},
		},
	}
}

// DefaultCoreCatalog holds built-in CoreSchemas for offline fallback and tests.
var DefaultCoreCatalog = NewCatalog()

// Catalog stores SchemaEntry records indexed by lowercase kind name.
type Catalog struct {
	mu      sync.RWMutex
	entries map[string]SchemaEntry
}

// NewCatalog initializes a schema Catalog with CoreSchemas and optional extras.
func NewCatalog(extras ...SchemaEntry) *Catalog {
	c := &Catalog{entries: CoreSchemas()}
	for i := range extras {
		c.Register(extras[i])
	}
	return c
}

// Register adds or updates a SchemaEntry in the catalog.
//
//nolint:gocritic // value parameter matches public catalog construction ergonomics
func (c *Catalog) Register(entry SchemaEntry) {
	key := strings.ToLower(strings.TrimSpace(entry.Kind))
	if key == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = map[string]SchemaEntry{}
	}
	if entry.Example == nil && len(entry.Spec) > 0 {
		entry.Example = buildExampleFromEntry(&entry)
	}
	c.entries[key] = entry
}

// ReplaceDiscovered keeps BuiltIn entries and replaces dynamically discovered entries.
func (c *Catalog) ReplaceDiscovered(entries []SchemaEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	kept := map[string]SchemaEntry{}
	for k := range c.entries {
		v := c.entries[k]
		if v.BuiltIn {
			kept[k] = v
		}
	}
	for i := range entries {
		e := entries[i]
		e.BuiltIn = false
		if e.Example == nil && len(e.Spec) > 0 {
			e.Example = buildExampleFromEntry(&e)
		}
		key := strings.ToLower(strings.TrimSpace(e.Kind))
		if key != "" {
			kept[key] = e
		}
	}
	c.entries = kept
}

// Lookup looks up a schema by kind name or via a Kind Catalog resolution.
func (c *Catalog) Lookup(kind string, kindCatalog *kinds.Catalog) (SchemaEntry, bool) {
	if c == nil {
		return DefaultCoreCatalog.Lookup(kind, kindCatalog)
	}
	key := strings.ToLower(strings.TrimSpace(kind))
	if kindCatalog != nil {
		if k, ok := kindCatalog.Lookup(kind); ok {
			key = strings.ToLower(k.Kind)
		}
	}
	c.mu.RLock()
	e, ok := c.entries[key]
	c.mu.RUnlock()
	return e, ok
}

// Known returns all documented kind names in sorted order.
func (c *Catalog) Known() []string {
	if c == nil {
		return DefaultCoreCatalog.Known()
	}
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]string, 0, len(c.entries))
	for k := range c.entries {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Lookup looks up a built-in core schema by kind name or alias.
func Lookup(kind string) (SchemaEntry, bool) {
	return DefaultCoreCatalog.Lookup(kind, kinds.DefaultCoreCatalog)
}

// Known returns sorted built-in core kind keys.
func Known() []string {
	return DefaultCoreCatalog.Known()
}

// ExampleFor returns the minimal example for a built-in kind.
func ExampleFor(kind string) (any, bool) {
	e, ok := Lookup(kind)
	if !ok || e.Example == nil {
		return nil, false
	}
	return e.Example, true
}

// FromOpenAPIv3Schema converts a discovered Kubernetes CRD OpenAPI v3 JSON schema
// into a SchemaEntry with field docs and a minimal valid example.
//
//nolint:gocritic // value Kind matches caller loop & test ergonomics
func FromOpenAPIv3Schema(k kinds.Kind, raw map[string]any) SchemaEntry {
	scope := "Namespaced"
	if !k.Namespaced || k.ClusterScoped {
		scope = "Cluster"
	}
	entry := SchemaEntry{
		Kind:       k.Kind,
		APIVersion: k.APIVersion(),
		Group:      k.Group,
		Version:    k.Version,
		Plural:     k.Plural,
		Scope:      scope,
		Spec:       map[string]FieldDoc{},
		RawSchema:  raw,
	}
	if desc, ok := raw["description"].(string); ok {
		entry.Description = desc
	}
	props, _ := raw["properties"].(map[string]any)
	if specObj, ok := props["spec"].(map[string]any); ok {
		reqSet := toStringSet(specObj["required"])
		specProps, _ := specObj["properties"].(map[string]any)
		for fieldName, rawProp := range specProps {
			propMap, _ := rawProp.(map[string]any)
			entry.Spec[fieldName] = fieldDocFromSchema(propMap, reqSet[fieldName])
		}
	}
	entry.Example = buildExampleFromEntry(&entry)
	return entry
}

func fieldDocFromSchema(prop map[string]any, required bool) FieldDoc {
	doc := FieldDoc{Required: required}
	if prop == nil {
		doc.Type = "any"
		return doc
	}
	typ, _ := prop["type"].(string)
	switch typ {
	case "array":
		if items, ok := prop["items"].(map[string]any); ok {
			if itType, ok := items["type"].(string); ok && itType != "" {
				doc.Type = "[]" + itType
			} else {
				doc.Type = "[]any"
			}
		} else {
			doc.Type = "[]any"
		}
	case "object":
		if ap, ok := prop["additionalProperties"].(map[string]any); ok {
			if valType, ok := ap["type"].(string); ok && valType != "" {
				doc.Type = "map[string]" + valType
			} else {
				doc.Type = "object"
			}
		} else {
			doc.Type = "object"
		}
	case "":
		if prop["x-kubernetes-int-or-string"] == true {
			doc.Type = "string|integer"
		} else {
			doc.Type = "any"
		}
	default:
		doc.Type = typ
	}
	if rawEnum, ok := prop["enum"].([]any); ok {
		for _, ev := range rawEnum {
			if s, ok := ev.(string); ok {
				doc.Enum = append(doc.Enum, s)
			}
		}
	}
	if desc, ok := prop["description"].(string); ok && desc != "" {
		doc.Note = strings.TrimSpace(strings.SplitN(desc, "\n", 2)[0])
	}
	return doc
}

func toStringSet(v any) map[string]bool {
	out := map[string]bool{}
	raw, ok := v.([]any)
	if !ok {
		return out
	}
	for _, item := range raw {
		if s, ok := item.(string); ok {
			out[s] = true
		}
	}
	return out
}

func buildExampleFromEntry(e *SchemaEntry) map[string]any {
	meta := map[string]any{
		"name": "example-" + strings.ToLower(e.Kind),
	}
	if e.Scope == "Namespaced" {
		meta["namespace"] = "default"
	}
	spec := map[string]any{}
	keys := make([]string, 0, len(e.Spec))
	for k, doc := range e.Spec {
		if doc.Required {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		spec[k] = exampleValue(k, e.Spec[k])
	}
	out := map[string]any{
		"apiVersion": e.APIVersion,
		"kind":       e.Kind,
		"metadata":   meta,
	}
	if len(spec) > 0 {
		out["spec"] = spec
	}
	return out
}

func exampleValue(field string, doc FieldDoc) any {
	if len(doc.Enum) > 0 {
		return doc.Enum[0]
	}
	switch doc.Type {
	case "integer", "number":
		return 1
	case "boolean":
		return false
	case "[]string":
		if field == "command" {
			return []string{"sh", "-c", "echo ok"}
		}
		return []string{"example"}
	case "[]integer":
		return []int{1}
	case "[]object":
		return []map[string]any{{}}
	case "object":
		return map[string]any{}
	case "map[string]string":
		return map[string]string{"key": "value"}
	case "map[string]integer":
		return map[string]int{"key": 1}
	default:
		if strings.Contains(field, "Image") || field == "image" {
			return "ubuntu:24.04"
		}
		return "example-" + field
	}
}

// OpenAPIProperty converts a FieldDoc to a JSON Schema 2020-12 property definition
// for fallback OpenAPI 3.1 emission when no raw OpenAPI v3 schema is attached.
func OpenAPIProperty(doc FieldDoc) map[string]any {
	out := map[string]any{}
	switch {
	case doc.Type == "integer":
		out["type"] = "integer"
	case doc.Type == "number":
		out["type"] = "number"
	case doc.Type == "boolean":
		out["type"] = "boolean"
	case doc.Type == "object":
		out["type"] = "object"
	case strings.HasPrefix(doc.Type, "[]"):
		elem := strings.TrimPrefix(doc.Type, "[]")
		if elem == "" || elem == "any" {
			elem = "string"
		}
		out["type"] = "array"
		out["items"] = map[string]any{"type": elem}
	case strings.HasPrefix(doc.Type, "map[string]"):
		valType := strings.TrimPrefix(doc.Type, "map[string]")
		if valType == "" || valType == "any" {
			valType = "string"
		}
		out["type"] = "object"
		out["additionalProperties"] = map[string]any{"type": valType}
	default:
		out["type"] = "string"
	}
	if len(doc.Enum) > 0 {
		out["enum"] = slices.Clone(doc.Enum)
	}
	if doc.Note != "" {
		out["description"] = doc.Note
	}
	return out
}

// CloneEntry returns a copy of a SchemaEntry with cloned maps so callers can
// mutate safely.
func CloneEntry(e *SchemaEntry) SchemaEntry {
	if e == nil {
		return SchemaEntry{}
	}
	cp := *e
	if cp.Spec != nil {
		cp.Spec = maps.Clone(cp.Spec)
	}
	return cp
}
