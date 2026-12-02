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

package apiserver

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"sort"
	"strings"

	"k8s.io/client-go/discovery"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/contracts"
)

const openAPIJSONContentType = "application/json"

// syncLiveCRDSchemas fetches live OpenAPI v3 schemas from kube-apiserver ONLY
// for the explicitly whitelisted *.scclabs.dev API group/versions in
// contracts.Resources(). It never touches core/v1, RBAC, admission, or any
// non-whitelisted API group.
//
// Fetched schemas override the compile-time contracts/crds/ snapshots in
// GET /v1/openapi.json so cluster CRD upgrades take effect within the 30s
// discovery TTL without rebuilding kp-apiserver. Any unavailable or offline
// CRD falls back seamlessly to its pinned compile-time snapshot.
func (s *Server) syncLiveCRDSchemas(disc discovery.DiscoveryInterface) {
	if disc == nil {
		return
	}
	oaClient := disc.OpenAPIV3()
	if oaClient == nil {
		return
	}
	gvPaths, err := oaClient.Paths()
	if err != nil || len(gvPaths) == 0 {
		return
	}

	// Build the exact allowlist of "apis/<group>/<version>" -> expected kinds.
	allowedGVs := map[string]map[string]bool{}
	for _, p := range contracts.Resources() {
		if p.Group == "" || p.Version == "" || p.Kind == "" {
			continue
		}
		gvPath := "apis/" + p.Group + "/" + p.Version
		if allowedGVs[gvPath] == nil {
			allowedGVs[gvPath] = map[string]bool{}
		}
		allowedGVs[gvPath][p.Kind] = true
	}

	// Deterministic traversal order for reproducible hashing.
	sortedPaths := make([]string, 0, len(allowedGVs))
	for gvPath := range allowedGVs {
		if _, ok := gvPaths[gvPath]; ok {
			sortedPaths = append(sortedPaths, gvPath)
		}
	}
	sort.Strings(sortedPaths)
	if len(sortedPaths) == 0 {
		return
	}

	fetched := make(map[string]map[string]any)
	hasher := sha256.New()
	for _, gvPath := range sortedPaths {
		gv := gvPaths[gvPath]
		raw, sErr := gv.Schema(openAPIJSONContentType)
		if sErr != nil || len(raw) == 0 {
			continue
		}
		parts := strings.Split(gvPath, "/") // ["apis", group, version]
		if len(parts) != 3 {
			continue
		}
		group, version := parts[1], parts[2]
		extracted := extractWhitelistedGroupSchemas(raw, group, version, allowedGVs[gvPath])
		for kind, schema := range extracted {
			key := group + "/" + version + "/" + kind
			fetched[key] = schema
		}
		_, _ = hasher.Write([]byte(gvPath))
		_, _ = hasher.Write(raw)
	}
	if len(fetched) == 0 {
		return
	}

	nextHash := hex.EncodeToString(hasher.Sum(nil))
	s.liveOpenAPIMu.RLock()
	unchanged := s.liveSchemaHash == nextHash && len(s.liveOpenAPIJSON) > 0
	s.liveOpenAPIMu.RUnlock()
	if unchanged {
		return
	}

	rawDoc, mErr := json.Marshal(api.BuildWithOverrides(nil, fetched))
	if mErr != nil {
		return
	}
	sum := sha256.Sum256(rawDoc)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`

	s.liveOpenAPIMu.Lock()
	s.liveSchemas = fetched
	s.liveSchemaHash = nextHash
	s.liveOpenAPIJSON = rawDoc
	s.liveOpenAPIETag = etag
	s.liveOpenAPIMu.Unlock()
}

func (s *Server) liveSchemasSnapshot() map[string]map[string]any {
	s.liveOpenAPIMu.RLock()
	defer s.liveOpenAPIMu.RUnlock()
	if len(s.liveSchemas) == 0 {
		return nil
	}
	out := make(map[string]map[string]any, len(s.liveSchemas))
	maps.Copy(out, s.liveSchemas)
	return out
}

func (s *Server) cachedLiveOpenAPI() (raw []byte, etag string) {
	s.liveOpenAPIMu.RLock()
	defer s.liveOpenAPIMu.RUnlock()
	return s.liveOpenAPIJSON, s.liveOpenAPIETag
}

// extractWhitelistedGroupSchemas parses one Kubernetes /openapi/v3/apis/{g}/{v}
// JSON document and extracts sanitized OpenAPI 3.1 schemas for the requested
// kinds only. Local #/components/schemas/... $refs (other than root metadata)
// are inlined so the resulting schema is self-contained under our clean <Kind>
// component name without leaking raw reverse-DNS Kubernetes schema names.
func extractWhitelistedGroupSchemas(raw []byte, group, version string, allowedKinds map[string]bool) map[string]map[string]any {
	var doc struct {
		Components struct {
			Schemas map[string]map[string]any `json:"schemas"`
		} `json:"components"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil || len(doc.Components.Schemas) == 0 {
		return nil
	}

	out := make(map[string]map[string]any, len(allowedKinds))
	for schemaName, rawSchema := range doc.Components.Schemas {
		kind := matchSchemaGVK(schemaName, rawSchema, group, version, allowedKinds)
		if kind == "" {
			continue
		}
		inlined := inlineLocalRefs(rawSchema, doc.Components.Schemas, 0, true)
		delete(inlined, "x-kubernetes-group-version-kind")
		out[kind] = contracts.SanitizeOpenAPI31Schema(inlined, true)
	}
	return out
}

