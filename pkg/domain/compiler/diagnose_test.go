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

package compiler

import (
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
)

func TestBuildDiagnosisFourDimensions(t *testing.T) {
	parent := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "trainjob.scclabs.dev/v1alpha1",
			"kind":       "TrainTask",
			"metadata":   map[string]any{"name": "run-1", "namespace": "team-a", "uid": "uid-train-1"},
			"status": map[string]any{
				"phase":   "Pending",
				"reason":  "WaitingForQuota",
				"message": "waiting in localqueue",
			},
		},
	}
	kw := unstructured.Unstructured{
		Object: map[string]any{
			"metadata": map[string]any{
				"name":            "kueue-run-1",
				"ownerReferences": []any{map[string]any{"name": "run-1", "uid": "uid-train-1"}},
			},
			"spec": map[string]any{"queueName": "team-a-lq"},
			"status": map[string]any{
				"conditions": []any{
					map[string]any{"type": "Admitted", "status": "False", "reason": "Pending", "message": "insufficient GPU quota"},
				},
			},
		},
	}
	pods := []corev1.Pod{{
		ObjectMeta: metav1.ObjectMeta{Name: "run-1-worker-0", Namespace: "team-a"},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			ContainerStatuses: []corev1.ContainerStatus{{
				Name:         "trainer",
				RestartCount: 1,
				LastTerminationState: corev1.ContainerState{
					Terminated: &corev1.ContainerStateTerminated{ExitCode: 137, Reason: "OOMKilled"},
				},
			}},
		},
	}}
	events := []corev1.Event{{
		InvolvedObject: corev1.ObjectReference{Kind: "Pod", Name: "run-1-worker-0"},
		Type:           corev1.EventTypeWarning,
		Reason:         "FailedScheduling",
		Message:        "0/3 nodes available",
	}}
	prevLogs := map[string][]string{"run-1-worker-0/trainer": {"CUDA OOM killed"}}

	diag := BuildDiagnosis("TrainTask", "run-1", "team-a", parent, []unstructured.Unstructured{kw}, pods, prevLogs, events)
	if diag.Queue == nil || diag.Queue.Admitted {
		t.Fatalf("expected pending queue diagnosis: %+v", diag.Queue)
	}
	if len(diag.Pods) != 1 || len(diag.Pods[0].Containers[0].PreviousCrashLog) != 1 {
		t.Fatalf("expected crash logs in pod diagnosis: %+v", diag.Pods)
	}
	if len(diag.Events) != 1 || len(diag.Hints) < 2 {
		t.Fatalf("expected warning event and actionable hints: %+v", diag)
	}
}
