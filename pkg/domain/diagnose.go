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

package domain

import (
	"fmt"
	"sort"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

// BuildDiagnosis assembles 4-dimensional troubleshooting state (resource status/conditions,
// Kueue admission, Pods + crash logs, and Warning Events) for any workload.
// When includeNodeName is false (non-cluster-admin callers), pod.Spec.NodeName
// is redacted so cluster physical node topology is never leaked.
func BuildDiagnosis(
	kind, name, ns string,
	obj *unstructured.Unstructured,
	kueueWorkloads []unstructured.Unstructured,
	pods []corev1.Pod,
	prevLogs map[string][]string,
	events []corev1.Event,
	includeNodeName bool,
) DiagnoseResponse {
	resp := DiagnoseResponse{
		Kind:      kind,
		Name:      name,
		Namespace: ns,
	}

	var hints []string
	seenHint := map[string]bool{}
	addHint := func(h string) {
		h = strings.TrimSpace(h)
		if h != "" && !seenHint[h] {
			seenHint[h] = true
			hints = append(hints, h)
		}
	}

	if obj != nil {
		resp.Phase, _, _ = unstructured.NestedString(obj.Object, "status", "phase")
		resp.Reason, _, _ = unstructured.NestedString(obj.Object, "status", "reason")
		resp.Message, _, _ = unstructured.NestedString(obj.Object, "status", "message")
		resp.Conditions = ProjectConditions(obj)
		if resp.Kind == "" {
			resp.Kind = obj.GetKind()
		}
	}

	if qd := findQueueDiagnosis(obj, name, kueueWorkloads); qd != nil {
		resp.Queue = qd
		if !qd.Admitted && qd.Message != "" {
			addHint(fmt.Sprintf("Kueue workload %s is pending admission (%s): %s", qd.WorkloadName, qd.Reason, qd.Message))
		}
	}

	podNames := map[string]bool{name: true}
	for i := range pods {
		p := &pods[i]
		podNames[p.Name] = true
		nodeName := ""
		if includeNodeName {
			nodeName = p.Spec.NodeName
		}
		pd := PodDiagnosis{
			Name:     p.Name,
			NodeName: nodeName,
			Phase:    string(p.Status.Phase),
			Reason:   p.Status.Reason,
			Message:  p.Status.Message,
		}
		for j := range p.Status.ContainerStatuses {
			cs := &p.Status.ContainerStatuses[j]
			cd := ContainerDiagnosis{
				Name:         cs.Name,
				Ready:        cs.Ready,
				RestartCount: cs.RestartCount,
			}
			switch {
			case cs.State.Running != nil:
				cd.State = "Running"
			case cs.State.Waiting != nil:
				cd.State = "Waiting"
				cd.Reason = cs.State.Waiting.Reason
				if cs.State.Waiting.Message != "" {
					addHint(fmt.Sprintf("pod %s container %s waiting (%s): %s", p.Name, cs.Name, cs.State.Waiting.Reason, cs.State.Waiting.Message))
				}
			case cs.State.Terminated != nil:
				cd.State = "Terminated"
				cd.Reason = cs.State.Terminated.Reason
				ec := cs.State.Terminated.ExitCode
				cd.ExitCode = &ec
			}
			if cs.LastTerminationState.Terminated != nil {
				ec := cs.LastTerminationState.Terminated.ExitCode
				if cd.ExitCode == nil {
					cd.ExitCode = &ec
				}
				if cs.LastTerminationState.Terminated.Reason == "OOMKilled" || ec == 137 {
					addHint(fmt.Sprintf("pod %s container %s experienced OOMKilled (exit %d); select a higher-memory InstanceType", p.Name, cs.Name, ec))
				}
			}
			if lines := prevLogs[p.Name+"/"+cs.Name]; len(lines) > 0 {
				cd.PreviousCrashLog = lines
			} else if lines := prevLogs[p.Name]; len(lines) > 0 {
				cd.PreviousCrashLog = lines
			}
			pd.Containers = append(pd.Containers, cd)
		}
		resp.Pods = append(resp.Pods, pd)
	}

	for i := range events {
		ev := &events[i]
		if ev.Type != corev1.EventTypeWarning {
			continue
		}
		invName := ev.InvolvedObject.Name
		if !podNames[invName] && !strings.HasPrefix(invName, name+"-") && invName != name {
			continue
		}
		var lastSeen string
		if !ev.LastTimestamp.IsZero() {
			lastSeen = ev.LastTimestamp.UTC().Format(time.RFC3339)
		} else if !ev.EventTime.IsZero() {
			lastSeen = ev.EventTime.UTC().Format(time.RFC3339)
		}
		resp.Events = append(resp.Events, EventDiagnosis{
			InvolvedKind: ev.InvolvedObject.Kind,
			InvolvedName: invName,
			Reason:       ev.Reason,
			Message:      ev.Message,
			Count:        ev.Count,
			LastSeen:     lastSeen,
		})
		if ev.Reason == "FailedScheduling" || ev.Reason == "FailedMount" || ev.Reason == "Failed" {
			addHint(fmt.Sprintf("%s %s %s: %s", ev.InvolvedObject.Kind, invName, ev.Reason, ev.Message))
		}
	}

	sort.Slice(resp.Events, func(i, j int) bool {
		return resp.Events[i].LastSeen > resp.Events[j].LastSeen
	})
	resp.Hints = hints
	return resp
}

func findQueueDiagnosis(parent *unstructured.Unstructured, name string, workloads []unstructured.Unstructured) *QueueDiagnosis {
	parentUID := ""
	if parent != nil {
		parentUID = string(parent.GetUID())
	}
	for i := range workloads {
		w := &workloads[i]
		matched := false
		for _, or := range w.GetOwnerReferences() {
			if (parentUID != "" && string(or.UID) == parentUID) || or.Name == name {
				matched = true
				break
			}
		}
		if !matched && strings.Contains(w.GetName(), name) {
			matched = true
		}
		if !matched {
			continue
		}
		qName, _, _ := unstructured.NestedString(w.Object, "spec", "queueName")
		qd := &QueueDiagnosis{
			WorkloadName: w.GetName(),
			QueueName:    qName,
		}
		conds, _, _ := unstructured.NestedSlice(w.Object, "status", "conditions")
		for _, rc := range conds {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			t, _ := cm["type"].(string)
			s, _ := cm["status"].(string)
			r, _ := cm["reason"].(string)
			m, _ := cm["message"].(string)
			if t == "Admitted" {
				qd.Admitted = s == "True"
				qd.Reason = r
				qd.Message = m
			} else if t == "QuotaReserved" && qd.Reason == "" {
				qd.Reason = r
				qd.Message = m
			}
		}
		return qd
	}
	return nil
}
