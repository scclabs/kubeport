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

// Package meteringpack is the metering module's pure layer: price selection,
// decimal arithmetic on amounts, and usage-window aggregation. It holds no
// client.
package meteringpack

import (
	"fmt"
	"hash/fnv"
	"math/big"
	"sort"
	"time"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
)

// SelectRule picks the most specific rule for a usage fact.
//
// Specificity is scored field by field, and ties break on name so two
// equally specific rules never alternate between reconciles. An empty
// narrowing field means "any", which is less specific than a rule that names
// it: a rule for one instance type must beat the pool-wide default.
func SelectRule(rules []meteringv1alpha1.BillingRule, spec *meteringv1alpha1.UsageRecordSpec) *meteringv1alpha1.BillingRule {
	evalAt := time.Now()
	if !spec.WindowStart.IsZero() {
		evalAt = spec.WindowStart.Time
	}
	var best *meteringv1alpha1.BillingRule
	bestScore := -1
	for i := range rules {
		r := &rules[i]
		if r.Spec.Metric != spec.Metric {
			continue
		}
		if !within(r, evalAt) {
			continue
		}
		if r.Spec.ResourcePool != "" && r.Spec.ResourcePool != spec.ResourcePool {
			continue
		}
		if r.Spec.InstanceType != "" && r.Spec.InstanceType != spec.InstanceType {
			continue
		}
		if r.Spec.BillingMode != "" && r.Spec.BillingMode != spec.BillingMode {
			continue
		}
		score := specificity(r)
		if score > bestScore || (score == bestScore && best != nil && r.Name < best.Name) {
			best = r
			bestScore = score
		}
	}
	return best
}

func specificity(r *meteringv1alpha1.BillingRule) int {
	n := 0
	for _, f := range []string{r.Spec.ResourcePool, r.Spec.InstanceType, r.Spec.BillingMode} {
		if f != "" {
			n++
		}
	}
	return n
}

func within(r *meteringv1alpha1.BillingRule, now time.Time) bool {
	if r.Spec.EffectiveFrom != nil && now.Before(r.Spec.EffectiveFrom.Time) {
		return false
	}
	if r.Spec.EffectiveTo != nil && now.After(r.Spec.EffectiveTo.Time) {
		return false
	}
	return true
}

// Amount is quantity × price minus the free tier, in exact decimal arithmetic.
//
// Floating point is not an option for money: 0.1+0.2 in a bill is a support
// ticket. big.Rat does the arithmetic exactly and the decimal string is
// rounded once, at the end.
func Amount(quantity, price, freeTier string) (string, error) {
	q, ok := new(big.Rat).SetString(quantity)
	if !ok {
		return "", fmt.Errorf("quantity %q is not a decimal", quantity)
	}
	p, ok := new(big.Rat).SetString(price)
	if !ok {
		return "", fmt.Errorf("unit price %q is not a decimal", price)
	}
	billable := new(big.Rat).Set(q)
	if freeTier != "" {
		f, ok := new(big.Rat).SetString(freeTier)
		if !ok {
			return "", fmt.Errorf("free tier %q is not a decimal", freeTier)
		}
		billable.Sub(billable, f)
		if billable.Sign() < 0 {
			billable.SetInt64(0)
		}
	}
	total := new(big.Rat).Mul(billable, p)
	return formatRat(total), nil
}

// formatRat renders a rational as a decimal string with 4 places, trimmed.
func formatRat(r *big.Rat) string {
	return formatRatAt(r, 4)
}

// formatRatAt renders a rational with up to places decimals, trimmed.
//
// The collector writes an open window on every tick, so the quantity it
// stores moves; four places is the resolution a GiB-hour needs, and two is
// enough for a claim-second count.
func formatRatAt(r *big.Rat, places int) string {
	out := r.FloatString(places)
	if places > 0 {
		for len(out) > 1 && out[len(out)-1] == '0' {
			out = out[:len(out)-1]
		}
		if out[len(out)-1] == '.' {
			out = out[:len(out)-1]
		}
	}
	return out
}

