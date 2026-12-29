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

// Package cache provides dynamic informer-backed O(1) secondary indices, cluster
// capability probing, platform defaults resolution, and 8-hop ownerReference
// Pod topology traversal for kp-apiserver.
package cache

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/dynamic/dynamicinformer"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"
	toolscache "k8s.io/client-go/tools/cache"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/contracts"
	"github.com/scclabs/kubeport/pkg/domain"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// Core & operator GroupVersionResources tracked by overview, catalogs,
// workspace governance, diagnostics, and 8-hop Pod topology resolution.
//
// Sensitive resources (secrets, nodes, RBAC, leases) are deliberately excluded.
var (
	GVRNamespaces      = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}
	GVRPods            = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "pods"}
	GVRPVCs            = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "persistentvolumeclaims"}
	GVREvents          = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "events"}
	GVRConfigMaps      = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "configmaps"}
	GVRServiceAccounts = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "serviceaccounts"}
	GVRStorageClass    = schema.GroupVersionResource{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}

	GVRReplicaSets  = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "replicasets"}
	GVRStatefulSets = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "statefulsets"}
	GVRDeployments  = schema.GroupVersionResource{Group: "apps", Version: "v1", Resource: "deployments"}
	GVRJobs         = schema.GroupVersionResource{Group: "batch", Version: "v1", Resource: "jobs"}

	GVRWorkspaces           = schema.GroupVersionResource{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces"}
	GVRInstanceTypes        = schema.GroupVersionResource{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "instancetypes"}
	GVRResourcePools        = schema.GroupVersionResource{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "resourcepools"}
	GVRDatasets             = schema.GroupVersionResource{Group: "datadock.scclabs.dev", Version: "v1alpha1", Resource: "datasets"}
	GVRDevBoxes             = schema.GroupVersionResource{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes"}
	GVRSSHGateways          = schema.GroupVersionResource{Group: "sshgw.scclabs.dev", Version: "v1alpha1", Resource: "sshgateways"}
	GVRFileServers          = schema.GroupVersionResource{Group: "fileserver.scclabs.dev", Version: "v1alpha1", Resource: "fileservers"}
	GVRImageBuilds          = schema.GroupVersionResource{Group: "imgbuild.scclabs.dev", Version: "v1alpha1", Resource: "imagebuilds"}
	GVRClusterModels        = schema.GroupVersionResource{Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "clustermodels"}
	GVRModels               = schema.GroupVersionResource{Group: "modeldock.scclabs.dev", Version: "v1alpha1", Resource: "models"}
	GVRTrainTasks           = schema.GroupVersionResource{Group: "training.scclabs.dev", Version: "v1alpha1", Resource: "traintasks"}
	GVRInferenceDeployments = schema.GroupVersionResource{Group: "inference.scclabs.dev", Version: "v1alpha1", Resource: "inferencedeployments"}
)

// PlatformConfig captures cluster defaults extracted from ConfigMaps and Flags.
type PlatformConfig struct {
	SystemNamespace     string
	StorageClass        string
	SharedStorageClass  string
	TrashRetention      string
	Registry            string
	IngressDomain       string
	IngressPort         int
	SSHGatewayName      string
	SSHGatewayNamespace string
	Storage             domain.StorageCatalogConfig
}

// StoreConfig configures a Store instance.
type StoreConfig struct {
	ClusterName       string
	SystemNamespace   string
	AccountsNamespace string
	ManagersNamespace string
	DefaultStorageCls string
	SharedStorageCls  string
	DefaultRegistry   string
	HarborEnabled     bool
	EnableVolTrash    *bool
	Kinds             *domain.Catalog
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
	views       []domain.StorageClassView
}

// Store maintains dynamic informer caches and event-driven O(1) secondary indices
// for safe core resources and discovered CRDs, falling back to direct client-go
// reads before sync or in unit tests.
type Store struct {
	cfg StoreConfig
	log *slog.Logger

	mu               sync.RWMutex
	stopCh           <-chan struct{}
	factory          dynamicinformer.DynamicSharedInformerFactory
	cmFactory        dynamicinformer.DynamicSharedInformerFactory
	saFactories      map[string]dynamicinformer.DynamicSharedInformerFactory
	saInformers      map[string]informers.GenericInformer
	informers        map[schema.GroupVersionResource]informers.GenericInformer
	handlerRegs      map[schema.GroupVersionResource]toolscache.ResourceEventHandlerRegistration
	unavailInformers map[schema.GroupVersionResource]bool

	idx *secondaryIndex

	cfgCacheMu sync.RWMutex
	cmCache    map[string]cachedCMConfig
	scCache    cachedStorageCatalog

	parsedMu         sync.RWMutex
	parsedTypesValid bool
	parsedTypes      []domain.ParsedInstanceType
	parsedPoolsValid bool
	parsedPools      []domain.ParsedResourcePool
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
		cp.Kinds = domain.DefaultCoreCatalog
	}
	log := cp.Log
	if log == nil {
		log = slog.Default()
	}
	return &Store{
		cfg:              cp,
		log:              log,
		informers:        map[schema.GroupVersionResource]informers.GenericInformer{},
		handlerRegs:      map[schema.GroupVersionResource]toolscache.ResourceEventHandlerRegistration{},
		unavailInformers: map[schema.GroupVersionResource]bool{},
		saFactories:      map[string]dynamicinformer.DynamicSharedInformerFactory{},
		saInformers:      map[string]informers.GenericInformer{},
		idx:              newSecondaryIndex(),
	}
}

