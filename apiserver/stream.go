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
	"io"
	"net/http"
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

	var rankPtr, replicaPtr *int32
	if q.Has("rank") {
		n, err := strconv.ParseInt(q.Get("rank"), 10, 32)
		if err != nil || n < 0 {
			writeErr(w, api.BadRequest("invalid rank query parameter", "rank must be a non-negative integer"))
			return
		}
		v := int32(n)
		rankPtr = &v
	}
	if q.Has("replica") {
		n, err := strconv.ParseInt(q.Get("replica"), 10, 32)
		if err != nil || n < 0 {
			writeErr(w, api.BadRequest("invalid replica query parameter", "replica must be a non-negative integer"))
			return
		}
		v := int32(n)
		replicaPtr = &v
	}

	pod, err := s.resolveWorkloadPod(r.Context(), sc, kind, name, ns, q.Get("pod"), q.Get("role"), rankPtr, replicaPtr, false)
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

// resolveWorkloadPod finds the Pod associated with a Pod or custom resource in ns
// using the N-hop ownerReferences graph index and standard workload labels.
func (s *Server) resolveWorkloadPod(ctx context.Context, sc *scoped, kind *kinds.Kind, name, ns, explicitPod, role string, rank, replica *int32, requireRunning bool) (*corev1.Pod, error) {
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}
	pod, err := s.cache.ResolveTargetPod(ctx, cs, kind, name, ns, explicitPod, role, rank, replica, requireRunning)
	if err != nil {
		return nil, FromAPI(err)
	}
	return pod, nil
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