func matchSchemaGVK(schemaName string, schema map[string]any, group, version string, allowedKinds map[string]bool) string {
	if gvks, ok := schema["x-kubernetes-group-version-kind"].([]any); ok {
		for _, rawGVK := range gvks {
			m, ok := rawGVK.(map[string]any)
			if !ok {
				continue
			}
			g, _ := m["group"].(string)
			v, _ := m["version"].(string)
			k, _ := m["kind"].(string)
			if g == group && v == version && allowedKinds[k] {
				return k
			}
		}
	}
	suffix := "." + version + "."
	if idx := strings.LastIndex(schemaName, suffix); idx >= 0 {
		k := schemaName[idx+len(suffix):]
		if allowedKinds[k] {
			return k
		}
	}
	return ""
}

const localSchemaRefPrefix = "#/components/schemas/"

func inlineLocalRefs(node map[string]any, allSchemas map[string]map[string]any, depth int, isRoot bool) map[string]any {
	if node == nil || depth > 8 {
		return map[string]any{"type": "object"}
	}
	if ref, ok := node["$ref"].(string); ok && strings.HasPrefix(ref, localSchemaRefPrefix) {
		targetName := strings.TrimPrefix(ref, localSchemaRefPrefix)
		if targetName == "io.k8s.apimachinery.pkg.api.resource.Quantity" {
			return map[string]any{
				"anyOf": []any{
					map[string]any{"type": "integer"},
					map[string]any{"type": "string"},
				},
			}
		}
		if target, exists := allSchemas[targetName]; exists {
			return inlineLocalRefs(target, allSchemas, depth+1, false)
		}
		return map[string]any{"type": "object"}
	}

	out := make(map[string]any, len(node))
	for k, v := range node {
		switch k {
		case "properties":
			if pm, ok := v.(map[string]any); ok {
				nextProps := make(map[string]any, len(pm))
				for pk, pv := range pm {
					if isRoot && pk == "metadata" {
						// Root metadata is mapped to #/components/schemas/ObjectMeta by SanitizeOpenAPI31Schema.
						continue
					}
					if child, ok := pv.(map[string]any); ok {
						nextProps[pk] = inlineLocalRefs(child, allSchemas, depth+1, false)
					} else {
						nextProps[pk] = pv
					}
				}
				out[k] = nextProps
				continue
			}
		case "items", "additionalProperties":
			if child, ok := v.(map[string]any); ok {
				out[k] = inlineLocalRefs(child, allSchemas, depth+1, false)
				continue
			}
		case "anyOf", "oneOf", "allOf":
			if list, ok := v.([]any); ok {
				nextList := make([]any, 0, len(list))
				for _, item := range list {
					if child, ok := item.(map[string]any); ok {
						nextList = append(nextList, inlineLocalRefs(child, allSchemas, depth+1, false))
					} else {
						nextList = append(nextList, item)
					}
				}
				out[k] = nextList
				continue
			}
		}
		out[k] = v
	}
	return out
}
