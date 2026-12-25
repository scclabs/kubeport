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

// Package contracts embeds the pinned CustomResourceDefinition YAML snapshots
// extracted from charts/kubeport subcharts (via `make sync-crds`) so
// kp-apiserver can automatically generate complete OpenAPI 3.1 contracts and
// Inspector schemas without handwritten business DTOs or operator Go imports.
package contracts

import (
	"embed"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"

	"sigs.k8s.io/yaml"
)

//go:embed crds
var crdsFS embed.FS

// CRDContract is the parsed metadata and OpenAPI v3 schema of one pinned CRD.
type CRDContract struct {
	Subchart    string
	Group       string
	Version     string
	Kind        string
	ListKind    string
	Plural      string
	Singular    string
	Namespaced  bool
	HasStatus   bool
	Description string
	Schema      map[string]any
}

type manifestDoc struct {
	Charts map[string]string   `json:"charts"`
	CRDs   map[string][]string `json:"crds"`
}

type rawCRD struct {
	Metadata struct {
		Name string `json:"name"`
	} `json:"metadata"`
	Spec struct {
		Group string `json:"group"`
		Scope string `json:"scope"`
		Names struct {
			Kind     string `json:"kind"`
			ListKind string `json:"listKind"`
			Plural   string `json:"plural"`
			Singular string `json:"singular"`
		} `json:"names"`
		Versions []struct {
			Name    string `json:"name"`
			Served  bool   `json:"served"`
			Storage bool   `json:"storage"`
			Schema  struct {
				OpenAPIV3Schema map[string]any `json:"openAPIV3Schema"`
			} `json:"schema"`
			Subresources struct {
				Status map[string]any `json:"status"`
			} `json:"subresources"`
		} `json:"versions"`
	} `json:"spec"`
}

var (
	loadOnce    sync.Once
	cachedCRDs  []CRDContract
	cachedError error
)

// LoadCRDs parses and caches every pinned CRD from embedded contracts/crds/.
// Each returned CRDContract owns a defensive deep copy of its Schema map so
// concurrent OpenAPI builders can never race on shared nested maps.
func LoadCRDs() ([]CRDContract, error) {
	loadOnce.Do(func() {
		cachedCRDs, cachedError = parseEmbeddedCRDs()
	})
	if cachedError != nil {
		return nil, cachedError
	}
	out := make([]CRDContract, len(cachedCRDs))
	for i := range cachedCRDs {
		out[i] = cachedCRDs[i]
		out[i].Schema = cloneAnyMap(cachedCRDs[i].Schema)
	}
	return out, nil
}

