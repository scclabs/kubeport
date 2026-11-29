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
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, name, ns string) {
	if !kind.Namespaced {
		writeErr(w, api.BadRequest(kind.Kind+" is cluster-scoped and has no pod logs", ""))
		return
	}
	if !validResourceName(name) {
		writeErr(w, api.BadRequest("invalid resource name "+name, ""))
		return
	}
	q := r.URL.Query()
	container := q.Get("container")
	follow := q.Get("follow") == "true"
	tail := int64(200)
	if v := q.Get("tailLines"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		switch {
		case err != nil || n < 1:
			tail = 1
		case n > 10000:
			tail = 10000
		default:
			tail = n
		}
	}

	var rankPtr *int32
	if q.Has("rank") {
		n, err := strconv.ParseInt(q.Get("rank"), 10, 32)
		if err != nil || n < 0 {
			writeErr(w, api.BadRequest("invalid rank query parameter", "rank must be a non-negative integer"))
			return
		}
		v := int32(n)
		rankPtr = &v
	}

	pod, err := s.resolveWorkloadPod(r.Context(), sc, kind, name, ns, q.Get("pod"), q.Get("role"), rankPtr, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	if container == "" {
		if len(pod.Spec.Containers) == 0 {
			writeErr(w, &api.Error{
				Status:  http.StatusConflict,
				Code:    "NO_CONTAINER",
				Message: "pod " + pod.Name + " has no containers",
				Hint:    "the pod may still be initializing",
			})
			return
		}
		container = pod.Spec.Containers[0].Name
	}

	opts := &corev1.PodLogOptions{Container: container, Follow: follow, TailLines: &tail}
	if q.Get("previous") == "true" {
		opts.Previous = true
	}
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	stream, err := cs.CoreV1().Pods(pod.Namespace).GetLogs(pod.Name, opts).Stream(r.Context())
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	defer func() { _ = stream.Close() }()

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("X-Kubeport-Pod", pod.Name)
	w.Header().Set("X-Kubeport-Container", container)
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	buf := make([]byte, 32<<10)
	for {
		n, readErr := stream.Read(buf)
		if n > 0 {
			if _, werr := w.Write(buf[:n]); werr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
		if readErr != nil {
			if readErr != io.EOF {
				s.log.Debug("apiserver: log stream ended", "pod", pod.Name, "err", readErr)
			}
			return
		}
	}
}

// resolveWorkloadPod finds the Pod associated with a Pod or custom resource in ns:
//   - Direct Pod lookup when kind.Kind == "Pod"
//   - Ownership walk (direct OwnerReference, or 1-hop via ReplicaSet/StatefulSet/Job)
//   - Standard labels (app.kubernetes.io/instance, app.kubernetes.io/name, group/singular=name)
func (s *Server) resolveWorkloadPod(ctx context.Context, sc *scoped, kind *kinds.Kind, name, ns, explicitPod, role string, rank *int32, requireRunning bool) (*corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("namespace is required", "pass -n / --namespace or use /v1/namespaces/{namespace}/...")
	}
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}

	if kind.Group == "" && kind.Kind == "Pod" {
		pod, getErr := cs.CoreV1().Pods(ns).Get(ctx, name, metav1.GetOptions{})
		if getErr != nil {
			return nil, FromAPI(getErr)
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

	podList, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{Limit: 500})
	if err != nil {
		return nil, FromAPI(err)
	}
	parentOwners := collectIntermediateOwners(ctx, cs, ns, kind.Kind, name)

	var candidates []corev1.Pod
	for i := range podList.Items {
		pod := &podList.Items[i]
		if !podMatchesWorkload(pod, kind, name, parentOwners) {
			continue
		}
		if explicitPod != "" && pod.Name != explicitPod {
			continue
		}
		if role != "" && !podMatchesRole(pod, role) {
			continue
		}
		if rank != nil && !podMatchesRank(pod, *rank) {
			continue
		}
		candidates = append(candidates, *pod)
	}

	if len(candidates) == 0 {
		return nil, &api.Error{
			Status:  http.StatusNotFound,
			Code:    "POD_NOT_FOUND",
			Message: fmt.Sprintf("no pod found for %s %s in namespace %s", kind.Kind, name, ns),
			Hint:    "wait for the workload pod to be created, or pass ?pod=<pod-name>",
		}
	}

	for i := range candidates {
		if candidates[i].Status.Phase == corev1.PodRunning {
			return &candidates[i], nil
		}
	}
	if requireRunning {
		return nil, &api.Error{
			Status:  http.StatusConflict,
			Code:    "POD_NOT_RUNNING",
			Message: fmt.Sprintf("pod %s for %s %s is %s, not Running", candidates[0].Name, kind.Kind, name, candidates[0].Status.Phase),
		}
	}
	return &candidates[0], nil
}

func collectIntermediateOwners(ctx context.Context, cs kubernetes.Interface, ns, kindName, resName string) map[typesKey]struct{} {
	owners := map[typesKey]struct{}{}
	matchOwnerRefs := func(refs []metav1.OwnerReference) bool {
		return slices.ContainsFunc(refs, func(ref metav1.OwnerReference) bool {
			return ref.Kind == kindName && ref.Name == resName
		})
	}
	if rsList, err := cs.AppsV1().ReplicaSets(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
		for i := range rsList.Items {
			rs := &rsList.Items[i]
			if matchOwnerRefs(rs.OwnerReferences) {
				owners[typesKey{Kind: "ReplicaSet", Name: rs.Name}] = struct{}{}
			}
		}
	}
	if stsList, err := cs.AppsV1().StatefulSets(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
		for i := range stsList.Items {
			sts := &stsList.Items[i]
			if matchOwnerRefs(sts.OwnerReferences) {
				owners[typesKey{Kind: "StatefulSet", Name: sts.Name}] = struct{}{}
			}
		}
	}
	if jobList, err := cs.BatchV1().Jobs(ns).List(ctx, metav1.ListOptions{Limit: 200}); err == nil {
		for i := range jobList.Items {
			j := &jobList.Items[i]
			if matchOwnerRefs(j.OwnerReferences) {
				owners[typesKey{Kind: "Job", Name: j.Name}] = struct{}{}
			}
		}
	}
	return owners
}

type typesKey struct {
	Kind string
	Name string
}

func podMatchesWorkload(pod *corev1.Pod, kind *kinds.Kind, name string, intermediate map[typesKey]struct{}) bool {
	for _, ref := range pod.OwnerReferences {
		if ref.Kind == kind.Kind && ref.Name == name {
			return true
		}
		if _, ok := intermediate[typesKey{Kind: ref.Kind, Name: ref.Name}]; ok {
			return true
		}
	}
	labels := pod.Labels
	if len(labels) == 0 {
		return false
	}
	for _, key := range []string{
		"app.kubernetes.io/instance",
		"app.kubernetes.io/name",
		kind.Group + "/" + kind.Name,
		kind.Name,
		"kubeport.scclabs.dev/job",
		"kubeport.scclabs.dev/service",
	} {
		if key != "/" && labels[key] == name {
			return true
		}
	}
	return false
}

func podMatchesRole(pod *corev1.Pod, role string) bool {
	for _, k := range []string{"kubeport.scclabs.dev/role", "role", "app.kubernetes.io/component"} {
		if strings.EqualFold(pod.Labels[k], role) {
			return true
		}
	}
	return false
}

func podMatchesRank(pod *corev1.Pod, rank int32) bool {
	want := strconv.Itoa(int(rank))
	for _, k := range []string{"kubeport.scclabs.dev/rank", "batch.kubernetes.io/job-completion-index", "apps.kubernetes.io/pod-index"} {
		if pod.Labels[k] == want {
			return true
		}
	}
	return strings.HasSuffix(pod.Name, "-"+want)
}

func validResourceName(name string) bool {
	if name == "" || len(name) > 253 {
		return false
	}
	isAlnum := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
	}
	if !isAlnum(name[0]) || !isAlnum(name[len(name)-1]) {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
		default:
			return false
		}
	}
	return !strings.Contains(name, "..")
}

func listPodsFor(ctx context.Context, cfg *rest.Config, ns string) ([]corev1.Pod, error) {
	cs, err := clientsetFor(cfg)
	if err != nil {
		return nil, err
	}
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{Limit: 200})
	if err != nil {
		return nil, err
	}
	return pods.Items, nil
}

func clientsetFor(cfg *rest.Config) (kubernetes.Interface, error) {
	return kubernetes.NewForConfig(cfg)
}
