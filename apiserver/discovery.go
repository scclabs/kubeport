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
	"github.com/scclabs/kubeport/pkg/domain"
)

const (
	discoveryTTL            = 30 * time.Second
	discoveryMissMinRefresh = 2 * time.Second
)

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

// RegisterKind registers a Kind directly on s (used by unit tests and offline embeddings).
//
//nolint:gocritic // value Kind matches public test-helper ergonomics
func (s *Server) RegisterKind(k domain.Kind) {
	k.BuiltIn = true
	s.kinds.Register(k)
}

// SetDiscovery overrides the Kubernetes DiscoveryInterface used for dynamic CRD discovery.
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
// starts informers for newly discovered resources, coalescing concurrent callers
// via singleflight-style wait channels so expiry never stampedes kube-apiserver.
func (s *Server) syncDiscovery(ctx context.Context, force bool) {
	// In production (Start called), background ticker refreshes discovery every
	// 30s; non-forced HTTP requests return immediately once initial sync completes.
	if !force && s.started.Load() && s.initialDiscDone.Load() {
		return
	}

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
	if s.discRunning {
		waitCh := s.discWaitCh
		s.discMu.Unlock()
		if waitCh != nil {
			select {
			case <-waitCh:
			case <-ctx.Done():
			}
		}
		return
	}
	waitCh := make(chan struct{})
	s.discRunning = true
	s.discWaitCh = waitCh
	s.discMu.Unlock()

	defer func() {
		s.discMu.Lock()
		s.discRunning = false
		s.discWaitCh = nil
		close(waitCh)
		s.discMu.Unlock()
	}()

	disc, err := s.discoveryClient()
	if err != nil || disc == nil {
		return
	}

	lists, err := disc.ServerPreferredResources()
	if err != nil && len(lists) == 0 {
		s.log.Debug("apiserver: server-preferred discovery failed", "err", err)
		return
	}

	discoveredKinds := make([]domain.Kind, 0, 32)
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
			discoveredKinds = append(discoveredKinds, domain.Kind{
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

	// Replace discovered kinds when authoritative discovery succeeded (even if 0
	// CRDs remain after uninstall) or when partial discovery returned CRDs.
	if err == nil || len(discoveredKinds) > 0 {
		s.kinds.ReplaceDiscovered(discoveredKinds)
	}
	s.discMu.Lock()
	s.discSyncedAt = time.Now()
	s.discMu.Unlock()

	if s.cache != nil && len(discoveredKinds) > 0 {
		s.cache.SyncInformers()
	}
	s.syncLiveCRDSchemas(disc)
}

type installedOpenAPISnapshot struct {
	key  string
	raw  []byte
	etag string
}

func (s *Server) serveOpenAPI(w http.ResponseWriter, r *http.Request) {
	if q := r.URL.Query().Get("installed"); q == "true" || q == "1" {
		// Filtering by installed cluster CRDs discloses live cluster topology, so
		// require an authenticated caller (#13).
		if _, ok := s.caller(w, r); !ok {
			return
		}
		s.syncDiscovery(r.Context(), false)
		raw, etag := s.cachedInstalledOpenAPI()
		api.ServeJSONWithETag(w, r, raw, etag)
		return
	}

	s.syncDiscovery(r.Context(), false)
	if raw, etag := s.cachedLiveOpenAPI(); len(raw) > 0 {
		api.ServeJSONWithETag(w, r, raw, etag)
		return
	}
	if strings.TrimSpace(s.cfg.ConsoleURL) != "" {
		raw, etag := s.cachedStaticWithServerURL()
		api.ServeJSONWithETag(w, r, raw, etag)
		return
	}
	api.ServeCachedOpenAPI(w, r)
}

func (s *Server) cachedStaticWithServerURL() (raw []byte, etag string) {
	cacheKey := "static|" + strings.TrimSpace(s.cfg.ConsoleURL)
	s.instOpenAPIMu.RLock()
	if s.instOpenAPICache.key == cacheKey && len(s.instOpenAPICache.raw) > 0 {
		raw, etag = s.instOpenAPICache.raw, s.instOpenAPICache.etag
		s.instOpenAPIMu.RUnlock()
		return raw, etag
	}
	s.instOpenAPIMu.RUnlock()

	encoded, err := json.Marshal(api.BuildWithServerURL(nil, nil, s.cfg.ConsoleURL))
	if err != nil {
		return []byte("{}"), ""
	}
	sum := sha256.Sum256(encoded)
	newETag := `"` + hex.EncodeToString(sum[:8]) + `"`
	return encoded, newETag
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

	var schemaHash string
	var liveSnap map[string]map[string]any
	if snap := s.liveOpenAPISnap.Load(); snap != nil {
		schemaHash = snap.schemaHash
		liveSnap = snap.schemas
	}

	cacheKey := schemaHash + "|" + s.cfg.ConsoleURL + "|" + strings.Join(installedKeys, ",")
	s.instOpenAPIMu.RLock()
	if s.instOpenAPICache.key == cacheKey && len(s.instOpenAPICache.raw) > 0 {
		raw, etag = s.instOpenAPICache.raw, s.instOpenAPICache.etag
		s.instOpenAPIMu.RUnlock()
		return raw, etag
	}
	s.instOpenAPIMu.RUnlock()

	doc := api.BuildWithServerURL(installed, liveSnap, s.cfg.ConsoleURL)
	encoded, err := json.Marshal(doc)
	if err != nil {
		return []byte("{}"), ""
	}
	sum := sha256.Sum256(encoded)
	newETag := `"` + hex.EncodeToString(sum[:8]) + `"`

	s.instOpenAPIMu.Lock()
	s.instOpenAPICache = installedOpenAPISnapshot{
		key:  cacheKey,
		raw:  encoded,
		etag: newETag,
	}
	s.instOpenAPIMu.Unlock()
	return encoded, newETag
}
