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

package controller

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/tools/record"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"

	"github.com/scclabs/kubeport/apis/wellknown"
)

// J-04: when the status patch that records GangAdmitted=True fails with a
// Conflict, the next reconcile must not emit a second Admitted event for the
// same transition. The transition is decided from the condition the APIReader
// holds, and a conflicting write leaves that condition as the next reconcile
// finds it, so the same transition is decided again; an Event is therefore only
// correct once its own write has landed.
//
// This test failed on the pre-fix code, which emitted before writeStatus, with
// two Admitted events; it passes with the emit after a successful writeStatus.
func TestTrainJobAdmittedEventSurvivesStatusConflict(t *testing.T) {
	job := groupJob("wp0", 0, 0)
	job.Status.Phase = wellknown.PhaseStarting
	rec := record.NewFakeRecorder(32)

	// Once armed, the first status write fails with a Conflict; every later
	// status patch goes through to the fake.
	armed, conflicted := false, false
	c := admissionFake(t, job, gatedGroupPod(job, 0), gatedGroupPod(job, 1)).
		WithInterceptorFuncs(interceptor.Funcs{
			SubResourcePatch: func(ctx context.Context, cl client.Client, sub string, obj client.Object, patch client.Patch, opts ...client.SubResourcePatchOption) error {
				if armed && !conflicted && sub == "status" {
					conflicted = true
					return apierrors.NewConflict(
						schema.GroupResource{Group: "train.scclabs.dev", Resource: "trainjobs"},
						obj.GetName(), nil)
				}
				return cl.SubResource(sub).Patch(ctx, obj, patch, opts...)
			},
		}).Build()

	r := &TrainJobReconciler{Client: c, APIReader: c, Recorder: rec}

	// 1. Gated: WaitingForAdmission is emitted and written.
	reconcileJob(t, r, job)
	if got := drainEvents(rec); len(got) != 1 || got[0] != EventWaitingForAdmission {
		t.Fatalf("while gated: events = %v, want [WaitingForAdmission]", got)
	}

	// 2. Release the gate the same way the sibling test does.
	var pods corev1.PodList
	if err := c.List(context.Background(), &pods, client.InNamespace("acme")); err != nil {
		t.Fatal(err)
	}
	for i := range pods.Items {
		p := &pods.Items[i]
		p.Status.Conditions = nil
		p.Status.Phase = corev1.PodPending
		if err := c.Status().Update(context.Background(), p); err != nil {
			t.Fatal(err)
		}
	}

	armed = true
	// 3. Admitted, but the status patch conflicts. The error is expected here.
	req := ctrl.Request{NamespacedName: client.ObjectKeyFromObject(job)}
	if _, err := r.Reconcile(context.Background(), req); err == nil {
		t.Fatal("first reconcile after release: want the injected Conflict to surface, got nil")
	}
	if !conflicted {
		t.Fatal("interceptor never saw the status patch; test setup is wrong")
	}

	// 4. The retry succeeds.
	reconcileJob(t, r, job)

	got := drainEvents(rec)
	admitted := 0
	for _, reason := range got {
		if reason == EventAdmitted {
			admitted++
		}
	}
	if admitted != 1 {
		t.Fatalf("Admitted events after Conflict + retry = %d (all events %v), want 1", admitted, got)
	}
}
