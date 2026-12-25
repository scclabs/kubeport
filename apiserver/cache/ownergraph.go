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
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/informers"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const maxOwnerHops = 8

type ownerKey struct {
	kind string
	name string
}

// ResolveTargetPod finds one Pod associated with a higher-level workload in ns
// via N-hop ownerReferences traversal and domain-qualified workload labels.
func (s *Store) ResolveTargetPod(
	ctx context.Context,
	cs kubernetes.Interface,
	kind *domain.Kind,
	name, ns, explicitPod, role string,
	rank, replica *int32,
	requireRunning bool,
) (*corev1.Pod, error) {
	return s.ResolveTargetPodWithUID(ctx, cs, kind, name, ns, "", explicitPod, role, rank, replica, requireRunning)
}

// ResolveTargetPodWithUID resolves one Pod owned by (kind, name, targetUID),
// verifying UID equality on 1-hop ownerReferences when targetUID is non-empty.
func (s *Store) ResolveTargetPodWithUID(
	ctx context.Context,
	cs kubernetes.Interface,
	kind *domain.Kind,
	name, ns string,
	targetUID types.UID,
	explicitPod, role string,
	rank, replica *int32,
	requireRunning bool,
) (*corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("namespace is required", "use /v1/namespaces/{namespace}/...")
	}
	if kind != nil && kind.Group == "" && kind.Kind == "Pod" {
		return nil, api.Forbidden("bare Pod targeting is disabled", "use workload :logs, :exec, or :diagnose endpoints")
	}

	pods, err := s.ResolveWorkloadPodsWithUID(ctx, cs, kind, name, ns, targetUID)
	if err != nil {
		return nil, err
	}

	candidates := make([]corev1.Pod, 0, len(pods))
	for i := range pods {
		pod := &pods[i]
		if explicitPod != "" && pod.Name != explicitPod {
			continue
		}
		if role != "" && !PodMatchesRole(pod, role) {
			continue
		}
		if rank != nil && !PodMatchesRank(pod, *rank) {
			continue
		}
		if replica != nil && !PodMatchesReplica(pod, *replica) {
			continue
		}
		candidates = append(candidates, *pod)
	}

	if len(candidates) == 0 {
		kindLabel := "Resource"
		if kind != nil && kind.Kind != "" {
			kindLabel = kind.Kind
		}
		return nil, &api.Error{
			Status:  http.StatusNotFound,
			Code:    "POD_NOT_FOUND",
			Message: fmt.Sprintf("no pod found for %s %s in namespace %s", kindLabel, name, ns),
			Hint:    "wait for the workload pod to be created, or pass ?pod=<pod-name>",
		}
	}

	for i := range candidates {
		if candidates[i].Status.Phase == corev1.PodRunning {
			return &candidates[i], nil
		}
	}
	if requireRunning {
		kindLabel := "Resource"
		if kind != nil && kind.Kind != "" {
			kindLabel = kind.Kind
		}
		return nil, &api.Error{
			Status:  http.StatusConflict,
			Code:    "POD_NOT_RUNNING",
			Message: fmt.Sprintf("pod %s for %s %s is %s, not Running", candidates[0].Name, kindLabel, name, candidates[0].Status.Phase),
		}
	}
	return &candidates[0], nil
}

// ResolveWorkloadPods returns every Pod in ns owned (up to 8 hops) by or
// carrying an authoritative domain-qualified label for kind/name.
func (s *Store) ResolveWorkloadPods(
	ctx context.Context,
	cs kubernetes.Interface,
	kind *domain.Kind,
	name, ns string,
) ([]corev1.Pod, error) {
	return s.ResolveWorkloadPodsWithUID(ctx, cs, kind, name, ns, "")
}

