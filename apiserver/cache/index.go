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

package cache

import (
	"strings"
	"sync"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/pkg/domain"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

type trackedObjState struct {
	ns           string
	podRunning   bool
	activeVolume bool
}

type workspaceRecord struct {
	name                string
	namespace           string
	explicitNamespace   bool
	suspended           bool
	holdAndDrain        bool
	deleting            bool
	hasResourcePoolSpec bool
	resourcePools       []string
	storagePools        []string
	harborProject       string
}

type nsOwnerKey struct {
	ns        string
	kindLower string
	name      string
}

type childNode struct {
	kindLower string
	name      string
}

type nsLabelKey struct {
	ns  string
	key string
	val string
}

type podGraphEntry struct {
	owners []nsOwnerKey
	labels []nsLabelKey
}

// secondaryIndex maintains event-driven O(1) counters, Workspace governance
// maps, and forward ownerReference adjacency lists so steady-state reads run
// with zero linear scans and zero allocations.
type secondaryIndex struct {
	mu sync.RWMutex

	// Per-GVR idempotent object state & O(1) counts.
	objsByGVR    map[schema.GroupVersionResource]map[string]trackedObjState
	totalByGVR   map[schema.GroupVersionResource]int
	nsCountByGVR map[schema.GroupVersionResource]map[string]int

	// Pod running counts (total uses totalByGVR[GVRPods] / nsCountByGVR[GVRPods]).
	podRunningAll  int
	podRunningByNS map[string]int

	// Active user PVC counts.
	activeVolAll  int
	activeVolByNS map[string]int

	// Workspace O(1) indexes.
	wsByName       map[string]workspaceRecord
	wsExplicitByNS map[string]string

	// Forward ownerReference adjacency index for 8-hop Pod topology resolution.
	ctrlOwnersBySelf map[nsOwnerKey][]nsOwnerKey
	childrenByOwner  map[nsOwnerKey]map[childNode]struct{}
	podGraphByKey    map[string]podGraphEntry
	podsByOwner      map[nsOwnerKey]map[string]struct{}
	podsByLabel      map[nsLabelKey]map[string]struct{}
}

func newSecondaryIndex() *secondaryIndex {
	return &secondaryIndex{
		objsByGVR:        map[schema.GroupVersionResource]map[string]trackedObjState{},
		totalByGVR:       map[schema.GroupVersionResource]int{},
		nsCountByGVR:     map[schema.GroupVersionResource]map[string]int{},
		podRunningByNS:   map[string]int{},
		activeVolByNS:    map[string]int{},
		wsByName:         map[string]workspaceRecord{},
		wsExplicitByNS:   map[string]string{},
		ctrlOwnersBySelf: map[nsOwnerKey][]nsOwnerKey{},
		childrenByOwner:  map[nsOwnerKey]map[childNode]struct{}{},
		podGraphByKey:    map[string]podGraphEntry{},
		podsByOwner:      map[nsOwnerKey]map[string]struct{}{},
		podsByLabel:      map[nsLabelKey]map[string]struct{}{},
	}
}

func objIndexKey(ns, name string) string {
	if ns == "" {
		return name
	}
	return ns + "/" + name
}

func (idx *secondaryIndex) upsert(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
	if u == nil {
		return
	}
	ns := u.GetNamespace()
	name := u.GetName()
	if name == "" {
		return
	}
	key := objIndexKey(ns, name)
	nextState := trackedObjState{
		ns:           ns,
		podRunning:   gvr == GVRPods && isRunningPod(u),
		activeVolume: gvr == GVRPVCs && isActiveUserVolume(u),
	}

	idx.mu.Lock()
	defer idx.mu.Unlock()

	gvrMap := idx.objsByGVR[gvr]
	if gvrMap == nil {
		gvrMap = map[string]trackedObjState{}
		idx.objsByGVR[gvr] = gvrMap
	}
	prev, existed := gvrMap[key]
	if !existed {
		idx.totalByGVR[gvr]++
		if ns != "" {
			nsMap := idx.nsCountByGVR[gvr]
			if nsMap == nil {
				nsMap = map[string]int{}
				idx.nsCountByGVR[gvr] = nsMap
			}
			nsMap[ns]++
		}
	}
	gvrMap[key] = nextState

	if gvr == GVRPods {
		if existed && prev.podRunning {
			idx.podRunningAll--
			idx.podRunningByNS[prev.ns]--
		}
		if nextState.podRunning {
			idx.podRunningAll++
			idx.podRunningByNS[ns]++
		}
		idx.upsertPodGraphLocked(ns, name, u)
		return
	}

	if gvr == GVRPVCs {
		if existed && prev.activeVolume {
			idx.activeVolAll--
			idx.activeVolByNS[prev.ns]--
		}
		if nextState.activeVolume {
			idx.activeVolAll++
			idx.activeVolByNS[ns]++
		}
		return
	}

	if gvr.Group == "workspace.scclabs.dev" && gvr.Resource == "workspaces" {
		idx.upsertWorkspaceLocked(u)
		return
	}

	if isIntermediateControllerGVR(gvr) {
		idx.upsertControllerGraphLocked(ns, u)
	}
}

func (idx *secondaryIndex) remove(gvr schema.GroupVersionResource, u *unstructured.Unstructured) {
	if u == nil {
		return
	}
	ns := u.GetNamespace()
	name := u.GetName()
	if name == "" {
		return
	}
	key := objIndexKey(ns, name)

	idx.mu.Lock()
	defer idx.mu.Unlock()

	gvrMap := idx.objsByGVR[gvr]
	if gvrMap != nil {
		if prev, existed := gvrMap[key]; existed {
			delete(gvrMap, key)
			idx.totalByGVR[gvr]--
			if prev.ns != "" {
				if nsMap := idx.nsCountByGVR[gvr]; nsMap != nil {
					nsMap[prev.ns]--
					if nsMap[prev.ns] <= 0 {
						delete(nsMap, prev.ns)
					}
				}
			}
			if gvr == GVRPods && prev.podRunning {
				idx.podRunningAll--
				idx.podRunningByNS[prev.ns]--
				if idx.podRunningByNS[prev.ns] <= 0 {
					delete(idx.podRunningByNS, prev.ns)
				}
			}
			if gvr == GVRPVCs && prev.activeVolume {
				idx.activeVolAll--
				idx.activeVolByNS[prev.ns]--
				if idx.activeVolByNS[prev.ns] <= 0 {
					delete(idx.activeVolByNS, prev.ns)
				}
			}
		}
	}

	if gvr == GVRPods {
		idx.removePodGraphLocked(ns, name)
		return
	}
	if gvr.Group == "workspace.scclabs.dev" && gvr.Resource == "workspaces" {
		idx.removeWorkspaceLocked(name)
		return
	}
	if isIntermediateControllerGVR(gvr) {
		idx.removeControllerGraphLocked(ns, strings.ToLower(u.GetKind()), name)
	}
}

func (idx *secondaryIndex) countGVR(gvr schema.GroupVersionResource, ns string) int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if ns == "" {
		return idx.totalByGVR[gvr]
	}
	if nsMap := idx.nsCountByGVR[gvr]; nsMap != nil {
		return nsMap[ns]
	}
	return 0
}

