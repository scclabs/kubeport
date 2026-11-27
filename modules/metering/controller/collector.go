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
	"math/big"
	"os"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	logf "sigs.k8s.io/controller-runtime/pkg/log"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/metering/pkg/meteringpack"
)

const (
	// DefaultInterval is how often the collector samples the cluster.
	//
	// It bounds how much a workload can consume before the collector's first
	// sight of it, and nothing else: the arithmetic is anchored on the pod's
	// own timestamps, so a longer interval costs accuracy only for a workload
	// that starts and ends between two samples.
	DefaultInterval = 5 * time.Minute
	// IntervalEnv overrides DefaultInterval (a Go duration, e.g. "30s").
	IntervalEnv = "KP_METERING_INTERVAL"
	// ClusterNameEnv names the compute cluster in every record this
	// collector writes.
	ClusterNameEnv = "KP_CLUSTER_NAME"
	// DefaultClusterName is the fallback when neither the field nor the env
	// is set; a single-cluster development deployment needs no configuration.
	DefaultClusterName = "local"

	// ConditionCollecting reports whether this collector last completed a
	// pass. It is set on every Workspace, because a UsageRecord has no status
	// and a stale bill that looks healthy is the failure it exists to catch.
	ConditionCollecting = "MeteringCollecting"
	// ConditionReasonObserved is set on a successful pass.
	ConditionReasonObserved = "UsageObserved"
	// ConditionReasonFailed is set when a pass could not list or write.
	ConditionReasonFailed = "UsageObservationFailed"

	// managedByKey and managedByValue mark the records this collector owns.
	// A record without them is someone else's — an import, a hand-written
	// correction, an aggregator's backfill — and is never rewritten.
	managedByKey   = "app.kubernetes.io/managed-by"
	managedByValue = "kubeport"
)

// Collector is the producer of UsageRecords.
//
// It is the one thing in the platform that turns running workloads into
// billable facts. Everything else in metering is downstream of it: the
// UsageRecordReconciler validates what the collector writes, and kp-apiserver
// aggregates usage summaries over those records.
type Collector struct {
	// Client reads workloads and writes records.
	Client client.Client
	// Cluster is the value written to spec.cluster.
	Cluster string
	// Interval is the sampling period; zero means DefaultInterval.
	Interval time.Duration
	// Now is the clock; nil means time.Now. A test sets it.
	Now func() time.Time
}

// SetupWithManager starts the collector alongside the manager.
func (c *Collector) SetupWithManager(mgr ctrl.Manager) error {
	if c.Client == nil {
		c.Client = mgr.GetClient()
	}
	return mgr.Add(c)
}

// NeedLeaderElection makes the manager run exactly one collector, so a
// leader change cannot put two passes on one window at the same time.
func (c *Collector) NeedLeaderElection() bool { return true }

// Start runs the sampling loop until ctx is cancelled.
//
// The manager starts a Runnable after its cache is synced, so the first pass
// sees a complete view rather than an empty one — which matters, because a
// pass over an empty cache would settle live windows at zero.
func (c *Collector) Start(ctx context.Context) error {
	log := logf.FromContext(ctx).WithName("metering-collector")
	interval := c.interval()
	log.Info("starting usage collector", "interval", interval, "cluster", c.cluster())

	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		if err := c.Sample(ctx); err != nil {
			// A failed pass is retried on the next tick and loses nothing:
			// every window is derived from live state, not from this pass.
			log.Error(err, "usage sampling pass failed")
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}

func (c *Collector) interval() time.Duration {
	if c.Interval > 0 {
		return c.Interval
	}
	if v := os.Getenv(IntervalEnv); v != "" {
		if d, err := time.ParseDuration(v); err == nil && d > 0 {
			return d
		}
	}
	return DefaultInterval
}

func (c *Collector) cluster() string {
	if c.Cluster != "" {
		return c.Cluster
	}
	if v := os.Getenv(ClusterNameEnv); v != "" {
		return v
	}
	return DefaultClusterName
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now().UTC()
	}
	return time.Now().UTC()
}

