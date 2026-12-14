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

// Package cache provides dynamic informer-backed read indices, cluster
// capability probing, platform defaults resolution, and N-hop ownerReference
// Pod topology traversal for kp-apiserver.
package cache

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// Core & well-known GroupVersionResources read by overview, catalogs,
// metering, diagnostics, and 8-hop Pod topology resolution.
var (
	GVRNamespaces   = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}
	GVRPods         = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}
	GVRServices     = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "services"}
	GVRPVCs         = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}
	GVREvents       = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}
	GVRNodes        = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "nodes"}
	GVRConfigMaps   = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}
	GVRStorageClass = schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}

	GVRReplicaSets  = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}
	GVRStatefulSets = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}
	GVRDeployments  = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	GVRJobs         = schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}
	GVRCronJobs     = schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "cronjobs"}

	GVRWorkspaces      = schema.GroupVersionResource{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces"}
	GVRInstanceTypes   = schema.GroupVersionResource{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"}
	GVRResourcePools   = schema.GroupVersionResource{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"}
	GVRDevBoxes        = schema.GroupVersionResource{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes"}
	GVRSSHGateways     = schema.GroupVersionResource{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgateways"}
	GVRFileServers     = schema.GroupVersionResource{Group: "fileserver.scclabs.dev", Version: "v1alpha1", Resource: "fileservers"}
	GVRImageBuilds     = schema.GroupVersionResource{Group: "imgbuild.scclabs.dev", Version: "v1alpha1", Resource: "imagebuilds"}
	GVRClusterModels   = schema.GroupVersionResource{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "clustermodels"}
	GVRResourceUsages  = schema.GroupVersionResource{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusages"}
	GVRTrainTasks      = schema.GroupVersionResource{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintasks"}
	GVRTrainTaskGroups = schema.GroupVersionResource{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintaskgroups"}
	GVRBenchmarkSuites = schema.GroupVersionResource{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "benchmarksuites"}
	GVRInferenceSvcs   = schema.GroupVersionResource{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "inferenceservices"}
)

// PlatformConfig captures cluster defaults extracted from ConfigMaps and Flags.
type PlatformConfig struct {
	SystemNamespace     string
	StorageClass        string
	SharedStorageClass  string
	DefaultSharedSize   string
	TrashRetention      string
	Registry            string
	IngressDomain       string
	IngressPort         int
	SSHGatewayName      string
	SSHGatewayNamespace string
	Storage             domainv1.StorageCatalogConfig
}

// StoreConfig configures a Store instance.
type StoreConfig struct {
	ClusterName       string
	SystemNamespace   string
	DefaultStorageCls string
	SharedStorageCls  string
	DefaultRegistry   string
	HarborEnabled     bool
	EnableVolTrash    *bool
	Kinds             *kinds.Catalog
	Dynamic           dynamic.Interface
	Clientset         kubernetes.Interface
	Log               *slog.Logger
}

type cachedCMConfig struct {
	rv  string
	val any
}

type cachedStorageCatalog struct {
	fingerprint string
	views       []domainv1.StorageClassView
}

// Store maintains dynamic informer caches for safe core resources and
// discovered CRDs, falling back to direct client-go reads before sync or in tests.
type Store struct {
	cfg StoreConfig
	log *slog.Logger

	mu        sync.RWMutex
	stopCh    <-chan struct{}
	factory   dynamicinformer.DynamicSharedInformerFactory
	cmFactory dynamicinformer.DynamicSharedInformerFactory
	informers map[schema.GroupVersionResource]informers.GenericInformer

	cfgCacheMu sync.RWMutex
	cmCache    map[string]cachedCMConfig
	scCache    cachedStorageCatalog
}

// NewStore initializes a Store without starting background informers yet.
func NewStore(cfg *StoreConfig) *Store {
	if cfg == nil {
		cfg = &StoreConfig{}
	}
	cp := *cfg
	if cp.SystemNamespace == "" {
		cp.SystemNamespace = wellknown.DefaultSystemNS
	}
	if cp.Kinds == nil {
		cp.Kinds = kinds.DefaultCoreCatalog
	}
	log := cp.Log
	if log == nil {
		log = slog.Default()
	}
	return &Store{
		cfg:       cp,
		log:       log,
		informers: map[schema.GroupVersionResource]informers.GenericInformer{},
	}
}

// Start launches background dynamic informers for core and currently discovered
// resources until ctx is cancelled.
func (s *Store) Start(ctx context.Context) {
	if s.cfg.Dynamic == nil {
		return
	}
	s.mu.Lock()
	if s.factory == nil {
		s.factory = dynamicinformer.NewDynamicSharedInformerFactory(s.cfg.Dynamic, 5*time.Minute)
	}
	if s.cmFactory == nil {
		s.cmFactory = dynamicinformer.NewFilteredDynamicSharedInformerFactory(s.cfg.Dynamic, 5*time.Minute, s.cfg.SystemNamespace, nil)
	}
	s.stopCh = ctx.Done()
	s.mu.Unlock()

	s.SyncInformers()
}

// SyncInformers ensures informers are started for all tracked core GVRs and any
// newly discovered allowed CRDs in s.cfg.Kinds.
func (s *Store) SyncInformers() {
	s.mu.RLock()
	factory := s.factory
	cmFactory := s.cmFactory
	stopCh := s.stopCh
	s.mu.RUnlock()
	if factory == nil || stopCh == nil {
		return
	}

	targets := []schema.GroupVersionResource{
		GVRNamespaces,
		GVRPods,
		GVRServices,
		GVRPVCs,
		GVREvents,
		GVRNodes,
		GVRConfigMaps,
		GVRStorageClass,
		GVRReplicaSets,
		GVRStatefulSets,
		GVRDeployments,
		GVRJobs,
	}
	allKinds := s.cfg.Kinds.All()
	for i := range allKinds {
		k := &allKinds[i]
		if k.Group == "" {
			continue
		}
		if shouldCacheGroup(k.Group) {
			targets = append(targets, kinds.GVR(k))
		}
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	added := false
	addedCM := false
	for _, gvr := range targets {
		if _, exists := s.informers[gvr]; exists {
			continue
		}
		var gen informers.GenericInformer
		if gvr == GVRConfigMaps && cmFactory != nil {
			gen = cmFactory.ForResource(gvr)
			addedCM = true
		} else {
			gen = factory.ForResource(gvr)
			added = true
		}
		if err := gen.Informer().SetTransform(trimCachedObject); err != nil {
			s.log.Warn("failed to set informer transform", "gvr", gvr.String(), "error", err)
		}
		s.informers[gvr] = gen
	}
	if added {
		factory.Start(stopCh)
	}
	if addedCM {
		cmFactory.Start(stopCh)
	}
}

const kubectlLastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// trimCachedObject strips write-time Kubernetes bookkeeping fields that are
// never read by kp-apiserver's catalog, overview, or topology queries, cutting
// live informer heap usage without affecting k8sproxy pass-throughs.
func trimCachedObject(obj any) (any, error) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok || u == nil || u.Object == nil {
		return obj, nil
	}
	meta, ok := u.Object["metadata"].(map[string]any)
	if !ok {
		return obj, nil
	}
	delete(meta, "managedFields")
	if ann, ok := meta["annotations"].(map[string]any); ok {
		delete(ann, kubectlLastAppliedAnnotation)
		if len(ann) == 0 {
			delete(meta, "annotations")
		}
	}
	return u, nil
}

func shouldCacheGroup(group string) bool {
	switch group {
	case "workspace.scclabs.dev",
		"datadock.scclabs.dev",
		"devbox.scclabs.dev",
		"sshgw.scclabs.dev",
		"fileserver.scclabs.dev",
		"imgbuild.scclabs.dev",
		"modelhub.scclabs.dev",
		"trainjob.scclabs.dev",
		"infer.scclabs.dev",
		"metering.scclabs.dev",
		"voltrash.scclabs.dev",
		"obs.scclabs.dev",
		"apps",
		"batch",
		"kueue.x-k8s.io",
		"trainer.kubeflow.org",
		"jobset.x-k8s.io",
		"leaderworkerset.x-k8s.io":
		return true
	default:
		return false
	}
}

// ResolveGVR returns the discovered GVR for a group + plural/kind, falling back
// to fallback when not yet discovered.
func (s *Store) ResolveGVR(group, plural string, fallback schema.GroupVersionResource) schema.GroupVersionResource {
	if s != nil && s.cfg.Kinds != nil {
		if k, ok := s.cfg.Kinds.Lookup(plural + "." + group); ok {
			return kinds.GVR(&k)
		}
	}
	return fallback
}

// HasKind reports whether a resource matching plural.group (or kind.group) is
// registered in the discovery catalog.
func (s *Store) HasKind(group, pluralOrKind string) bool {
	if s == nil || s.cfg.Kinds == nil {
		return false
	}
	_, ok := s.cfg.Kinds.Lookup(pluralOrKind + "." + group)
	return ok
}

// List returns unstructured objects for gvr (namespaced if ns != "", cluster-wide
// or all-namespaces if ns == ""). Uses synced informer cache when ready, else
// falls back to direct dynamic client listing.
func (s *Store) List(ctx context.Context, gvr schema.GroupVersionResource, ns string) ([]unstructured.Unstructured, error) {
	s.mu.RLock()
	gen := s.informers[gvr]
	s.mu.RUnlock()

	if gen != nil && gen.Informer().HasSynced() {
		lister := gen.Lister()
		var rawObjs []any
		var err error
		if ns != "" {
			items, lErr := lister.ByNamespace(ns).List(labels.Everything())
			err = lErr
			rawObjs = make([]any, len(items))
			for i, o := range items {
				rawObjs[i] = o
			}
		} else {
			items, lErr := lister.List(labels.Everything())
			err = lErr
			rawObjs = make([]any, len(items))
			for i, o := range items {
				rawObjs[i] = o
			}
		}
		if err == nil {
			out := make([]unstructured.Unstructured, 0, len(rawObjs))
			for _, o := range rawObjs {
				if u, ok := o.(*unstructured.Unstructured); ok && u != nil {
					out = append(out, *u.DeepCopy())
				}
			}
			sortUnstructuredByName(out)
			return out, nil
		}
	}
	return s.ListFresh(ctx, gvr, ns)
}

// ForEach invokes fn for every object of gvr in ns (or cluster-wide when ns == "")
// directly from the synced informer cache without DeepCopy or sorting. Callers
// must treat the passed *unstructured.Unstructured as strictly read-only.
func (s *Store) ForEach(ctx context.Context, gvr schema.GroupVersionResource, ns string, fn func(*unstructured.Unstructured) bool) error {
	s.mu.RLock()
	gen := s.informers[gvr]
	s.mu.RUnlock()

	if gen != nil && gen.Informer().HasSynced() {
		lister := gen.Lister()
		if ns != "" {
			items, err := lister.ByNamespace(ns).List(labels.Everything())
			if err == nil {
				for _, o := range items {
					if u, ok := o.(*unstructured.Unstructured); ok && u != nil {
						if !fn(u) {
							return nil
						}
					}
				}
				return nil
			}
		} else {
			items, err := lister.List(labels.Everything())
			if err == nil {
				for _, o := range items {
					if u, ok := o.(*unstructured.Unstructured); ok && u != nil {
						if !fn(u) {
							return nil
						}
					}
				}
				return nil
			}
		}
	}

	items, err := s.ListFresh(ctx, gvr, ns)
	if err != nil {
		return err
	}
	for i := range items {
		if !fn(&items[i]) {
			return nil
		}
	}
	return nil
}

// Count returns the object count for gvr in ns without DeepCopy or sorting when
// the informer cache is synced.
func (s *Store) Count(ctx context.Context, gvr schema.GroupVersionResource, ns string) (int, error) {
	s.mu.RLock()
	gen := s.informers[gvr]
	s.mu.RUnlock()

	if gen != nil && gen.Informer().HasSynced() {
		lister := gen.Lister()
		if ns != "" {
			items, err := lister.ByNamespace(ns).List(labels.Everything())
			if err == nil {
				return len(items), nil
			}
		} else {
			items, err := lister.List(labels.Everything())
			if err == nil {
				return len(items), nil
			}
		}
	}
	items, err := s.ListFresh(ctx, gvr, ns)
	if err != nil {
		return 0, err
	}
	return len(items), nil
}

// CountMatching counts objects matching pred without DeepCopy or sorting.
func (s *Store) CountMatching(ctx context.Context, gvr schema.GroupVersionResource, ns string, pred func(*unstructured.Unstructured) bool) (int, error) {
	count := 0
	err := s.ForEach(ctx, gvr, ns, func(u *unstructured.Unstructured) bool {
		if pred(u) {
			count++
		}
		return true
	})
	return count, err
}

func (s *Store) getReadOnly(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (obj *unstructured.Unstructured, synced bool, err error) {
	s.mu.RLock()
	gen := s.informers[gvr]
	s.mu.RUnlock()

	if gen != nil && gen.Informer().HasSynced() {
		var raw any
		var lErr error
		if ns != "" {
			raw, lErr = gen.Lister().ByNamespace(ns).Get(name)
		} else {
			raw, lErr = gen.Lister().Get(name)
		}
		if lErr == nil {
			if u, ok := raw.(*unstructured.Unstructured); ok && u != nil {
				return u, true, nil
			}
		} else if !apierrors.IsNotFound(lErr) {
			return nil, true, lErr
		}
	}
	fresh, fErr := s.GetFresh(ctx, gvr, ns, name)
	return fresh, false, fErr
}

// ListFresh bypasses the informer cache and reads directly from kube-apiserver,
// paginating with Continue tokens so collections over 500 items are not truncated.
func (s *Store) ListFresh(ctx context.Context, gvr schema.GroupVersionResource, ns string) ([]unstructured.Unstructured, error) {
	if s.cfg.Dynamic == nil {
		return nil, nil
	}
	ri := s.cfg.Dynamic.Resource(gvr)
	var out []unstructured.Unstructured
	var cont string
	for {
		opts := metav1.ListOptions{Limit: 500, Continue: cont}
		var (
			list *unstructured.UnstructuredList
			err  error
		)
		if ns != "" {
			list, err = ri.Namespace(ns).List(ctx, opts)
		} else {
			list, err = ri.List(ctx, opts)
		}
		if err != nil {
			return nil, err
		}
		if list == nil {
			break
		}
		out = append(out, list.Items...)
		cont = list.GetContinue()
		if cont == "" {
			break
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	sortUnstructuredByName(out)
	return out, nil
}

// Get returns one unstructured object by gvr, namespace, and name using the
// informer cache when synced, falling back to direct dynamic Get.
func (s *Store) Get(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
	s.mu.RLock()
	gen := s.informers[gvr]
	s.mu.RUnlock()

	if gen != nil && gen.Informer().HasSynced() {
		var obj any
		var err error
		if ns != "" {
			obj, err = gen.Lister().ByNamespace(ns).Get(name)
		} else {
			obj, err = gen.Lister().Get(name)
		}
		if err == nil {
			if u, ok := obj.(*unstructured.Unstructured); ok && u != nil {
				return u.DeepCopy(), nil
			}
		} else if !apierrors.IsNotFound(err) {
			return nil, err
		}
	}
	return s.GetFresh(ctx, gvr, ns, name)
}

// GetFresh reads directly from kube-apiserver bypassing local informer cache.
func (s *Store) GetFresh(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
	if s.cfg.Dynamic == nil {
		return nil, apierrors.NewNotFound(schema.GroupResource{Group: gvr.Group, Resource: gvr.Resource}, name)
	}
	ri := s.cfg.Dynamic.Resource(gvr)
	if ns != "" {
		return ri.Namespace(ns).Get(ctx, name, metav1.GetOptions{})
	}
	return ri.Get(ctx, name, metav1.GetOptions{})
}

// Dynamic returns the underlying dynamic.Interface.
func (s *Store) Dynamic() dynamic.Interface { return s.cfg.Dynamic }

// Clientset returns the typed kubernetes.Interface (may be nil in tests).
func (s *Store) Clientset() kubernetes.Interface { return s.cfg.Clientset }

// Kinds returns the live discovered Kind catalog.
func (s *Store) Kinds() *kinds.Catalog { return s.cfg.Kinds }

type workspacePlatformDoc struct {
	TrashRetention string `yaml:"trashRetention"`
	Storage        struct {
		DefaultStorageClass   string `yaml:"defaultStorageClass"`
		DefaultTrashRetention string `yaml:"defaultTrashRetention"`
		SharedVolume          struct {
			StorageClassName string `yaml:"storageClassName"`
			DefaultSize      string `yaml:"defaultSize"`
		} `yaml:"sharedVolume"`
	} `yaml:"storage"`
	Ingress struct {
		Domain string `yaml:"domain"`
		Port   int    `yaml:"port"`
	} `yaml:"ingress"`
}

type fileServerConfigDoc struct {
	Ingress struct {
		Domain string `yaml:"domain"`
		Port   int    `yaml:"port"`
	} `yaml:"ingress"`
}

type storageConfigDoc struct {
	Storage domainv1.StorageCatalogConfig `yaml:"storage"`
}

func (s *Store) readCachedConfigMap(ctx context.Context, ns, name string, parse func(string) (any, bool)) (rv string, val any, ok bool) {
	cm, synced, err := s.getReadOnly(ctx, GVRConfigMaps, ns, name)
	if err != nil || cm == nil {
		return "", nil, false
	}
	rv = cm.GetResourceVersion()
	cacheKey := ns + "/" + name
	if synced && rv != "" {
		s.cfgCacheMu.RLock()
		if entry, hit := s.cmCache[cacheKey]; hit && entry.rv == rv {
			s.cfgCacheMu.RUnlock()
			return rv, entry.val, true
		}
		s.cfgCacheMu.RUnlock()
	}
	raw, found, _ := unstructured.NestedString(cm.Object, "data", "config.yaml")
	if !found || raw == "" {
		return rv, nil, false
	}
	parsed, valid := parse(raw)
	if !valid {
		return rv, nil, false
	}
	if synced && rv != "" {
		s.cfgCacheMu.Lock()
		if s.cmCache == nil {
			s.cmCache = make(map[string]cachedCMConfig, 4)
		}
		s.cmCache[cacheKey] = cachedCMConfig{rv: rv, val: parsed}
		s.cfgCacheMu.Unlock()
	}
	return rv, parsed, true
}

func (s *Store) platformConfigWithRVs(ctx context.Context, scList []unstructured.Unstructured) (pc PlatformConfig, storageCMRV string) {
	pc = PlatformConfig{
		SystemNamespace:    s.cfg.SystemNamespace,
		StorageClass:       s.cfg.DefaultStorageCls,
		SharedStorageClass: s.cfg.SharedStorageCls,
		Registry:           s.cfg.DefaultRegistry,
	}

	if _, v, ok := s.readCachedConfigMap(ctx, pc.SystemNamespace, wellknown.WorkspacePlatformCM, func(raw string) (any, bool) {
		var doc workspacePlatformDoc
		if yaml.Unmarshal([]byte(raw), &doc) != nil {
			return nil, false
		}
		return doc, true
	}); ok {
		doc := v.(workspacePlatformDoc)
		pc.TrashRetention = firstNonEmpty(doc.TrashRetention, doc.Storage.DefaultTrashRetention)
		if pc.SharedStorageClass == "" {
			pc.SharedStorageClass = doc.Storage.SharedVolume.StorageClassName
		}
		pc.DefaultSharedSize = doc.Storage.SharedVolume.DefaultSize
		if pc.StorageClass == "" {
			pc.StorageClass = doc.Storage.DefaultStorageClass
		}
		pc.IngressDomain = doc.Ingress.Domain
		pc.IngressPort = doc.Ingress.Port
	}

	if _, v, ok := s.readCachedConfigMap(ctx, pc.SystemNamespace, wellknown.FileServerConfigCM, func(raw string) (any, bool) {
		var doc fileServerConfigDoc
		if yaml.Unmarshal([]byte(raw), &doc) != nil {
			return nil, false
		}
		return doc, true
	}); ok {
		doc := v.(fileServerConfigDoc)
		if pc.IngressDomain == "" {
			pc.IngressDomain = doc.Ingress.Domain
		}
		if pc.IngressPort == 0 {
			pc.IngressPort = doc.Ingress.Port
		}
	}

	if rv, v, ok := s.readCachedConfigMap(ctx, pc.SystemNamespace, wellknown.StorageConfigCM, func(raw string) (any, bool) {
		var doc storageConfigDoc
		if yaml.Unmarshal([]byte(raw), &doc) != nil {
			return nil, false
		}
		return doc, true
	}); ok {
		storageCMRV = rv
		doc := v.(storageConfigDoc)
		pc.Storage = doc.Storage
	}

	if (pc.StorageClass == "" || pc.SharedStorageClass == "") && scList == nil {
		scList, _ = s.listStorageClassesReadOnly(ctx)
	}
	if pc.StorageClass == "" {
		pc.StorageClass = detectDefaultStorageClassFrom(scList)
	}
	if pc.SharedStorageClass == "" {
		pc.SharedStorageClass = detectSharedStorageClassFrom(scList, &pc.Storage, pc.SharedStorageClass)
	}
	if pc.TrashRetention == "" {
		pc.TrashRetention = "24h"
	}

	if s.HasKind("sshgw.scclabs.dev", "sshgateways") {
		_ = s.ForEach(ctx, GVRSSHGateways, "", func(u *unstructured.Unstructured) bool {
			if pc.SSHGatewayName == "" || u.GetNamespace() < pc.SSHGatewayNamespace ||
				(u.GetNamespace() == pc.SSHGatewayNamespace && u.GetName() < pc.SSHGatewayName) {
				pc.SSHGatewayName = u.GetName()
				pc.SSHGatewayNamespace = u.GetNamespace()
			}
			return true
		})
	}

	return pc, storageCMRV
}

// PlatformConfig reads workspace-platform / kp-fileserver-config / kp-storage-config
// / StorageClasses / SSHGateways to derive runtime defaults for /v1/capabilities
// and the curated StorageClass catalog.
func (s *Store) PlatformConfig(ctx context.Context) PlatformConfig {
	pc, _ := s.platformConfigWithRVs(ctx, nil)
	return pc
}

func (s *Store) listStorageClassesReadOnly(ctx context.Context) (items []unstructured.Unstructured, synced bool) {
	s.mu.RLock()
	gen := s.informers[GVRStorageClass]
	s.mu.RUnlock()
	if gen != nil && gen.Informer().HasSynced() {
		rawObjs, err := gen.Lister().List(labels.Everything())
		if err == nil {
			out := make([]unstructured.Unstructured, 0, len(rawObjs))
			for _, o := range rawObjs {
				if u, ok := o.(*unstructured.Unstructured); ok && u != nil {
					out = append(out, *u)
				}
			}
			sortUnstructuredByName(out)
			return out, true
		}
	}
	list, err := s.ListFresh(ctx, GVRStorageClass, "")
	if err != nil {
		return nil, false
	}
	return list, false
}

func detectDefaultStorageClassFrom(scs []unstructured.Unstructured) string {
	if len(scs) == 0 {
		return ""
	}
	for i := range scs {
		ann := scs[i].GetAnnotations()
		if ann["storageclass.kubernetes.io/is-default-class"] == "true" ||
			ann["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
			return scs[i].GetName()
		}
	}
	for i := range scs {
		name := scs[i].GetName()
		if strings.HasPrefix(name, "block-") {
			return name
		}
	}
	for i := range scs {
		prov, _, _ := unstructured.NestedString(scs[i].Object, "provisioner")
		if strings.Contains(prov, "rbd") || strings.Contains(prov, "local-path") {
			return scs[i].GetName()
		}
	}
	return scs[0].GetName()
}

func detectSharedStorageClassFrom(scs []unstructured.Unstructured, cfg *domainv1.StorageCatalogConfig, preferred string) string {
	if len(scs) == 0 {
		return ""
	}
	catalog := compiler.BuildStorageClassCatalog(scs, cfg, "", preferred)
	if c, ok := compiler.FindStorageClass(catalog, preferred); ok && compiler.StorageClassSupportsMode(&c, "ReadWriteMany") {
		return c.Name
	}
	for i := range catalog {
		if compiler.StorageClassSupportsMode(&catalog[i], "ReadWriteMany") {
			return catalog[i].Name
		}
	}
	return ""
}

// StorageClasses projects the live StorageClass catalog with the Helm-managed
// policy overlay and platform defaults applied.
func (s *Store) StorageClasses(ctx context.Context) []domainv1.StorageClassView {
	scs, synced := s.listStorageClassesReadOnly(ctx)
	if len(scs) == 0 {
		return nil
	}
	pc, storageCMRV := s.platformConfigWithRVs(ctx, scs)

	var fp string
	if synced {
		var b strings.Builder
		b.Grow(len(scs)*24 + 64)
		b.WriteString(storageCMRV)
		b.WriteByte('|')
		b.WriteString(pc.StorageClass)
		b.WriteByte('|')
		b.WriteString(pc.SharedStorageClass)
		allHaveRV := true
		for i := range scs {
			rv := scs[i].GetResourceVersion()
			if rv == "" {
				allHaveRV = false
				break
			}
			b.WriteByte('|')
			b.WriteString(scs[i].GetName())
			b.WriteByte(':')
			b.WriteString(rv)
		}
		if allHaveRV {
			fp = b.String()
			s.cfgCacheMu.RLock()
			if s.scCache.fingerprint == fp && s.scCache.views != nil {
				views := slices.Clone(s.scCache.views)
				s.cfgCacheMu.RUnlock()
				return views
			}
			s.cfgCacheMu.RUnlock()
		}
	}

	views := compiler.BuildStorageClassCatalog(scs, &pc.Storage, pc.StorageClass, pc.SharedStorageClass)
	if fp != "" {
		s.cfgCacheMu.Lock()
		s.scCache = cachedStorageCatalog{fingerprint: fp, views: slices.Clone(views)}
		s.cfgCacheMu.Unlock()
	}
	return views
}

func (s *Store) detectVolTrash(ctx context.Context, sysNS string) bool {
	if s.cfg.EnableVolTrash != nil {
		return *s.cfg.EnableVolTrash
	}
	if s.HasKind("voltrash.scclabs.dev", "trashedvolumes") {
		return true
	}
	if sysNS == "" {
		sysNS = s.cfg.SystemNamespace
	}
	if cm, err := s.Get(ctx, GVRConfigMaps, sysNS, wellknown.WorkspacePlatformCM); err == nil && cm != nil {
		if raw, ok, _ := unstructured.NestedString(cm.Object, "data", "config.yaml"); ok && strings.Contains(raw, "trashRetention") {
			return true
		}
	}
	return false
}

// kindRef names one CustomResourceDefinition probe.
type kindRef struct {
	group  string
	plural string
}

// featureRule is the single declarative definition of a gateway feature. Both
// FeatureEnabled and Capabilities evaluate this table, so the runtime gate and
// the published capability matrix can never diverge.
type featureRule struct {
	name   string
	always bool
	config bool // derived from the platform ConfigMap, not from CRD discovery
	probes []kindRef
}

var featureRules = []featureRule{
	{name: "workspaces", probes: []kindRef{{"workspace.scclabs.dev", "workspaces"}}},
	{name: "instanceTypes", probes: []kindRef{{"workspace.scclabs.dev", "instancetypes"}}},
	{name: "volumes", always: true},
	{name: "storageClasses", always: true},
	{name: "volumeTrash", config: true},
	{name: "fileSession", probes: []kindRef{{"fileserver.scclabs.dev", "fileservers"}}},
	{name: "devboxes", probes: []kindRef{{"devbox.scclabs.dev", "devboxes"}}},
	{name: "sshRoutes", probes: []kindRef{{"sshgw.scclabs.dev", "sshroutes"}}},
	{name: "imageBuilds", probes: []kindRef{{"imgbuild.scclabs.dev", "imagebuilds"}}},
	{name: "models", probes: []kindRef{
		{"modelhub.scclabs.dev", "clustermodels"},
		{"modelhub.scclabs.dev", "clustermodelpools"},
	}},
	{name: "modelMounts", probes: []kindRef{{"modelhub.scclabs.dev", "clustermodels"}}},
	{name: "trainTasks", probes: []kindRef{{"trainjob.scclabs.dev", "traintasks"}}},
	{name: "trainTaskGroups", probes: []kindRef{{"trainjob.scclabs.dev", "traintaskgroups"}}},
	{name: "benchmarks", probes: []kindRef{{"trainjob.scclabs.dev", "benchmarksuites"}}},
	{name: "inferences", probes: []kindRef{{"infer.scclabs.dev", "inferenceservices"}}},
	{name: "usage", probes: []kindRef{
		{"metering.scclabs.dev", "resourceusages"},
		{"metering.scclabs.dev", "resourcemeters"},
	}},
	{name: "datasets", probes: []kindRef{
		{"datadock.scclabs.dev", "clusterdatasets"},
		{"datadock.scclabs.dev", "clusterdatasetpools"},
	}},
	{name: "observability", probes: []kindRef{{"obs.scclabs.dev", "metricstenants"}}},
	{name: "images"},
	{name: "imageRobots"},
	{name: "diagnose", always: true},
}

// moduleRule maps one operator module to its discovery signal.
type moduleRule struct {
	name   string
	group  string // any CRD in this API group enables the module
	config bool
	probes []kindRef
}

var moduleRules = []moduleRule{
	{name: "workspace", probes: []kindRef{
		{"workspace.scclabs.dev", "instancetypes"},
		{"workspace.scclabs.dev", "workspaces"},
	}},
	{name: "devbox", probes: []kindRef{{"devbox.scclabs.dev", "devboxes"}}},
	{name: "sshgw", probes: []kindRef{{"sshgw.scclabs.dev", "sshroutes"}}},
	{name: "fileserver", probes: []kindRef{{"fileserver.scclabs.dev", "fileservers"}}},
	{name: "voltrash", config: true},
	{name: "imgbuild", probes: []kindRef{{"imgbuild.scclabs.dev", "imagebuilds"}}},
	{name: "modelhub", probes: []kindRef{
		{"modelhub.scclabs.dev", "clustermodels"},
		{"modelhub.scclabs.dev", "clustermodelpools"},
	}},
	{name: "metering", probes: []kindRef{
		{"metering.scclabs.dev", "resourceusages"},
		{"metering.scclabs.dev", "resourcemeters"},
	}},
	{name: "trainjob", probes: []kindRef{{"trainjob.scclabs.dev", "traintasks"}}},
	{name: "infersvc", probes: []kindRef{{"infer.scclabs.dev", "inferenceservices"}}},
	{name: "datadock", probes: []kindRef{
		{"datadock.scclabs.dev", "clusterdatasets"},
		{"datadock.scclabs.dev", "clusterdatasetpools"},
	}},
	{name: "observability", probes: []kindRef{{"obs.scclabs.dev", "metricstenants"}}},
	{name: "harbor"},
	{name: "kueue", group: "kueue.x-k8s.io"},
	{name: "trainer", group: "trainer.kubeflow.org"},
	{name: "jobset", group: "jobset.x-k8s.io"},
	{name: "lws", group: "leaderworkerset.x-k8s.io"},
	{name: "gateway", group: "gateway.networking.k8s.io"},
}

// FeatureEnabled reports whether a single logical feature is active without
// probing unrelated platform ConfigMaps or StorageClasses.
func (s *Store) FeatureEnabled(ctx context.Context, feature string) bool {
	for _, rule := range featureRules {
		if rule.name == feature {
			return s.featureActive(ctx, rule)
		}
	}
	return false
}

func (s *Store) featureActive(ctx context.Context, rule featureRule) bool {
	switch {
	case rule.always:
		return true
	case rule.name == "images" || rule.name == "imageRobots":
		return s.cfg.HarborEnabled
	case rule.config:
		return s.detectVolTrash(ctx, s.cfg.SystemNamespace)
	}
	for _, probe := range rule.probes {
		if s.HasKind(probe.group, probe.plural) {
			return true
		}
	}
	return false
}

// Capabilities computes the cluster's capability-aware feature matrix from live
// CRD discovery and platform configuration.
func (s *Store) Capabilities(ctx context.Context) domainv1.CapabilitiesResponse {
	pc := s.PlatformConfig(ctx)

	modules := make(map[string]bool, len(moduleRules))
	for _, rule := range moduleRules {
		switch {
		case rule.name == "harbor":
			modules[rule.name] = s.cfg.HarborEnabled
		case rule.config:
			modules[rule.name] = s.detectVolTrash(ctx, pc.SystemNamespace)
		case rule.group != "":
			modules[rule.name] = s.hasGroup(rule.group)
		default:
			for _, probe := range rule.probes {
				if s.HasKind(probe.group, probe.plural) {
					modules[rule.name] = true
					break
				}
			}
		}
	}

	features := make(map[string]bool, len(featureRules))
	for _, rule := range featureRules {
		features[rule.name] = s.featureActive(ctx, rule)
	}

	return domainv1.CapabilitiesResponse{
		Cluster:  s.cfg.ClusterName,
		Modules:  modules,
		Features: features,
		Defaults: domainv1.PlatformDefaults{
			StorageClass:        pc.StorageClass,
			SharedStorageClass:  pc.SharedStorageClass,
			TrashRetention:      pc.TrashRetention,
			Registry:            pc.Registry,
			IngressDomain:       pc.IngressDomain,
			IngressPort:         pc.IngressPort,
			SSHGatewayName:      pc.SSHGatewayName,
			SSHGatewayNamespace: pc.SSHGatewayNamespace,
		},
	}
}

func (s *Store) hasGroup(group string) bool {
	if s == nil || s.cfg.Kinds == nil {
		return false
	}
	return s.cfg.Kinds.HasGroup(group)
}

func sortUnstructuredByName(items []unstructured.Unstructured) {
	sort.Slice(items, func(i, j int) bool {
		if items[i].GetNamespace() != items[j].GetNamespace() {
			return items[i].GetNamespace() < items[j].GetNamespace()
		}
		return items[i].GetName() < items[j].GetName()
	})
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}
