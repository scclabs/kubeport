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
	"crypto/sha256"
	"encoding/hex"
	"fmt"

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

// TrainJobGroupReconciler expands a group (optionally a sweep) into TrainJobs.
//
// Groups exist because hyper-parameter search and ordered pipelines are the
// two shapes people actually use. Both are expressed as member TrainJobs with
// deterministic names, so a controller restart re-derives the same objects
// instead of creating duplicates.
type TrainJobGroupReconciler struct {
	client.Client
}

// jobNamespace is the tenant namespace member jobs land in.
func (r *TrainJobGroupReconciler) jobNamespace(g *trainv1alpha1.TrainJobGroup) string {
	return wellknown.WorkspaceNamespace(g.Spec.Workspace)
}

// SetupWithManager registers the group controller.
func (r *TrainJobGroupReconciler) SetupWithManager(mgr ctrl.Manager) error {
	return ctrl.NewControllerManagedBy(mgr).
		For(&trainv1alpha1.TrainJobGroup{}).
		Owns(&trainv1alpha1.TrainJob{}).
		Named("trainjobgroup").
		Complete(r)
}

// maxSweepJobs caps how many member jobs one group may expand to. It bounds
// the work a single reconcile can ask of the API server; raising it is a
// behaviour change, not a tuning knob.
const maxSweepJobs = 256

// Reconcile materializes the member jobs and aggregates their phases.
func (r *TrainJobGroupReconciler) Reconcile(ctx context.Context, req ctrl.Request) (ctrl.Result, error) {
	var g trainv1alpha1.TrainJobGroup
	if err := r.Get(ctx, req.NamespacedName, &g); err != nil {
		return ctrl.Result{}, client.IgnoreNotFound(err)
	}
	base := g.DeepCopy()
	ns := g.Namespace
	if err := kubeutil.ValidateWorkspaceNamespace(&g, g.Spec.Workspace); err != nil {
		kubeutil.SetCondition(&g.Status.Conditions, &metav1.Condition{
			Type: condWorkers, Status: metav1.ConditionFalse, Reason: "InvalidWorkspace",
			Message: err.Error(), ObservedGeneration: g.Generation,
		})
		g.Status.Phase = wellknown.PhaseFailed
		return ctrl.Result{}, r.writeStatus(ctx, &g, base)
	}

	if g.Spec.Sweep != nil {
		for _, k := range g.Spec.Sweep.EnvKeys {
			if len(g.Spec.Sweep.Values[k]) == 0 {
				kubeutil.SetCondition(&g.Status.Conditions, &metav1.Condition{
					Type: condWorkers, Status: metav1.ConditionFalse, Reason: "InvalidSweep",
					Message: fmt.Sprintf("sweep key %q has no values", k), ObservedGeneration: g.Generation,
				})
				g.Status.Phase = wellknown.PhaseFailed
				return ctrl.Result{}, r.writeStatus(ctx, &g, base)
			}
		}
		if k, dup := trainpack.DuplicateSweepKey(g.Spec.Sweep); dup {
			kubeutil.SetCondition(&g.Status.Conditions, &metav1.Condition{
				Type: condWorkers, Status: metav1.ConditionFalse, Reason: "InvalidSweep",
				Message: fmt.Sprintf("sweep key %q is listed more than once", k), ObservedGeneration: g.Generation,
			})
			g.Status.Phase = wellknown.PhaseFailed
			return ctrl.Result{}, r.writeStatus(ctx, &g, base)
		}
	}

	// The size is decided before anything is expanded: a grid of a billion
	// combinations must be refused, not materialised first and counted after.
	if n, over := trainpack.SweepSize(g.Spec.Sweep, len(g.Spec.Jobs)); over || n > maxSweepJobs {
		msg := fmt.Sprintf("expanded sweep has %d jobs (max %d)", n, maxSweepJobs)
		if over {
			msg = fmt.Sprintf("expanded sweep has more jobs than fit in an int (max %d)", maxSweepJobs)
		}
		kubeutil.SetCondition(&g.Status.Conditions, &metav1.Condition{
			Type: condWorkers, Status: metav1.ConditionFalse, Reason: "SweepTooLarge",
			Message: msg, ObservedGeneration: g.Generation,
		})
		g.Status.Phase = wellknown.PhaseFailed
		return ctrl.Result{}, r.writeStatus(ctx, &g, base)
	}

	members, err := r.expand(&g)
	if err != nil {
		kubeutil.SetCondition(&g.Status.Conditions, &metav1.Condition{
			Type: condWorkers, Status: metav1.ConditionFalse, Reason: "InvalidSweep",
			Message: err.Error(), ObservedGeneration: g.Generation,
		})
		return ctrl.Result{RequeueAfter: requeueShort}, r.writeStatus(ctx, &g, base)
	}

	// Which members may exist is a pure decision (trainpack.GroupSchedule);
	// this loop only supplies it with what the cluster says. The two used to be
	// one loop, and the consequence was that "has not succeeded yet" and "has
	// failed" were the same boolean — good enough while a Sequential group ran
	// with a window of one, wrong the moment a window can hold several members.
	states := make([]trainpack.GroupMemberState, len(members))
	for i, m := range members {
		var existing trainv1alpha1.TrainJob
		switch err := r.Get(ctx, client.ObjectKey{Namespace: ns, Name: m.Name}, &existing); {
		case err == nil:
			states[i] = trainpack.GroupMemberState{Exists: true, Phase: existing.Status.Phase}
		case !apierrors.IsNotFound(err):
			return ctrl.Result{}, fmt.Errorf("get member job %s: %w", m.Name, err)
		}
	}
	for i := 0; i < trainpack.GroupSchedule(g.Spec.Mode, g.Spec.MaxParallelism, states); i++ {
		if states[i].Exists {
			continue
		}
		if err := r.Create(ctx, members[i]); err != nil && !apierrors.IsAlreadyExists(err) {
			// The refusal goes into the group's status before the error is
			// returned, so the failure is visible while controller-runtime
			// backs off, not only in the operator log.
			return ctrl.Result{}, r.recordChildCreateFailure(ctx, &g, base,
				fmt.Errorf("create member job %s: %w", members[i].Name, err))
		}
	}
	// Every create this pass either succeeded or was already there, so a
	// failure recorded by an earlier pass no longer describes the group.
	if meta.FindStatusCondition(g.Status.Conditions, condChildCreate) != nil {
		kubeutil.SetCondition(&g.Status.Conditions, childCreateCleared(g.Generation))
	}

	var list trainv1alpha1.TrainJobList
	if err := r.List(ctx, &list, client.InNamespace(ns), client.MatchingLabels{"kubeport.scclabs.dev/group": g.Name}); err != nil {
		return ctrl.Result{}, fmt.Errorf("list member jobs: %w", err)
	}
	var succeeded, failed, running int32
	for i := range list.Items {
		switch list.Items[i].Status.Phase {
		case wellknown.PhaseSucceeded:
			succeeded++
		case wellknown.PhaseFailed:
			failed++
		default:
			running++
		}
	}
	g.Status.TotalJobs = int32(len(members))
	g.Status.SucceededJobs = succeeded
	g.Status.FailedJobs = failed
	g.Status.Phase = trainpack.GroupPhase(len(members), succeeded, failed)
	g.Status.ObservedGeneration = g.Generation
	if err := r.writeStatus(ctx, &g, base); err != nil {
		return ctrl.Result{}, err
	}
	if g.Status.Phase == wellknown.PhaseSucceeded || (g.Status.Phase == wellknown.PhaseFailed && running == 0) {
		return ctrl.Result{}, nil
	}
	return ctrl.Result{RequeueAfter: requeueShort}, nil
}

