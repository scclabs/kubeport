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
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

type inferPodSelector struct {
	Pod     string
	Replica *int32
	Role    string
	Canary  bool
}

type inferInstanceSummary struct {
	Pod        string   `json:"pod"`
	Replica    string   `json:"replica,omitempty"`
	Role       string   `json:"role,omitempty"`
	Track      string   `json:"track,omitempty"`
	Revision   string   `json:"revision,omitempty"`
	Phase      string   `json:"phase"`
	Ready      bool     `json:"ready"`
	Serving    bool     `json:"serving"`
	Isolated   bool     `json:"isolated"`
	NodeName   string   `json:"nodeName,omitempty"`
	PodIP      string   `json:"podIP,omitempty"`
	Restarts   int32    `json:"restarts"`
	StartedAt  string   `json:"startedAt,omitempty"`
	Containers []string `json:"containers,omitempty"`
}

func (s *Server) listInferInstances(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, name, ns string) {
	if ns == "" {
		writeErr(w, api.BadRequest("listing instances needs a workspace", "pass --workspace or X-Kubeport-Workspace"))
		return
	}
	res := sc.dyn.Resource(kinds.GVR(kind)).Namespace(ns)
	if _, err := res.Get(r.Context(), name, metav1.GetOptions{}); err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	sel := wellknown.LabelInferService + "=" + name + "," + wellknown.LabelWorkloadKind + "=" + wellknown.WorkloadInfer
	pods, err := cs.CoreV1().Pods(ns).List(r.Context(), metav1.ListOptions{LabelSelector: sel})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	items := make([]inferInstanceSummary, 0, len(pods.Items))
	for i := range pods.Items {
		p := &pods.Items[i]
		if !p.DeletionTimestamp.IsZero() || p.Labels["app.kubernetes.io/name"] == "inferservice-epp" {
			continue
		}
		var ready bool
		for _, c := range p.Status.Conditions {
			if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue {
				ready = true
				break
			}
		}
		var restarts int32
		for i := range p.Status.ContainerStatuses {
			restarts += p.Status.ContainerStatuses[i].RestartCount
		}
		containers := make([]string, 0, len(p.Spec.Containers))
		for i := range p.Spec.Containers {
			containers = append(containers, p.Spec.Containers[i].Name)
		}
		track := p.Labels[wellknown.LabelInferTrack]
		if track == "" {
			track = "stable"
		}
		isolated := p.Labels[wellknown.LabelInferIsolated] == "true" || p.Labels[wellknown.LabelInferServing] == "false"
		serving := p.Labels[wellknown.LabelInferServing] != "false" && !isolated
		startedAt := ""
		if p.Status.StartTime != nil {
			startedAt = p.Status.StartTime.UTC().Format("2006-01-02T15:04:05Z")
		}
		items = append(items, inferInstanceSummary{
			Pod:        p.Name,
			Replica:    p.Labels[wellknown.LabelInferReplica],
			Role:       p.Labels[wellknown.LabelInferRole],
			Track:      track,
			Revision:   p.Labels[wellknown.LabelInferRevision],
			Phase:      string(p.Status.Phase),
			Ready:      ready,
			Serving:    serving,
			Isolated:   isolated,
			NodeName:   p.Spec.NodeName,
			PodIP:      p.Status.PodIP,
			Restarts:   restarts,
			StartedAt:  startedAt,
			Containers: containers,
		})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Track != items[j].Track {
			return items[i].Track < items[j].Track
		}
		if items[i].Role != items[j].Role {
			return items[i].Role < items[j].Role
		}
		return items[i].Pod < items[j].Pod
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"service": name,
		"items":   items,
		"total":   len(items),
	})
}

