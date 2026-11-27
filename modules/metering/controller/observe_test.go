// Copyright 2026 the scclabs Authors.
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
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	gatewayv1alpha1 "github.com/scclabs/kubeport/apis/gateway/v1alpha1"
	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
	sandboxv1alpha1 "github.com/scclabs/kubeport/apis/sandbox/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

var sampleTime = time.Date(2026, 11, 20, 10, 30, 0, 0, time.UTC)

func runningPod(kind string, extra map[string]string) *corev1.Pod {
	l := wellknown.WorkloadLabels("acme", "h800", "8xh800", kind)
	for k, v := range extra {
		l[k] = v
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "llama-0",
			Namespace:         "acme",
			Labels:            l,
			CreationTimestamp: metav1.NewTime(sampleTime.Add(-40 * time.Minute)),
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning,
			Conditions: []corev1.PodCondition{{
				Type:               corev1.PodReady,
				Status:             corev1.ConditionTrue,
				LastTransitionTime: metav1.NewTime(sampleTime.Add(-30 * time.Minute)),
			}},
		},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "main",
			Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("4"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			}},
		}}},
	}
}

func TestPodSubjectUsesTheOwnerLabel(t *testing.T) {
	pod := runningPod(wellknown.WorkloadTrain, map[string]string{"kubeport.scclabs.dev/job": "llama"})
	got := podSubject(pod)
	if got.Kind != "TrainJob" || got.Name != "llama" {
		t.Fatalf("subject = %+v", got)
	}
	if got.Workspace != "acme" || got.ResourcePool != "h800" || got.InstanceType != "8xh800" {
		t.Fatalf("subject lost its labels: %+v", got)
	}
	if got.BillingMode != "" {
		t.Fatalf("an unset billing mode must stay empty so the pool-wide rule matches: %+v", got)
	}
}

func TestPodSubjectFallsBackToThePodName(t *testing.T) {
	// No owner label: billing the pod under its own name under-bills nothing,
	// whereas dropping it would.
	pod := runningPod(wellknown.WorkloadInfer, nil)
	if got := podSubject(pod); got.Name != "llama-0" || got.Kind != "InferService" {
		t.Fatalf("subject = %+v", got)
	}
}

func TestPodSubjectMapsDevBoxClaim(t *testing.T) {
	pod := runningPod(wellknown.WorkloadDevBox, map[string]string{wellknown.LabelWorkloadKind + "-claim": "box"})
	if got := podSubject(pod); got.Kind != "DevBox" || got.Name != "box" {
		t.Fatalf("subject = %+v", got)
	}
}

func TestPodSubjectIgnoresUnlabelablePods(t *testing.T) {
	// A system pod that happens to carry a workspace label is not a tenant
	// workload and must not be billed.
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Name:   "controller",
		Labels: map[string]string{wellknown.LabelWorkspace: "acme"},
	}}
	if got := podSubject(pod); !got.Empty() {
		t.Fatalf("unrelated pod billed as %+v", got)
	}
}

func TestBillableStart(t *testing.T) {
	// Ready at -30m, created at -40m: the pod held its GPU while its image
	// was still pulling, so the moment it first existed is the answer.
	pod := runningPod(wellknown.WorkloadTrain, nil)
	start, ok := BillableStart(pod, sampleTime)
	if !ok || !start.Equal(sampleTime.Add(-30*time.Minute)) {
		t.Fatalf("BillableStart = %s, %v", start, ok)
	}

	// Succeeded and terminating pods hold nothing.
	done := runningPod(wellknown.WorkloadTrain, nil)
	done.Status.Phase = corev1.PodSucceeded
	if _, ok := BillableStart(done, sampleTime); ok {
		t.Fatal("a finished pod must not be billed")
	}
	gone := runningPod(wellknown.WorkloadTrain, nil)
	gone.DeletionTimestamp = &metav1.Time{Time: sampleTime}
	if _, ok := BillableStart(gone, sampleTime); ok {
		t.Fatal("a deleting pod must not be billed")
	}

	// A pending pod bills from its scheduled time: its GPUs are reserved.
	pending := runningPod(wellknown.WorkloadTrain, nil)
	pending.Status.Phase = corev1.PodPending
	pending.Status.StartTime = &metav1.Time{Time: sampleTime.Add(-20 * time.Minute)}
	if start, ok := BillableStart(pending, sampleTime); !ok || !start.Equal(sampleTime.Add(-20*time.Minute)) {
		t.Fatalf("pending BillableStart = %s, %v", start, ok)
	}

	// An unscheduled Pending pod holds no node or GPU capacity and must not be billed.
	unscheduled := runningPod(wellknown.WorkloadTrain, nil)
	unscheduled.Status.Phase = corev1.PodPending
	unscheduled.Status.Conditions = nil
	unscheduled.Status.StartTime = nil
	unscheduled.Spec.NodeName = ""
	if start, ok := BillableStart(unscheduled, sampleTime); ok {
		t.Fatalf("unscheduled pending pod must not be billed, got start=%s", start)
	}

	// PodScheduled takes precedence over PodReady so image pull time on a bound GPU is billed.
	sched := runningPod(wellknown.WorkloadTrain, nil)
	sched.Status.Conditions = append(sched.Status.Conditions, corev1.PodCondition{
		Type:               corev1.PodScheduled,
		Status:             corev1.ConditionTrue,
		LastTransitionTime: metav1.NewTime(sampleTime.Add(-35 * time.Minute)),
	})
	if start, ok := BillableStart(sched, sampleTime); !ok || !start.Equal(sampleTime.Add(-35*time.Minute)) {
		t.Fatalf("scheduled BillableStart = %s, %v", start, ok)
	}
}