func (idx *secondaryIndex) podCounts(ns string) (running, total int) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if ns == "" {
		return idx.podRunningAll, idx.totalByGVR[GVRPods]
	}
	if nsMap := idx.nsCountByGVR[GVRPods]; nsMap != nil {
		total = nsMap[ns]
	}
	return idx.podRunningByNS[ns], total
}

func (idx *secondaryIndex) activeVolumeCount(ns string) int {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if ns == "" {
		return idx.activeVolAll
	}
	return idx.activeVolByNS[ns]
}

func (idx *secondaryIndex) upsertWorkspaceLocked(u *unstructured.Unstructured) {
	name := u.GetName()
	if prev, ok := idx.wsByName[name]; ok && prev.explicitNamespace && idx.wsExplicitByNS[prev.namespace] == name {
		delete(idx.wsExplicitByNS, prev.namespace)
	}
	statusNS := extractStringField(u.Object, "status", "namespace")
	specNS := extractStringField(u.Object, "spec", "namespace")
	explicit := statusNS != "" || specNS != ""
	targetNS := firstNonEmpty(statusNS, specNS, name)

	specMap, _ := u.Object["spec"].(map[string]any)
	_, hasResPools := specMap["resourcePools"]
	var resPools []string
	if hasResPools {
		resPools = extractStringSlice(specMap, "resourcePools")
	}
	storagePools := extractStringSlice(u.Object, "spec", "storagePools")

	suspended := extractBoolField(u.Object, "spec", "suspend") ||
		extractBoolField(u.Object, "spec", "suspended") ||
		extractBoolField(u.Object, "status", "suspended") ||
		extractBoolField(u.Object, "spec", "suspension", "suspended") ||
		strings.EqualFold(extractStringField(u.Object, "metadata", "annotations", wellknown.WorkspaceSuspendedAnnotation), "true") ||
		strings.EqualFold(extractStringField(u.Object, "metadata", "annotations", wellknown.WorkspaceAccessFrozenAnnotation), "true")
	holdAndDrain := extractBoolField(u.Object, "spec", "holdAndDrain") ||
		(suspended && strings.EqualFold(extractStringField(u.Object, "spec", "suspendPolicy"), "HoldAndDrain")) ||
		strings.EqualFold(extractStringField(u.Object, "spec", "suspension", "policy"), "HoldAndDrain")
	deleting := extractStringField(u.Object, "metadata", "deletionTimestamp") != ""

	harborProj := firstNonEmpty(
		extractStringField(u.Object, "status", "registry", "project"),
		extractStringField(u.Object, "status", "harbor", "projectName"),
		extractStringField(u.Object, "spec", "registry", "project"),
		extractStringField(u.Object, "spec", "harbor", "projectName"),
	)

	rec := workspaceRecord{
		name:                name,
		namespace:           targetNS,
		explicitNamespace:   explicit,
		suspended:           suspended,
		holdAndDrain:        holdAndDrain,
		deleting:            deleting,
		hasResourcePoolSpec: hasResPools,
		resourcePools:       resPools,
		storagePools:        storagePools,
		harborProject:       harborProj,
	}
	idx.wsByName[name] = rec
	if explicit && targetNS != "" {
		idx.wsExplicitByNS[targetNS] = name
	}
}