// ResolveWorkloadPodsWithUID resolves all Pods in ns belonging to kind/name,
// using the O(K_owned) incremental forward adjacency index when informers are
// synced and falling back to bounded dynamic/clientset traversal otherwise.
func (s *Store) ResolveWorkloadPodsWithUID(
	ctx context.Context,
	cs kubernetes.Interface,
	kind *domain.Kind,
	name, ns string,
	targetUID types.UID,
) ([]corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("namespace is required", "use /v1/namespaces/{namespace}/...")
	}
	if kind != nil && kind.Group == "" && kind.Kind == "Pod" {
		return nil, api.Forbidden("bare Pod targeting is disabled", "")
	}

	kindName := ""
	if kind != nil {
		kindName = kind.Kind
	}

	// Fast O(K_owned) path when Pod & controller informers have synced.
	if podsInf, ok := s.fastGraphInformersSynced(); ok {
		ownedNames, labeledNames := s.idx.resolveOwnedPodNames(ns, kind, name)
		if len(ownedNames) == 0 && len(labeledNames) == 0 {
			return nil, nil
		}
		nsLister := podsInf.Lister().ByNamespace(ns)
		matched := make([]corev1.Pod, 0, len(ownedNames)+len(labeledNames))
		for _, podName := range ownedNames {
			raw, err := nsLister.Get(podName)
			if err != nil {
				continue
			}
			u, ok := raw.(*unstructured.Unstructured)
			if !ok || u == nil {
				continue
			}
			if targetUID != "" && !matchesDirectUIDWhenSameKind(u, kindName, name, targetUID) {
				continue
			}
			if p := fastToCorePod(u); p != nil {
				matched = append(matched, *p)
			}
		}
		for _, podName := range labeledNames {
			raw, err := nsLister.Get(podName)
			if err != nil {
				continue
			}
			u, ok := raw.(*unstructured.Unstructured)
			if !ok || u == nil {
				continue
			}
			// S-02 defense-in-depth: never hijack a Pod via labels if its
			// ownerReferences point to a conflicting *.scclabs.dev resource.
			if hasConflictingCustomOwner(u.Object, kindName, name) {
				continue
			}
			if p := fastToCorePod(u); p != nil {
				matched = append(matched, *p)
			}
		}
		sort.Slice(matched, func(i, j int) bool { return matched[i].Name < matched[j].Name })
		return matched, nil
	}

	// Fallback path when background informers have not started or are still syncing.
	ownerRefs := s.collectOwnerIndex(ctx, cs, ns)

	if s != nil && s.cfg.Dynamic != nil {
		matched := make([]corev1.Pod, 0, 4)
		err := s.ForEach(ctx, GVRPods, ns, func(u *unstructured.Unstructured) bool {
			owned := unstructuredOwnedByTarget(u, ownerRefs, kindName, name, targetUID)
			labeled := !owned && !hasConflictingCustomOwner(u.Object, kindName, name) && podMatchesUnstructuredLabels(u.Object, kind, name)
			if owned || labeled {
				if p := fastToCorePod(u); p != nil {
					matched = append(matched, *p)
				}
			}
			return true
		})
		if err == nil {
			return matched, nil
		}
	}

	if cs != nil {
		matched := make([]corev1.Pod, 0, 4)
		var cont string
		for {
			podList, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{Limit: 500, Continue: cont})
			if err != nil {
				return nil, err
			}
			for i := range podList.Items {
				pod := &podList.Items[i]
				owned := podOwnedByTarget(pod.OwnerReferences, ownerRefs, kindName, name, targetUID)
				labeled := !owned && !hasConflictingPodOwner(pod.OwnerReferences, kindName, name) && podMatchesLabelsMap(pod.Labels, kind, name)
				if owned || labeled {
					matched = append(matched, *pod)
				}
			}
			cont = podList.Continue
			if cont == "" {
				break
			}
		}
		return matched, nil
	}
	return nil, nil
}

