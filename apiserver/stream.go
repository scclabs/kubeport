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
	"strconv"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// podForKind names the pod whose logs answer a `logs` request.
//
// The mapping is deliberately explicit rather than a label convention: the
// modules own their pod naming, and the API server translating "which pod holds
// this TrainJob's output" beside the kind table keeps that knowledge in one file.
func podPrefixForKind(kind *kinds.Kind) bool {
	switch kind.Kind {
	case "DevBox", "TrainJob", "InferService", "RLJob", "Sandbox", "ImageBuild":
		return true
	default:
		return false
	}
}

// streamLogs resolves the pod that carries a workload's logs and streams them.
//
// Logs are proxied as plain text with the upstream streaming, so `kpctl ...
// logs -f` behaves like `kubectl logs -f` without the API server buffering a
// single line.
func (s *Server) streamLogs(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, name, ns string) {
	if !podPrefixForKind(kind) {
		writeErr(w, api.BadRequest(kind.Kind+" has no pod logs", "logs are available for DevBox, TrainJob, InferService, RLJob, Sandbox and ImageBuild"))
		return
	}
	q := r.URL.Query()
	container := q.Get("container")
	follow := q.Get("follow") == "true"
	tail := int64(200)
	if v := q.Get("tailLines"); v != "" {
		if n, err := strconv.ParseInt(v, 10, 64); err == nil {
			tail = n
		}
	}

	pod, err := s.resolvePod(r, sc, kind, name, ns)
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

// resolvePod finds the pod a workload owns.
//
// The objects carry a label per kind, so the lookup is a label selector on the
// owning object's name rather than a parse of the pod name — a rename in a
// module can never silently break log streaming here.
func (s *Server) resolvePod(r *http.Request, sc *scoped, kind *kinds.Kind, name, ns string) (*corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("logs need a workspace", "pass --workspace so the API server knows which namespace to read")
	}
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}

	// The workload's own pods carry the object name as a label; a running pod
	// is preferred over a pending one.
	selector := "app.kubernetes.io/name=" + name
	if kubeportKind := workloadKindLabel(kind); kubeportKind != "" {
		selector += "," + wellknown.LabelWorkloadKind + "=" + kubeportKind
	}
	pods, err := cs.CoreV1().Pods(ns).List(r.Context(), metav1.ListOptions{LabelSelector: selector})
	if err == nil && len(pods.Items) > 0 {
		best := &pods.Items[0]
		for i := range pods.Items {
			if pods.Items[i].Status.Phase == corev1.PodRunning {
				best = &pods.Items[i]
				break
			}
		}
		return best, nil
	}
	// Fall back to the object name itself, which is how a single-pod
	// workload (devbox, sandbox) is named.
	pod, getErr := cs.CoreV1().Pods(ns).Get(r.Context(), name, metav1.GetOptions{})
	if getErr != nil {
		return nil, &api.Error{Status: http.StatusNotFound, Code: "POD_NOT_FOUND",
			Message: fmt.Sprintf("no pod carries logs for %s %s yet", kind.Kind, name),
			Hint:    "wait for the workload to reach Running, then retry"}
	}
	return pod, nil
}

// listPodsFor is used by the overview endpoint to count live pods.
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

// workloadKindLabel maps a kind onto the module's workload-kind label value.
func workloadKindLabel(kind *kinds.Kind) string {
	switch kind.Kind {
	case "DevBox":
		return "devbox"
	case "TrainJob", "TrainJobGroup", "BenchmarkSuite", "TrainSweep":
		return "train"
	case "InferService":
		return "infer"
	case "RLJob":
		return "rl"
	case "Sandbox", "SandboxClaim":
		return "sandbox"
	case "ImageBuild":
		return "imagebuild"
	default:
		return ""
	}
}

// clientsetFor builds a typed client set for a cluster without panicking on
// invalid rest configs.
func clientsetFor(cfg *rest.Config) (kubernetes.Interface, error) {
	return kubernetes.NewForConfig(cfg)
}
