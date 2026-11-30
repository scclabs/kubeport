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
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/openapi"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/schema"
)

const (
	discoveryTTL            = 30 * time.Second
	discoveryMissMinRefresh = 2 * time.Second
)

// excludedAPIGroups blocks cluster-admin, identity, admission, and internal
// Kubernetes discovery groups from dynamic CRUD exposure. Core v1 resources
// are also excluded here because only the curated CoreKinds allowlist
// (Namespace, PersistentVolumeClaim, Service, Pod, Event) is permitted,
// keeping Secrets, ServiceAccounts, and Nodes inaccessible.
var excludedAPIGroups = map[string]bool{
	"":                             true,
	"rbac.authorization.k8s.io":    true,
	"admissionregistration.k8s.io": true,
	"certificates.k8s.io":          true,
	"authentication.k8s.io":        true,
	"authorization.k8s.io":         true,
	"apiextensions.k8s.io":         true,
	"apiregistration.k8s.io":       true,
	"discovery.k8s.io":             true,
	"flowcontrol.apiserver.k8s.io": true,
	"coordination.k8s.io":          true,
	"node.k8s.io":                  true,
	"events.k8s.io":                true,
	"storage.k8s.io":               true,
	"scheduling.k8s.io":            true,
	"policy":                       true,
	"internal.apiserver.k8s.io":    true,
}

// RegisterKind registers a Kind (and optional SchemaEntry) directly on s.
// Used by unit tests and offline embeddings.
//
//nolint:gocritic // value Kind matches public test-helper ergonomics
func (s *Server) RegisterKind(k kinds.Kind, entry *schema.SchemaEntry) {
	s.kinds.Register(k)
	if entry != nil {
		s.schemas.Register(*entry)
	} else {
		s.schemas.Register(schema.FromOpenAPIv3Schema(k, nil))
	}
}

// SetDiscovery overrides the Kubernetes DiscoveryInterface used for dynamic
// CRD and OpenAPI v3 schema discovery (primarily for unit tests).
func (s *Server) SetDiscovery(d discovery.DiscoveryInterface) {
	s.discMu.Lock()
	s.disc = d
	s.discSyncedAt = time.Time{}
	s.discMu.Unlock()
}

func (s *Server) discoveryClient() (discovery.DiscoveryInterface, error) {
	s.discMu.Lock()
	defer s.discMu.Unlock()
	if s.disc != nil {
		return s.disc, nil
	}
	if s.localCfg == nil {
		return nil, nil
	}
	cs, err := discovery.NewDiscoveryClientForConfig(s.localCfg)
	if err != nil {
		return nil, err
	}
	s.disc = cs
	return cs, nil
}

// syncDiscovery refreshes installed non-core Kubernetes CRDs and their OpenAPI v3
// schemas into s.kinds and s.schemas when the cache is stale or force is true.
func (s *Server) syncDiscovery(ctx context.Context, force bool) {
	s.discMu.Lock()
	now := time.Now()
	if !s.discSyncedAt.IsZero() {
		if !force && now.Sub(s.discSyncedAt) < discoveryTTL {
			s.discMu.Unlock()
			return
		}
		if force && now.Sub(s.discSyncedAt) < discoveryMissMinRefresh {
			s.discMu.Unlock()
			return
		}
	}
	s.discMu.Unlock()

	disc, err := s.discoveryClient()
	if err != nil || disc == nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	_ = probeCtx // DiscoveryInterface methods take no context in client-go v0.34.

	lists, err := disc.ServerPreferredResources()
	if err != nil && len(lists) == 0 {
		s.log.Debug("apiserver: server-preferred discovery failed", "err", err)
		return
	}

	var oaPaths map[string]openapi.GroupVersion
	if oa := disc.OpenAPIV3(); oa != nil {
		if p, oaErr := oa.Paths(); oaErr == nil {
			oaPaths = p
		}
	}
	oaSchemasCache := map[string]map[string]any{}

	discoveredKinds := make([]kinds.Kind, 0)
	discoveredSchemas := make([]schema.SchemaEntry, 0)

	for _, list := range lists {
		if list == nil || list.GroupVersion == "" {
			continue
		}
		gv, parseErr := k8sschema.ParseGroupVersion(list.GroupVersion)
		if parseErr != nil || excludedAPIGroups[gv.Group] {
			continue
		}
		var gvSchemas map[string]any
		if oaPaths != nil {
			key := fmt.Sprintf("apis/%s/%s", gv.Group, gv.Version)
			if cached, ok := oaSchemasCache[key]; ok {
				gvSchemas = cached
			} else if gvClient, ok := oaPaths[key]; ok {
				if rawBytes, sErr := gvClient.Schema("application/json"); sErr == nil {
					var doc struct {
						Components struct {
							Schemas map[string]any `json:"schemas"`
						} `json:"components"`
					}
					if json.Unmarshal(rawBytes, &doc) == nil && doc.Components.Schemas != nil {
						gvSchemas = doc.Components.Schemas
					}
				}
				oaSchemasCache[key] = gvSchemas
			}
		}

		for i := range list.APIResources {
			ar := &list.APIResources[i]
			if strings.Contains(ar.Name, "/") || ar.Kind == "" || ar.Name == "" {
				continue
			}
			// Double-check against core Secrets just in case.
			if gv.Group == "" && strings.EqualFold(ar.Name, "secrets") {
				continue
			}
			aliases := make([]string, 0, len(ar.ShortNames)+1)
			aliases = append(aliases, ar.ShortNames...)
			if ar.SingularName != "" && !strings.EqualFold(ar.SingularName, ar.Kind) {
				aliases = append(aliases, ar.SingularName)
			}
			k := kinds.Kind{
				Name:          strings.ToLower(ar.Kind),
				Kind:          ar.Kind,
				Group:         gv.Group,
				Version:       gv.Version,
				Plural:        ar.Name,
				Categories:    append([]string(nil), ar.Categories...),
				Namespaced:    ar.Namespaced,
				ClusterScoped: !ar.Namespaced,
				Aliases:       aliases,
				Verbs:         []string(ar.Verbs),
			}
			discoveredKinds = append(discoveredKinds, k)

			rawObjSchema := findOpenAPIKindSchema(gvSchemas, &k)
			discoveredSchemas = append(discoveredSchemas, schema.FromOpenAPIv3Schema(k, rawObjSchema))
		}
	}

	s.discMu.Lock()
	if s.localDyn == nil || len(discoveredKinds) > 0 {
		if len(discoveredKinds) > 0 {
			s.kinds.ReplaceDiscovered(discoveredKinds)
			s.schemas.ReplaceDiscovered(discoveredSchemas)
		}
	}
	s.discSyncedAt = time.Now()
	s.discMu.Unlock()
	if s.cache != nil && len(discoveredKinds) > 0 {
		s.cache.SyncInformers()
	}
}