func TestBillableWindowSettlesTerminatedPod(t *testing.T) {
	pod := runningPod(wellknown.WorkloadTrain, nil)
	pod.Status.Phase = corev1.PodSucceeded
	pod.Status.Conditions = append(pod.Status.Conditions, corev1.PodCondition{
		Type:               corev1.PodScheduled,
		Status:             corev1.ConditionTrue,
		LastTransitionTime: metav1.NewTime(sampleTime.Add(-10 * time.Minute)),
	})
	finished := sampleTime.Add(-2 * time.Minute)
	pod.Status.ContainerStatuses = []corev1.ContainerStatus{{
		Name: "main",
		State: corev1.ContainerState{
			Terminated: &corev1.ContainerStateTerminated{FinishedAt: metav1.NewTime(finished)},
		},
	}}
	start, end, ok := BillableWindow(pod, sampleTime)
	if !ok {
		t.Fatal("finished pod must produce a billable settlement window")
	}
	if !start.Equal(sampleTime.Add(-10*time.Minute)) || !end.Equal(finished) {
		t.Fatalf("window = [%s, %s), want [-10m, -2m)", start, end)
	}
}

func TestPodObservationCarriesBothMetrics(t *testing.T) {
	pod := runningPod(wellknown.WorkloadTrain, map[string]string{"kubeport.scclabs.dev/job": "llama"})
	for _, metric := range []struct {
		metric meteringv1alpha1.UsageMetric
		units  int64
	}{
		{meteringv1alpha1.MetricGPUHour, 8},
		{meteringv1alpha1.MetricCPUHour, 4000},
	} {
		o := podObservation(pod, metric.metric, sampleTime)
		if len(o.Intervals) != 1 {
			t.Fatalf("%s has %d intervals", metric.metric, len(o.Intervals))
		}
		if o.Intervals[0].Units != metric.units {
			t.Fatalf("%s units = %d, want %d", metric.metric, o.Intervals[0].Units, metric.units)
		}
		if !o.Intervals[0].End.Equal(sampleTime) {
			t.Fatalf("%s end = %s", metric.metric, o.Intervals[0].End)
		}
	}
}

func boundPVC(workspace, gib string) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "disk-1",
			Namespace:         workspace,
			Labels:            map[string]string{wellknown.LabelWorkspace: workspace},
			CreationTimestamp: metav1.NewTime(sampleTime.Add(-2 * time.Hour)),
		},
		Status: corev1.PersistentVolumeClaimStatus{
			Phase:    corev1.ClaimBound,
			Capacity: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse(gib)},
		},
	}
}

func TestStorageObservation(t *testing.T) {
	o := storageObservation(boundPVC("acme", "100Gi"), sampleTime)
	if o.Metric != meteringv1alpha1.MetricStorageGiBHour || o.Subject.Kind != "Workspace" || o.Subject.Workspace != "acme" {
		t.Fatalf("observation = %+v", o)
	}
	if len(o.Intervals) != 1 || o.Intervals[0].Units != 100 {
		t.Fatalf("intervals = %+v", o.Intervals)
	}

	// An unbound claim states a request, not capacity.
	pending := boundPVC("acme", "100Gi")
	pending.Status.Phase = corev1.ClaimPending
	if o := storageObservation(pending, sampleTime); !o.Subject.Empty() {
		t.Fatalf("unbound claim billed: %+v", o)
	}
}