func (s *Store) fastGraphInformersSynced() (informers.GenericInformer, bool) {
	if s == nil {
		return nil, false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	if s.factory == nil {
		return nil, false
	}
	pInf := s.informers[GVRPods]
	pReg := s.handlerRegs[GVRPods]
	if pInf == nil || !pInf.Informer().HasSynced() || (pReg != nil && !pReg.HasSynced()) {
		return nil, false
	}
	for _, gvr := range []schema.GroupVersionResource{GVRReplicaSets, GVRStatefulSets, GVRDeployments, GVRJobs} {
		inf := s.informers[gvr]
		reg := s.handlerRegs[gvr]
		if inf == nil || !inf.Informer().HasSynced() || (reg != nil && !reg.HasSynced()) {
			return nil, false
		}
	}
	for gvr, inf := range s.informers {
		if isIntermediateControllerGVR(gvr) {
			reg := s.handlerRegs[gvr]
			if !inf.Informer().HasSynced() || (reg != nil && !reg.HasSynced()) {
				return nil, false
			}
		}
	}
	return pInf, true
}

func (s *Store) collectOwnerIndex(ctx context.Context, cs kubernetes.Interface, ns string) map[ownerKey][]metav1.OwnerReference {
	idx := map[ownerKey][]metav1.OwnerReference{}

	if s != nil && s.cfg.Dynamic != nil {
		gvrs := []struct {
			kind    string
			gvr     schema.GroupVersionResource
			require bool
			group   string
			plural  string
		}{
			{kind: "ReplicaSet", gvr: GVRReplicaSets},
			{kind: "StatefulSet", gvr: GVRStatefulSets},
			{kind: "Deployment", gvr: GVRDeployments},
			{kind: "Job", gvr: GVRJobs},
			{kind: "TrainJob", group: "trainer.kubeflow.org", plural: "trainjobs", require: true, gvr: s.ResolveGVR("trainer.kubeflow.org", "trainjobs", schema.GroupVersionResource{Group: "trainer.kubeflow.org", Version: "v1alpha1", Resource: "trainjobs"})},
			{kind: "JobSet", group: "jobset.x-k8s.io", plural: "jobsets", require: true, gvr: s.ResolveGVR("jobset.x-k8s.io", "jobsets", schema.GroupVersionResource{Group: "jobset.x-k8s.io", Version: "v1alpha2", Resource: "jobsets"})},
			{kind: "LeaderWorkerSet", group: "leaderworkerset.x-k8s.io", plural: "leaderworkersets", require: true, gvr: s.ResolveGVR("leaderworkerset.x-k8s.io", "leaderworkersets", schema.GroupVersionResource{Group: "leaderworkerset.x-k8s.io", Version: "v1", Resource: "leaderworkersets"})},
		}
		allSynced := true
		anySucceeded := false
		for _, entry := range gvrs {
			if entry.require && s.cfg.Kinds != nil && !s.HasKind(entry.group, entry.plural) {
				continue
			}
			if _, synced := s.informerSynced(entry.gvr); !synced {
				allSynced = false
			}
			if err := s.ForEach(ctx, entry.gvr, ns, func(u *unstructured.Unstructured) bool {
				refs := u.GetOwnerReferences()
				if len(refs) > 0 {
					k := ownerKey{kind: entry.kind, name: u.GetName()}
					idx[k] = append(idx[k], refs...)
				}
				return true
			}); err == nil {
				anySucceeded = true
			}
		}
		// Never fall back to live typed List calls when dynamic/informer reads
		// succeeded (fixing the len(idx)==0 live-API stampede on controller-less namespaces).
		if allSynced || anySucceeded || cs == nil {
			return idx
		}
	}

	if cs != nil {
		if rsList, err := cs.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
			for i := range rsList.Items {
				k := ownerKey{kind: "ReplicaSet", name: rsList.Items[i].Name}
				idx[k] = rsList.Items[i].OwnerReferences
			}
		}
		if stsList, err := cs.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
			for i := range stsList.Items {
				k := ownerKey{kind: "StatefulSet", name: stsList.Items[i].Name}
				idx[k] = stsList.Items[i].OwnerReferences
			}
		}
		if depList, err := cs.AppsV1().Deployments(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
			for i := range depList.Items {
				k := ownerKey{kind: "Deployment", name: depList.Items[i].Name}
				idx[k] = depList.Items[i].OwnerReferences
			}
		}
		if jobList, err := cs.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
			for i := range jobList.Items {
				k := ownerKey{kind: "Job", name: jobList.Items[i].Name}
				idx[k] = jobList.Items[i].OwnerReferences
			}
		}
	}
	return idx
}