// memberJobName prefixes member with the group name so two TrainJobGroups in
// the same namespace do not collide, and bounds the DNS label to 63 chars.
func memberJobName(raw string) string {
	sanitized := wellknown.SanitizeName(raw)
	if len(sanitized) <= 63 {
		return sanitized
	}
	sum := sha256.Sum256([]byte(raw))
	suffix := "-" + hex.EncodeToString(sum[:4])
	prefix := sanitized[:63-len(suffix)]
	return wellknown.SanitizeName(prefix) + suffix
}

// expand builds the member TrainJob objects in declaration order, including
// sweep combinations.
func (r *TrainJobGroupReconciler) expand(g *trainv1alpha1.TrainJobGroup) ([]*trainv1alpha1.TrainJob, error) {
	ns := r.jobNamespace(g)
	combos := trainpack.ExpandSweep(g.Spec.Sweep)
	var out []*trainv1alpha1.TrainJob
	for i := range g.Spec.Jobs {
		member := &g.Spec.Jobs[i]
		bases := []map[string]string{{}}
		if len(combos) > 0 {
			bases = combos
		}
		for _, combo := range bases {
			rawName := g.Name + "-" + member.Name
			if len(combo) > 0 {
				rawName = trainpack.SweepJobName(g.Name, member.Name, combo)
			}
			name := memberJobName(rawName)
			spec := *member.TrainJob.DeepCopy()
			if spec.Workspace == "" {
				spec.Workspace = g.Spec.Workspace
			}
			env := kubeutil.CopyMap(spec.Env)
			if env == nil {
				env = map[string]string{}
			}
			for k, v := range combo {
				env[k] = v
			}
			spec.Env = env

			job := &trainv1alpha1.TrainJob{
				ObjectMeta: metav1.ObjectMeta{
					Name:      name,
					Namespace: ns,
					Labels: map[string]string{
						wellknown.LabelWorkspace:       g.Spec.Workspace,
						"kubeport.scclabs.dev/group":   g.Name,
						"app.kubernetes.io/managed-by": "kubeport",
					},
				},
				Spec: spec,
			}
			if err := controllerutil.SetControllerReference(g, job, r.Scheme()); err != nil {
				return nil, fmt.Errorf("own member job: %w", err)
			}
			out = append(out, job)
		}
	}
	return out, nil
}

func (r *TrainJobGroupReconciler) writeStatus(ctx context.Context, g, base *trainv1alpha1.TrainJobGroup) error {
	if err := r.Status().Patch(ctx, g, client.MergeFrom(base)); err != nil {
		return fmt.Errorf("patch trainjobgroup status: %w", err)
	}
	return nil
}

// recordChildCreateFailure writes a refused member create into the group's
// status and hands the error back, so the reconcile is retried with backoff.
// It returns the create's failure, with the status write's failure attached
// when that also failed, since the status is what the user reads.
func (r *TrainJobGroupReconciler) recordChildCreateFailure(ctx context.Context, g, base *trainv1alpha1.TrainJobGroup, createErr error) error {
	kubeutil.SetCondition(&g.Status.Conditions, childCreateFailed(g.Generation, createErr))
	if err := r.writeStatus(ctx, g, base); err != nil {
		return fmt.Errorf("%w; and recording it: %w", createErr, err)
	}
	return createErr
}
