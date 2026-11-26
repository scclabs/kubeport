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

package kubeutil

import (
	"testing"
	"time"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func TestEvaluateTidalAvailabilityDailyLifecycle(t *testing.T) {
	sh, err := time.LoadLocation("Asia/Shanghai")
	if err != nil {
		t.Fatal(err)
	}
	preDrain := int32(600) // 10 minutes
	spec := &workspacev1alpha1.ResourcePoolAvailabilitySpec{
		Kind:            workspacev1alpha1.ResourcePoolAvailabilityTidal,
		DesiredState:    workspacev1alpha1.ResourcePoolDesiredAuto,
		Timezone:        "Asia/Shanghai",
		OnlineCron:      "0 21 * * *",
		DrainStartCron:  "30 7 * * *",
		OfflineCron:     "0 8 * * *",
		PreDrainSeconds: &preDrain,
	}

	// 21:00 with nodes joined -> Online, WindowOpen=true, next transition 07:30 next day.
	ev := EvaluateTidalAvailability(spec, time.Date(2026, 11, 26, 21, 5, 0, 0, sh), 8, 2)
	if ev.State != workspacev1alpha1.ResourcePoolAvailabilityStateOnline || !ev.WindowOpen || ev.Drained {
		t.Fatalf("21:05 eval = %+v", ev)
	}
	if ev.NextTransitionAt == nil || !ev.NextTransitionAt.Equal(time.Date(2026, 11, 27, 7, 30, 0, 0, sh)) {
		t.Fatalf("21:05 nextTransition = %v, want 2026-11-27 07:30", ev.NextTransitionAt)
	}

	// 21:05 with 0 nodes -> Offline (WaitingForNodes), WindowOpen=false.
	evNoNodes := EvaluateTidalAvailability(spec, time.Date(2026, 11, 26, 21, 5, 0, 0, sh), 0, 0)
	if evNoNodes.State != workspacev1alpha1.ResourcePoolAvailabilityStateOffline || evNoNodes.WindowOpen || evNoNodes.Reason != "WaitingForNodes" {
		t.Fatalf("21:05 no nodes eval = %+v", evNoNodes)
	}

	// 07:35 -> PreDrain (within 10m of 07:30), next transition 07:40.
	evPre := EvaluateTidalAvailability(spec, time.Date(2026, 11, 27, 7, 35, 0, 0, sh), 8, 3)
	if evPre.State != workspacev1alpha1.ResourcePoolAvailabilityStatePreDrain || evPre.WindowOpen || evPre.Drained {
		t.Fatalf("07:35 eval = %+v", evPre)
	}
	if evPre.NextTransitionAt == nil || !evPre.NextTransitionAt.Equal(time.Date(2026, 11, 27, 7, 40, 0, 0, sh)) {
		t.Fatalf("07:35 nextTransition = %v, want 07:40", evPre.NextTransitionAt)
	}

	// 07:42 with active workloads -> Draining, Drained=false.
	evDrain := EvaluateTidalAvailability(spec, time.Date(2026, 11, 27, 7, 42, 0, 0, sh), 8, 2)
	if evDrain.State != workspacev1alpha1.ResourcePoolAvailabilityStateDraining || evDrain.WindowOpen || evDrain.Drained {
		t.Fatalf("07:42 eval = %+v", evDrain)
	}

	// 07:50 with 0 active workloads and 8 nodes -> Drained, Drained=true.
	evDrained := EvaluateTidalAvailability(spec, time.Date(2026, 11, 27, 7, 50, 0, 0, sh), 8, 0)
	if evDrained.State != workspacev1alpha1.ResourcePoolAvailabilityStateDrained || evDrained.WindowOpen || !evDrained.Drained {
		t.Fatalf("07:50 eval = %+v", evDrained)
	}

	// 08:05 with nodes still attached -> still Drained (handoff still safe until nodes leave).
	evHold := EvaluateTidalAvailability(spec, time.Date(2026, 11, 27, 8, 5, 0, 0, sh), 8, 0)
	if evHold.State != workspacev1alpha1.ResourcePoolAvailabilityStateDrained || !evHold.Drained {
		t.Fatalf("08:05 nodes present eval = %+v", evHold)
	}

	// 08:10 after nodes leave -> Offline, next transition 21:00.
	evOff := EvaluateTidalAvailability(spec, time.Date(2026, 11, 27, 8, 10, 0, 0, sh), 0, 0)
	if evOff.State != workspacev1alpha1.ResourcePoolAvailabilityStateOffline || evOff.WindowOpen || !evOff.Drained {
		t.Fatalf("08:10 eval = %+v", evOff)
	}
	if evOff.NextTransitionAt == nil || !evOff.NextTransitionAt.Equal(time.Date(2026, 11, 27, 21, 0, 0, 0, sh)) {
		t.Fatalf("08:10 nextTransition = %v, want 21:00", evOff.NextTransitionAt)
	}
}

func TestEvaluateTidalAvailabilityDesiredOverridesAndNoCron(t *testing.T) {
	sh, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 11, 26, 22, 0, 0, 0, sh)

	// Emergency drain override during online cron window.
	spec := &workspacev1alpha1.ResourcePoolAvailabilitySpec{
		Kind:         workspacev1alpha1.ResourcePoolAvailabilityTidal,
		DesiredState: workspacev1alpha1.ResourcePoolDesiredDrain,
		OnlineCron:   "0 21 * * *",
	}
	ev := EvaluateTidalAvailability(spec, now, 4, 1)
	if ev.State != workspacev1alpha1.ResourcePoolAvailabilityStateDraining || ev.WindowOpen {
		t.Fatalf("emergency drain eval = %+v", ev)
	}
	evClean := EvaluateTidalAvailability(spec, now, 4, 0)
	if evClean.State != workspacev1alpha1.ResourcePoolAvailabilityStateDrained || !evClean.Drained {
		t.Fatalf("emergency drained eval = %+v", evClean)
	}

	// Online override during daytime offline window.
	spec.DesiredState = workspacev1alpha1.ResourcePoolDesiredOnline
	evKeep := EvaluateTidalAvailability(spec, time.Date(2026, 11, 27, 10, 0, 0, 0, sh), 4, 0)
	if evKeep.State != workspacev1alpha1.ResourcePoolAvailabilityStateOnline || !evKeep.WindowOpen {
		t.Fatalf("online override eval = %+v", evKeep)
	}

	// Event-driven tidal pool with no crons configured.
	noCron := &workspacev1alpha1.ResourcePoolAvailabilitySpec{
		Kind:         workspacev1alpha1.ResourcePoolAvailabilityTidal,
		DesiredState: workspacev1alpha1.ResourcePoolDesiredAuto,
	}
	if ev := EvaluateTidalAvailability(noCron, now, 2, 0); ev.State != workspacev1alpha1.ResourcePoolAvailabilityStateOnline {
		t.Fatalf("no-cron with nodes = %+v, want Online", ev)
	}
	if ev := EvaluateTidalAvailability(noCron, now, 0, 0); ev.State != workspacev1alpha1.ResourcePoolAvailabilityStateOffline {
		t.Fatalf("no-cron without nodes = %+v, want Offline", ev)
	}
}

