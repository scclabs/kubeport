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

// podPrefixForKind names the kinds whose logs can be streamed.
func podPrefixForKind(kind *kinds.Kind) bool {
	switch kind.Kind {
	case "DevBox", "TrainJob", "InferService", "RLJob", "Sandbox", "SandboxClaim", "ImageBuild":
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
		writeErr(w, api.BadRequest(kind.Kind+" has no pod logs", "logs are available for DevBox, TrainJob, InferService, RLJob, Sandbox, SandboxClaim and ImageBuild"))
		return
	}
	if !validVolumeName(name) {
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

// resolvePod finds the pod a workload owns using the module's exact owner labels.
func (s *Server) resolvePod(r *http.Request, sc *scoped, kind *kinds.Kind, name, ns string) (*corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("logs need a workspace", "pass --workspace so the API server knows which namespace to read")
	}
	if kind.Kind == "SandboxClaim" {
		return s.sandboxPod(r, sc, kind, name, ns)
	}
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}

	kubeportKind := workloadKindLabel(kind)
	pickPod := func(items []corev1.Pod) *corev1.Pod {
		if len(items) == 0 {
			return nil
		}
		best := &items[0]
		for i := range items {
			if items[i].Status.Phase == corev1.PodRunning {
				return &items[i]
			}
		}
		return best
	}

	var namespaces []string
	namespaces = append(namespaces, ns)
	if kind.Kind == "ImageBuild" {
		namespaces = append(namespaces, wellknown.BuildNamespace(ns))
	}

	var selectors []string
	switch kind.Kind {
	case "DevBox":
		selectors = []string{
			wellknown.LabelWorkloadKind + "-claim=" + name + "," + wellknown.LabelWorkloadKind + "=devbox",
			"app.kubernetes.io/name=" + name + "," + wellknown.LabelWorkloadKind + "=devbox",
		}
	case "TrainJob":
		selectors = []string{
			"kubeport.scclabs.dev/job=" + name + "," + wellknown.LabelWorkloadKind + "=train",
			"app.kubernetes.io/name=" + name + "," + wellknown.LabelWorkloadKind + "=train",
		}
	case "InferService":
		q := r.URL.Query()
		if q.Get("pod") != "" || q.Has("replica") || q.Get("role") != "" || q.Get("canary") == "true" {
			var repPtr *int32
			if q.Has("replica") {
				n, convErr := strconv.ParseInt(q.Get("replica"), 10, 32)
				if convErr != nil || n < 0 {
					return nil, api.BadRequest("invalid replica query parameter", "replica must be a non-negative integer")
				}
				v := int32(n)
				repPtr = &v
			}
			return s.resolveInferPod(r.Context(), sc, kind, name, ns, inferPodSelector{
				Pod:     q.Get("pod"),
				Replica: repPtr,
				Role:    q.Get("role"),
				Canary:  q.Get("canary") == "true",
			}, false)
		}
		selectors = []string{
			"kubeport.scclabs.dev/service=" + name + "," + wellknown.LabelWorkloadKind + "=infer",
			"app.kubernetes.io/name=" + name + "," + wellknown.LabelWorkloadKind + "=infer",
		}
	case "RLJob":
		selectors = []string{
			"kubeport.scclabs.dev/rl-job=" + name + "," + wellknown.LabelWorkloadKind + "=rl",
			"app.kubernetes.io/name=" + name + "," + wellknown.LabelWorkloadKind + "=rl",
		}
	case "Sandbox":
		selectors = []string{
			"sandbox.scclabs.dev/sandbox=" + name,
			"app.kubernetes.io/name=" + name + "," + wellknown.LabelWorkloadKind + "=sandbox",
		}
	case "ImageBuild":
		selectors = []string{
			"kubeport.scclabs.dev/build=" + name,
			wellknown.LabelImageBuildName + "=" + name,
			"app.kubernetes.io/name=" + name + "," + wellknown.LabelWorkloadKind + "=imagebuild",
		}
	}

	for _, targetNS := range namespaces {
		for _, sel := range selectors {
			pods, listErr := cs.CoreV1().Pods(targetNS).List(r.Context(), metav1.ListOptions{LabelSelector: sel})
			if listErr == nil && len(pods.Items) > 0 {
				return pickPod(pods.Items), nil
			}
		}
	}

	// Only fall back to direct pod lookup when the pod carries the matching
	// workload-kind label so system pods (e.g. kp-fileagent) cannot be read.
	podCandidates := []string{name}
	if kind.Kind == "Sandbox" {
		podCandidates = append(podCandidates, name+"-sbx")
	}
	for _, cand := range podCandidates {
		pod, getErr := cs.CoreV1().Pods(ns).Get(r.Context(), cand, metav1.GetOptions{})
		if getErr == nil && (kubeportKind == "" || pod.Labels[wellknown.LabelWorkloadKind] == kubeportKind) {
			return pod, nil
		}
	}
	return nil, &api.Error{Status: http.StatusNotFound, Code: "POD_NOT_FOUND",
		Message: fmt.Sprintf("no pod carries logs for %s %s yet", kind.Kind, name),
		Hint:    "wait for the workload to reach Running, then retry"}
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
