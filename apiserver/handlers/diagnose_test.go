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
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	k8sfake "k8s.io/client-go/kubernetes/fake"
)

func TestFetchPreviousCrashLogsTargetsRestartingContainers(t *testing.T) {
	cs := k8sfake.NewClientset()
	pods := []corev1.Pod{
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-healthy", Namespace: "team-a"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "app", RestartCount: 0},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-crash-1", Namespace: "team-a"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{
						Name:         "worker",
						RestartCount: 2,
						LastTerminationState: corev1.ContainerState{
							Terminated: &corev1.ContainerStateTerminated{ExitCode: 137},
						},
					},
				},
			},
		},
		{
			ObjectMeta: metav1.ObjectMeta{Name: "pod-crash-2", Namespace: "team-a"},
			Status: corev1.PodStatus{
				ContainerStatuses: []corev1.ContainerStatus{
					{Name: "sidecar", RestartCount: 1},
					{Name: "healthy", RestartCount: 0},
				},
			},
		},
	}

	got := fetchPreviousCrashLogs(t.Context(), cs, "team-a", pods)
	if _, ok := got["pod-healthy/app"]; ok {
		t.Fatalf("healthy container should not be fetched: %+v", got)
	}
	if _, ok := got["pod-crash-2/healthy"]; ok {
		t.Fatalf("healthy side container should not be fetched: %+v", got)
	}
	// k8sfake's fake GetLogs returns a dummy "fake logs" stream for Pods.GetLogs.
	if lines := got["pod-crash-1/worker"]; len(lines) == 0 || !strings.Contains(lines[0], "fake") {
		t.Fatalf("expected fake previous logs for pod-crash-1/worker, got %+v", got)
	}
	if lines := got["pod-crash-2/sidecar"]; len(lines) == 0 || !strings.Contains(lines[0], "fake") {
		t.Fatalf("expected fake previous logs for pod-crash-2/sidecar, got %+v", got)
	}

	// Ensure nil clientset or empty pods returns an empty map without panicking.
	if empty := fetchPreviousCrashLogs(t.Context(), nil, "team-a", pods); len(empty) != 0 {
		t.Fatalf("expected empty map on nil clientset, got %+v", empty)
	}
}
