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

//go:build integration

package controller_test

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/modules/train/controller"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// eventCount counts the Event objects the API holds for one reason on one job,
// the same thing J-04 counts with `kubectl get events | wc -l`.
func eventCount(t *testing.T, env *testenv.Env, ctx context.Context, ns, job, reason string) int {
	t.Helper()
	var list corev1.EventList
	if err := env.Client.List(ctx, &list, client.InNamespace(ns)); err != nil {
		t.Fatalf("list events: %v", err)
	}
	n := 0
	for i := range list.Items {
		e := &list.Items[i]
		if e.InvolvedObject.Kind == "TrainJob" && e.InvolvedObject.Name == job && e.Reason == reason {
			n++
		}
	}
	return n
}

// The admission path through the real recorder and the API: one
// WaitingForAdmission while the gates hold, then exactly one Admitted once they
// lift, and no second Admitted while the job keeps reconciling to Running. This
// is the API-level counterpart of the Conflict unit test; the API object count
// is what J-04 reads.
func TestTrainJobAdmittedEventIsOneObjectOnTheAPI(t *testing.T) {
	env, ctx, ns := startTrain(t)

	job := &trainv1alpha1.TrainJob{
		ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "admit-once"},
		Spec: trainv1alpha1.TrainJobSpec{
			Workspace: trainWorkspace, Framework: "Torchrun", Image: "busybox:1.36",
			ResourcePool: trainPool, InstanceType: trainInstanceType,
			Queue: "team-nlp-high", Workers: 2, Command: []string{"sleep", "3600"},
		},
	}
	if err := env.Client.Create(ctx, job); err != nil {
		t.Fatalf("create trainjob: %v", err)
	}
	key := client.ObjectKeyFromObject(job)
	for rank := int32(0); rank < 2; rank++ {
		waitForPod(t, env, ctx, ns, trainpack.WorkerName(job, rank))
		setGate(t, env, ctx, ns, trainpack.WorkerName(job, rank), true)
	}

	// Events reach the API asynchronously; wait for the first one before counting.
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		return eventCount(t, env, ctx, ns, job.Name, controller.EventWaitingForAdmission) >= 1, nil
	})
	if n := eventCount(t, env, ctx, ns, job.Name, controller.EventWaitingForAdmission); n != 1 {
		t.Fatalf("WaitingForAdmission event objects while gated = %d, want 1", n)
	}

	for rank := int32(0); rank < 2; rank++ {
		setGate(t, env, ctx, ns, trainpack.WorkerName(job, rank), false)
	}
	var live trainv1alpha1.TrainJob
	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		if err := env.Client.Get(ctx, key, &live); err != nil {
			return false, err
		}
		gc := gangAdmissionCond(live.Status.Conditions)
		return gc != nil && gc.Status == metav1.ConditionTrue && gc.Reason == "Admitted", nil
	})

	testenv.WaitFor(ctx, t, 60*time.Second, func(ctx context.Context) (bool, error) {
		return eventCount(t, env, ctx, ns, job.Name, controller.EventAdmitted) >= 1, nil
	})
	// Give the recorder and the job's later reconciles (Starting → Running)
	// time to produce a duplicate if one is going to; the count must stay at 1.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if n := eventCount(t, env, ctx, ns, job.Name, controller.EventAdmitted); n != 1 {
			t.Fatalf("Admitted event objects = %d, want exactly 1", n)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if n := eventCount(t, env, ctx, ns, job.Name, controller.EventWaitingForAdmission); n != 1 {
		t.Fatalf("WaitingForAdmission event objects after release = %d, want 1", n)
	}
}
