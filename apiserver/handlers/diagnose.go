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

package handlers

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	"github.com/scclabs/kubeport/pkg/identity"
)

func (h *Handler) handleDiagnose(
	w http.ResponseWriter,
	r *http.Request,
	p *identity.Principal,
	ns, kindName string,
	gvr schema.GroupVersionResource,
	name string,
) {
	if strings.TrimSpace(name) == "" {
		h.writeErr(w, api.BadRequest("resource name is required", ""))
		return
	}
	ctx := r.Context()
	obj, err := h.deps.Cache.GetFresh(ctx, gvr, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}

	var kueueWorkloads []unstructured.Unstructured
	if h.deps.Cache.HasKind("kueue.x-k8s.io", "workloads") {
		kwGVR := h.deps.Cache.ResolveGVR("kueue.x-k8s.io", "workloads", schema.GroupVersionResource{
			Group:    "kueue.x-k8s.io",
			Version:  "v1beta2",
			Resource: "workloads",
		})
		kueueWorkloads, _ = h.deps.Cache.ListFresh(ctx, kwGVR, ns)
	}

	var cs kubernetes.Interface
	if h.deps.ClientsetFor != nil {
		cs, _ = h.deps.ClientsetFor(ctx, p, h.deps.ClusterName, ns)
	}
	if cs == nil {
		cs = h.deps.Cache.Clientset()
	}

	k := h.kindFor(ctx, kindName, gvr, kindName)
	pods, _ := h.deps.Cache.ResolveWorkloadPods(ctx, cs, k, name, ns)

	prevLogs := fetchPreviousCrashLogs(ctx, cs, ns, pods)

	var events []corev1.Event
	if cs != nil {
		if evList, evErr := cs.CoreV1().Events(ns).List(ctx, metav1.ListOptions{}); evErr == nil && evList != nil {
			events = evList.Items
		}
	}

	h.writeJSON(w, http.StatusOK, compiler.BuildDiagnosis(kindName, name, ns, obj, kueueWorkloads, pods, prevLogs, events))
}

const (
	maxDiagnoseLogPods        = 16
	maxDiagnoseLogContainers  = 32
	diagnoseLogConcurrency    = 8
	diagnoseLogPerCallTimeout = 2 * time.Second
)

func fetchPreviousCrashLogs(ctx context.Context, cs kubernetes.Interface, ns string, pods []corev1.Pod) map[string][]string {
	prevLogs := map[string][]string{}
	if cs == nil || len(pods) == 0 {
		return prevLogs
	}
	type logTarget struct {
		pod       string
		container string
	}
	var targets []logTarget
	podLimit := min(len(pods), maxDiagnoseLogPods)
	for i := range podLimit {
		pod := &pods[i]
		for j := range pod.Status.ContainerStatuses {
			cst := &pod.Status.ContainerStatuses[j]
			if cst.RestartCount == 0 && cst.LastTerminationState.Terminated == nil {
				continue
			}
			targets = append(targets, logTarget{pod: pod.Name, container: cst.Name})
			if len(targets) >= maxDiagnoseLogContainers {
				break
			}
		}
		if len(targets) >= maxDiagnoseLogContainers {
			break
		}
	}
	if len(targets) == 0 {
		return prevLogs
	}

	var (
		mu  sync.Mutex
		wg  sync.WaitGroup
		sem = make(chan struct{}, diagnoseLogConcurrency)
	)
	tail := int64(50)
	for _, tgt := range targets {
		wg.Add(1)
		go func(t logTarget) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			callCtx, cancel := context.WithTimeout(ctx, diagnoseLogPerCallTimeout)
			defer cancel()
			rawLog, logErr := cs.CoreV1().Pods(ns).GetLogs(t.pod, &corev1.PodLogOptions{
				Container: t.container,
				Previous:  true,
				TailLines: &tail,
			}).DoRaw(callCtx)
			if logErr == nil && len(rawLog) > 0 {
				lines := strings.Split(strings.TrimRight(string(rawLog), "\n"), "\n")
				mu.Lock()
				prevLogs[t.pod+"/"+t.container] = lines
				mu.Unlock()
			}
		}(tgt)
	}
	wg.Wait()
	return prevLogs
}
