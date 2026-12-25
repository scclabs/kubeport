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
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain"
)

const logChunkWriteTimeout = 30 * time.Second

func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request, sc *scoped, kind *domain.Kind, gvr schema.GroupVersionResource, name, ns string) {
	if !kind.Namespaced {
		writeErr(w, api.BadRequest(kind.Kind+" is cluster-scoped and has no pod logs", ""))
		return
	}
	if !validResourceName(name) {
		writeErr(w, api.BadRequest("invalid resource name "+name, ""))
		return
	}
	q := r.URL.Query()
	follow := false
	if v := q.Get("follow"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			writeErr(w, api.BadRequest("invalid follow query parameter", "pass follow=true or follow=false"))
			return
		}
		follow = b
	}
	previous := false
	if v := q.Get("previous"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			writeErr(w, api.BadRequest("invalid previous query parameter", "pass previous=true or previous=false"))
			return
		}
		previous = b
	}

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

	pod, err := s.resolveWorkloadPodWithGVR(r.Context(), sc, kind, gvr, name, ns, q.Get("pod"), q.Get("role"), rankPtr, replicaPtr, false)
	if err != nil {
		writeErr(w, err)
		return
	}

	container, cErr := selectPodContainer(pod, q.Get("container"))
	if cErr != nil {
		writeErr(w, cErr)
		return
	}

	opts := &corev1.PodLogOptions{Container: container, Follow: follow, Previous: previous, TailLines: &tail}
	cs := sc.streamCS
	if cs == nil {
		cs = sc.cs
	}
	if cs == nil {
		var csErr error
		cs, csErr = clientsetFor(sc.cfg)
		if csErr != nil {
			writeErr(w, FromAPI(csErr))
			return
		}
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
	rc := http.NewResponseController(w)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}
	bufPtr := logStreamBufPool.Get().(*[]byte)
	defer logStreamBufPool.Put(bufPtr)
	buf := *bufPtr
	for {
		n, readErr := stream.Read(buf)
		if n > 0 {
			_ = rc.SetWriteDeadline(time.Now().Add(logChunkWriteTimeout))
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

func (s *Server) resolveWorkloadPod(ctx context.Context, sc *scoped, kind *domain.Kind, name, ns, explicitPod, role string, rank, replica *int32, requireRunning bool) (*corev1.Pod, error) {
	var gvr schema.GroupVersionResource
	if kind != nil {
		gvr = domain.KindGVR(kind)
	}
	return s.resolveWorkloadPodWithGVR(ctx, sc, kind, gvr, name, ns, explicitPod, role, rank, replica, requireRunning)
}

func (s *Server) resolveWorkloadPodWithGVR(ctx context.Context, sc *scoped, kind *domain.Kind, gvr schema.GroupVersionResource, name, ns, explicitPod, role string, rank, replica *int32, requireRunning bool) (*corev1.Pod, error) {
	cs := sc.cs
	if cs == nil {
		var err error
		cs, err = clientsetFor(sc.cfg)
		if err != nil {
			return nil, FromAPI(err)
		}
	}
	var targetUID types.UID
	if gvr.Resource != "" && s.cache != nil {
		if _, exists, authoritative := s.cache.LookupExistingMeta(gvr, ns, name); authoritative && !exists {
			return nil, api.NotFound(kind.Kind+" "+name+" not found in namespace "+ns, "")
		}
		if obj, err := s.cache.Get(ctx, gvr, ns, name); err == nil && obj != nil {
			targetUID = obj.GetUID()
		}
	}
	pod, err := s.cache.ResolveTargetPodWithUID(ctx, cs, kind, name, ns, targetUID, explicitPod, role, rank, replica, requireRunning)
	if err != nil {
		return nil, FromAPI(err)
	}
	return pod, nil
}

var logStreamBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 32<<10)
		return &buf
	},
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

func clientsetFor(cfg *rest.Config) (kubernetes.Interface, error) {
	return kubernetes.NewForConfig(cfg)
}
