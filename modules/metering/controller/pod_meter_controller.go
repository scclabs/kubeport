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
	"fmt"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/metering/pkg/meteringpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// PodMeterReconciler attaches FinalizerMetering to every billable tenant pod
// and settles its final UsageRecords upon termination or deletion before
// releasing the finalizer. This eliminates the 5-minute blindspot where short-
// lived GPU jobs could finish and be deleted between Collector ticks.
type PodMeterReconciler struct {
	client.Client
	Collector *Collector
}

// SetupWithManager registers the pod metering finalizer controller.
func (r *PodMeterReconciler) SetupWithManager(mgr ctrl.Manager) error {
	if r.Collector == nil {
		r.Collector = &Collector{Client: mgr.GetClient()}
	}
	return ctrl.NewControllerManagedBy(mgr).
		For(&corev1.Pod{}).
		Named("metering-pod").
		Complete(r)
}

// Reconcile ensures billable pods hold FinalizerMetering while active and
// settles final usage before releasing the finalizer on termination/deletion.
func (r *PodMeterReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var pod corev1.Pod
	if err := r.Get(ctx, req.NamespacedName, &pod); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}

	subject := podSubject(&pod)
	if subject.Empty() {
		return ctrl.Result{}, nil
	}

	terminal := pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed
	deleting := !pod.DeletionTimestamp.IsZero()

	if !deleting && !terminal {
		if !kubeutil.HasFinalizer(&pod, wellknown.FinalizerMetering) {
			base := pod.DeepCopy()
			kubeutil.AddFinalizer(&pod, wellknown.FinalizerMetering)
			if err := r.Patch(ctx, &pod, client.MergeFrom(base)); err != nil {
				return ctrl.Result{}, client.IgnoreNotFound(err)
			}
		}
		return ctrl.Result{}, nil
	}

	if !kubeutil.HasFinalizer(&pod, wellknown.FinalizerMetering) {
		return ctrl.Result{}, nil
	}

	if err := r.settlePod(ctx, &pod); err != nil {
		if apierrors.IsForbidden(err) {
			// Namespace is already terminating; log and release the finalizer so
			// workspace teardown never deadlocks.
			logf.FromContext(ctx).Info("skipping final metering settlement in terminating namespace",
				"pod", req.NamespacedName, "err", err.Error())
		} else {
			return ctrl.Result{RequeueAfter: 5 * time.Second}, err
		}
	}

	base := pod.DeepCopy()
	kubeutil.RemoveFinalizer(&pod, wellknown.FinalizerMetering)
	if err := r.Patch(ctx, &pod, client.MergeFrom(base)); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	return ctrl.Result{}, nil
}

func (r *PodMeterReconciler) settlePod(ctx context.Context, pod *corev1.Pod) error {
	c := r.Collector
	if c == nil {
		c = &Collector{Client: r.Client}
	}
	now := c.now()
	cluster := c.cluster()
	subject := podSubject(pod)
	if subject.Empty() {
		return nil
	}
	recordNS := wellknown.WorkspaceNamespace(subject.Workspace)

	var existing meteringv1alpha1.UsageRecordList
	if err := r.List(ctx, &existing, client.InNamespace(recordNS)); err != nil {
		return fmt.Errorf("list usage records: %w", err)
	}
	owned := make(map[types.NamespacedName]*meteringv1alpha1.UsageRecord, len(existing.Items))
	for i := range existing.Items {
		rec := &existing.Items[i]
		if rec.Spec.Cluster != cluster || rec.Labels[managedByKey] != managedByValue {
			continue
		}
		owned[types.NamespacedName{Namespace: rec.Namespace, Name: rec.Name}] = rec
	}

	for _, metric := range []meteringv1alpha1.UsageMetric{
		meteringv1alpha1.MetricGPUHour,
		meteringv1alpha1.MetricCPUHour,
	} {
		obs := podObservation(pod, metric, now)
		if obs.Subject.Empty() || len(obs.Intervals) == 0 {
			continue
		}
		first := obs.Intervals[0].Start
		end := obs.Intervals[0].End
		for _, period := range meteringpack.PeriodsBetween(first, end) {
			if err := c.settle(ctx, cluster, &obs, period, end, owned); err != nil {
				return err
			}
		}
	}
	return nil
}
