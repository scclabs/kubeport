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
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const maxOwnerHops = 8

type ownerKey struct {
	kind string
	name string
}

// ResolveTargetPod finds one Pod associated with a Pod or higher-level workload
// in ns via N-hop ownerReferences traversal (covering ReplicaSet, StatefulSet,
// Deployment, Job, CronJob, TrainJob, JobSet, LeaderWorkerSet) and standard labels.
func (s *Store) ResolveTargetPod(
	ctx context.Context,
	cs kubernetes.Interface,
	kind *kinds.Kind,
	name, ns, explicitPod, role string,
	rank, replica *int32,
	requireRunning bool,
) (*corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("namespace is required", "pass -n / --namespace or use /v1/namespaces/{namespace}/...")
	}
	if kind != nil && kind.Group == "" && kind.Kind == "Pod" {
		if cs != nil {
			pod, err := cs.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
			if err != nil {
				return nil, err
			}
			if requireRunning && pod.Status.Phase != corev1.PodRunning {
				return nil, &api.Error{
					Status:  http.StatusConflict,
					Code:    "POD_NOT_RUNNING",
					Message: fmt.Sprintf("Pod %s is %s, not Running", pod.Name, pod.Status.Phase),
				}
			}
			return pod, nil
		}
		if u, err := s.Get(ctx, GVRPods, ns, name); err == nil && u != nil {
			pod := toCorePod(u)
			if pod != nil {
				if requireRunning && pod.Status.Phase != corev1.PodRunning {
					return nil, &api.Error{
						Status:  http.StatusConflict,
						Code:    "POD_NOT_RUNNING",
						Message: fmt.Sprintf("Pod %s is %s, not Running", pod.Name, pod.Status.Phase),
					}
				}
				return pod, nil
			}
		}
	}

	pods, err := s.ResolveWorkloadPods(ctx, cs, kind, name, ns)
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
// labeled for kind/name.
func (s *Store) ResolveWorkloadPods(
	ctx context.Context,
	cs kubernetes.Interface,
	kind *kinds.Kind,
	name, ns string,
) ([]corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("namespace is required", "pass -n / --namespace or use /v1/namespaces/{namespace}/...")
	}

	if kind != nil && kind.Group == "" && kind.Kind == "Pod" {
		if s != nil && s.cfg.Dynamic != nil {
			if u, _, err := s.getReadOnly(ctx, GVRPods, ns, name); err == nil && u != nil {
				if p := toCorePod(u); p != nil {
					return []corev1.Pod{*p}, nil
				}
			}
		}
		if cs != nil {
			pod, err := cs.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
			if err == nil && pod != nil {
				return []corev1.Pod{*pod}, nil
			}
		}
		return nil, nil
	}

	ownerRefs := s.collectOwnerIndex(ctx, cs, ns)
	kindName := ""
	if kind != nil {
		kindName = kind.Kind
	}

	if s != nil && s.cfg.Dynamic != nil {
		matched := make([]corev1.Pod, 0, 4)
		err := s.ForEach(ctx, GVRPods, ns, func(u *unstructured.Unstructured) bool {
			if unstructuredOwnedByTarget(u, ownerRefs, kindName, name) || podMatchesLabelsMap(u.GetLabels(), kind, name) {
				if p := toCorePod(u); p != nil {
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
				if podOwnedByTarget(pod.OwnerReferences, ownerRefs, kindName, name) || podMatchesLabels(pod, kind, name) {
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

func (s *Store) collectOwnerIndex(ctx context.Context, cs kubernetes.Interface, ns string) map[ownerKey][]metav1.OwnerReference {
	idx := map[ownerKey][]metav1.OwnerReference{}

	// If Store has Dynamic client / informer cache, query intermediate owner types
	// via zero-copy ForEach without DeepCopy or sorting.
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
		for _, entry := range gvrs {
			if entry.require && s.cfg.Kinds != nil && !s.HasKind(entry.group, entry.plural) {
				continue
			}
			_ = s.ForEach(ctx, entry.gvr, ns, func(u *unstructured.Unstructured) bool {
				refs := u.GetOwnerReferences()
				if len(refs) > 0 {
					k := ownerKey{kind: entry.kind, name: u.GetName()}
					idx[k] = append(idx[k], refs...)
				}
				return true
			})
		}
		if len(idx) > 0 || cs == nil {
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

func unstructuredOwnedByTarget(
	u *unstructured.Unstructured,
	ownerIdx map[ownerKey][]metav1.OwnerReference,
	targetKind, targetName string,
) bool {
	if u == nil || targetKind == "" || targetName == "" {
		return false
	}
	meta, _ := u.Object["metadata"].(map[string]any)
	rawRefs, _ := meta["ownerReferences"].([]any)
	if len(rawRefs) == 0 {
		return false
	}
	// Fast 1-hop / 2-hop check with zero heap allocation for the common case.
	if len(rawRefs) == 1 {
		rm, ok := rawRefs[0].(map[string]any)
		if !ok {
			return false
		}
		k, _ := rm["kind"].(string)
		n, _ := rm["name"].(string)
		if strings.EqualFold(k, targetKind) && n == targetName {
			return true
		}
		parents := ownerIdx[ownerKey{kind: k, name: n}]
		if len(parents) == 0 {
			return false
		}
		return podOwnedByTarget(parents, ownerIdx, targetKind, targetName)
	}
	return podOwnedByTarget(u.GetOwnerReferences(), ownerIdx, targetKind, targetName)
}

func podOwnedByTarget(
	direct []metav1.OwnerReference,
	ownerIdx map[ownerKey][]metav1.OwnerReference,
	targetKind, targetName string,
) bool {
	if targetKind == "" || targetName == "" || len(direct) == 0 {
		return false
	}
	for _, ref := range direct {
		if strings.EqualFold(ref.Kind, targetKind) && ref.Name == targetName {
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

func podMatchesLabels(pod *corev1.Pod, kind *kinds.Kind, name string) bool {
	return podMatchesLabelsMap(pod.Labels, kind, name)
}

func podMatchesLabelsMap(labels map[string]string, kind *kinds.Kind, name string) bool {
	if len(labels) == 0 {
		return false
	}
	if labels["app.kubernetes.io/instance"] == name ||
		labels["app.kubernetes.io/name"] == name ||
		labels[wellknown.LabelPodJob] == name ||
		labels[wellknown.LabelPodService] == name ||
		labels[wellknown.LabelDevBoxName] == name ||
		labels["inference.scclabs.dev/deployment"] == name ||
		labels["trainer.kubeflow.org/trainjob-name"] == name ||
		labels["jobset.sigs.k8s.io/jobset-name"] == name ||
		labels["leaderworkerset.sigs.k8s.io/name"] == name {
		return true
	}
	if kind != nil {
		if kind.Group != "" && kind.Name != "" && labels[kind.Group+"/"+kind.Name] == name {
			return true
		}
		if kind.Name != "" && labels[kind.Name] == name {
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
		"inference.scclabs.dev/role",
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

func toCorePod(u *unstructured.Unstructured) *corev1.Pod {
	if u == nil {
		return nil
	}
	var pod corev1.Pod
	if err := runtime.DefaultUnstructuredConverter.FromUnstructured(u.Object, &pod); err != nil {
		return nil
	}
	return &pod
}
