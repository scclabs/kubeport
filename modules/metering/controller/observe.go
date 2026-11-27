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
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/modules/metering/pkg/meteringpack"
)

// ownerLabels are the per-module label keys that name the object a pod
// belongs to, in the order they are tried.
//
// The collector cannot import modules/train to ask for its job label: modules
// never import each other, and labels are the cross-module contract. A key
// that changes shape upstream therefore shows up here as a pod billed under
// its own name rather than as a compile error — ugly, but not an under-bill.
var ownerLabels = []string{
	"kubeport.scclabs.dev/job",     // TrainJob
	"kubeport.scclabs.dev/service", // InferService
	"kubeport.scclabs.dev/rl-job",  // RLJob
	"kubeport.scclabs.dev/build",   // ImageBuild
	"kubeport.scclabs.dev/disk",    // CloudDisk
	"sandbox.scclabs.dev/pool",     // SandboxPool / Sandbox
	// DevBox stamps LabelWorkloadKind + "-claim" with the box's name.
	wellknown.LabelWorkloadKind + "-claim",
}

// canonicalKinds maps a workload-kind label onto the CRD kind it names.
//
// The label is what the workload modules already stamp on every pod; the kind
// is what the record reports, so `kpctl get ur` says "TrainJob llama" rather
// than "train llama". An unrecognized kind is not billed at all: a label the
// collector cannot attribute is more likely a system pod carrying a reused key
// than a tenant workload.
func canonicalKind(workloadKind string) (string, bool) {
	switch workloadKind {
	case wellknown.WorkloadDevBox:
		return "DevBox", true
	case wellknown.WorkloadTrain:
		return "TrainJob", true
	case wellknown.WorkloadInfer:
		return "InferService", true
	case wellknown.WorkloadRL:
		return "RLJob", true
	case wellknown.WorkloadSandbox:
		return "Sandbox", true
	case wellknown.WorkloadImageBuild:
		return "ImageBuild", true
	default:
		return "", false
	}
}

// podSubject is the billable subject a pod belongs to.
//
// Pods of one gang or one replica set merge into one subject, so a rank that
// restarts does not open a second bill line and the record name stays stable
// across the restart. The pod's own name is the fallback owner: billing a pod
// under its name is uglier than billing it under its job, but it is the only
// fallback that is not under-billing.
func podSubject(pod *corev1.Pod) meteringpack.Subject {
	return podSubjectWithNode(pod, "")
}

func podSubjectWithNode(pod *corev1.Pod, nodeProvisioning string) meteringpack.Subject {
	workspace := pod.Labels[wellknown.LabelWorkspace]
	kind, ok := canonicalKind(pod.Labels[wellknown.LabelWorkloadKind])
	if workspace == "" || !ok {
		return meteringpack.Subject{}
	}

	name := ""
	for _, key := range ownerLabels {
		if v := pod.Labels[key]; v != "" {
			name = v
			break
		}
	}
	if name == "" {
		name = pod.Name
	}

	queueClass := pod.Labels[wellknown.LabelQueueClass]
	if queueClass == "" {
		switch {
		case pod.Labels[wellknown.LabelQueue] == wellknown.QueueSpot || pod.Labels[wellknown.LabelBillingMode] == wellknown.BillingSpot:
			queueClass = wellknown.QueueClassSpot
		case pod.Labels[wellknown.LabelQueue] == wellknown.QueueOnDemand:
			queueClass = wellknown.QueueClassOnDemand
		}
	}

	return meteringpack.Subject{
		Workspace:          workspace,
		Kind:               kind,
		Name:               name,
		InstanceType:       pod.Labels[wellknown.LabelInstanceType],
		ResourcePool:       pod.Labels[wellknown.LabelResourcePool],
		BillingMode:        pod.Labels[wellknown.LabelBillingMode],
		QueueClass:         queueClass,
		ActualProvisioning: nodeProvisioning,
		ExternalLabels:     wellknown.ExtractExternalLabels(pod.Annotations),
	}
}