func (idx *secondaryIndex) removeWorkspaceLocked(name string) {
	if prev, ok := idx.wsByName[name]; ok {
		if prev.explicitNamespace && idx.wsExplicitByNS[prev.namespace] == name {
			delete(idx.wsExplicitByNS, prev.namespace)
		}
		delete(idx.wsByName, name)
	}
}

func (idx *secondaryIndex) workspaceByName(name string) (workspaceRecord, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	rec, ok := idx.wsByName[name]
	return rec, ok
}

func (idx *secondaryIndex) workspaceByNamespace(ns string) (workspaceRecord, bool) {
	idx.mu.RLock()
	defer idx.mu.RUnlock()
	if wsName, ok := idx.wsExplicitByNS[ns]; ok {
		if rec, found := idx.wsByName[wsName]; found {
			return rec, true
		}
	}
	if rec, ok := idx.wsByName[ns]; ok && !rec.explicitNamespace {
		return rec, true
	}
	return workspaceRecord{}, false
}

func isIntermediateControllerGVR(gvr schema.GroupVersionResource) bool {
	switch gvr.Group {
	case "apps", "batch", "trainer.kubeflow.org", "jobset.x-k8s.io", "leaderworkerset.x-k8s.io":
		return true
	default:
		return false
	}
}

func (idx *secondaryIndex) upsertControllerGraphLocked(ns string, u *unstructured.Unstructured) {
	if ns == "" || u == nil {
		return
	}
	kindLower := strings.ToLower(u.GetKind())
	name := u.GetName()
	if kindLower == "" || name == "" {
		return
	}
	idx.removeControllerGraphLocked(ns, kindLower, name)

	parents := extractOwnerKeys(ns, u.Object)
	if len(parents) == 0 {
		return
	}
	self := nsOwnerKey{ns: ns, kindLower: kindLower, name: name}
	child := childNode{kindLower: kindLower, name: name}
	idx.ctrlOwnersBySelf[self] = parents
	for _, p := range parents {
		set := idx.childrenByOwner[p]
		if set == nil {
			set = map[childNode]struct{}{}
			idx.childrenByOwner[p] = set
		}
		set[child] = struct{}{}
	}
}