func matchesDirectUIDWhenSameKind(u *unstructured.Unstructured, targetKind, targetName string, targetUID types.UID) bool {
	if targetUID == "" || u == nil {
		return true
	}
	meta, _ := u.Object["metadata"].(map[string]any)
	rawRefs, _ := meta["ownerReferences"].([]any)
	for _, r := range rawRefs {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		k, _ := rm["kind"].(string)
		n, _ := rm["name"].(string)
		uid, _ := rm["uid"].(string)
		if strings.EqualFold(k, targetKind) && n == targetName && uid != "" && types.UID(uid) != targetUID {
			return false
		}
	}
	return true
}

func hasConflictingCustomOwner(obj map[string]any, targetKind, targetName string) bool {
	meta, _ := obj["metadata"].(map[string]any)
	rawRefs, _ := meta["ownerReferences"].([]any)
	for _, r := range rawRefs {
		rm, ok := r.(map[string]any)
		if !ok {
			continue
		}
		apiVer, _ := rm["apiVersion"].(string)
		k, _ := rm["kind"].(string)
		n, _ := rm["name"].(string)
		if strings.Contains(apiVer, ".scclabs.dev/") && (!strings.EqualFold(k, targetKind) || n != targetName) {
			return true
		}
	}
	return false
}

func hasConflictingPodOwner(refs []metav1.OwnerReference, targetKind, targetName string) bool {
	for _, ref := range refs {
		if strings.Contains(ref.APIVersion, ".scclabs.dev/") && (!strings.EqualFold(ref.Kind, targetKind) || ref.Name != targetName) {
			return true
		}
	}
	return false
}

func unstructuredOwnedByTarget(
	u *unstructured.Unstructured,
	ownerIdx map[ownerKey][]metav1.OwnerReference,
	targetKind, targetName string,
	targetUID types.UID,
) bool {
	if u == nil || targetKind == "" || targetName == "" {
		return false
	}
	meta, _ := u.Object["metadata"].(map[string]any)
	rawRefs, _ := meta["ownerReferences"].([]any)
	if len(rawRefs) == 0 {
		return false
	}
	if len(rawRefs) == 1 {
		rm, ok := rawRefs[0].(map[string]any)
		if !ok {
			return false
		}
		k, _ := rm["kind"].(string)
		n, _ := rm["name"].(string)
		uid, _ := rm["uid"].(string)
		if strings.EqualFold(k, targetKind) && n == targetName {
			return targetUID == "" || uid == "" || types.UID(uid) == targetUID
		}
		parents := ownerIdx[ownerKey{kind: k, name: n}]
		if len(parents) == 0 {
			return false
		}
		return podOwnedByTarget(parents, ownerIdx, targetKind, targetName, targetUID)
	}
	return podOwnedByTarget(u.GetOwnerReferences(), ownerIdx, targetKind, targetName, targetUID)
}

func podOwnedByTarget(
	direct []metav1.OwnerReference,
	ownerIdx map[ownerKey][]metav1.OwnerReference,
	targetKind, targetName string,
	targetUID types.UID,
) bool {
	if targetKind == "" || targetName == "" || len(direct) == 0 {
		return false
	}
	for _, ref := range direct {
		if strings.EqualFold(ref.Kind, targetKind) && ref.Name == targetName {
			if targetUID != "" && ref.UID != "" && ref.UID != targetUID {
				return false
			}
			return true
		}
	}
	if len(ownerIdx) == 0 {
		return false
	}
	type node struct {
		ref   metav1.OwnerReference
		depth int
	}
	queue := make([]node, 0, len(direct)*2)
	for _, ref := range direct {
		queue = append(queue, node{ref: ref, depth: 1})
	}
	visited := make(map[ownerKey]bool, len(direct)*2)

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if strings.EqualFold(cur.ref.Kind, targetKind) && cur.ref.Name == targetName {
			if targetUID != "" && cur.ref.UID != "" && cur.ref.UID != targetUID {
				continue
			}
			return true
		}
		if cur.depth >= maxOwnerHops {
			continue
		}
		key := ownerKey{kind: cur.ref.Kind, name: cur.ref.Name}
		if visited[key] {
			continue
		}
		visited[key] = true
		for _, parent := range ownerIdx[key] {
			queue = append(queue, node{ref: parent, depth: cur.depth + 1})
		}
	}
	return false
}

