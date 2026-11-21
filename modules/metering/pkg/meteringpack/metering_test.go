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

func TestAmountIsExactDecimal(t *testing.T) {
	// 3 GPU-hours at 12.5 CNY, no free tier.
	got, err := Amount("3", "12.5", "")
	if err != nil || got != "37.5" {
		t.Fatalf("Amount = %q, %v", got, err)
	}
	// A free tier larger than the usage must bill zero, not negative.
	got, err = Amount("2", "10", "5")
	if err != nil || got != "0" {
		t.Fatalf("free-tier Amount = %q, %v", got, err)
	}
	if _, err := Amount("abc", "1", ""); err == nil {
		t.Fatal("a non-decimal quantity must be rejected")
	}
}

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

func TestSelectRulePrefersSpecificity(t *testing.T) {
	rules := []meteringv1alpha1.BillingRule{
		{ObjectMeta: metav1.ObjectMeta{Name: "pool"}, Spec: meteringv1alpha1.BillingRuleSpec{
			Metric: meteringv1alpha1.MetricGPUHour, ResourcePool: "h800", UnitPrice: "10"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "flavor"}, Spec: meteringv1alpha1.BillingRuleSpec{
			Metric: meteringv1alpha1.MetricGPUHour, ResourcePool: "h800", InstanceType: "8xh800", UnitPrice: "12"}},
		{ObjectMeta: metav1.ObjectMeta{Name: "other-pool"}, Spec: meteringv1alpha1.BillingRuleSpec{
			Metric: meteringv1alpha1.MetricGPUHour, ResourcePool: "a100", UnitPrice: "1"}},
	}
	got := SelectRule(rules, &meteringv1alpha1.UsageRecordSpec{
		Metric: meteringv1alpha1.MetricGPUHour, ResourcePool: "h800", InstanceType: "8xh800",
	})
	if got == nil || got.Name != "flavor" {
		t.Fatalf("rule = %v", got)
	}
	if got := SelectRule(rules, &meteringv1alpha1.UsageRecordSpec{
		Metric: meteringv1alpha1.MetricCPUHour, ResourcePool: "h800",
	}); got != nil {
		t.Fatalf("a CPU record must not match a GPU rule: %v", got)
	}
}

func TestSelectRuleUsesWindowStart(t *testing.T) {
	jan1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	feb1 := time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC)
	mar1 := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	rules := []meteringv1alpha1.BillingRule{
		{ObjectMeta: metav1.ObjectMeta{Name: "jan-rate"}, Spec: meteringv1alpha1.BillingRuleSpec{
			Metric: meteringv1alpha1.MetricGPUHour, UnitPrice: "10",
			EffectiveFrom: &metav1.Time{Time: jan1},
			EffectiveTo:   &metav1.Time{Time: feb1.Add(-time.Second)},
		}},
		{ObjectMeta: metav1.ObjectMeta{Name: "feb-rate"}, Spec: meteringv1alpha1.BillingRuleSpec{
			Metric: meteringv1alpha1.MetricGPUHour, UnitPrice: "15",
			EffectiveFrom: &metav1.Time{Time: feb1},
			EffectiveTo:   &metav1.Time{Time: mar1},
		}},
	}
	janRecord := &meteringv1alpha1.UsageRecordSpec{
		Metric:      meteringv1alpha1.MetricGPUHour,
		WindowStart: metav1.NewTime(jan1.Add(48 * time.Hour)),
	}
	got := SelectRule(rules, janRecord)
	if got == nil || got.Name != "jan-rate" {
		t.Fatalf("historical Jan record matched %v, want jan-rate", got)
	}
	febRecord := &meteringv1alpha1.UsageRecordSpec{
		Metric:      meteringv1alpha1.MetricGPUHour,
		WindowStart: metav1.NewTime(feb1.Add(48 * time.Hour)),
	}
	got = SelectRule(rules, febRecord)
	if got == nil || got.Name != "feb-rate" {
		t.Fatalf("Feb record matched %v, want feb-rate", got)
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
}