// Start launches background dynamic informers (with defaultResync=0 to avoid
// periodic full-cache deep-copy spikes) for core and currently discovered
// resources until ctx is cancelled.
func (s *Store) Start(ctx context.Context) {
	if s.cfg.Dynamic == nil {
		return
	}
	s.mu.Lock()
	if s.factory == nil {
		s.factory = dynamicinformer.NewDynamicSharedInformerFactory(s.cfg.Dynamic, 0)
	}
	if s.cmFactory == nil {
		s.cmFactory = dynamicinformer.NewFilteredDynamicSharedInformerFactory(s.cfg.Dynamic, 0, s.cfg.SystemNamespace, nil)
	}
	for _, saNS := range []string{strings.TrimSpace(s.cfg.AccountsNamespace), strings.TrimSpace(s.cfg.ManagersNamespace)} {
		if saNS == "" {
			continue
		}
		if _, exists := s.saFactories[saNS]; !exists {
			s.saFactories[saNS] = dynamicinformer.NewFilteredDynamicSharedInformerFactory(s.cfg.Dynamic, 0, saNS, nil)
		}
	}
	s.stopCh = ctx.Done()
	s.mu.Unlock()

	s.SyncInformers()
}

// HasSynced reports whether background informers (when started) have completed
// their initial LIST sync. When no background informers were started (e.g.
// standalone tests without Start), HasSynced returns true.
func (s *Store) HasSynced() bool {
	if s == nil {
		return true
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.factory == nil {
		return true
	}
	if len(s.informers) == 0 {
		return false
	}
	for gvr, gen := range s.informers {
		if s.unavailInformers[gvr] {
			continue
		}
		if !gen.Informer().HasSynced() {
			return false
		}
		if reg := s.handlerRegs[gvr]; reg != nil && !reg.HasSynced() {
			return false
		}
	}
	for _, saInf := range s.saInformers {
		if !saInf.Informer().HasSynced() {
			return false
		}
	}
	return true
}

// SyncInformers ensures informers are started for all tracked core GVRs,
// namespace-scoped workspace identity ServiceAccounts, and any newly discovered
// allowed CRDs in s.cfg.Kinds.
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
		GVRPVCs,
		GVREvents,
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
		if ShouldCacheResource(k.Group, k.Plural) {
			targets = append(targets, domain.KindGVR(k))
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
		if isOptionalCRDTarget(gvr) {
			targetGVR := gvr
			_ = gen.Informer().SetWatchErrorHandler(func(r *toolscache.Reflector, err error) {
				if apierrors.IsNotFound(err) || apierrors.IsForbidden(err) {
					s.mu.Lock()
					alreadyMarked := s.unavailInformers[targetGVR]
					s.unavailInformers[targetGVR] = true
					s.mu.Unlock()
					if !alreadyMarked {
						s.log.Warn("optional CRD informer unavailable; degrading gracefully to on-demand reads", "gvr", targetGVR.String(), "err", err)
					}
					return
				}
				toolscache.DefaultWatchErrorHandler(context.Background(), r, err)
			})
		}
		reg := s.attachEventHandlers(gvr, gen.Informer())
		s.informers[gvr] = gen
		if reg != nil {
			s.handlerRegs[gvr] = reg
		}
	}
	for saNS, saFac := range s.saFactories {
		if _, exists := s.saInformers[saNS]; exists {
			continue
		}
		gen := saFac.ForResource(GVRServiceAccounts)
		if err := gen.Informer().SetTransform(trimCachedObject); err != nil {
			s.log.Warn("failed to set SA informer transform", "namespace", saNS, "error", err)
		}
		s.saInformers[saNS] = gen
		saFac.Start(stopCh)
	}
	if added {
		factory.Start(stopCh)
	}
	if addedCM {
		cmFactory.Start(stopCh)
	}
}

const kubectlLastAppliedAnnotation = "kubectl.kubernetes.io/last-applied-configuration"

// trimCachedObject strips write-time Kubernetes bookkeeping fields and heavy
// unused Pod/Event payload subtrees so 50k+ cached objects stay compact in heap
// without affecting k8sproxy pass-throughs.
func trimCachedObject(obj any) (any, error) {
	u, ok := obj.(*unstructured.Unstructured)
	if !ok || u == nil || u.Object == nil {
		return obj, nil
	}
	if meta, ok := u.Object["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
		if ann, ok := meta["annotations"].(map[string]any); ok {
			delete(ann, kubectlLastAppliedAnnotation)
			if len(ann) == 0 {
				delete(meta, "annotations")
			}
		}
	}
	switch u.GetKind() {
	case "Pod":
		trimPodFields(u.Object)
	case "Event":
		delete(u.Object, "source")
		delete(u.Object, "series")
		delete(u.Object, "reportingComponent")
		delete(u.Object, "reportingInstance")
	case "ServiceAccount":
		delete(u.Object, "secrets")
		delete(u.Object, "imagePullSecrets")
	}
	return u, nil
}