func parseEmbeddedCRDs() ([]CRDContract, error) {
	rawManifest, err := fs.ReadFile(crdsFS, "crds/manifest.yaml")
	if err != nil {
		return nil, fmt.Errorf("contracts: read manifest.yaml: %w", err)
	}
	var manifest manifestDoc
	if err := yaml.Unmarshal(rawManifest, &manifest); err != nil {
		return nil, fmt.Errorf("contracts: parse manifest.yaml: %w", err)
	}

	var out []CRDContract
	for subchart, names := range manifest.CRDs {
		for _, name := range names {
			file := path.Join("crds", subchart, name+".yaml")
			raw, err := fs.ReadFile(crdsFS, file)
			if err != nil {
				return nil, fmt.Errorf("contracts: read %s: %w", file, err)
			}
			var crd rawCRD
			if err := yaml.Unmarshal(raw, &crd); err != nil {
				return nil, fmt.Errorf("contracts: parse %s: %w", file, err)
			}
			version := ""
			var schema map[string]any
			hasStatus := false
			for _, v := range crd.Spec.Versions {
				if v.Storage || version == "" {
					version = v.Name
					schema = v.Schema.OpenAPIV3Schema
					hasStatus = v.Subresources.Status != nil
				}
				if v.Storage {
					break
				}
			}
			if version == "" {
				return nil, fmt.Errorf("contracts: %s declares no version", file)
			}
			listKind := crd.Spec.Names.ListKind
			if listKind == "" {
				listKind = crd.Spec.Names.Kind + "List"
			}
			desc, _ := schema["description"].(string)
			out = append(out, CRDContract{
				Subchart:    subchart,
				Group:       crd.Spec.Group,
				Version:     version,
				Kind:        crd.Spec.Names.Kind,
				ListKind:    listKind,
				Plural:      crd.Spec.Names.Plural,
				Singular:    crd.Spec.Names.Singular,
				Namespaced:  crd.Spec.Scope == "Namespaced",
				HasStatus:   hasStatus,
				Description: strings.TrimSpace(desc),
				Schema:      SanitizeOpenAPI31Schema(schema, true),
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		if out[i].Group != out[j].Group {
			return out[i].Group < out[j].Group
		}
		return out[i].Plural < out[j].Plural
	})
	return out, nil
}

// SanitizeOpenAPI31Schema normalizes a Kubernetes CRD openAPIV3Schema for clean
// OpenAPI 3.1 / JSON Schema 2020-12 export and SDK generation. When rootObject
// is true, top-level metadata is typed as #/components/schemas/ObjectMeta.
func SanitizeOpenAPI31Schema(in map[string]any, rootObject bool) map[string]any {
	if in == nil {
		return map[string]any{"type": "object"}
	}
	out := sanitizeNode(in)
	if rootObject {
		props, _ := out["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
			out["properties"] = props
		}
		props["metadata"] = map[string]any{"$ref": "#/components/schemas/ObjectMeta"}
		if _, ok := out["type"]; !ok {
			out["type"] = "object"
		}
	}
	return out
}

func sanitizeNode(node map[string]any) map[string]any {
	out := make(map[string]any, len(node))
	for k, v := range node {
		switch k {
		case "x-kubernetes-validations":
			// CEL rules are kube-apiserver internal; omit from external OpenAPI docs.
			continue
		case "properties":
			if pm, ok := v.(map[string]any); ok {
				cleanProps := make(map[string]any, len(pm))
				for pk, pv := range pm {
					if child, ok := pv.(map[string]any); ok {
						cleanProps[pk] = sanitizeNode(child)
					} else {
						cleanProps[pk] = pv
					}
				}
				out[k] = cleanProps
				continue
			}
		case "items", "additionalProperties":
			if child, ok := v.(map[string]any); ok {
				out[k] = sanitizeNode(child)
				continue
			}
		case "anyOf", "oneOf", "allOf":
			if list, ok := v.([]any); ok {
				cleanList := make([]any, 0, len(list))
				for _, item := range list {
					if child, ok := item.(map[string]any); ok {
						cleanList = append(cleanList, sanitizeNode(child))
					} else {
						cleanList = append(cleanList, item)
					}
				}
				out[k] = cleanList
				continue
			}
		}
		out[k] = v
	}

	if ios, _ := out["x-kubernetes-int-or-string"].(bool); ios {
		if _, hasType := out["type"]; !hasType {
			if _, hasAny := out["anyOf"]; !hasAny {
				if _, hasOne := out["oneOf"]; !hasOne {
					out["oneOf"] = []any{
						map[string]any{"type": "integer"},
						map[string]any{"type": "string"},
					}
				}
			}
		}
	}
	if preserve, _ := out["x-kubernetes-preserve-unknown-fields"].(bool); preserve {
		if _, hasType := out["type"]; !hasType {
			out["type"] = "object"
		}
		if _, hasAP := out["additionalProperties"]; !hasAP {
			out["additionalProperties"] = true
		}
	}
	return out
}

// ExampleObject builds a realistic, first-time-user-friendly create example
// for c. It starts from curatedExamples[c.Plural], prunes any field absent from
// c.Schema (including live cluster CRD overrides), and auto-fills any required
// schema fields not already covered so examples never drift or fail validation.
func ExampleObject(c *CRDContract) map[string]any {
	if c == nil {
		return nil
	}
	name := "example-" + c.Singular
	if c.Singular == "" {
		name = "example"
	}
	specSchema := crdSpecSchema(c)
	spec := map[string]any{}
	metadata := map[string]any{"name": name}
	if cur, ok := curatedExamples[c.Plural]; ok {
		if cur.name != "" {
			metadata["name"] = cur.name
		}
		if len(cur.labels) > 0 {
			metadata["labels"] = cloneAnyMap(cur.labels)
		}
		if cur.spec != nil {
			spec = pruneToSchema(cloneAnyMap(cur.spec), specSchema)
		}
	}
	if specSchema != nil {
		for k, v := range exampleFromObjectSchema(specSchema, 0) {
			if _, exists := spec[k]; !exists {
				spec[k] = v
			}
		}
	}
	return map[string]any{
		"apiVersion": c.Group + "/" + c.Version,
		"kind":       c.Kind,
		"metadata":   metadata,
		"spec":       spec,
	}
}

func exampleFromObjectSchema(schema map[string]any, depth int) map[string]any {
	out := map[string]any{}
	if depth > 2 {
		return out
	}
	props, _ := schema["properties"].(map[string]any)
	if len(props) == 0 {
		return out
	}
	reqSet := map[string]bool{}
	if reqRaw, ok := schema["required"].([]any); ok {
		for _, r := range reqRaw {
			if s, ok := r.(string); ok {
				reqSet[s] = true
			}
		}
	}
	keys := make([]string, 0, len(props))
	for k := range props {
		if reqSet[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if child, ok := props[k].(map[string]any); ok {
			out[k] = exampleValue(k, child, depth+1)
		}
	}
	return out
}

func exampleValue(name string, schema map[string]any, depth int) any {
	if def, ok := schema["default"]; ok {
		return def
	}
	if enums, ok := schema["enum"].([]any); ok && len(enums) > 0 {
		return enums[0]
	}
	typ, _ := schema["type"].(string)
	switch typ {
	case "string":
		return semanticStringExample(name)
	case "integer":
		if minVal, ok := schema["minimum"]; ok {
			return minVal
		}
		return 1
	case "number":
		return 1.0
	case "boolean":
		return true
	case "array":
		if itemSchema, ok := schema["items"].(map[string]any); ok && depth <= 2 {
			return []any{exampleValue(name, itemSchema, depth+1)}
		}
		return []any{}
	case "object":
		return exampleFromObjectSchema(schema, depth)
	default:
		return semanticStringExample(name)
	}
}