// Sample takes one observation of the cluster and settles every billable
// window against it.
//
// # The windowing rule
//
// Time is cut into hour-aligned UTC periods. A record is named for its
// (cluster, kind, subject, metric, period start) and for nothing else, so a
// pass that runs twice writes the same object twice rather than a second
// record. An hour is the period because an hour is the unit every rate metric
// is priced in: an open period that has run for one hour states exactly the
// units it held, which is a number an operator can check against a bill.
//
// A period is OPEN until now reaches its end. While open, the record's
// quantity is recomputed from live state — each subject's intervals
// intersected with the period — and only ever raised: a pass never lowers a
// quantity it has already published. The pass that sees the period end seals
// the record at the boundary, and a sealed record is never written again.
// That is what makes a window impossible to bill twice: its quantity can only
// grow, and it can only grow up to the period's end.
//
// Nothing is carried in memory between passes. The per-process state a naive
// collector would keep — the previous sample time, a cumulative counter — is
// exactly what a restart loses, and losing it is either a double bill or a
// hole in the bill. Recomputing every open period from the workloads' own
// timestamps makes a restart a no-op and makes two collectors agree.
//
// Periods that were missed entirely are recomputed from the earliest
// observation still visible. A collector that was down over the end of an hour
// still bills that hour, because the pod that ran in it still reports when it
// started.
func (c *Collector) Sample(ctx context.Context) error {
	now := c.now()
	cluster := c.cluster()

	observations, touched, err := c.observe(ctx, now)
	if err != nil {
		return c.report(ctx, touched, err)
	}
	bySubject := meteringpack.Merge(observations)

	// Every record this cluster's collector owns, by name. Reading the set
	// once turns what would otherwise be a round of 404s into a map lookup.
	var existing meteringv1alpha1.UsageRecordList
	if err := c.Client.List(ctx, &existing); err != nil {
		return c.report(ctx, touched, fmt.Errorf("list usage records: %w", err))
	}
	owned := make(map[types.NamespacedName]*meteringv1alpha1.UsageRecord, len(existing.Items))
	for i := range existing.Items {
		rec := &existing.Items[i]
		if rec.Spec.Cluster != cluster || rec.Labels[managedByKey] != managedByValue {
			continue
		}
		owned[types.NamespacedName{Namespace: rec.Namespace, Name: rec.Name}] = rec
	}

	var failures []error
	for i := range bySubject {
		obs := &bySubject[i]
		if obs.Subject.Empty() {
			continue
		}
		first, ok := meteringpack.EarliestStart([]meteringpack.Observation{*obs})
		if !ok {
			// The subject is visible but holding nothing this pass. Its open
			// period still stands at whatever the last pass settled; zero is
			// not a reason to rewrite a number already published.
			continue
		}
		if minStart := meteringpack.PeriodStart(now.Add(-48 * time.Hour)); first.Before(minStart) {
			first = minStart
		}
		for _, period := range meteringpack.PeriodsBetween(first, now) {
			if err := c.settle(ctx, cluster, obs, period, now, owned); err != nil {
				failures = append(failures, err)
			}
		}
	}

	if len(failures) > 0 {
		return c.report(ctx, touched, fmt.Errorf("%d usage windows could not be settled: %w", len(failures), failures[0]))
	}
	return c.report(ctx, touched, nil)
}