func (s *Server) resolveInferPod(
	ctx context.Context,
	sc *scoped,
	kind *kinds.Kind,
	serviceName, ns string,
	filter inferPodSelector,
	requireRunning bool,
) (*corev1.Pod, error) {
	if ns == "" {
		return nil, api.BadRequest("workspace is required for InferService pod resolution", "pass --workspace or X-Kubeport-Workspace")
	}
	if filter.Pod != "" && !validVolumeName(filter.Pod) {
		return nil, api.BadRequest("invalid pod name "+filter.Pod, "")
	}
	if filter.Replica != nil && *filter.Replica < 0 {
		return nil, api.BadRequest("replica must be non-negative", "")
	}
	if filter.Role != "" && !validVolumeName(filter.Role) {
		return nil, api.BadRequest("invalid role name "+filter.Role, "")
	}

	res := sc.dyn.Resource(kinds.GVR(kind)).Namespace(ns)
	if _, err := res.Get(ctx, serviceName, metav1.GetOptions{}); err != nil {
		return nil, FromAPI(err)
	}

	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return nil, FromAPI(err)
	}
	parts := []string{
		wellknown.LabelInferService + "=" + serviceName,
		wellknown.LabelWorkloadKind + "=" + wellknown.WorkloadInfer,
	}
	if filter.Replica != nil {
		parts = append(parts, wellknown.LabelInferReplica+"="+strconv.Itoa(int(*filter.Replica)))
	}
	if filter.Role != "" {
		parts = append(parts, wellknown.LabelInferRole+"="+filter.Role)
	}
	if filter.Canary {
		parts = append(parts, wellknown.LabelInferTrack+"=canary")
	}
	pods, err := cs.CoreV1().Pods(ns).List(ctx, metav1.ListOptions{LabelSelector: strings.Join(parts, ",")})
	if err != nil {
		return nil, FromAPI(err)
	}

	var matches []corev1.Pod
	for i := range pods.Items {
		p := &pods.Items[i]
		if !p.DeletionTimestamp.IsZero() || p.Labels["app.kubernetes.io/name"] == "inferservice-epp" {
			continue
		}
		if filter.Pod != "" && p.Name != filter.Pod {
			continue
		}
		matches = append(matches, *p)
	}
	if len(matches) == 0 {
		return nil, &api.Error{
			Status:  http.StatusNotFound,
			Code:    "POD_NOT_FOUND",
			Message: "InferService " + serviceName + " has no matching serving pod in " + ns,
			Hint:    "run `kpctl infer instances " + serviceName + "` to inspect active instances",
		}
	}
	if !requireRunning {
		for i := range matches {
			if matches[i].Status.Phase == corev1.PodRunning {
				return &matches[i], nil
			}
		}
		return &matches[0], nil
	}
	for i := range matches {
		if matches[i].Status.Phase == corev1.PodRunning {
			return &matches[i], nil
		}
	}
	return nil, &api.Error{
		Status:  http.StatusConflict,
		Code:    "INSTANCE_NOT_RUNNING",
		Message: "InferService " + serviceName + " pod " + matches[0].Name + " is " + string(matches[0].Status.Phase) + ", not Running",
		Hint:    "wait until the pod is Running before exec",
	}
}

func (s *Server) execInferService(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, serviceName, ns string) {
	req, ok := readExecBody(w, r)
	if !ok {
		return
	}
	if ns == "" {
		writeErr(w, api.BadRequest("exec needs a workspace", "pass --workspace so the API server knows which namespace the service is in"))
		return
	}
	if req.Rank != 0 {
		writeErr(w, api.BadRequest("exec on InferService uses replica, pod, role, or canary — not rank",
			"omit rank and pass pod, replica, role, or canary"))
		return
	}
	pod, err := s.resolveInferPod(r.Context(), sc, kind, serviceName, ns, inferPodSelector{
		Pod:     req.Pod,
		Replica: req.Replica,
		Role:    req.Role,
		Canary:  req.Canary,
	}, true)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, s.runExec(r.Context(), sc, pod, req.Container, req.Command))
}

type inferInstanceTargetRequest struct {
	Pod     string `json:"pod,omitempty"`
	Replica *int32 `json:"replica,omitempty"`
	Role    string `json:"role,omitempty"`
	Canary  bool   `json:"canary,omitempty"`
}

func (s *Server) recreateInferInstance(w http.ResponseWriter, r *http.Request, sc *scoped, target dynamic.ResourceInterface, kind *kinds.Kind, serviceName, ns string) {
	if ns == "" {
		writeErr(w, api.BadRequest("recreateInstance needs a workspace", "pass --workspace or X-Kubeport-Workspace"))
		return
	}
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req inferInstanceTargetRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("invalid recreateInstance body: "+err.Error(), `{"pod":"svc-0"}`))
		return
	}
	if strings.TrimSpace(req.Pod) == "" && req.Replica == nil {
		writeErr(w, api.BadRequest("recreateInstance requires pod or replica", `{"pod":"svc-0"}`))
		return
	}

	pod, err := s.resolveInferPod(r.Context(), sc, kind, serviceName, ns, inferPodSelector(req), false)
	if err != nil {
		writeErr(w, err)
		return
	}
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	if err := cs.CoreV1().Pods(ns).Delete(r.Context(), pod.Name, metav1.DeleteOptions{}); err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	// Best-effort clear from spec.isolatedPods so replacement pod starts serving.
	if obj, getErr := target.Get(r.Context(), serviceName, metav1.GetOptions{}); getErr == nil {
		existing, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "isolatedPods")
		var next []string
		removed := false
		for _, item := range existing {
			if item == pod.Name {
				removed = true
				continue
			}
			next = append(next, item)
		}
		if removed {
			if next == nil {
				next = []string{}
			}
			patch, _ := json.Marshal(map[string]any{"spec": map[string]any{"isolatedPods": next}})
			_, _ = target.Patch(r.Context(), serviceName, types.MergePatchType, patch, metav1.PatchOptions{})
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"recreated": true,
		"service":   serviceName,
		"pod":       pod.Name,
	})
}