func TestClaimObservation(t *testing.T) {
	claim := &sandboxv1alpha1.SandboxClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "rl-env",
			Namespace:         "acme",
			CreationTimestamp: metav1.NewTime(sampleTime.Add(-5 * time.Minute)),
		},
		Spec:   sandboxv1alpha1.SandboxClaimSpec{Pool: "saver", Workspace: "acme"},
		Status: sandboxv1alpha1.SandboxClaimStatus{Phase: "Bound"},
	}
	o := claimObservation(claim, sampleTime)
	if o.Metric != meteringv1alpha1.MetricSandboxSecond || o.Subject.Kind != "SandboxClaim" || o.Subject.ResourcePool != "saver" {
		t.Fatalf("observation = %+v", o)
	}
	if len(o.Intervals) != 1 || o.Intervals[0].Units != 1 {
		t.Fatalf("intervals = %+v", o.Intervals)
	}

	// An expired claim stops at its deadline, not at the sample.
	expired := claim.DeepCopy()
	expired.Status.ExpiresAt = &metav1.Time{Time: sampleTime.Add(-time.Minute)}
	o = claimObservation(expired, sampleTime)
	if !o.Intervals[0].End.Equal(sampleTime.Add(-time.Minute)) {
		t.Fatalf("expired claim end = %s", o.Intervals[0].End)
	}

	// Released and Pending claims hold nothing.
	for _, phase := range []string{"Released", "Pending", "Failed"} {
		c := claim.DeepCopy()
		c.Status.Phase = phase
		if o := claimObservation(c, sampleTime); !o.Subject.Empty() {
			t.Fatalf("%s claim billed: %+v", phase, o)
		}
	}
}

func TestDedicatedGatewayObservations(t *testing.T) {
	// Shared gateways are never billed.
	sharedHTTP := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default", CreationTimestamp: metav1.NewTime(sampleTime.Add(-time.Hour))},
		Spec:       gatewayv1alpha1.HTTPGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeShared, GatewayClassName: "eg"},
		Status:     gatewayv1alpha1.HTTPGatewayStatus{Phase: wellknown.PhaseRunning},
	}
	if o := httpGatewayObservation(sharedHTTP, sampleTime); !o.Subject.Empty() {
		t.Fatalf("shared HTTPGateway must not be billed: %+v", o)
	}
	sharedSSH := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "default", CreationTimestamp: metav1.NewTime(sampleTime.Add(-time.Hour))},
		Spec:       gatewayv1alpha1.SSHGatewaySpec{TenancyMode: gatewayv1alpha1.TenancyModeShared, Host: "ssh.example.com"},
		Status:     gatewayv1alpha1.SSHGatewayStatus{Phase: wellknown.PhaseRunning},
	}
	if o := sshGatewayObservation(sharedSSH, sampleTime); !o.Subject.Empty() {
		t.Fatalf("shared SSHGateway must not be billed: %+v", o)
	}

	// Dedicated Running gateways emit gateway-hour records with tier & externalLabels.
	dedHTTP := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-http", CreationTimestamp: metav1.NewTime(sampleTime.Add(-2 * time.Hour))},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			TenancyMode:      gatewayv1alpha1.TenancyModeDedicated,
			Workspace:        "acme",
			Tier:             "dedicated-http-pro",
			BillingMode:      wellknown.BillingElastic,
			GatewayClassName: "eg",
			ExternalLabels:   map[string]string{"order_id": "ord-123"},
		},
		Status: gatewayv1alpha1.HTTPGatewayStatus{Phase: wellknown.PhaseRunning},
	}
	ho := httpGatewayObservation(dedHTTP, sampleTime)
	if ho.Metric != meteringv1alpha1.MetricGatewayHour ||
		ho.Subject.Workspace != "acme" ||
		ho.Subject.Kind != "HTTPGateway" ||
		ho.Subject.InstanceType != "dedicated-http-pro" ||
		ho.Subject.BillingMode != wellknown.BillingElastic ||
		ho.Subject.ExternalLabels["order_id"] != "ord-123" ||
		len(ho.Intervals) != 1 || ho.Intervals[0].Units != 1 {
		t.Fatalf("unexpected dedicated HTTPGateway observation: %+v", ho)
	}

	dedSSH := &gatewayv1alpha1.SSHGateway{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-ssh", CreationTimestamp: metav1.NewTime(sampleTime.Add(-time.Hour))},
		Spec: gatewayv1alpha1.SSHGatewaySpec{
			TenancyMode: gatewayv1alpha1.TenancyModeDedicated,
			Workspace:   "acme",
			Host:        "ssh.acme.example.com",
		},
		Status: gatewayv1alpha1.SSHGatewayStatus{Phase: wellknown.PhaseRunning},
	}
	so := sshGatewayObservation(dedSSH, sampleTime)
	if so.Metric != meteringv1alpha1.MetricGatewayHour ||
		so.Subject.Workspace != "acme" ||
		so.Subject.Kind != "SSHGateway" ||
		so.Subject.InstanceType != "dedicated-ssh" ||
		so.Subject.BillingMode != wellknown.BillingSubscription {
		t.Fatalf("unexpected dedicated SSHGateway observation: %+v", so)
	}

	// Pending dedicated gateway is not billed yet.
	pendingSSH := dedSSH.DeepCopy()
	pendingSSH.Status.Phase = wellknown.PhasePending
	if o := sshGatewayObservation(pendingSSH, sampleTime); !o.Subject.Empty() {
		t.Fatalf("pending dedicated SSHGateway must not be billed: %+v", o)
	}
}

