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

package meteringpack

import (
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
)

func TestQuantityInWindowScalesByWindow(t *testing.T) {
	start := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	gpuObs := []Observation{{
		Metric:    meteringv1alpha1.MetricGPUHour,
		Intervals: []Interval{{Start: start, End: start.Add(2 * time.Hour), Units: 8}},
	}}
	got, err := QuantityInWindow(meteringv1alpha1.MetricGPUHour, gpuObs, start, start.Add(90*time.Minute))
	if err != nil || got != "12" {
		t.Fatalf("gpu-hour = %q, %v", got, err)
	}
	sbxObs := []Observation{{
		Metric:    meteringv1alpha1.MetricSandboxSecond,
		Intervals: []Interval{{Start: start, End: start.Add(30 * time.Second), Units: 1}},
	}}
	got, err = QuantityInWindow(meteringv1alpha1.MetricSandboxSecond, sbxObs, start, start.Add(time.Hour))
	if err != nil || got != "30" {
		t.Fatalf("sandbox-second = %q, %v", got, err)
	}
}

func TestRecordNameForClusterIsStable(t *testing.T) {
	start := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	spec := meteringv1alpha1.UsageRecordSpec{
		WorkloadKind: "TrainJob", WorkloadName: "llama", Metric: meteringv1alpha1.MetricGPUHour,
		WindowStart: metav1.NewTime(start),
	}
	first := RecordNameForCluster(&spec, "")
	if first != "trainjob-llama-gpu-hour-20260301t100000" {
		t.Fatalf("RecordNameForCluster = %q", first)
	}
	// The same fact in a different (but equivalent) spec value must produce
	// the same name: a retry cannot double-bill.
	again := spec
	if RecordNameForCluster(&again, "") != first {
		t.Fatal("record naming is not deterministic")
	}

	// QueueClass and ActualProvisioning distinguish spot waterfall records on different node tiers.
	specOD := spec
	specOD.InstanceType = "8xh800"
	specOD.QueueClass = "spot"
	specOD.ActualProvisioning = "ondemand"
	specTidal := specOD
	specTidal.ActualProvisioning = "tidal"
	if RecordNameForCluster(&specOD, "") == RecordNameForCluster(&specTidal, "") {
		t.Fatalf("expected distinct record names across provisioning tiers, both %q", RecordNameForCluster(&specOD, ""))
	}
}