// BillableStart is when a pod began holding capacity, or false if it is not
// holding any right now.
//
// Capacity is reserved as soon as the scheduler binds the pod (PodScheduled),
// falling back to StartTime, PodReady, or CreationTimestamp.
func BillableStart(pod *corev1.Pod, now time.Time) (time.Time, bool) {
	if pod.DeletionTimestamp != nil {
		return time.Time{}, false
	}
	switch pod.Status.Phase {
	case corev1.PodRunning:
		if t, ok := scheduledAt(pod); ok && !t.After(now) {
			return t, true
		}
		if t, ok := readyAt(pod); ok && !t.After(now) {
			return t, true
		}
		return clampStart(pod.CreationTimestamp.Time, now), true
	case corev1.PodPending:
		if t, ok := scheduledAt(pod); ok && !t.After(now) {
			return t, true
		}
		if pod.Status.StartTime != nil && !pod.Status.StartTime.IsZero() {
			return clampStart(pod.Status.StartTime.Time, now), true
		}
		if pod.Spec.NodeName != "" {
			return clampStart(pod.CreationTimestamp.Time, now), true
		}
		return time.Time{}, false
	default:
		return time.Time{}, false
	}
}

// BillableWindow returns the exact [start, end) interval a pod held compute
// capacity, including pods that just finished (Succeeded/Failed) or are being
// deleted (holding FinalizerMetering) so short-lived workloads never escape
// billing between periodic collector ticks.
func BillableWindow(pod *corev1.Pod, now time.Time) (start, end time.Time, ok bool) {
	if pod.DeletionTimestamp != nil || pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
		end = terminatedAt(pod, now)
		if t, hasSched := scheduledAt(pod); hasSched && !t.After(end) {
			start = t
		} else if t, hasReady := readyAt(pod); hasReady && !t.After(end) {
			start = t
		} else if pod.Status.Phase == corev1.PodSucceeded || pod.Status.Phase == corev1.PodFailed {
			start = clampStart(pod.CreationTimestamp.Time, end)
		} else {
			// Deleted while Pending before ever being scheduled: held no capacity.
			return time.Time{}, time.Time{}, false
		}
		if !end.After(start) {
			return time.Time{}, time.Time{}, false
		}
		return start, end, true
	}
	s, billable := BillableStart(pod, now)
	if !billable {
		return time.Time{}, time.Time{}, false
	}
	return s, now, true
}

// scheduledAt returns the PodScheduled=True transition timestamp when present.
func scheduledAt(pod *corev1.Pod) (time.Time, bool) {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodScheduled && c.Status == corev1.ConditionTrue && !c.LastTransitionTime.IsZero() {
			return c.LastTransitionTime.Time, true
		}
	}
	return time.Time{}, false
}

// terminatedAt finds the latest container termination timestamp, falling back
// to DeletionTimestamp or now.
func terminatedAt(pod *corev1.Pod, now time.Time) time.Time {
	var latest time.Time
	for i := range pod.Status.ContainerStatuses {
		cs := &pod.Status.ContainerStatuses[i]
		if cs.State.Terminated != nil && !cs.State.Terminated.FinishedAt.IsZero() {
			if cs.State.Terminated.FinishedAt.After(latest) {
				latest = cs.State.Terminated.FinishedAt.Time
			}
		}
	}
	if !latest.IsZero() {
		if latest.After(now) {
			return now
		}
		return latest
	}
	if pod.DeletionTimestamp != nil && !pod.DeletionTimestamp.IsZero() && !pod.DeletionTimestamp.After(now) {
		return pod.DeletionTimestamp.Time
	}
	return now
}

// readyAt is the transition into Ready, when the kubelet reported every
// container up. A pod that never became Ready is billed from its start time.
func readyAt(pod *corev1.Pod) (time.Time, bool) {
	for _, c := range pod.Status.Conditions {
		if c.Type == corev1.PodReady && c.Status == corev1.ConditionTrue && !c.LastTransitionTime.IsZero() {
			return c.LastTransitionTime.Time, true
		}
	}
	if pod.Status.StartTime != nil && !pod.Status.StartTime.IsZero() {
		return pod.Status.StartTime.Time, true
	}
	return time.Time{}, false
}