func TestStorageAndGatewayObservationHardening(t *testing.T) {
	// Projected shared & public PVCs and kubeport-system PVCs must not bill tenants.
	for _, name := range []string{"kp-sharedvolume-datasets", "kp-publicdata-imagenet"} {
		pvc := boundPVC("acme", "500Gi")
		pvc.Name = name
		if o := storageObservation(pvc, sampleTime); !o.Subject.Empty() {
			t.Fatalf("projected shared/public PVC %s billed tenant: %+v", name, o)
		}
	}
	sysPVC := boundPVC(wellknown.SystemNamespace, "50Gi")
	if o := storageObservation(sysPVC, sampleTime); !o.Subject.Empty() {
		t.Fatalf("kubeport-system PVC must not bill: %+v", o)
	}
	spoofPVC := boundPVC("acme", "100Gi")
	spoofPVC.Namespace = "evil-ns"
	if o := storageObservation(spoofPVC, sampleTime); !o.Subject.Empty() {
		t.Fatalf("cross-namespace workspace-labeled PVC must not bill: %+v", o)
	}

	// Gateway billing starts at Ready/Programmed transition time, not CreationTimestamp.
	readyAt := sampleTime.Add(-20 * time.Minute)
	dedHTTP := &gatewayv1alpha1.HTTPGateway{
		ObjectMeta: metav1.ObjectMeta{
			Name:              "acme-http",
			CreationTimestamp: metav1.NewTime(sampleTime.Add(-2 * time.Hour)),
		},
		Spec: gatewayv1alpha1.HTTPGatewaySpec{
			TenancyMode: gatewayv1alpha1.TenancyModeDedicated,
			Workspace:   "acme",
		},
		Status: gatewayv1alpha1.HTTPGatewayStatus{
			Phase: wellknown.PhaseRunning,
			Conditions: []metav1.Condition{{
				Type:               "Programmed",
				Status:             metav1.ConditionTrue,
				LastTransitionTime: metav1.NewTime(readyAt),
			}},
		},
	}
	ho := httpGatewayObservation(dedHTTP, sampleTime)
	if len(ho.Intervals) != 1 || !ho.Intervals[0].Start.Equal(readyAt) {
		t.Fatalf("expected gateway billing start at %s, got %+v", readyAt, ho.Intervals)
	}
}

func TestPodSubjectWithNodeCapturesQueueClassAndActualProvisioning(t *testing.T) {
	pod := runningPod(wellknown.WorkloadTrain, map[string]string{
		wellknown.LabelQueue:       wellknown.QueueSpot,
		wellknown.LabelQueueClass:  wellknown.QueueClassSpot,
		wellknown.LabelBillingMode: wellknown.BillingSpot,
	})
	sub := podSubjectWithNode(pod, wellknown.ProvisioningTidal)
	if sub.QueueClass != wellknown.QueueClassSpot || sub.ActualProvisioning != wellknown.ProvisioningTidal {
		t.Fatalf("unexpected queue/provisioning subject fields: %+v", sub)
	}

	obs := podObservationWithNode(pod, wellknown.ProvisioningOnDemand, meteringv1alpha1.MetricGPUHour, sampleTime)
	if obs.Subject.QueueClass != wellknown.QueueClassSpot || obs.Subject.ActualProvisioning != wellknown.ProvisioningOnDemand {
		t.Fatalf("unexpected observation subject: %+v", obs.Subject)
	}

	// Fallback queueClass inference when LabelQueueClass is omitted on legacy/manual spot pod.
	podFallback := runningPod(wellknown.WorkloadTrain, map[string]string{
		wellknown.LabelQueue: wellknown.QueueSpot,
	})
	subFB := podSubjectWithNode(podFallback, wellknown.ProvisioningIaaSSpot)
	if subFB.QueueClass != wellknown.QueueClassSpot || subFB.ActualProvisioning != wellknown.ProvisioningIaaSSpot {
		t.Fatalf("expected fallback queueClass spot + iaas-spot provisioning, got %+v", subFB)
	}
}