// settle writes one subject's record for one period.
func (c *Collector) settle(
	ctx context.Context,
	cluster string,
	obs *meteringpack.Observation,
	period, now time.Time,
	owned map[types.NamespacedName]*meteringv1alpha1.UsageRecord,
) error {
	end := now
	if periodEnd := meteringpack.PeriodEnd(period); !now.Before(periodEnd) {
		// The period is over: close it exactly on its boundary, so no
		// fraction of a second is billed twice by the next period's start.
		end = periodEnd
	}
	if !end.After(period) {
		return nil
	}

	spec := meteringv1alpha1.UsageRecordSpec{
		Workspace:          obs.Subject.Workspace,
		Cluster:            cluster,
		WorkloadKind:       obs.Subject.Kind,
		WorkloadName:       obs.Subject.Name,
		Metric:             obs.Metric,
		InstanceType:       obs.Subject.InstanceType,
		ResourcePool:       obs.Subject.ResourcePool,
		BillingMode:        obs.Subject.BillingMode,
		QueueClass:         obs.Subject.QueueClass,
		ActualProvisioning: obs.Subject.ActualProvisioning,
		ExternalLabels:     wellknown.CloneStringMap(obs.Subject.ExternalLabels),
		WindowStart:        metav1.NewTime(period),
		WindowEnd:          ptrTime(end),
	}
	quantity, err := meteringpack.QuantityInWindow(obs.Metric, []meteringpack.Observation{*obs}, period, end)
	if err != nil {
		return fmt.Errorf("quantity for %s: %w", obs.Subject.Key(), err)
	}
	spec.Quantity = quantity

	// Nothing held, nothing billed. The collector observes every rate metric
	// for every pod — a GPU pod is also a CPU pod — and a record with
	// quantity 0 is a line a bill has to explain and no one can: it means the
	// subject existed and consumed nothing, which is not a thing to charge
	// for. A later pass that finds real usage creates the record then.
	if isZeroQuantity(quantity) {
		return nil
	}

	name := meteringpack.RecordNameForCluster(&spec, cluster)
	key := types.NamespacedName{
		Namespace: wellknown.WorkspaceNamespace(spec.Workspace),
		Name:      name,
	}
	live, ok := owned[key]
	if !ok {
		return c.create(ctx, key, &spec, owned)
	}

	sealed := live.Spec.WindowEnd != nil && !live.Spec.WindowEnd.Time.Before(meteringpack.PeriodEnd(period))
	if sealed {
		// Sealed is final. Recomputing it could only lower or duplicate a
		// number a bill has already quoted.
		return nil
	}
	quantityIncreased := !meteringpack.AtLeast(live.Spec.Quantity, quantity)
	windowAdvanced := live.Spec.WindowEnd == nil || end.After(live.Spec.WindowEnd.Time)
	if !windowAdvanced && !quantityIncreased {
		// No new time and no new usage: the common case, and it must not
		// touch the API, because every write wakes UsageRecordReconciler.
		return nil
	}

	// Extending an open record is the only change this collector ever makes
	// to an existing object. Quantity is strictly monotonic so a transient
	// disappearance of one pod or a single-pod finalizer settlement can never
	// lower a number already published.
	patch := live.DeepCopy()
	if quantityIncreased {
		patch.Spec.Quantity = quantity
	}
	if windowAdvanced {
		patch.Spec.WindowEnd = ptrTime(end)
	}
	if err := c.Client.Patch(ctx, patch, client.MergeFrom(live)); err != nil {
		return fmt.Errorf("extend usage record %s: %w", key, err)
	}
	live.Spec.Quantity = patch.Spec.Quantity
	live.Spec.WindowEnd = patch.Spec.WindowEnd
	return nil
}

// isZeroQuantity reports a quantity that is numerically zero.
//
// It parses rather than string-compares, because "0", "0.0000" and "" all mean
// the same thing to a bill and only one of them is what the arithmetic emits
// today. A quantity that does not parse is not zero: it would be a bug, and
// dropping the record would hide the bug behind a missing bill line.
func isZeroQuantity(q string) bool {
	r, ok := new(big.Rat).SetString(q)
	return ok && r.Sign() == 0
}

// create writes a new record, tolerating a race with another collector.
func (c *Collector) create(ctx context.Context, key types.NamespacedName, spec *meteringv1alpha1.UsageRecordSpec, owned map[types.NamespacedName]*meteringv1alpha1.UsageRecord) error {
	rec := &meteringv1alpha1.UsageRecord{
		ObjectMeta: metav1.ObjectMeta{
			Name:      key.Name,
			Namespace: key.Namespace,
			Labels: map[string]string{
				managedByKey:                managedByValue,
				wellknown.LabelWorkspace:    spec.Workspace,
				wellknown.LabelCluster:      spec.Cluster,
				wellknown.LabelWorkloadKind: spec.WorkloadKind,
				wellknown.LabelMetric:       string(spec.Metric),
			},
		},
		Spec: *spec.DeepCopy(),
	}
	if err := c.Client.Create(ctx, rec); err != nil {
		if apierrors.IsAlreadyExists(err) {
			// Another collector, or a pass that raced its own list, created
			// it first. Its quantity is as good as ours, and the next pass
			// raises whichever is lower.
			return nil
		}
		return fmt.Errorf("create usage record %s: %w", key, err)
	}
	owned[key] = rec
	return nil
}

func ptrTime(t time.Time) *metav1.Time {
	v := metav1.NewTime(t.UTC())
	return &v
}