func (s *Server) setInferInstanceIsolation(w http.ResponseWriter, r *http.Request, sc *scoped, target dynamic.ResourceInterface, kind *kinds.Kind, serviceName, ns string, isolate bool) {
	if ns == "" {
		writeErr(w, api.BadRequest("isolateInstance needs a workspace", "pass --workspace or X-Kubeport-Workspace"))
		return
	}
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Pod string `json:"pod"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("invalid isolation body: "+err.Error(), `{"pod":"svc-0"}`))
		return
	}
	req.Pod = strings.TrimSpace(req.Pod)
	if req.Pod == "" || !validVolumeName(req.Pod) {
		writeErr(w, api.BadRequest("valid pod name is required", `{"pod":"svc-0"}`))
		return
	}

	if isolate {
		if _, err := s.resolveInferPod(r.Context(), sc, kind, serviceName, ns, inferPodSelector{Pod: req.Pod}, false); err != nil {
			writeErr(w, err)
			return
		}
	}

	obj, err := target.Get(r.Context(), serviceName, metav1.GetOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	existing, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "isolatedPods")
	next := make([]string, 0, len(existing)+1)
	seen := false
	for _, p := range existing {
		if p == req.Pod {
			seen = true
			if !isolate {
				continue
			}
		}
		next = append(next, p)
	}
	if isolate && !seen {
		next = append(next, req.Pod)
	}
	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{
			"isolatedPods": next,
		},
	})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	if _, err := target.Patch(r.Context(), serviceName, types.MergePatchType, patch, metav1.PatchOptions{}); err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"service":      serviceName,
		"pod":          req.Pod,
		"isolated":     isolate,
		"isolatedPods": next,
	})
}

func (s *Server) promoteInferService(w http.ResponseWriter, r *http.Request, target dynamic.ResourceInterface, serviceName, ns string) {
	if ns == "" {
		writeErr(w, api.BadRequest("promote needs a workspace", "pass --workspace or X-Kubeport-Workspace"))
		return
	}
	raw, err := readBodyOptional(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Revision string `json:"revision,omitempty"`
	}
	if strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeErr(w, api.BadRequest("invalid promote body: "+err.Error(), `{"revision":"*"}`))
			return
		}
	}
	rev := strings.TrimSpace(req.Revision)
	if rev == "" {
		cur, getErr := target.Get(r.Context(), serviceName, metav1.GetOptions{})
		if getErr != nil {
			writeErr(w, FromAPI(getErr))
			return
		}
		rev = nestedString(cur.Object, "status", "targetRevision")
		if rev == "" {
			rev = "*"
		}
	}
	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{"paused": false},
		"metadata": map[string]any{
			"annotations": map[string]any{
				wellknown.AnnotationInferPromoteRevision: rev,
			},
		},
	})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	updated, err := target.Patch(r.Context(), serviceName, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) rollbackInferService(w http.ResponseWriter, r *http.Request, target dynamic.ResourceInterface, serviceName, ns string) {
	if ns == "" {
		writeErr(w, api.BadRequest("rollback needs a workspace", "pass --workspace or X-Kubeport-Workspace"))
		return
	}
	raw, err := readBodyOptional(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		Revision string `json:"revision,omitempty"`
	}
	if strings.TrimSpace(string(raw)) != "" {
		if err := json.Unmarshal(raw, &req); err != nil {
			writeErr(w, api.BadRequest("invalid rollback body: "+err.Error(), `{"revision":"previous"}`))
			return
		}
	}
	rev := strings.TrimSpace(req.Revision)
	if rev == "" {
		rev = "previous"
	}
	patch, err := json.Marshal(map[string]any{
		"spec": map[string]any{"paused": false},
		"metadata": map[string]any{
			"annotations": map[string]any{
				wellknown.AnnotationInferRollbackTo: rev,
			},
		},
	})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	updated, err := target.Patch(r.Context(), serviceName, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, updated)
}
