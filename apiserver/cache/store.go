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
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// Core & well-known GroupVersionResources used across composition handlers.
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
	GVRDevBoxCommits   = schema.GroupVersionResource{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxcommits"}
	GVRImagePrewarms   = schema.GroupVersionResource{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "imageprewarms"}
	GVRSSHGateways     = schema.GroupVersionResource{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgateways"}
	GVRSSHRoutes       = schema.GroupVersionResource{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshroutes"}
	GVRHTTPRoutes      = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "httproutes"}
	GVRGRPCRoutes      = schema.GroupVersionResource{Group: "gateway.networking.k8s.io", Version: "v1", Resource: "grpcroutes"}
	GVRFileServers     = schema.GroupVersionResource{Group: "fileserver.scclabs.dev", Version: "v1alpha1", Resource: "fileservers"}
	GVRImageBuilds     = schema.GroupVersionResource{Group: "imgbuild.scclabs.dev", Version: "v1alpha1", Resource: "imagebuilds"}
	GVRModelRepos      = schema.GroupVersionResource{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelrepositories"}
	GVRModelArtifacts  = schema.GroupVersionResource{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelartifacts"}
	GVRModelCaches     = schema.GroupVersionResource{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelcaches"}
	GVRModelExports    = schema.GroupVersionResource{Group: "modelhub.scclabs.dev", Version: "v1alpha1", Resource: "modelexports"}
	GVRResourceUsages  = schema.GroupVersionResource{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusages"}
	GVRTrainTasks      = schema.GroupVersionResource{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintasks"}
	GVRTrainTaskGroups = schema.GroupVersionResource{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "traintaskgroups"}
	GVRBenchmarkSuites = schema.GroupVersionResource{Group: "trainjob.scclabs.dev", Version: "v1alpha1", Resource: "benchmarksuites"}
	GVRInferenceSvcs   = schema.GroupVersionResource{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "inferenceservices"}
	GVRModelRoutes     = schema.GroupVersionResource{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "modelroutes"}
	GVRTokenRateLimits = schema.GroupVersionResource{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "tokenratelimitpolicies"}
	GVRLoRABindings    = schema.GroupVersionResource{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "lorabindings"}
	GVRRolloutChannels = schema.GroupVersionResource{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "rolloutchannels"}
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
	IngressClass        string
	FileServerIdle      string
	FileServerAuthMode  string
	SSHGatewayName      string
	SSHGatewayNamespace string
	Storage             domainv1.StorageCatalogConfig

	// DevBox northbound assembly and storage settings. Explicit API-server flags
	// win; empty values fall back to the platform ConfigMap or live discovery.
	DevBoxSSHGatewayName       string
	DevBoxSSHGatewayNamespace  string
	DevBoxHTTPEnabled          bool
	DevBoxHTTPParentName       string
	DevBoxHTTPParentNamespace  string
	DevBoxHTTPSectionName      string
	DevBoxDomain               string
	DevBoxScheme               string
	DevBoxPublicHTTPSPort      int
	DevBoxRootDiskStorageClass string
	DevBoxDefaultRootDiskSize  string
}

// StoreConfig configures a Store instance.
type StoreConfig struct {
	ClusterName       string
	SystemNamespace   string
	DefaultStorageCls string
	SharedStorageCls  string
	DefaultRegistry   string
	EnableVolTrash    *bool

	// DevBox SSH/Gateway API assembly and storage overrides supplied by
	// kp-apiserver flags. DevBoxHTTPEnabled nil means enabled.
	DevBoxSSHGateway           string
	DevBoxHTTPEnabled          *bool
	DevBoxHTTPParentRef        string
	DevBoxHTTPSectionName      string
	DevBoxDomain               string
	DevBoxScheme               string
	DevBoxPublicHTTPSPort      int
	DevBoxRootDiskStorageClass string
	DevBoxDefaultRootDiskSize  string
	Kinds                      *kinds.Catalog
	Dynamic                    dynamic.Interface
	Clientset                  kubernetes.Interface
	Log                        *slog.Logger
}

// Store maintains dynamic informer caches for safe core resources and
// discovered CRDs, falling back to direct client-go reads before sync or in tests.
type Store struct {
	cfg StoreConfig
	log *slog.Logger

	mu        sync.RWMutex
	stopCh    <-chan struct{}
	factory   dynamicinformer.DynamicSharedInformerFactory
	informers map[schema.GroupVersionResource]informers.GenericInformer
	hooks     []func(namespace string)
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

// OnNamespaceChange registers a callback fired whenever watched namespaced
// resources change in the informer cache.
func (s *Store) OnNamespaceChange(fn func(namespace string)) {
	if fn == nil {
		return
	}
	s.mu.Lock()
	s.hooks = append(s.hooks, fn)
	s.mu.Unlock()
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
	s.stopCh = ctx.Done()
	s.mu.Unlock()

	s.SyncInformers()
}

// SyncInformers ensures informers are started for all tracked core GVRs and any
// newly discovered allowed CRDs in s.cfg.Kinds.
func (s *Store) SyncInformers() {
	s.mu.RLock()
	factory := s.factory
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
	for _, gvr := range targets {
		if _, exists := s.informers[gvr]; exists {
			continue
		}
		gen := factory.ForResource(gvr)
		if isReconciledWatchGVR(gvr) {
			_, _ = gen.Informer().AddEventHandler(toolscache.ResourceEventHandlerFuncs{
				AddFunc:    func(obj any) { s.emitNamespaceObj(obj) },
				UpdateFunc: func(_, newObj any) { s.emitNamespaceObj(newObj) },
				DeleteFunc: func(obj any) { s.emitNamespaceObj(obj) },
			})
		}
		s.informers[gvr] = gen
		added = true
	}
	if added {
		factory.Start(stopCh)
	}
}

func (s *Store) emitNamespaceObj(obj any) {
	if ds, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		obj = ds.Obj
	}
	u, ok := obj.(*unstructured.Unstructured)
	if !ok || u == nil {
		return
	}
	ns := u.GetNamespace()
	if ns == "" {
		return
	}
	s.mu.RLock()
	hooks := append([]func(string){}, s.hooks...)
	s.mu.RUnlock()
	for _, fn := range hooks {
		fn(ns)
	}
}

func shouldCacheGroup(group string) bool {
	if strings.HasSuffix(group, ".scclabs.dev") {
		return true
	}
	switch group {
	case "apps", "batch", "kueue.x-k8s.io", "trainer.kubeflow.org", "jobset.x-k8s.io", "leaderworkerset.x-k8s.io", "gateway.networking.k8s.io":
		return true
	default:
		return false
	}
}

func isReconciledWatchGVR(gvr schema.GroupVersionResource) bool {
	switch gvr {
	case GVRPVCs, GVRFileServers, GVRDevBoxes, GVRSSHRoutes, GVRHTTPRoutes, GVRGRPCRoutes, GVRInferenceSvcs, GVRModelRoutes, GVRTokenRateLimits, GVRLoRABindings:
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
		var objs []any
		var err error
		if ns != "" {
			rawObjs, lErr := lister.ByNamespace(ns).List(labels.Everything())
			err = lErr
			for _, o := range rawObjs {
				objs = append(objs, o)
			}
		} else {
			rawObjs, lErr := lister.List(labels.Everything())
			err = lErr
			for _, o := range rawObjs {
				objs = append(objs, o)
			}
		}
		if err == nil {
			out := make([]unstructured.Unstructured, 0, len(objs))
			for _, o := range objs {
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

// ListFresh bypasses the informer cache and reads directly from kube-apiserver.
func (s *Store) ListFresh(ctx context.Context, gvr schema.GroupVersionResource, ns string) ([]unstructured.Unstructured, error) {
	if s.cfg.Dynamic == nil {
		return nil, nil
	}
	ri := s.cfg.Dynamic.Resource(gvr)
	var list *unstructured.UnstructuredList
	var err error
	if ns != "" {
		list, err = ri.Namespace(ns).List(ctx, metav1.ListOptions{Limit: 500})
	} else {
		list, err = ri.List(ctx, metav1.ListOptions{Limit: 500})
	}
	if err != nil {
		return nil, err
	}
	if list == nil {
		return nil, nil
	}
	sortUnstructuredByName(list.Items)
	return list.Items, nil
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
		// Fall through to live GET on NotFound in case informer hasn't caught a recent write yet.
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

// PlatformConfig reads workspace-platform / kp-fileserver-config / StorageClasses
// / SSHGateways to derive runtime defaults without hardcoded vendor strings.
func (s *Store) PlatformConfig(ctx context.Context) PlatformConfig {
	pc := PlatformConfig{
		SystemNamespace:    s.cfg.SystemNamespace,
		StorageClass:       s.cfg.DefaultStorageCls,
		SharedStorageClass: s.cfg.SharedStorageCls,
		Registry:           s.cfg.DefaultRegistry,
	}
	// Gateway API settings published by the platform ConfigMap. Explicit
	// kp-apiserver flags win over these.
	var platformGateway struct {
		ParentRef       string
		ParentName      string
		ParentNamespace string
		SectionName     string
		Domain          string
		Port            int
	}

	if cm, err := s.Get(ctx, GVRConfigMaps, pc.SystemNamespace, wellknown.WorkspacePlatformCM); err == nil && cm != nil {
		if raw, ok, _ := unstructured.NestedString(cm.Object, "data", "config.yaml"); ok && raw != "" {
			var doc struct {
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
					ClassName string `yaml:"className"`
					Domain    string `yaml:"domain"`
					Port      int    `yaml:"port"`
				} `yaml:"ingress"`
				Gateway struct {
					ParentRef       string `yaml:"parentRef"`
					ParentName      string `yaml:"parentName"`
					ParentNamespace string `yaml:"parentNamespace"`
					SectionName     string `yaml:"sectionName"`
					Domain          string `yaml:"domain"`
					Port            int    `yaml:"port"`
				} `yaml:"gateway"`
			}
			if yaml.Unmarshal([]byte(raw), &doc) == nil {
				pc.TrashRetention = firstNonEmpty(doc.TrashRetention, doc.Storage.DefaultTrashRetention)
				pc.SharedStorageClass = doc.Storage.SharedVolume.StorageClassName
				pc.DefaultSharedSize = doc.Storage.SharedVolume.DefaultSize
				if pc.StorageClass == "" {
					pc.StorageClass = doc.Storage.DefaultStorageClass
				}
				pc.IngressDomain = doc.Ingress.Domain
				pc.IngressPort = doc.Ingress.Port
				pc.IngressClass = doc.Ingress.ClassName
				platformGateway.ParentRef = doc.Gateway.ParentRef
				platformGateway.ParentName = doc.Gateway.ParentName
				platformGateway.ParentNamespace = doc.Gateway.ParentNamespace
				platformGateway.SectionName = doc.Gateway.SectionName
				platformGateway.Domain = doc.Gateway.Domain
				platformGateway.Port = doc.Gateway.Port
			}
		}
	}

	if cm, err := s.Get(ctx, GVRConfigMaps, pc.SystemNamespace, wellknown.FileServerConfigCM); err == nil && cm != nil {
		if raw, ok, _ := unstructured.NestedString(cm.Object, "data", "config.yaml"); ok && raw != "" {
			var doc struct {
				FileServer struct {
					IdleTimeout string `yaml:"idleTimeout"`
					AuthMode    string `yaml:"authMode"`
				} `yaml:"fileServer"`
				Ingress struct {
					ClassName string `yaml:"className"`
					Domain    string `yaml:"domain"`
					Port      int    `yaml:"port"`
				} `yaml:"ingress"`
			}
			if yaml.Unmarshal([]byte(raw), &doc) == nil {
				pc.FileServerIdle = doc.FileServer.IdleTimeout
				pc.FileServerAuthMode = doc.FileServer.AuthMode
				if pc.IngressDomain == "" {
					pc.IngressDomain = doc.Ingress.Domain
				}
				if pc.IngressPort == 0 {
					pc.IngressPort = doc.Ingress.Port
				}
				if pc.IngressClass == "" {
					pc.IngressClass = doc.Ingress.ClassName
				}
			}
		}
	}

	if cm, err := s.Get(ctx, GVRConfigMaps, pc.SystemNamespace, wellknown.StorageConfigCM); err == nil && cm != nil {
		if raw, ok, _ := unstructured.NestedString(cm.Object, "data", "config.yaml"); ok && raw != "" {
			var doc struct {
				Storage domainv1.StorageCatalogConfig `yaml:"storage"`
			}
			if yaml.Unmarshal([]byte(raw), &doc) == nil {
				pc.Storage = doc.Storage
			}
		}
	}

	if pc.StorageClass == "" {
		pc.StorageClass = s.detectDefaultStorageClass(ctx)
	}
	if pc.SharedStorageClass == "" {
		// Only fall back to a class that actually provisions ReadWriteMany.
		// Reusing a block-class default here would create permanently Pending
		// RWX PVCs for callers that omit accessMode.
		pc.SharedStorageClass = s.detectSharedStorageClass(ctx, &pc.Storage, pc.SharedStorageClass)
	}
	if pc.TrashRetention == "" {
		pc.TrashRetention = "24h"
	}

	pc.DevBoxHTTPEnabled = s.cfg.DevBoxHTTPEnabled == nil || *s.cfg.DevBoxHTTPEnabled
	pc.DevBoxDomain = firstNonEmpty(s.cfg.DevBoxDomain, platformGateway.Domain, pc.IngressDomain)
	pc.DevBoxScheme = firstNonEmpty(s.cfg.DevBoxScheme, "https")
	pc.DevBoxPublicHTTPSPort = s.cfg.DevBoxPublicHTTPSPort
	if pc.DevBoxPublicHTTPSPort <= 0 {
		pc.DevBoxPublicHTTPSPort = platformGateway.Port
	}
	if pc.DevBoxPublicHTTPSPort <= 0 {
		pc.DevBoxPublicHTTPSPort = pc.IngressPort
	}
	if pc.DevBoxPublicHTTPSPort <= 0 {
		pc.DevBoxPublicHTTPSPort = 443
	}
	if ref := splitNamespacedRef(firstNonEmpty(s.cfg.DevBoxHTTPParentRef, platformGateway.ParentRef), pc.SystemNamespace); ref.name != "" {
		pc.DevBoxHTTPParentNamespace = ref.namespace
		pc.DevBoxHTTPParentName = ref.name
	} else if platformGateway.ParentName != "" {
		pc.DevBoxHTTPParentName = platformGateway.ParentName
		pc.DevBoxHTTPParentNamespace = firstNonEmpty(platformGateway.ParentNamespace, pc.SystemNamespace)
	}
	pc.DevBoxHTTPSectionName = firstNonEmpty(s.cfg.DevBoxHTTPSectionName, platformGateway.SectionName)
	pc.DevBoxRootDiskStorageClass = strings.TrimSpace(s.cfg.DevBoxRootDiskStorageClass)
	pc.DevBoxDefaultRootDiskSize = strings.TrimSpace(s.cfg.DevBoxDefaultRootDiskSize)

	if ref := splitNamespacedRef(s.cfg.DevBoxSSHGateway, pc.SystemNamespace); ref.name != "" {
		pc.DevBoxSSHGatewayNamespace = ref.namespace
		pc.DevBoxSSHGatewayName = ref.name
	} else if s.HasKind("sshgw.scclabs.dev", "sshgateways") {
		if gws, err := s.List(ctx, GVRSSHGateways, ""); err == nil && len(gws) > 0 {
			pc.SSHGatewayName = gws[0].GetName()
			pc.SSHGatewayNamespace = gws[0].GetNamespace()
			pc.DevBoxSSHGatewayName = pc.SSHGatewayName
			pc.DevBoxSSHGatewayNamespace = pc.SSHGatewayNamespace
		}
	}

	return pc
}

func (s *Store) detectDefaultStorageClass(ctx context.Context) string {
	scs, err := s.List(ctx, GVRStorageClass, "")
	if err != nil || len(scs) == 0 {
		return ""
	}
	for i := range scs {
		ann := scs[i].GetAnnotations()
		if ann["storageclass.kubernetes.io/is-default-class"] == "true" ||
			ann["storageclass.beta.kubernetes.io/is-default-class"] == "true" {
			return scs[i].GetName()
		}
	}
	// Prefer RWO/block StorageClass with volume expansion when no default annotation is present.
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

// detectSharedStorageClass returns a ReadWriteMany-capable class for implicit
// shared volumes. It returns "" when the cluster has no shared filesystem
// class, letting callers fall back to ReadWriteOnce instead of creating a PVC
// that can never bind.
func (s *Store) detectSharedStorageClass(ctx context.Context, cfg *domainv1.StorageCatalogConfig, preferred string) string {
	scs, err := s.List(ctx, GVRStorageClass, "")
	if err != nil || len(scs) == 0 {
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
	scs, err := s.List(ctx, GVRStorageClass, "")
	if err != nil {
		return nil
	}
	pc := s.PlatformConfig(ctx)
	return compiler.BuildStorageClassCatalog(scs, &pc.Storage, pc.StorageClass, pc.SharedStorageClass)
}

func (s *Store) detectVolTrash(ctx context.Context, sysNS string) bool {
	if s.cfg.EnableVolTrash != nil {
		return *s.cfg.EnableVolTrash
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

// featureRule is the single declarative definition of a domain feature. Both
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
		{"modelhub.scclabs.dev", "modelcaches"},
		{"modelhub.scclabs.dev", "modelartifacts"},
	}},
	{name: "modelMounts", probes: []kindRef{{"modelhub.scclabs.dev", "modelcaches"}}},
	{name: "trainTasks", probes: []kindRef{{"trainjob.scclabs.dev", "traintasks"}}},
	{name: "trainTaskGroups", probes: []kindRef{{"trainjob.scclabs.dev", "traintaskgroups"}}},
	{name: "benchmarks", probes: []kindRef{{"trainjob.scclabs.dev", "benchmarksuites"}}},
	{name: "inferences", probes: []kindRef{{"infer.scclabs.dev", "inferenceservices"}}},
	{name: "usage", probes: []kindRef{
		{"metering.scclabs.dev", "resourceusages"},
		{"metering.scclabs.dev", "resourcemeters"},
	}},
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
		{"modelhub.scclabs.dev", "modelcaches"},
		{"modelhub.scclabs.dev", "modelartifacts"},
	}},
	{name: "metering", probes: []kindRef{
		{"metering.scclabs.dev", "resourceusages"},
		{"metering.scclabs.dev", "resourcemeters"},
	}},
	{name: "trainjob", probes: []kindRef{{"trainjob.scclabs.dev", "traintasks"}}},
	{name: "infersvc", probes: []kindRef{{"infer.scclabs.dev", "inferenceservices"}}},
	{name: "kueue", group: "kueue.x-k8s.io"},
	{name: "trainer", group: "trainer.kubeflow.org"},
	{name: "jobset", group: "jobset.x-k8s.io"},
	{name: "lws", group: "leaderworkerset.x-k8s.io"},
	{name: "gateway", group: "gateway.networking.k8s.io"},
}

// FeatureEnabled reports whether a single logical domain feature is active
// without probing unrelated platform ConfigMaps or StorageClasses.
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
			StorageClass:               pc.StorageClass,
			SharedStorageClass:         pc.SharedStorageClass,
			TrashRetention:             pc.TrashRetention,
			Registry:                   pc.Registry,
			IngressDomain:              pc.IngressDomain,
			IngressPort:                pc.IngressPort,
			SSHGatewayName:             pc.SSHGatewayName,
			SSHGatewayNamespace:        pc.SSHGatewayNamespace,
			DevBoxHTTPEnabled:          pc.DevBoxHTTPEnabled,
			DevBoxHTTPParentName:       pc.DevBoxHTTPParentName,
			DevBoxHTTPParentNamespace:  pc.DevBoxHTTPParentNamespace,
			DevBoxDomain:               pc.DevBoxDomain,
			DevBoxScheme:               pc.DevBoxScheme,
			DevBoxPublicHTTPSPort:      pc.DevBoxPublicHTTPSPort,
			DevBoxRootDiskStorageClass: pc.DevBoxRootDiskStorageClass,
			DevBoxDefaultRootDiskSize:  pc.DevBoxDefaultRootDiskSize,
		},
	}
}

// hasGroup reports whether the discovery catalog contains any CRD in group.
func (s *Store) hasGroup(group string) bool {
	if s == nil || s.cfg.Kinds == nil {
		return false
	}
	all := s.cfg.Kinds.All()
	for i := range all {
		if all[i].Group == group {
			return true
		}
	}
	return false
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

type namespacedRef struct {
	namespace string
	name      string
}

// splitNamespacedRef parses "<namespace>/<name>" or "<name>". The default
// namespace is only applied when the name is bare.
func splitNamespacedRef(value, defaultNS string) namespacedRef {
	value = strings.TrimSpace(value)
	if value == "" {
		return namespacedRef{}
	}
	if ns, name, ok := strings.Cut(value, "/"); ok {
		return namespacedRef{namespace: strings.TrimSpace(ns), name: strings.TrimSpace(name)}
	}
	return namespacedRef{namespace: defaultNS, name: value}
}