// WindowKey is the stable suffix of a usage window's record name.
//
// Records are immutable facts keyed by (subject, metric, window start), so a
// reconciler that runs twice writes the same name twice instead of billing
// the customer twice.
func WindowKey(workloadKind, workloadName string, metric meteringv1alpha1.UsageMetric, start time.Time) string {
	return fmt.Sprintf("%s-%s-%s-%s", workloadKind, workloadName, metric, start.UTC().Format("20060102T150405"))
}

// RecordName is the full object name of a usage record.
func RecordName(spec *meteringv1alpha1.UsageRecordSpec) string {
	return recordNameWithVariant("", spec)
}

// RecordNameForCluster is RecordName widened by the compute cluster (and
// deterministic variant hash when instanceType/resourcePool/billingMode differ).
//
// A record's name must be unique on the cluster that holds it. Two tenants
// whose workspaces carry the same billable name — every workspace has a
// "devbox" — and whose windows start in the same hour would otherwise collide,
// and the second Create would be silently dropped as AlreadyExists. Multi-pool
// or resized workloads in the same hour also carry distinct (instanceType,
// resourcePool, billingMode) tuples and must not collide.
func RecordNameForCluster(spec *meteringv1alpha1.UsageRecordSpec, cluster string) string {
	return recordNameWithVariant(cluster, spec)
}

func recordNameWithVariant(cluster string, spec *meteringv1alpha1.UsageRecordSpec) string {
	if spec == nil {
		return RecordNameFor(cluster, "", "", "", time.Time{})
	}
	if spec.InstanceType == "" && spec.ResourcePool == "" && spec.BillingMode == "" {
		return RecordNameFor(cluster, spec.WorkloadKind, spec.WorkloadName, spec.Metric, spec.WindowStart.Time)
	}
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s", spec.InstanceType, spec.ResourcePool, spec.BillingMode)
	variant := fmt.Sprintf("%08x", h.Sum32())
	parts := []string{cluster, spec.WorkloadKind, spec.WorkloadName, string(spec.Metric), variant}
	if spec.WorkloadName == "" {
		parts = []string{cluster, spec.WorkloadKind, string(spec.Metric), variant}
	}
	return fit(parts, spec.WindowStart.Time.UTC().Format(stampLayout))
}

// CloseWindow bounds an open window at now.
func CloseWindow(start, now time.Time) (*time.Time, time.Duration) {
	if now.Before(start) {
		return nil, 0
	}
	return &now, now.Sub(start)
}

// QuantityFor converts a window's resource usage into the metric's unit.
//
// GPU and CPU are scaled to hours, storage to GiB-hours, and sandbox claims to
// seconds, because that is how each is priced: a GPU card-hour and a
// GiB-hour are different products with different tariffs.
func QuantityFor(metric meteringv1alpha1.UsageMetric, window time.Duration, units int64) (string, error) {
	switch metric {
	case meteringv1alpha1.MetricGPUHour, meteringv1alpha1.MetricCPUHour,
		meteringv1alpha1.MetricStorageGiBHour, meteringv1alpha1.MetricGatewayHour:
		return formatRat(new(big.Rat).Mul(
			new(big.Rat).SetInt64(units),
			hoursFraction(window),
		)), nil
	case meteringv1alpha1.MetricSandboxSecond:
		return formatRat(new(big.Rat).SetFrac(
			big.NewInt(int64(window)), big.NewInt(int64(time.Second)),
		)), nil
	case meteringv1alpha1.MetricRegistryGiB, meteringv1alpha1.MetricObjectGiB:
		return formatRat(new(big.Rat).SetInt64(units)), nil
	default:
		return "", fmt.Errorf("unknown metric %q", metric)
	}
}

// hoursFraction is a window expressed in hours, exactly.
func hoursFraction(window time.Duration) *big.Rat {
	return new(big.Rat).SetFrac(big.NewInt(int64(window)), big.NewInt(int64(time.Hour)))
}

// SortRecords orders records chronologically for reporting.
func SortRecords(records []meteringv1alpha1.UsageRecord) {
	sort.SliceStable(records, func(i, j int) bool {
		return records[i].Spec.WindowStart.Before(&records[j].Spec.WindowStart)
	})
}

func sanitize(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			out = append(out, r)
		case r >= 'A' && r <= 'Z':
			out = append(out, r+'a'-'A')
		default:
			out = append(out, '-')
		}
	}
	return string(out)
}
