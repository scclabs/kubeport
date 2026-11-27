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

func TestQuantityForScalesByWindow(t *testing.T) {
	got, err := QuantityFor(meteringv1alpha1.MetricGPUHour, 90*time.Minute, 8)
	if err != nil || got != "12" {
		t.Fatalf("gpu-hour = %q, %v", got, err)
	}
	got, err = QuantityFor(meteringv1alpha1.MetricSandboxSecond, 30*time.Second, 1)
	if err != nil || got != "30" {
		t.Fatalf("sandbox-second = %q, %v", got, err)
	}
}

func TestRecordNameIsStable(t *testing.T) {
	start := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	spec := meteringv1alpha1.UsageRecordSpec{
		WorkloadKind: "TrainJob", WorkloadName: "llama", Metric: meteringv1alpha1.MetricGPUHour,
		WindowStart: metav1.NewTime(start),
	}
	first := RecordName(&spec)
	if first != "trainjob-llama-gpu-hour-20260301t100000" {
		t.Fatalf("RecordName = %q", first)
	}
	// The same fact in a different (but equivalent) spec value must produce
	// the same name: a retry cannot double-bill.
	again := spec
	if RecordName(&again) != first {
		t.Fatal("record naming is not deterministic")
	}

	// QueueClass and ActualProvisioning distinguish spot waterfall records on different node tiers.
	specOD := spec
	specOD.InstanceType = "8xh800"
	specOD.QueueClass = "spot"
	specOD.ActualProvisioning = "ondemand"
	specTidal := specOD
	specTidal.ActualProvisioning = "tidal"
	if RecordName(&specOD) == RecordName(&specTidal) {
		t.Fatalf("expected distinct record names across provisioning tiers, both %q", RecordName(&specOD))
	}
}