func (idx *secondaryIndex) removeControllerGraphLocked(ns, kindLower, name string) {
	if ns == "" || kindLower == "" || name == "" {
		return
	}
	self := nsOwnerKey{ns: ns, kindLower: kindLower, name: name}
	parents, ok := idx.ctrlOwnersBySelf[self]
	if !ok {
		return
	}
	child := childNode{kindLower: kindLower, name: name}
	for _, p := range parents {
		if set := idx.childrenByOwner[p]; set != nil {
			delete(set, child)
			if len(set) == 0 {
				delete(idx.childrenByOwner, p)
			}
		}
	}
	delete(idx.ctrlOwnersBySelf, self)
}

var indexedPodWorkloadLabels = []string{
	wellknown.LabelDevBoxName,
	wellknown.LabelInferenceDeployment,
	wellknown.LabelPodJob,
	wellknown.LabelPodService,
	"trainer.kubeflow.org/trainjob-name",
	"jobset.sigs.k8s.io/jobset-name",
	"leaderworkerset.sigs.k8s.io/name",
}

func (idx *secondaryIndex) upsertPodGraphLocked(ns, podName string, u *unstructured.Unstructured) {
	if ns == "" || podName == "" {
		return
	}
	idx.removePodGraphLocked(ns, podName)

	owners := extractOwnerKeys(ns, u.Object)
	var lblKeys []nsLabelKey
	if meta, ok := u.Object["metadata"].(map[string]any); ok {
		if rawLbls, ok := meta["labels"].(map[string]any); ok && len(rawLbls) > 0 {
			for _, lk := range indexedPodWorkloadLabels {
				if v, ok := rawLbls[lk].(string); ok && v != "" {
					lblKeys = append(lblKeys, nsLabelKey{ns: ns, key: lk, val: v})
				}
			}
			for k, rawV := range rawLbls {
				if strings.HasSuffix(k, ".scclabs.dev/") || !strings.Contains(k, ".scclabs.dev/") {
					continue
				}
				if k == wellknown.LabelDevBoxName || k == wellknown.LabelInferenceDeployment ||
					k == wellknown.LabelPodJob || k == wellknown.LabelPodService {
					continue
				}
				if v, ok := rawV.(string); ok && v != "" {
					lblKeys = append(lblKeys, nsLabelKey{ns: ns, key: k, val: v})
				}
			}
		}
	}

	if len(owners) == 0 && len(lblKeys) == 0 {
		return
	}
	pkey := objIndexKey(ns, podName)
	idx.podGraphByKey[pkey] = podGraphEntry{owners: owners, labels: lblKeys}
	for _, ow := range owners {
		set := idx.podsByOwner[ow]
		if set == nil {
			set = map[string]struct{}{}
			idx.podsByOwner[ow] = set
		}
		set[podName] = struct{}{}
	}
	for _, lk := range lblKeys {
		set := idx.podsByLabel[lk]
		if set == nil {
			set = map[string]struct{}{}
			idx.podsByLabel[lk] = set
		}
		set[podName] = struct{}{}
	}
}

func (idx *secondaryIndex) removePodGraphLocked(ns, podName string) {
	pkey := objIndexKey(ns, podName)
	prev, ok := idx.podGraphByKey[pkey]
	if !ok {
		return
	}
	for _, ow := range prev.owners {
		if set := idx.podsByOwner[ow]; set != nil {
			delete(set, podName)
			if len(set) == 0 {
				delete(idx.podsByOwner, ow)
			}
		}
	}
	for _, lk := range prev.labels {
		if set := idx.podsByLabel[lk]; set != nil {
			delete(set, podName)
			if len(set) == 0 {
				delete(idx.podsByLabel, lk)
			}
		}
	}
	delete(idx.podGraphByKey, pkey)
}