// candidateLabelKeysForKind returns ONLY domain-qualified workload selector keys
// valid for kind. Generic app.kubernetes.io/name and app.kubernetes.io/instance
// labels are strictly excluded to prevent cross-kind Pod hijacking (S-02).
func candidateLabelKeysForKind(kind *domain.Kind) []string {
	if kind == nil {
		return []string{wellknown.LabelPodJob, wellknown.LabelPodService}
	}
	switch kind.Kind {
	case "DevBox":
		return []string{wellknown.LabelDevBoxName, "devbox.scclabs.dev/devbox"}
	case "InferenceDeployment":
		return []string{wellknown.LabelInferenceDeployment, "leaderworkerset.sigs.k8s.io/name", wellknown.LabelPodService}
	case "TrainTask":
		return []string{"training.scclabs.dev/traintask", "trainer.kubeflow.org/trainjob-name", "jobset.sigs.k8s.io/jobset-name", wellknown.LabelPodJob}
	case "ImageBuild":
		return []string{"imgbuild.scclabs.dev/imagebuild", wellknown.LabelPodJob}
	default:
		if kind.Group != "" && kind.Name != "" {
			return []string{kind.Group + "/" + kind.Name}
		}
		return nil
	}
}

func podMatchesUnstructuredLabels(obj map[string]any, kind *domain.Kind, name string) bool {
	meta, _ := obj["metadata"].(map[string]any)
	rawLabels, _ := meta["labels"].(map[string]any)
	if len(rawLabels) == 0 {
		return false
	}
	for _, k := range candidateLabelKeysForKind(kind) {
		if v, _ := rawLabels[k].(string); v == name {
			return true
		}
	}
	return false
}

func podMatchesLabelsMap(lbls map[string]string, kind *domain.Kind, name string) bool {
	if len(lbls) == 0 {
		return false
	}
	for _, k := range candidateLabelKeysForKind(kind) {
		if lbls[k] == name {
			return true
		}
	}
	return false
}

// PodMatchesRole reports whether pod matches a role filter.
func PodMatchesRole(pod *corev1.Pod, role string) bool {
	for _, k := range []string{
		wellknown.LabelPodRole,
		"role",
		"app.kubernetes.io/component",
		"jobset.sigs.k8s.io/replicatedjob-name",
		wellknown.LabelInferenceRole,
		"trainer.kubeflow.org/job-name",
	} {
		if strings.EqualFold(pod.Labels[k], role) {
			return true
		}
	}
	return false
}

// PodMatchesRank reports whether pod matches a numeric worker rank.
func PodMatchesRank(pod *corev1.Pod, rank int32) bool {
	want := strconv.Itoa(int(rank))
	for _, k := range []string{
		wellknown.LabelPodRank,
		"batch.kubernetes.io/job-completion-index",
		"leaderworkerset.sigs.k8s.io/worker-index",
		"apps.kubernetes.io/pod-index",
	} {
		if pod.Labels[k] == want {
			return true
		}
	}
	return strings.HasSuffix(pod.Name, "-"+want)
}

// PodMatchesReplica reports whether pod matches a numeric replica index.
func PodMatchesReplica(pod *corev1.Pod, replica int32) bool {
	want := strconv.Itoa(int(replica))
	for _, k := range []string{
		wellknown.LabelPodReplica,
		"leaderworkerset.sigs.k8s.io/group-index",
		"jobset.sigs.k8s.io/job-index",
		"apps.kubernetes.io/pod-index",
	} {
		if pod.Labels[k] == want {
			return true
		}
	}
	return false
}

