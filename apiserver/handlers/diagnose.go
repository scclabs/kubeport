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
	"net/http"
	"strings"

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

	prevLogs := map[string][]string{}
	if cs != nil {
		tail := int64(50)
		for i := range pods {
			pod := &pods[i]
			for j := range pod.Status.ContainerStatuses {
				cst := &pod.Status.ContainerStatuses[j]
				if cst.RestartCount == 0 && cst.LastTerminationState.Terminated == nil {
					continue
				}
				rawLog, logErr := cs.CoreV1().Pods(ns).GetLogs(pod.Name, &corev1.PodLogOptions{
					Container: cst.Name,
					Previous:  true,
					TailLines: &tail,
				}).DoRaw(ctx)
				if logErr == nil && len(rawLog) > 0 {
					lines := strings.Split(strings.TrimRight(string(rawLog), "\n"), "\n")
					prevLogs[pod.Name+"/"+cst.Name] = lines
				}
			}
		}
	}

	var events []corev1.Event
	if cs != nil {
		if evList, evErr := cs.CoreV1().Events(ns).List(ctx, metav1.ListOptions{}); evErr == nil && evList != nil {
			events = evList.Items
		}
	}

	h.writeJSON(w, http.StatusOK, compiler.BuildDiagnosis(kindName, name, ns, obj, kueueWorkloads, pods, prevLogs, events))
}
