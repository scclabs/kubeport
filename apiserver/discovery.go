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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	k8sschema "k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/discovery"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

const (
	discoveryTTL            = 30 * time.Second
	discoveryMissMinRefresh = 2 * time.Second
)

// excludedAPIGroups blocks cluster-admin, identity, admission, and internal
// Kubernetes discovery groups from operator-capability detection. Core v1
// resources are also excluded here because the gateway only addresses the
// curated domain surface, never arbitrary core primitives.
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

// RegisterKind registers a Kind directly on s. Used by unit tests and offline
// embeddings that do not run cluster discovery.
//
//nolint:gocritic // value Kind matches public test-helper ergonomics
func (s *Server) RegisterKind(k kinds.Kind) {
	s.kinds.Register(k)
}

// SetDiscovery overrides the Kubernetes DiscoveryInterface used for dynamic
// CRD discovery (primarily for unit tests).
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

// syncDiscovery refreshes the installed operator CRD catalog into s.kinds and
// starts informers for newly discovered resources when the cache is stale or
// force is true. It never fetches OpenAPI v3 schemas: the gateway's own
// contract is the static domain OpenAPI document.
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

	lists, err := disc.ServerPreferredResources()
	if err != nil && len(lists) == 0 {
		s.log.Debug("apiserver: server-preferred discovery failed", "err", err)
		return
	}

	discoveredKinds := make([]kinds.Kind, 0)
	for _, list := range lists {
		if list == nil || list.GroupVersion == "" {
			continue
		}
		gv, parseErr := k8sschema.ParseGroupVersion(list.GroupVersion)
		if parseErr != nil || excludedAPIGroups[gv.Group] {
			continue
		}
		for i := range list.APIResources {
			ar := &list.APIResources[i]
			if strings.Contains(ar.Name, "/") || ar.Kind == "" || ar.Name == "" {
				continue
			}
			if gv.Group == "" && strings.EqualFold(ar.Name, "secrets") {
				continue
			}
			aliases := make([]string, 0, len(ar.ShortNames)+1)
			aliases = append(aliases, ar.ShortNames...)
			if ar.SingularName != "" && !strings.EqualFold(ar.SingularName, ar.Kind) {
				aliases = append(aliases, ar.SingularName)
			}
			discoveredKinds = append(discoveredKinds, kinds.Kind{
				Name:       strings.ToLower(ar.Kind),
				Kind:       ar.Kind,
				Group:      gv.Group,
				Version:    gv.Version,
				Plural:     ar.Name,
				Namespaced: ar.Namespaced,
				Aliases:    aliases,
			})
		}
	}

	s.discMu.Lock()
	if len(discoveredKinds) > 0 {
		s.kinds.ReplaceDiscovered(discoveredKinds)
	}
	s.discSyncedAt = time.Now()
	s.discMu.Unlock()
	if s.cache != nil && len(discoveredKinds) > 0 {
		s.cache.SyncInformers()
	}
	s.syncLiveCRDSchemas(disc)
	_ = ctx
}

func (s *Server) serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	s.syncDiscovery(r.Context(), false)

	if q := r.URL.Query().Get("installed"); q == "true" || q == "1" {
		raw, etag := s.cachedInstalledOpenAPI()
		api.ServeJSONWithETag(w, r, raw, etag)
		return
	}

	if raw, etag := s.cachedLiveOpenAPI(); len(raw) > 0 {
		api.ServeJSONWithETag(w, r, raw, etag)
		return
	}
	api.ServeCachedOpenAPI(w, r)
}

func (s *Server) cachedInstalledOpenAPI() (raw []byte, etag string) {
	allKinds := s.kinds.All()
	installedKeys := make([]string, 0, len(allKinds))
	installed := make(map[string]bool, len(allKinds))
	for i := range allKinds {
		k := &allKinds[i]
		if k.Group != "" && k.Plural != "" {
			key := k.Group + "/" + k.Plural
			if !installed[key] {
				installed[key] = true
				installedKeys = append(installedKeys, key)
			}
		}
	}
	sort.Strings(installedKeys)

	s.liveOpenAPIMu.RLock()
	schemaHash := s.liveSchemaHash
	cacheKey := schemaHash + "|" + strings.Join(installedKeys, ",")
	if s.installedOpenAPIKey == cacheKey && len(s.installedOpenAPIJSON) > 0 {
		raw, etag = s.installedOpenAPIJSON, s.installedOpenAPIETag
		s.liveOpenAPIMu.RUnlock()
		return raw, etag
	}
	var liveSnap map[string]map[string]any
	if len(s.liveSchemas) > 0 {
		liveSnap = make(map[string]map[string]any, len(s.liveSchemas))
		for k, v := range s.liveSchemas {
			liveSnap[k] = v
		}
	}
	s.liveOpenAPIMu.RUnlock()

	doc := api.BuildWithOverrides(installed, liveSnap)
	encoded, err := json.Marshal(doc)
	if err != nil {
		return []byte("{}"), ""
	}
	sum := sha256.Sum256(encoded)
	newETag := `"` + hex.EncodeToString(sum[:8]) + `"`

	s.liveOpenAPIMu.Lock()
	if s.liveSchemaHash == schemaHash {
		s.installedOpenAPIKey = cacheKey
		s.installedOpenAPIJSON = encoded
		s.installedOpenAPIETag = newETag
	}
	s.liveOpenAPIMu.Unlock()
	return encoded, newETag
}