// fastToCorePod converts an unstructured Pod into a corev1.Pod containing the
// exact fields consumed by :logs, :exec, and :diagnose without reflection.
func fastToCorePod(u *unstructured.Unstructured) *corev1.Pod {
	if u == nil || u.Object == nil {
		return nil
	}
	pod := &corev1.Pod{}
	if meta, ok := u.Object["metadata"].(map[string]any); ok {
		pod.Name, _ = meta["name"].(string)
		pod.Namespace, _ = meta["namespace"].(string)
		if uid, _ := meta["uid"].(string); uid != "" {
			pod.UID = types.UID(uid)
		}
		if rawLbls, ok := meta["labels"].(map[string]any); ok && len(rawLbls) > 0 {
			lbls := make(map[string]string, len(rawLbls))
			for k, v := range rawLbls {
				if s, ok := v.(string); ok {
					lbls[k] = s
				}
			}
			pod.Labels = lbls
		}
	}

	if spec, ok := u.Object["spec"].(map[string]any); ok {
		pod.Spec.NodeName, _ = spec["nodeName"].(string)
		if cs, ok := spec["containers"].([]any); ok && len(cs) > 0 {
			pod.Spec.Containers = make([]corev1.Container, 0, len(cs))
			for _, item := range cs {
				if m, ok := item.(map[string]any); ok {
					if cname, _ := m["name"].(string); cname != "" {
						pod.Spec.Containers = append(pod.Spec.Containers, corev1.Container{Name: cname})
					}
				}
			}
		}
		if ics, ok := spec["initContainers"].([]any); ok && len(ics) > 0 {
			pod.Spec.InitContainers = make([]corev1.Container, 0, len(ics))
			for _, item := range ics {
				if m, ok := item.(map[string]any); ok {
					if cname, _ := m["name"].(string); cname != "" {
						pod.Spec.InitContainers = append(pod.Spec.InitContainers, corev1.Container{Name: cname})
					}
				}
			}
		}
	}

	if status, ok := u.Object["status"].(map[string]any); ok {
		if ph, _ := status["phase"].(string); ph != "" {
			pod.Status.Phase = corev1.PodPhase(ph)
		}
		pod.Status.Reason, _ = status["reason"].(string)
		pod.Status.Message, _ = status["message"].(string)
		if csts, ok := status["containerStatuses"].([]any); ok && len(csts) > 0 {
			pod.Status.ContainerStatuses = extractContainerStatuses(csts)
		}
		if icsts, ok := status["initContainerStatuses"].([]any); ok && len(icsts) > 0 {
			pod.Status.InitContainerStatuses = extractContainerStatuses(icsts)
		}
	}
	return pod
}

func extractContainerStatuses(list []any) []corev1.ContainerStatus {
	out := make([]corev1.ContainerStatus, 0, len(list))
	for _, item := range list {
		m, ok := item.(map[string]any)
		if !ok {
			continue
		}
		var cs corev1.ContainerStatus
		cs.Name, _ = m["name"].(string)
		cs.Ready, _ = m["ready"].(bool)
		cs.RestartCount = extractInt32(m["restartCount"])
		if st, ok := m["state"].(map[string]any); ok {
			cs.State = extractContainerState(st)
		}
		if lst, ok := m["lastState"].(map[string]any); ok {
			cs.LastTerminationState = extractContainerState(lst)
		}
		out = append(out, cs)
	}
	return out
}

func extractContainerState(m map[string]any) corev1.ContainerState {
	var st corev1.ContainerState
	if w, ok := m["waiting"].(map[string]any); ok {
		reason, _ := w["reason"].(string)
		msg, _ := w["message"].(string)
		st.Waiting = &corev1.ContainerStateWaiting{Reason: reason, Message: msg}
	}
	if t, ok := m["terminated"].(map[string]any); ok {
		reason, _ := t["reason"].(string)
		msg, _ := t["message"].(string)
		st.Terminated = &corev1.ContainerStateTerminated{
			ExitCode: extractInt32(t["exitCode"]),
			Reason:   reason,
			Message:  msg,
		}
	}
	if _, ok := m["running"].(map[string]any); ok {
		st.Running = &corev1.ContainerStateRunning{}
	}
	return st
}

func extractInt32(v any) int32 {
	switch n := v.(type) {
	case int64:
		return int32(n)
	case int32:
		return n
	case int:
		return int32(n)
	case float64:
		return int32(n)
	default:
		return 0
	}
}