func (idx *secondaryIndex) resolveOwnedPodNames(ns string, kind *domain.Kind, name string) (ownedPods, labeledPods []string) {
	kindLower := ""
	if kind != nil {
		kindLower = strings.ToLower(kind.Kind)
	}

	idx.mu.RLock()
	defer idx.mu.RUnlock()

	if kindLower != "" && name != "" {
		type bfsItem struct {
			key   nsOwnerKey
			depth int
		}
		root := nsOwnerKey{ns: ns, kindLower: kindLower, name: name}
		queue := []bfsItem{{key: root, depth: 0}}
		visited := map[nsOwnerKey]bool{root: true}
		seenPods := map[string]bool{}

		for len(queue) > 0 {
			cur := queue[0]
			queue = queue[1:]
			for podName := range idx.podsByOwner[cur.key] {
				if !seenPods[podName] {
					seenPods[podName] = true
					ownedPods = append(ownedPods, podName)
				}
			}
			if cur.depth >= maxOwnerHops {
				continue
			}
			for child := range idx.childrenByOwner[cur.key] {
				ck := nsOwnerKey{ns: ns, kindLower: child.kindLower, name: child.name}
				if !visited[ck] {
					visited[ck] = true
					queue = append(queue, bfsItem{key: ck, depth: cur.depth + 1})
				}
			}
		}

		for _, lk := range candidateLabelKeysForKind(kind) {
			for podName := range idx.podsByLabel[nsLabelKey{ns: ns, key: lk, val: name}] {
				if !seenPods[podName] {
					seenPods[podName] = true
					labeledPods = append(labeledPods, podName)
				}
			}
		}
	}
	return ownedPods, labeledPods
}

func extractOwnerKeys(ns string, obj map[string]any) []nsOwnerKey {
	meta, _ := obj["metadata"].(map[string]any)
	rawRefs, _ := meta["ownerReferences"].([]any)
	if len(rawRefs) == 0 {
		return nil
	}
	out := make([]nsOwnerKey, 0, len(rawRefs))
	for _, r := range rawRefs {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		k, _ := rm["kind"].(string)
		n, _ := rm["name"].(string)
		if k != "" && n != "" {
			out = append(out, nsOwnerKey{ns: ns, kindLower: strings.ToLower(k), name: n})
		}
	}
	return out
}

func isRunningPod(u *unstructured.Unstructured) bool {
	if u == nil {
		return false
	}
	if extractStringField(u.Object, "metadata", "deletionTimestamp") != "" {
		return false
	}
	return extractStringField(u.Object, "status", "phase") == "Running"
}

func isActiveUserVolume(u *unstructured.Unstructured) bool {
	return u != nil && !domain.IsTrashedPVC(u) && !domain.IsInternalOrSystemPVC(u)
}

func extractStringField(obj map[string]any, fields ...string) string {
	cur := any(obj)
	for _, f := range fields {
		m, ok := cur.(map[string]any)
		if !ok {
			return ""
		}
		cur, ok = m[f]
		if !ok {
			return ""
		}
	}
	s, _ := cur.(string)
	return s
}

func extractBoolField(obj map[string]any, fields ...string) bool {
	cur := any(obj)
	for _, f := range fields {
		m, ok := cur.(map[string]any)
		if !ok {
			return false
		}
		cur, ok = m[f]
		if !ok {
			return false
		}
	}
	b, _ := cur.(bool)
	return b
}

func borrowStringMap(obj map[string]any, fields ...string) map[string]string {
	cur := any(obj)
	for _, f := range fields {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[f]
		if !ok {
			return nil
		}
	}
	raw, ok := cur.(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, v := range raw {
		if s, ok := v.(string); ok {
			out[k] = s
		}
	}
	return out
}

func extractStringSlice(obj map[string]any, fields ...string) []string {
	cur := any(obj)
	for _, f := range fields {
		m, ok := cur.(map[string]any)
		if !ok {
			return nil
		}
		cur, ok = m[f]
		if !ok {
			return nil
		}
	}
	switch list := cur.(type) {
	case []string:
		return append([]string(nil), list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	default:
		return nil
	}
}