func TestPoolAllowsAutoAllocateAndGracePeriod(t *testing.T) {
	elastic := &workspacev1alpha1.ResourcePool{Spec: workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingElastic}}
	spot := &workspacev1alpha1.ResourcePool{Spec: workspacev1alpha1.ResourcePoolSpec{BillingMode: wellknown.BillingSpot}}
	tidal := &workspacev1alpha1.ResourcePool{
		Spec: workspacev1alpha1.ResourcePoolSpec{
			BillingMode:  wellknown.BillingElastic,
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{Kind: workspacev1alpha1.ResourcePoolAvailabilityTidal},
		},
	}
	if !PoolAllowsAutoAllocate(elastic) {
		t.Fatal("elastic AlwaysOn pool should allow autoAllocate")
	}
	if PoolAllowsAutoAllocate(spot) {
		t.Fatal("spot pool must disallow autoAllocate by default")
	}
	if PoolAllowsAutoAllocate(tidal) {
		t.Fatal("tidal pool must disallow autoAllocate by default")
	}
	allow := true
	tidal.Spec.Availability.AllowAutoAllocate = &allow
	if !PoolAllowsAutoAllocate(tidal) {
		t.Fatal("explicit allowAutoAllocate=true must override tidal default")
	}

	if got := EffectiveTerminationGracePeriod(nil, &elastic.Spec); got != nil {
		t.Fatalf("AlwaysOn pool grace = %v, want nil", *got)
	}
	if got := EffectiveTerminationGracePeriod(nil, &tidal.Spec); got == nil || *got != DefaultTidalGracePeriodSeconds {
		t.Fatalf("Tidal default grace = %v, want %d", got, DefaultTidalGracePeriodSeconds)
	}
	customPoolGrace := int32(1200)
	tidal.Spec.Availability.GracePeriodSeconds = &customPoolGrace
	if got := EffectiveTerminationGracePeriod(nil, &tidal.Spec); got == nil || *got != 1200 {
		t.Fatalf("Tidal custom grace = %v, want 1200", got)
	}
	explicit := int64(300)
	if got := EffectiveTerminationGracePeriod(&explicit, &tidal.Spec); got == nil || *got != 300 {
		t.Fatalf("explicit grace = %v, want 300", got)
	}
}