func trimPodFields(obj map[string]any) {
	if spec, ok := obj["spec"].(map[string]any); ok {
		trimmedSpec := make(map[string]any, 4)
		if nn, ok := spec["nodeName"].(string); ok && nn != "" {
			trimmedSpec["nodeName"] = nn
		}
		if cs := trimContainerNameList(spec["containers"]); len(cs) > 0 {
			trimmedSpec["containers"] = cs
		}
		if ics := trimContainerNameList(spec["initContainers"]); len(ics) > 0 {
			trimmedSpec["initContainers"] = ics
		}
		if vols := trimPodPVCVolumes(spec["volumes"]); len(vols) > 0 {
			trimmedSpec["volumes"] = vols
		}
		obj["spec"] = trimmedSpec
	}
	if status, ok := obj["status"].(map[string]any); ok {
		trimmedStatus := make(map[string]any, 6)
		for _, k := range []string{"phase", "reason", "message", "startTime", "containerStatuses", "initContainerStatuses"} {
			if v, exists := status[k]; exists {
				trimmedStatus[k] = v
			}
		}
		obj["status"] = trimmedStatus
	}
}

func trimContainerNameList(raw any) []any {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	out := make([]any, 0, len(list))
	for _, item := range list {
		if m, ok := item.(map[string]any); ok {
			if name, _ := m["name"].(string); name != "" {
				out = append(out, map[string]any{"name": name})
			}
		}
	}
	return out
}