// clampStart keeps a start from the future from producing a negative window.
func clampStart(t, now time.Time) time.Time {
	if t.After(now) || t.IsZero() {
		return now
	}
	return t
}

// resourceID returns a stable unique identifier for a Kubernetes object so
// concurrent objects merged into one subject (e.g., pods in a TrainJob gang or
// PVCs in a Workspace) are summed while duplicate scans of the same object are
// deduplicated.
func resourceID(uid, namespace, name string) string {
	if uid != "" {
		return uid
	}
	return namespace + "/" + name
}

// podObservation is one pod's contribution to one metric.
//
// The single interval runs from the pod's scheduled/start time to this sample
// (or termination time for finished/deleting pods). The collector does not
// accumulate state between ticks: every tick recomputes the whole interval
// from the pod's own timestamps, which makes restarts and duplicate samples
// idempotent.
func podObservation(pod *corev1.Pod, metric meteringv1alpha1.UsageMetric, now time.Time) meteringpack.Observation {
	return podObservationWithNode(pod, "", metric, now)
}

func podObservationWithNode(pod *corev1.Pod, nodeProvisioning string, metric meteringv1alpha1.UsageMetric, now time.Time) meteringpack.Observation {
	subject := podSubjectWithNode(pod, nodeProvisioning)
	if subject.Empty() {
		return meteringpack.Observation{}
	}
	start, end, billable := BillableWindow(pod, now)
	if !billable {
		return meteringpack.Observation{Subject: subject, Metric: metric}
	}
	return meteringpack.Observation{
		Subject: subject,
		Metric:  metric,
		Intervals: []meteringpack.Interval{
			{
				Start:      start,
				End:        end,
				Units:      meteringpack.PodUnits(&pod.Spec, metric),
				ResourceID: resourceID(string(pod.UID), pod.Namespace, pod.Name),
			},
		},
	}
}

// workspaceSubject is the tenant as a whole, which is what storage bills.
type workspaceSubject = meteringpack.Subject

// storageObservation is a bound claim's capacity held by one tenant.
//
// The subject is the workspace, not the claim: the storage metric is declared
// per tenant ("persistent and parallel storage capacity"), a devbox and its
// system disk are one line on the bill, and one record per tenant per hour is
// the shape the evaluator already prices.
//
// An unbound claim states a request, not capacity — the storage class may
// provision less, more, or nothing — so it is not billed. The window starts at
// creation because that is the earliest moment the capacity could have
// existed, which also bills retroactively for a collector that was deployed
// after the claim, instead of leaving a permanent hole.
func storageObservation(pvc *corev1.PersistentVolumeClaim, now time.Time) meteringpack.Observation {
	if pvc == nil || pvc.Status.Phase != corev1.ClaimBound {
		return meteringpack.Observation{}
	}
	// SharedVolume and PublicData project shared backing claims (e.g. 500Ti)
	// into every workspace namespace; billing each tenant for projected shared
	// views would multiply-bill shared capacity.
	if strings.HasPrefix(pvc.Name, "kp-sharedvolume-") || strings.HasPrefix(pvc.Name, "kp-publicdata-") {
		return meteringpack.Observation{}
	}
	if pvc.Namespace == wellknown.SystemNamespace {
		return meteringpack.Observation{}
	}
	workspace := strings.TrimSpace(pvc.Labels[wellknown.LabelWorkspace])
	if workspace == "" {
		return meteringpack.Observation{}
	}
	if pvc.Namespace != "" && wellknown.WorkspaceNamespace(workspace) != pvc.Namespace {
		return meteringpack.Observation{}
	}
	gib := meteringpack.GiB(pvc.Status.Capacity[corev1.ResourceStorage])
	if gib <= 0 {
		return meteringpack.Observation{}
	}
	if pvc.DeletionTimestamp != nil {
		// Capacity stops existing at the deletion instant; billing past it
		// charges for a disk that is gone.
		now = pvc.DeletionTimestamp.Time
	}
	return meteringpack.Observation{
		Subject: workspaceSubject{
			Workspace:      workspace,
			Kind:           "Workspace",
			ExternalLabels: wellknown.ExtractExternalLabels(pvc.Annotations),
		},
		Metric: meteringv1alpha1.MetricStorageGiBHour,
		Intervals: []meteringpack.Interval{
			{
				Start:      clampStart(pvc.CreationTimestamp.Time, now),
				End:        now,
				Units:      gib,
				ResourceID: resourceID(string(pvc.UID), pvc.Namespace, pvc.Name),
			},
		},
	}
}