// observe lists every billable object once and converts it into observations,
// returning the workspaces the pass touched for the health report.
func (c *Collector) observe(ctx context.Context, now time.Time) ([]meteringpack.Observation, map[string]struct{}, error) {
	var pods corev1.PodList
	if err := c.Client.List(ctx, &pods, client.HasLabels{wellknown.LabelWorkspace}); err != nil {
		return nil, nil, fmt.Errorf("list workload pods: %w", err)
	}
	var claims corev1.PersistentVolumeClaimList
	if err := c.Client.List(ctx, &claims, client.HasLabels{wellknown.LabelWorkspace}); err != nil {
		return nil, nil, fmt.Errorf("list storage claims: %w", err)
	}
	// SandboxClaims are billable by spec.workspace, and the claim an agent
	// creates does not carry the workspace label itself, so no label filter
	// applies here; the list is bounded by the number of live sandbox claims.
	var sandboxes sandboxv1alpha1.SandboxClaimList
	if err := c.Client.List(ctx, &sandboxes); err != nil {
		return nil, nil, fmt.Errorf("list sandbox claims: %w", err)
	}
	var httpGateways gatewayv1alpha1.HTTPGatewayList
	if err := c.Client.List(ctx, &httpGateways); err != nil && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
		return nil, nil, fmt.Errorf("list http gateways: %w", err)
	}
	var sshGateways gatewayv1alpha1.SSHGatewayList
	if err := c.Client.List(ctx, &sshGateways); err != nil && !meta.IsNoMatchError(err) && !runtime.IsNotRegisteredError(err) {
		return nil, nil, fmt.Errorf("list ssh gateways: %w", err)
	}

	nodeProv := map[string]string{}
	var nodes corev1.NodeList
	if err := c.Client.List(ctx, &nodes); err == nil {
		for i := range nodes.Items {
			n := &nodes.Items[i]
			if prov := n.Labels[wellknown.LabelCapacityProvisioning]; prov != "" {
				nodeProv[n.Name] = prov
			}
		}
	}

	touched := map[string]struct{}{}
	obs := make([]meteringpack.Observation, 0, len(pods.Items)*2+len(claims.Items)+len(sandboxes.Items)+len(httpGateways.Items)+len(sshGateways.Items))
	for i := range pods.Items {
		pod := &pods.Items[i]
		prov := nodeProv[pod.Spec.NodeName]
		for _, metric := range []meteringv1alpha1.UsageMetric{
			meteringv1alpha1.MetricGPUHour,
			meteringv1alpha1.MetricCPUHour,
		} {
			o := podObservationWithNode(pod, prov, metric, now)
			if o.Subject.Empty() {
				continue
			}
			touched[o.Subject.Workspace] = struct{}{}
			obs = append(obs, o)
		}
	}
	for i := range claims.Items {
		if o := storageObservation(&claims.Items[i], now); !o.Subject.Empty() {
			touched[o.Subject.Workspace] = struct{}{}
			obs = append(obs, o)
		}
	}
	for i := range sandboxes.Items {
		if o := claimObservation(&sandboxes.Items[i], now); !o.Subject.Empty() {
			touched[o.Subject.Workspace] = struct{}{}
			obs = append(obs, o)
		}
	}
	for i := range httpGateways.Items {
		if o := httpGatewayObservation(&httpGateways.Items[i], now); !o.Subject.Empty() {
			touched[o.Subject.Workspace] = struct{}{}
			obs = append(obs, o)
		}
	}
	for i := range sshGateways.Items {
		if o := sshGatewayObservation(&sshGateways.Items[i], now); !o.Subject.Empty() {
			touched[o.Subject.Workspace] = struct{}{}
			obs = append(obs, o)
		}
	}
	return obs, touched, nil
}

// report writes the collector's health as a condition on every workspace the
// pass touched. It is best-effort: a pass that could not read or write usage
// has already failed at that, and a failed report must not mask it.
func (c *Collector) report(ctx context.Context, touched map[string]struct{}, passErr error) error {
	if len(touched) == 0 {
		return passErr
	}
	status, reason, message := metav1.ConditionTrue, ConditionReasonObserved, "usage observed at "+c.now().Format(time.RFC3339)
	if passErr != nil {
		status, reason, message = metav1.ConditionFalse, ConditionReasonFailed, passErr.Error()
	}
	for name := range touched {
		var ws workspacev1alpha1.Workspace
		if err := c.Client.Get(ctx, client.ObjectKey{Name: name}, &ws); err != nil {
			if apierrors.IsNotFound(err) {
				continue
			}
			return errors.Join(passErr, fmt.Errorf("read workspace %s for collector health: %w", name, err))
		}
		base := ws.DeepCopy()
		changed := meta.SetStatusCondition(&ws.Status.Conditions, metav1.Condition{
			Type:               ConditionCollecting,
			Status:             status,
			Reason:             reason,
			Message:            message,
			ObservedGeneration: ws.Generation,
		})
		if !changed {
			continue
		}
		if err := c.Client.Status().Patch(ctx, &ws, client.MergeFrom(base)); err != nil && !apierrors.IsConflict(err) {
			return errors.Join(passErr, fmt.Errorf("report collector health on workspace %s: %w", name, err))
		}
	}
	return passErr
}