func trimPodPVCVolumes(raw any) []any {
	list, ok := raw.([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	var out []any
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		pvc, ok := m["persistentVolumeClaim"].(map[string]any)
		if !ok {
			continue
		}
		claim, _ := pvc["claimName"].(string)
		if claim == "" {
			continue
		}
		entry := map[string]any{
			"persistentVolumeClaim": map[string]any{"claimName": claim},
		}
		if name, _ := m["name"].(string); name != "" {
			entry["name"] = name
		}
		out = append(out, entry)
	}
	return out
}

var cacheableResources = buildCacheableResources()

func buildCacheableResources() map[string]bool {
	m := map[string]bool{
		// Exact read-only topology resources granted in charts/kubeport/templates/apiserver.yaml.
		"apps/deployments":                          true,
		"apps/replicasets":                          true,
		"apps/statefulsets":                         true,
		"batch/jobs":                                true,
		"kueue.x-k8s.io/workloads":                  true,
		"trainer.kubeflow.org/trainjobs":            true,
		"jobset.x-k8s.io/jobsets":                   true,
		"leaderworkerset.x-k8s.io/leaderworkersets": true,
	}
	policies := contracts.Resources()
	for i := range policies {
		p := &policies[i]
		if p.Group != "" {
			m[p.Group+"/"+p.Resource] = true
		}
	}
	return m
}

// CacheableResources returns a sorted slice of "<group>/<plural>" pairs eligible
// for dynamic informer caching so boundary tests can enforce 1:1 Helm RBAC parity.
func CacheableResources() []string {
	out := make([]string, 0, len(cacheableResources))
	for k := range cacheableResources {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// ShouldCacheResource reports whether (group, plural) is explicitly whitelisted
// for informer caching and granted get/list/watch in kp-apiserver's ClusterRole.
func ShouldCacheResource(group, plural string) bool {
	if group == "" || plural == "" {
		return false
	}
	return cacheableResources[group+"/"+plural]
}

func isOptionalCRDTarget(gvr schema.GroupVersionResource) bool {
	switch gvr.Group {
	case "", "apps", "batch", "storage.k8s.io":
		return false
	default:
		return true
	}
}

// ResolveGVR returns the discovered GVR for a group + plural/kind, falling back
// to fallback when not yet discovered.
func (s *Store) ResolveGVR(group, plural string, fallback schema.GroupVersionResource) schema.GroupVersionResource {
	if s != nil && s.cfg.Kinds != nil {
		if k, ok := s.cfg.Kinds.Lookup(plural + "." + group); ok {
			return domain.KindGVR(&k)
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

func (s *Store) informerSynced(gvr schema.GroupVersionResource) (informers.GenericInformer, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	gen := s.informers[gvr]
	reg := s.handlerRegs[gvr]
	s.mu.RUnlock()
	if gen != nil && gen.Informer().HasSynced() && (reg == nil || reg.HasSynced()) {
		return gen, true
	}
	return gen, false
}

// LookupServiceAccount resolves a cached ServiceAccount from the namespace-scoped
// AccountsNamespace or ManagersNamespace informer with zero network round-trips.
// It returns (_, false) when the informer is not yet synced so callers fall back
// cleanly to a live Kubernetes Get.
func (s *Store) LookupServiceAccount(ns, name string) (*corev1.ServiceAccount, bool) {
	if s == nil || ns == "" || name == "" {
		return nil, false
	}
	s.mu.RLock()
	gen := s.saInformers[ns]
	s.mu.RUnlock()
	if gen == nil || !gen.Informer().HasSynced() {
		return nil, false
	}
	raw, err := gen.Lister().ByNamespace(ns).Get(name)
	if err != nil {
		if apierrors.IsNotFound(err) {
			return nil, true
		}
		return nil, false
	}
	u, ok := raw.(*unstructured.Unstructured)
	if !ok || u == nil {
		return nil, false
	}
	return &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:              u.GetName(),
			Namespace:         u.GetNamespace(),
			UID:               types.UID(extractStringField(u.Object, "metadata", "uid")),
			DeletionTimestamp: u.GetDeletionTimestamp(),
			Labels:            borrowStringMap(u.Object, "metadata", "labels"),
			Annotations:       borrowStringMap(u.Object, "metadata", "annotations"),
		},
	}, true
}

// LookupExistingMeta inspects the synced informer cache for (gvr, ns, name) and
// returns its immutable kubeport.scclabs.dev/created-by annotation and existence
// flag without allocating or hitting kube-apiserver. When the informer for gvr
// is not synced, authoritative is false.
func (s *Store) LookupExistingMeta(gvr schema.GroupVersionResource, ns, name string) (createdBy string, exists, authoritative bool) {
	gen, synced := s.informerSynced(gvr)
	if !synced || name == "" {
		return "", false, false
	}
	var (
		raw any
		err error
	)
	if ns != "" {
		raw, err = gen.Lister().ByNamespace(ns).Get(name)
	} else {
		raw, err = gen.Lister().Get(name)
	}
	if err != nil {
		if apierrors.IsNotFound(err) {
			return "", false, true
		}
		return "", false, false
	}
	u, ok := raw.(*unstructured.Unstructured)
	if !ok || u == nil {
		return "", false, false
	}
	createdBy = extractStringField(u.Object, "metadata", "annotations", wellknown.AnnotationCreatedBy)
	return createdBy, true, true
}

// List returns unstructured objects for gvr (namespaced if ns != "", cluster-wide
// or all-namespaces if ns == ""). Uses synced informer cache when ready, else
// falls back to direct dynamic client listing.
func (s *Store) List(ctx context.Context, gvr schema.GroupVersionResource, ns string) ([]unstructured.Unstructured, error) {
	if gen, synced := s.informerSynced(gvr); synced {
		lister := gen.Lister()
		var (
			items []any
			err   error
		)
		if ns != "" {
			rObjs, lErr := lister.ByNamespace(ns).List(labels.Everything())
			err = lErr
			if err == nil {
				out := make([]unstructured.Unstructured, 0, len(rObjs))
				for _, o := range rObjs {
					if u, ok := o.(*unstructured.Unstructured); ok && u != nil {
						out = append(out, *u.DeepCopy())
					}
				}
				sortUnstructuredByName(out)
				return out, nil
			}
		} else {
			rObjs, lErr := lister.List(labels.Everything())
			err = lErr
			if err == nil {
				out := make([]unstructured.Unstructured, 0, len(rObjs))
				for _, o := range rObjs {
					if u, ok := o.(*unstructured.Unstructured); ok && u != nil {
						out = append(out, *u.DeepCopy())
					}
				}
				sortUnstructuredByName(out)
				return out, nil
			}
		}
		_ = items
	}
	return s.ListFresh(ctx, gvr, ns)
}

// ForEach invokes fn for every object of gvr in ns (or cluster-wide when ns == "")
// directly from the synced informer cache without DeepCopy or sorting. Callers
// must treat the passed *unstructured.Unstructured as strictly read-only.
func (s *Store) ForEach(ctx context.Context, gvr schema.GroupVersionResource, ns string, fn func(*unstructured.Unstructured) bool) error {
	if gen, synced := s.informerSynced(gvr); synced {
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

// Count returns the object count for gvr in ns in O(1) with zero heap allocations
// when the informer cache is synced, falling back to ListFresh otherwise.
func (s *Store) Count(ctx context.Context, gvr schema.GroupVersionResource, ns string) (int, error) {
	if _, synced := s.informerSynced(gvr); synced {
		return s.idx.countGVR(gvr, ns), nil
	}
	items, err := s.ListFresh(ctx, gvr, ns)
	if err != nil {
		return 0, err
	}
	return len(items), nil
}

// PodCounts returns (running, total) Pod counts in O(1) with zero allocations
// when the Pod informer is synced.
func (s *Store) PodCounts(ctx context.Context, ns string) (running, total int, err error) {
	if _, synced := s.informerSynced(GVRPods); synced {
		r, t := s.idx.podCounts(ns)
		return r, t, nil
	}
	err = s.ForEach(ctx, GVRPods, ns, func(u *unstructured.Unstructured) bool {
		total++
		if isRunningPod(u) {
			running++
		}
		return true
	})
	return running, total, err
}

// ActiveVolumeCount returns the active user data volume (PVC) count in O(1)
// with zero allocations when the PVC informer is synced.
func (s *Store) ActiveVolumeCount(ctx context.Context, ns string) (int, error) {
	if _, synced := s.informerSynced(GVRPVCs); synced {
		return s.idx.activeVolumeCount(ns), nil
	}
	return s.CountMatching(ctx, GVRPVCs, ns, isActiveUserVolume)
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
	if gen, isSynced := s.informerSynced(gvr); isSynced {
		var raw any
		var lErr error
		if ns != "" {
			raw, lErr = gen.Lister().ByNamespace(ns).Get(name)
		} else {
			raw, lErr = gen.Lister().Get(name)
		}
		if lErr != nil {
			return nil, true, lErr
		}
		if u, ok := raw.(*unstructured.Unstructured); ok && u != nil {
			return u, true, nil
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
// informer cache when synced, falling back to direct dynamic Get when unsynced.
func (s *Store) Get(ctx context.Context, gvr schema.GroupVersionResource, ns, name string) (*unstructured.Unstructured, error) {
	if gen, synced := s.informerSynced(gvr); synced {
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
func (s *Store) Kinds() *domain.Catalog { return s.cfg.Kinds }

// InstanceTypesAndPools returns pre-parsed InstanceType and ResourcePool
// catalogs, caching parsed structs across requests while synced.
func (s *Store) InstanceTypesAndPools(ctx context.Context) ([]domain.ParsedInstanceType, []domain.ParsedResourcePool, error) {
	itGVR := s.ResolveGVR("workspace.scclabs.dev", "instancetypes", GVRInstanceTypes)
	poolGVR := s.ResolveGVR("workspace.scclabs.dev", "resourcepools", GVRResourcePools)

	_, itSynced := s.informerSynced(itGVR)
	_, poolSynced := s.informerSynced(poolGVR)

	var parsedITs []domain.ParsedInstanceType
	if itSynced {
		s.parsedMu.RLock()
		if s.parsedTypesValid {
			parsedITs = slices.Clone(s.parsedTypes)
		}
		s.parsedMu.RUnlock()
	}
	if parsedITs == nil {
		var parsed []domain.ParsedInstanceType
		err := s.ForEach(ctx, itGVR, "", func(u *unstructured.Unstructured) bool {
			if pt, pErr := domain.ParseInstanceType(u); pErr == nil {
				parsed = append(parsed, pt)
			}
			return true
		})
		if err != nil {
			return nil, nil, err
		}
		sort.Slice(parsed, func(i, j int) bool { return parsed[i].Name < parsed[j].Name })
		if itSynced {
			s.parsedMu.Lock()
			s.parsedTypes = slices.Clone(parsed)
			s.parsedTypesValid = true
			s.parsedMu.Unlock()
		}
		parsedITs = parsed
	}

	var pools []domain.ParsedResourcePool
	if poolSynced {
		s.parsedMu.RLock()
		if s.parsedPoolsValid {
			pools = slices.Clone(s.parsedPools)
		}
		s.parsedMu.RUnlock()
	}
	if pools == nil && (!s.HasKind("workspace.scclabs.dev", "instancetypes") || s.HasKind("workspace.scclabs.dev", "resourcepools") || poolSynced) {
		var parsed []domain.ParsedResourcePool
		_ = s.ForEach(ctx, poolGVR, "", func(u *unstructured.Unstructured) bool {
			parsed = append(parsed, domain.ParseResourcePool(u))
			return true
		})
		sort.Slice(parsed, func(i, j int) bool { return parsed[i].Name < parsed[j].Name })
		if poolSynced {
			s.parsedMu.Lock()
			s.parsedPools = slices.Clone(parsed)
			s.parsedPoolsValid = true
			s.parsedMu.Unlock()
		}
		pools = parsed
	} else if pools == nil {
		_ = s.ForEach(ctx, poolGVR, "", func(u *unstructured.Unstructured) bool {
			pools = append(pools, domain.ParseResourcePool(u))
			return true
		})
	}
	return parsedITs, pools, nil
}

// WorkspaceGovernance summarizes cached Workspace lifecycle flags for auth.
type WorkspaceGovernance struct {
	Namespace    string
	Suspended    bool
	HoldAndDrain bool
	Deleting     bool
}

// WorkspaceGovernanceByName returns cached Workspace governance flags in O(1)
// when the Workspace informer is synced.
func (s *Store) WorkspaceGovernanceByName(name string) (gov WorkspaceGovernance, found, synced bool) {
	wsGVR := s.ResolveGVR("workspace.scclabs.dev", "workspaces", GVRWorkspaces)
	if _, isSynced := s.informerSynced(wsGVR); !isSynced {
		return WorkspaceGovernance{}, false, false
	}
	rec, ok := s.idx.workspaceByName(name)
	if !ok {
		return WorkspaceGovernance{}, false, true
	}
	return WorkspaceGovernance{
		Namespace:    rec.namespace,
		Suspended:    rec.suspended,
		HoldAndDrain: rec.holdAndDrain,
		Deleting:     rec.deleting,
	}, true, true
}

// WorkspaceGovernanceByNamespace returns cached Workspace governance flags for
// the Workspace owning targetNS in O(1) when the Workspace informer is synced.
func (s *Store) WorkspaceGovernanceByNamespace(targetNS string) (gov WorkspaceGovernance, found, synced bool) {
	wsGVR := s.ResolveGVR("workspace.scclabs.dev", "workspaces", GVRWorkspaces)
	if _, isSynced := s.informerSynced(wsGVR); !isSynced {
		return WorkspaceGovernance{}, false, false
	}
	rec, ok := s.idx.workspaceByNamespace(targetNS)
	if !ok {
		return WorkspaceGovernance{}, false, true
	}
	return WorkspaceGovernance{
		Namespace:    rec.namespace,
		Suspended:    rec.suspended,
		HoldAndDrain: rec.holdAndDrain,
		Deleting:     rec.deleting,
	}, true, true
}

// AllowedResourcePools returns the resourcePool allowlist for ns in O(1) when synced.
func (s *Store) AllowedResourcePools(ctx context.Context, ns string) (pools []string, restricted bool) {
	if ns == "" || !s.HasKind("workspace.scclabs.dev", "workspaces") {
		return nil, false
	}
	wsGVR := s.ResolveGVR("workspace.scclabs.dev", "workspaces", GVRWorkspaces)
	if _, synced := s.informerSynced(wsGVR); synced {
		rec, ok := s.idx.workspaceByNamespace(ns)
		if !ok || !rec.hasResourcePoolSpec {
			return nil, false
		}
		return slices.Clone(rec.resourcePools), true
	}
	workspaces, err := s.List(ctx, wsGVR, "")
	if err != nil {
		return nil, false
	}
	ws := domain.WorkspaceForNamespace(ns, workspaces)
	if ws == nil {
		return nil, false
	}
	specMap, _ := ws.Object["spec"].(map[string]any)
	if specMap == nil {
		return nil, false
	}
	if _, hasKey := specMap["resourcePools"]; !hasKey {
		return nil, false
	}
	return extractStringSlice(specMap, "resourcePools"), true
}

// AllowedStoragePools returns the storagePool allowlist for ns in O(1) when synced.
func (s *Store) AllowedStoragePools(ctx context.Context, ns string) (pools []string, restricted bool) {
	if ns == "" || !s.HasKind("workspace.scclabs.dev", "workspaces") {
		return nil, false
	}
	wsGVR := s.ResolveGVR("workspace.scclabs.dev", "workspaces", GVRWorkspaces)
	if _, synced := s.informerSynced(wsGVR); synced {
		rec, ok := s.idx.workspaceByNamespace(ns)
		if !ok || len(rec.storagePools) == 0 {
			return nil, false
		}
		return slices.Clone(rec.storagePools), true
	}
	workspaces, err := s.List(ctx, wsGVR, "")
	if err != nil {
		return nil, false
	}
	ws := domain.WorkspaceForNamespace(ns, workspaces)
	if ws == nil {
		return nil, false
	}
	sp := extractStringSlice(ws.Object, "spec", "storagePools")
	if len(sp) == 0 {
		return nil, false
	}
	return sp, true
}

// HarborProjectForNamespace returns any explicit Harbor project configured on
// the Workspace owning ns in O(1) when synced.
func (s *Store) HarborProjectForNamespace(ctx context.Context, ns string) string {
	if ns == "" || !s.HasKind("workspace.scclabs.dev", "workspaces") {
		return ""
	}
	wsGVR := s.ResolveGVR("workspace.scclabs.dev", "workspaces", GVRWorkspaces)
	if _, synced := s.informerSynced(wsGVR); synced {
		if rec, ok := s.idx.workspaceByNamespace(ns); ok {
			return rec.harborProject
		}
		return ""
	}
	ws := s.WorkspaceSummary(ctx, ns, true)
	if ws == nil {
		return ""
	}
	return firstNonEmpty(
		extractStringField(ws, "status", "registry", "project"),
		extractStringField(ws, "status", "harbor", "projectName"),
		extractStringField(ws, "spec", "registry", "project"),
		extractStringField(ws, "spec", "harbor", "projectName"),
	)
}

// WorkspaceSummary returns the read-only spec/status summary of the Workspace
// owning ns in O(1) when synced. When includeInternal is false (non-admin
// tenant callers), internal platform fields are redacted (S-27).
func (s *Store) WorkspaceSummary(ctx context.Context, ns string, includeInternal bool) map[string]any {
	if ns == "" || s == nil || !s.HasKind("workspace.scclabs.dev", "workspaces") {
		return nil
	}
	wsGVR := s.ResolveGVR("workspace.scclabs.dev", "workspaces", GVRWorkspaces)
	if gen, synced := s.informerSynced(wsGVR); synced {
		rec, ok := s.idx.workspaceByNamespace(ns)
		if !ok {
			return nil
		}
		raw, err := gen.Lister().Get(rec.name)
		if err != nil {
			return nil
		}
		u, ok := raw.(*unstructured.Unstructured)
		if !ok || u == nil {
			return nil
		}
		return projectWorkspaceSummary(u.DeepCopy(), includeInternal)
	}

	var explicit, byName *unstructured.Unstructured
	_ = s.ForEach(ctx, wsGVR, "", func(u *unstructured.Unstructured) bool {
		statusNS := extractStringField(u.Object, "status", "namespace")
		specNS := extractStringField(u.Object, "spec", "namespace")
		switch {
		case statusNS == ns || specNS == ns:
			explicit = u.DeepCopy()
			return false
		case statusNS == "" && specNS == "" && u.GetName() == ns && byName == nil:
			byName = u.DeepCopy()
		}
		return true
	})
	matched := explicit
	if matched == nil {
		matched = byName
	}
	if matched == nil {
		return nil
	}
	return projectWorkspaceSummary(matched, includeInternal)
}

func projectWorkspaceSummary(u *unstructured.Unstructured, includeInternal bool) map[string]any {
	out := map[string]any{"name": u.GetName()}
	if includeInternal {
		if spec, ok := u.Object["spec"]; ok {
			out["spec"] = spec
		}
		if status, ok := u.Object["status"]; ok {
			out["status"] = status
		}
		return out
	}
	if rawSpec, ok := u.Object["spec"].(map[string]any); ok {
		safeSpec := map[string]any{}
		for _, k := range []string{"displayName", "description", "namespace", "quota", "quotas", "resourcePools", "storagePools", "queues", "suspended"} {
			if v, exists := rawSpec[k]; exists {
				safeSpec[k] = v
			}
		}
		out["spec"] = safeSpec
	}
	if rawStatus, ok := u.Object["status"].(map[string]any); ok {
		safeStatus := map[string]any{}
		for _, k := range []string{"phase", "namespace", "quota", "quotas", "queues", "conditions", "suspended", "observedGeneration"} {
			if v, exists := rawStatus[k]; exists {
				safeStatus[k] = v
			}
		}
		out["status"] = safeStatus
	}
	return out
}

type workspacePlatformDoc struct {
	TrashRetention string `yaml:"trashRetention"`
	Storage        struct {
		DefaultStorageClass   string `yaml:"defaultStorageClass"`
		DefaultTrashRetention string `yaml:"defaultTrashRetention"`
		SharedVolume          struct {
			StorageClassName string `yaml:"storageClassName"`
		} `yaml:"sharedVolume"`
	} `yaml:"storage"`
	Ingress struct {
		Domain string `yaml:"domain"`
		Port   int    `yaml:"port"`
	} `yaml:"ingress"`
}

type storageConfigDoc struct {
	Storage domain.StorageCatalogConfig `yaml:"storage"`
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
		if pc.StorageClass == "" {
			pc.StorageClass = doc.Storage.DefaultStorageClass
		}
		pc.IngressDomain = doc.Ingress.Domain
		pc.IngressPort = doc.Ingress.Port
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

// PlatformConfig reads workspace-platform / kp-storage-config / StorageClasses /
// SSHGateways to derive runtime defaults for /v1/capabilities and StorageClasses.
func (s *Store) PlatformConfig(ctx context.Context) PlatformConfig {
	pc, _ := s.platformConfigWithRVs(ctx, nil)
	return pc
}

func (s *Store) listStorageClassesReadOnly(ctx context.Context) (items []unstructured.Unstructured, synced bool) {
	if gen, isSynced := s.informerSynced(GVRStorageClass); isSynced {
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

func detectSharedStorageClassFrom(scs []unstructured.Unstructured, cfg *domain.StorageCatalogConfig, preferred string) string {
	if len(scs) == 0 {
		return ""
	}
	catalog := domain.BuildStorageClassCatalog(scs, cfg, "", preferred)
	if c, ok := domain.FindStorageClass(catalog, preferred); ok && domain.StorageClassSupportsMode(&c, "ReadWriteMany") {
		return c.Name
	}
	for i := range catalog {
		if domain.StorageClassSupportsMode(&catalog[i], "ReadWriteMany") {
			return catalog[i].Name
		}
	}
	return ""
}

// StorageClasses projects the live StorageClass catalog with the Helm-managed
// policy overlay and platform defaults applied.
func (s *Store) StorageClasses(ctx context.Context) []domain.StorageClassView {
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

	views := domain.BuildStorageClassCatalog(scs, &pc.Storage, pc.StorageClass, pc.SharedStorageClass)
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
	if cm, _, err := s.getReadOnly(ctx, GVRConfigMaps, sysNS, wellknown.WorkspacePlatformCM); err == nil && cm != nil {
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
	config bool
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
	{name: "egressProxies", probes: []kindRef{{"egress-proxy.scclabs.dev", "egressproxies"}}},
	{name: "gatewayAuthz", probes: []kindRef{{"auth.scclabs.dev", "httpaccesspolicies"}}},
	{name: "sshRoutes", probes: []kindRef{{"sshgw.scclabs.dev", "sshroutes"}}},
	{name: "imageBuilds", probes: []kindRef{{"imgbuild.scclabs.dev", "imagebuilds"}}},
	{name: "models", probes: []kindRef{
		{"modeldock.scclabs.dev", "clustermodels"},
		{"modeldock.scclabs.dev", "clustermodelpools"},
		{"modeldock.scclabs.dev", "models"},
	}},
	{name: "modelMounts", probes: []kindRef{{"modeldock.scclabs.dev", "clustermodels"}}},
	{name: "trainTasks", probes: []kindRef{{"training.scclabs.dev", "traintasks"}}},
	{name: "inferences", probes: []kindRef{{"inference.scclabs.dev", "inferencedeployments"}}},
	{name: "usage", probes: []kindRef{
		{"metering.scclabs.dev", "resourceusages"},
		{"metering.scclabs.dev", "resourceusagesummaries"},
		{"metering.scclabs.dev", "resourcemeters"},
	}},
	{name: "datasets", probes: []kindRef{
		{"datadock.scclabs.dev", "clusterdatasets"},
		{"datadock.scclabs.dev", "clusterdatasetpools"},
		{"datadock.scclabs.dev", "datasets"},
	}},
	{name: "observability", probes: []kindRef{{"obs.scclabs.dev", "metricstenants"}}},
	{name: "images"},
	{name: "imageRobots"},
	{name: "diagnose", always: true},
}

// moduleRule maps one operator module to its discovery signal.
type moduleRule struct {
	name   string
	group  string
	config bool
	probes []kindRef
}

var moduleRules = []moduleRule{
	{name: "workspace", probes: []kindRef{
		{"workspace.scclabs.dev", "instancetypes"},
		{"workspace.scclabs.dev", "workspaces"},
	}},
	{name: "devbox", probes: []kindRef{{"devbox.scclabs.dev", "devboxes"}}},
	{name: "egress-proxy", probes: []kindRef{{"egress-proxy.scclabs.dev", "egressproxies"}}},
	{name: "gateway-authz", probes: []kindRef{{"auth.scclabs.dev", "httpaccesspolicies"}}},
	{name: "sshgw", probes: []kindRef{{"sshgw.scclabs.dev", "sshroutes"}}},
	{name: "fileserver", probes: []kindRef{{"fileserver.scclabs.dev", "fileservers"}}},
	{name: "voltrash", config: true},
	{name: "imgbuild", probes: []kindRef{{"imgbuild.scclabs.dev", "imagebuilds"}}},
	{name: "modeldock", probes: []kindRef{
		{"modeldock.scclabs.dev", "clustermodels"},
		{"modeldock.scclabs.dev", "clustermodelpools"},
		{"modeldock.scclabs.dev", "models"},
	}},
	{name: "metering", probes: []kindRef{
		{"metering.scclabs.dev", "resourceusages"},
		{"metering.scclabs.dev", "resourceusagesummaries"},
		{"metering.scclabs.dev", "resourcemeters"},
	}},
	{name: "training", probes: []kindRef{{"training.scclabs.dev", "traintasks"}}},
	{name: "inference", probes: []kindRef{{"inference.scclabs.dev", "inferencedeployments"}}},
	{name: "datadock", probes: []kindRef{
		{"datadock.scclabs.dev", "clusterdatasets"},
		{"datadock.scclabs.dev", "clusterdatasetpools"},
		{"datadock.scclabs.dev", "datasets"},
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
func (s *Store) Capabilities(ctx context.Context) domain.CapabilitiesResponse {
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

	return domain.CapabilitiesResponse{
		Cluster:  s.cfg.ClusterName,
		Modules:  modules,
		Features: features,
		Defaults: domain.PlatformDefaults{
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

func (s *Store) attachEventHandlers(gvr schema.GroupVersionResource, inf toolscache.SharedIndexInformer) toolscache.ResourceEventHandlerRegistration {
	reg, _ := inf.AddEventHandler(toolscache.ResourceEventHandlerFuncs{
		AddFunc: func(obj any) {
			if u := extractUnstructured(obj); u != nil {
				s.onObjectUpsert(gvr, u)
			}
		},
		UpdateFunc: func(_, newObj any) {
			if u := extractUnstructured(newObj); u != nil {
				s.onObjectUpsert(gvr, u)
			}
		},
		DeleteFunc: func(obj any) {
			if u := extractUnstructured(obj); u != nil {
				s.onObjectDelete(gvr, u)
			}
		},
	})
	return reg
}

func (s *Store) onObjectUpsert(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
	s.idx.upsert(gvr, u)
	switch gvr.Resource {
	case "instancetypes":
		if gvr.Group == "workspace.scclabs.dev" {
			s.parsedMu.Lock()
			s.parsedTypesValid = false
			s.parsedMu.Unlock()
		}
	case "resourcepools":
		if gvr.Group == "workspace.scclabs.dev" {
			s.parsedMu.Lock()
			s.parsedPoolsValid = false
			s.parsedMu.Unlock()
		}
	}
}

func (s *Store) onObjectDelete(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
	s.idx.remove(gvr, u)
	switch gvr.Resource {
	case "instancetypes":
		if gvr.Group == "workspace.scclabs.dev" {
			s.parsedMu.Lock()
			s.parsedTypesValid = false
			s.parsedMu.Unlock()
		}
	case "resourcepools":
		if gvr.Group == "workspace.scclabs.dev" {
			s.parsedMu.Lock()
			s.parsedPoolsValid = false
			s.parsedMu.Unlock()
		}
	}
}

func extractUnstructured(obj any) *unstructured.Unstructured {
	if u, ok := obj.(*unstructured.Unstructured); ok {
		return u
	}
	if tomb, ok := obj.(toolscache.DeletedFinalStateUnknown); ok {
		if u, ok := tomb.Obj.(*unstructured.Unstructured); ok {
			return u
		}
	}
	if tombPtr, ok := obj.(*toolscache.DeletedFinalStateUnknown); ok && tombPtr != nil {
		if u, ok := tombPtr.Obj.(*unstructured.Unstructured); ok {
			return u
		}
	}
	return nil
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