// claimHoldingPhases are the SandboxClaim phases that hold a sandbox.
//
// They are string literals rather than constants because the sandbox module's
// phase names live in modules/sandbox, which this module may not import; the
// SandboxClaimStatus doc comment in apis/sandbox declares them, which makes
// the API — not a sibling module's package — the contract this file reads.
var claimHoldingPhases = map[string]bool{
	"Bound":    true,
	"Running":  true,
	"Starting": true,
}

// claimIsBilled reports whether a claim phase is holding an environment.
func claimIsBilled(claim *sandboxv1alpha1.SandboxClaim) bool {
	if claim.DeletionTimestamp != nil {
		return false
	}
	// Pending is waiting for a warm slot, Released and Failed hold nothing:
	// none of them consumed an isolated environment.
	return claimHoldingPhases[claim.Status.Phase]
}

// claimObservation is one claimed sandbox's held seconds.
//
// The claim is the billed object, never the sandbox's own pod: the pod's CPU
// is billed under the Sandbox workload kind and its seconds under the claim,
// so an RL job that evaluates episodes does not pay twice for the same
// environment. The window ends at the TTL deadline when it has passed in this
// sample — a claim whose reaper is slow is not billed for the delay — and at
// the claim's creation otherwise.
func claimObservation(claim *sandboxv1alpha1.SandboxClaim, now time.Time) meteringpack.Observation {
	if !claimIsBilled(claim) {
		return meteringpack.Observation{}
	}
	workspace := claim.Spec.Workspace
	if workspace == "" {
		workspace = claim.Labels[wellknown.LabelWorkspace]
	}
	if workspace == "" {
		workspace = claim.Namespace
	}
	if workspace == "" {
		return meteringpack.Observation{}
	}
	if e := claim.Status.ExpiresAt; e != nil && !e.IsZero() && now.After(e.Time) {
		now = e.Time
	}
	return meteringpack.Observation{
		Subject: meteringpack.Subject{
			Workspace:      workspace,
			Kind:           "SandboxClaim",
			Name:           claim.Name,
			ResourcePool:   claim.Spec.Pool,
			ExternalLabels: wellknown.ExtractExternalLabels(claim.Annotations),
		},
		Metric: meteringv1alpha1.MetricSandboxSecond,
		Intervals: []meteringpack.Interval{
			{
				Start:      clampStart(claim.CreationTimestamp.Time, now),
				End:        now,
				Units:      1,
				ResourceID: resourceID(string(claim.UID), claim.Namespace, claim.Name),
			},
		},
	}
}

