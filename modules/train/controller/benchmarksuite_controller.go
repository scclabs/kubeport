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
	"errors"
	"fmt"
	"sort"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/train/pkg/trainpack"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

// BenchmarkSuiteReconciler walks a worker-count ladder.
//
// Scale-out validation is the question "at what node count does this cluster
// stop scaling". Answering it means running the same job at 8, 64, 256 and
// 1024 workers, one step at a time, recording each result. The suite is a
// state machine over the ladder: create step N, wait for it, record, advance.
// condMeasurement reports whether a ladder step recorded a measurement.
const condMeasurement = "MeasurementAvailable"

type BenchmarkSuiteReconciler struct {
	client.Client
}

// SetupWithManager registers the benchmark controller.
func (r *BenchmarkSuiteReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&trainv1alpha1.BenchmarkSuite{}).
		Owns(&trainv1alpha1.TrainJob{}).
		Named("benchmarksuite").
		Complete(r)
}

// Reconcile advances the ladder.
func (r *BenchmarkSuiteReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var suite trainv1alpha1.BenchmarkSuite
	if err := r.Get(ctx, req.NamespacedName, &suite); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := suite.DeepCopy()
	ns := suite.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&suite, suite.Spec.Workspace); err != nil {
		kubeutil.SetCondition(&suite.Status.Conditions, &metav1.Condition{
			Type: condWorkers, Status: metav1.ConditionFalse, Reason: "InvalidWorkspace",
			Message: err.Error(), ObservedGeneration: suite.Generation,
		})
		suite.Status.Phase = wellknown.PhaseFailed
		suite.Status.ObservedGeneration = suite.Generation
		return ctrl.Result{}, r.writeStatus(ctx, &suite, base)
	}

	ladder := append([]int32(nil), suite.Spec.Ladder...)
	if len(ladder) == 0 {
		ladder = []int32{8, 64, 256}
	}
	sort.Slice(ladder, func(i, j int) bool { return ladder[i] < ladder[j] })

	step := int(suite.Status.CurrentStep)
	if step >= len(ladder) {
		suite.Status.Phase = wellknown.PhaseSucceeded
		suite.Status.ObservedGeneration = suite.Generation
		return ctrl.Result{}, r.writeStatus(ctx, &suite, base)
	}

	name := trainpack.BenchmarkJobName(&suite, step, ladder[step])
	var job trainv1alpha1.TrainJob
	err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: name}, &job)
	if apierrors.IsNotFound(err) {
		cmd, cmdArgs, cmdErr := trainpack.BenchmarkLauncher(suite.Spec.Pattern, ladder[step], suite.Spec.Command, suite.Spec.Args)
		if cmdErr != nil {
			// Which fault it is decides what the caller has to change, so the
			// reason names it rather than reporting every one of them as an
			// invalid pattern. Nothing is created: a suite with no launcher
			// cannot measure anything, and a placeholder would take the whole
			// ladder to say so at the end.
			reason := trainpack.ReasonInvalidPattern
			var le *trainpack.LauncherError
			if errors.As(cmdErr, &le) {
				reason = le.Reason
			}
			kubeutil.SetCondition(&suite.Status.Conditions, &metav1.Condition{
				Type: condWorkers, Status: metav1.ConditionFalse, Reason: reason,
				Message: cmdErr.Error(), ObservedGeneration: suite.Generation,
			})
			suite.Status.Phase = wellknown.PhaseFailed
			suite.Status.ObservedGeneration = suite.Generation
			return ctrl.Result{}, r.writeStatus(ctx, &suite, base)
		}
		desired := &trainv1alpha1.TrainJob{
			ObjectMeta: metav1.ObjectMeta{
				Name:      name,
				Namespace: ns,
				Labels: map[string]string{
					wellknown.LabelWorkspace:         suite.Spec.Workspace,
					"kubeport.scclabs.dev/benchmark": suite.Name,
				},
			},
			Spec: trainv1alpha1.TrainJobSpec{
				Workspace:         suite.Spec.Workspace,
				DisplayName:       fmt.Sprintf("%s @ %d workers", suite.Name, ladder[step]),
				Framework:         trainv1alpha1.FrameworkTorch,
				Image:             suite.Spec.Image,
				ResourcePool:      suite.Spec.ResourcePool,
				Queue:             suite.Spec.Queue,
				InstanceType:      suite.Spec.InstanceType,
				Workers:           ladder[step],
				Command:           cmd,
				Args:              cmdArgs,
				RDMA:              suite.Spec.RDMA,
				MaxRuntimeSeconds: int64(suite.Spec.DurationSeconds) + 300,
				Preemptible:       suite.Spec.Preemptible,
			},
		}
		if err := controllerutil.SetControllerReference(&suite, desired, r.Scheme()); err != nil {
			return ctrl.Result{}, fmt.Errorf("own benchmark job: %w", err)
		}
		if err := r.Create(ctx, desired); err != nil && !apierrors.IsAlreadyExists(err) {
			// Recorded before the error is returned, so a refused step is
			// visible in the suite's status while the reconcile backs off.
			createErr := fmt.Errorf("create benchmark job: %w", err)
			kubeutil.SetCondition(&suite.Status.Conditions, childCreateFailed(suite.Generation, createErr))
			if serr := r.writeStatus(ctx, &suite, base); serr != nil {
				return ctrl.Result{}, fmt.Errorf("%w; and recording it: %w", createErr, serr)
			}
			return ctrl.Result{}, createErr
		}
		if meta.FindStatusCondition(suite.Status.Conditions, condChildCreate) != nil {
			kubeutil.SetCondition(&suite.Status.Conditions, childCreateCleared(suite.Generation))
		}
		suite.Status.Phase = wellknown.PhaseRunning
		suite.Status.ObservedGeneration = suite.Generation
		return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &suite, base)
	}
	if err != nil {
		return ctrl.Result{}, fmt.Errorf("get benchmark job: %w", err)
	}

	switch job.Status.Phase {
	case wellknown.PhaseSucceeded:
		// A step passes only when a measurement was recorded. The job
		// succeeding proves it ran, not that it produced a number.
		//
		// The number comes from the step's own TrainJob, which read it out of
		// the workload's output on the pass that finished the job.
		result := trainv1alpha1.BenchmarkResult{
			Workers: ladder[step],
			Metric:  trainpack.ScalingMetric(job.Status.Metrics),
		}
		// What makes a step pass is that it produced a number: a benchmark that
		// produced none did not pass, it merely finished.
		result.Passed = result.Metric != nil
		// The ladder's baseline is its first step, which is this very result on
		// the pass that records that step, so the first step comes out 1 by
		// construction. Every later step is read against the result already at
		// index 0, and gets no efficiency at all if that baseline never
		// reported a number.
		baseline := result.Metric
		if len(suite.Status.Results) > 0 {
			baseline = suite.Status.Results[0].Metric
		}
		result.ScalingEfficiency = trainpack.ScalingEfficiency(baseline, result.Metric)
		suite.Status.Results = append(suite.Status.Results, result)
		if isBetterResult(&result, suite.Status.BestMetric) {
			suite.Status.BestMetric = &result
		}
		if result.Passed {
			kubeutil.SetCondition(&suite.Status.Conditions, &metav1.Condition{
				Type: condMeasurement, Status: metav1.ConditionTrue, Reason: "Measured",
				Message: fmt.Sprintf("step %d at %d workers measured %g %s",
					step, result.Workers, result.Metric.Value, result.Metric.Unit),
				ObservedGeneration: suite.Generation,
			})
		} else {
			kubeutil.SetCondition(&suite.Status.Conditions, &metav1.Condition{
				Type: condMeasurement, Status: metav1.ConditionFalse, Reason: "NoMeasurement",
				Message:            "step succeeded but reported no measurement: the workload printed no result in its output",
				ObservedGeneration: suite.Generation,
			})
		}
		suite.Status.CurrentStep++
		suite.Status.Phase = wellknown.PhaseRunning
		suite.Status.ObservedGeneration = suite.Generation
		if int(suite.Status.CurrentStep) >= len(ladder) {
			suite.Status.Phase = wellknown.PhaseSucceeded
		}
		return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &suite, base)
	case wellknown.PhaseFailed:
		// Record the failed step on the transition into Failed only. Its own
		// status write re-triggers this reconciler, and a failed suite never
		// advances CurrentStep, so without this guard the same failure would be
		// appended on every pass.
		if suite.Status.Phase == wellknown.PhaseFailed {
			return ctrl.Result{}, nil
		}
		suite.Status.Results = append(suite.Status.Results, trainv1alpha1.BenchmarkResult{Workers: ladder[step], Passed: false})
		suite.Status.Phase = wellknown.PhaseFailed
		suite.Status.ObservedGeneration = suite.Generation
		return ctrl.Result{}, r.writeStatus(ctx, &suite, base)
	}
	return ctrl.Result{RequeueAfter: requeueShort}, nil
}

// isBetterResult reports whether a step beats the best one recorded so far.
//
// A step that measured nothing is never the best one, however fast it looked:
// the ladder's answer is a number, and a step without one answers nothing.
func isBetterResult(candidate, best *trainv1alpha1.BenchmarkResult) bool {
	if candidate.Metric == nil {
		return false
	}
	if best == nil || best.Metric == nil {
		return true
	}
	return candidate.Metric.Value > best.Metric.Value
}

func (r *BenchmarkSuiteReconciler) writeStatus(ctx context.Context, s, base *trainv1alpha1.BenchmarkSuite) error {
	if err := r.Status().Patch(ctx, s, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch benchmarksuite status: %w", err)
	}
	return nil
}