func findOpenAPIKindSchema(schemas map[string]any, k *kinds.Kind) map[string]any {
	if len(schemas) == 0 {
		return nil
	}
	revGroup := reverseDot(k.Group)
	exact := revGroup + "." + k.Version + "." + k.Kind
	if v, ok := schemas[exact].(map[string]any); ok {
		return v
	}
	suffix := "." + k.Version + "." + k.Kind
	for key, val := range schemas {
		if strings.HasSuffix(key, suffix) {
			if m, ok := val.(map[string]any); ok {
				return m
			}
		}
	}
	for _, val := range schemas {
		m, ok := val.(map[string]any)
		if !ok {
			continue
		}
		if matchesGVKExt(m["x-kubernetes-group-version-kind"], k) {
			return m
		}
	}
	return nil
}

func reverseDot(group string) string {
	parts := strings.Split(group, ".")
	for i, j := 0, len(parts)-1; i < j; i, j = i+1, j-1 {
		parts[i], parts[j] = parts[j], parts[i]
	}
	return strings.Join(parts, ".")
}

func matchesGVKExt(ext any, k *kinds.Kind) bool {
	list, ok := ext.([]any)
	if !ok {
		return false
	}
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		g, _ := m["group"].(string)
		v, _ := m["version"].(string)
		kind, _ := m["kind"].(string)
		if g == k.Group && v == k.Version && kind == k.Kind {
			return true
		}
	}
	return false
}

// lookupKind resolves name in s.kinds, refreshing cluster discovery once on a miss.
func (s *Server) lookupKind(ctx context.Context, name string) (kinds.Kind, error) {
	s.syncDiscovery(ctx, false)
	if k, ok := s.kinds.Lookup(name); ok {
		return k, nil
	}
	s.syncDiscovery(ctx, true)
	if k, ok := s.kinds.Lookup(name); ok {
		return k, nil
	}
	return kinds.Kind{}, api.BadRequest(
		fmt.Sprintf("unknown kind %q", name),
		"GET /v1/kinds lists all built-in and dynamically discovered Kubernetes kinds",
	)
}

func (s *Server) serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	s.syncDiscovery(r.Context(), false)
	api.HandlerFrom(s.kinds, s.schemas)(w, r)
}

func discoveredGroupSummary(all []kinds.Kind) map[string]int {
	groups := map[string]int{}
	for i := range all {
		g := all[i].Group
		if g == "" {
			g = "core/v1"
		}
		groups[g]++
	}
	return groups
}

var coreNamespaceGVR = k8sschema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}

func listNamespacesCount(ctx context.Context, s *Server) (int, error) {
	sc, err := s.scope(ctx, s.cfg.ClusterName)
	if err != nil {
		return 0, err
	}
	list, err := sc.dyn.Resource(coreNamespaceGVR).List(ctx, metav1.ListOptions{Limit: 500})
	if err != nil {
		return 0, err
	}
	return len(list.Items), nil
}