// httpGatewayObservation turns a Dedicated Running HTTPGateway into a gateway-hour observation.
// Shared cluster gateways are never billed to individual workspaces.
func httpGatewayObservation(gw *gatewayv1alpha1.HTTPGateway, now time.Time) meteringpack.Observation {
	if gw == nil || gw.Spec.TenancyMode != gatewayv1alpha1.TenancyModeDedicated || gw.Spec.Workspace == "" {
		return meteringpack.Observation{}
	}
	if gw.Status.Phase != wellknown.PhaseRunning && gw.DeletionTimestamp == nil {
		return meteringpack.Observation{}
	}
	end := now
	if gw.DeletionTimestamp != nil && !gw.DeletionTimestamp.IsZero() && !gw.DeletionTimestamp.After(now) {
		if gw.Status.Phase != wellknown.PhaseRunning {
			return meteringpack.Observation{}
		}
		end = gw.DeletionTimestamp.Time
	}
	start := clampStart(gatewayBillableStart(gw.CreationTimestamp.Time, gw.Status.Conditions), end)
	if !end.After(start) {
		return meteringpack.Observation{}
	}
	tier := gw.Spec.Tier
	if tier == "" {
		tier = "dedicated-http"
	}
	billingMode := gw.Spec.BillingMode
	if billingMode == "" {
		billingMode = wellknown.BillingSubscription
	}
	ext := mergeExternalLabels(wellknown.ExtractExternalLabels(gw.Annotations), gw.Spec.ExternalLabels)
	return meteringpack.Observation{
		Subject: meteringpack.Subject{
			Workspace:      gw.Spec.Workspace,
			Kind:           "HTTPGateway",
			Name:           gw.Name,
			InstanceType:   tier,
			BillingMode:    billingMode,
			ExternalLabels: ext,
		},
		Metric: meteringv1alpha1.MetricGatewayHour,
		Intervals: []meteringpack.Interval{{
			Start:      start,
			End:        end,
			Units:      1,
			ResourceID: resourceID(string(gw.UID), "httpgateway", gw.Name),
		}},
	}
}

// sshGatewayObservation turns a Dedicated Running SSHGateway into a gateway-hour observation.
// Shared cluster gateways are never billed to individual workspaces.
func sshGatewayObservation(gw *gatewayv1alpha1.SSHGateway, now time.Time) meteringpack.Observation {
	if gw == nil || gw.Spec.TenancyMode != gatewayv1alpha1.TenancyModeDedicated || gw.Spec.Workspace == "" {
		return meteringpack.Observation{}
	}
	if gw.Status.Phase != wellknown.PhaseRunning && gw.DeletionTimestamp == nil {
		return meteringpack.Observation{}
	}
	end := now
	if gw.DeletionTimestamp != nil && !gw.DeletionTimestamp.IsZero() && !gw.DeletionTimestamp.After(now) {
		if gw.Status.Phase != wellknown.PhaseRunning {
			return meteringpack.Observation{}
		}
		end = gw.DeletionTimestamp.Time
	}
	start := clampStart(gatewayBillableStart(gw.CreationTimestamp.Time, gw.Status.Conditions), end)
	if !end.After(start) {
		return meteringpack.Observation{}
	}
	tier := gw.Spec.Tier
	if tier == "" {
		tier = "dedicated-ssh"
	}
	billingMode := gw.Spec.BillingMode
	if billingMode == "" {
		billingMode = wellknown.BillingSubscription
	}
	ext := mergeExternalLabels(wellknown.ExtractExternalLabels(gw.Annotations), gw.Spec.ExternalLabels)
	return meteringpack.Observation{
		Subject: meteringpack.Subject{
			Workspace:      gw.Spec.Workspace,
			Kind:           "SSHGateway",
			Name:           gw.Name,
			InstanceType:   tier,
			BillingMode:    billingMode,
			ExternalLabels: ext,
		},
		Metric: meteringv1alpha1.MetricGatewayHour,
		Intervals: []meteringpack.Interval{{
			Start:      start,
			End:        end,
			Units:      1,
			ResourceID: resourceID(string(gw.UID), "sshgateway", gw.Name),
		}},
	}
}

func mergeExternalLabels(base, extra map[string]string) map[string]string {
	if len(base) == 0 && len(extra) == 0 {
		return nil
	}
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

// gatewayBillableStart begins Dedicated gateway billing when the gateway first
// transitions to Ready/Programmed/GatewayReady instead of retroactively charging
// unprovisioned Pending time (falling back to creationTime only if no True
// readiness condition transition timestamp is recorded).
func gatewayBillableStart(creation time.Time, conds []metav1.Condition) time.Time {
	for _, wantType := range []string{"Programmed", "GatewayReady", "Ready"} {
		for i := range conds {
			c := &conds[i]
			if c.Type == wantType && c.Status == metav1.ConditionTrue && !c.LastTransitionTime.IsZero() {
				return c.LastTransitionTime.Time
			}
		}
	}
	return creation
}
