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

// Package meteringpack is the metering module's pure layer: interval math,
// usage-window aggregation, and deterministic record naming. It holds no client.
package meteringpack

import (
	"fmt"
	"hash/fnv"
	"math/big"
	"time"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
)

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

// RecordNameForCluster returns the deterministic object name of a usage record,
// qualified by compute cluster and a variant hash when
// instanceType/resourcePool/billingMode tiers differ.
//
// A record's name must be unique on the cluster that holds it. Two tenants
// whose workspaces carry the same billable name — every workspace has a
// "devbox" — and whose windows start in the same hour would otherwise collide,
// and the second Create would be silently dropped as AlreadyExists. Multi-pool
// or resized workloads in the same hour also carry distinct (instanceType,
// resourcePool, billingMode) tuples and must not collide.
func RecordNameForCluster(spec *meteringv1alpha1.UsageRecordSpec, cluster string) string {
	if spec == nil {
		return RecordNameFor(cluster, "", "", "", time.Time{})
	}
	if spec.InstanceType == "" && spec.ResourcePool == "" && spec.BillingMode == "" &&
		spec.QueueClass == "" && spec.ActualProvisioning == "" {
		return RecordNameFor(cluster, spec.WorkloadKind, spec.WorkloadName, spec.Metric, spec.WindowStart.Time)
	}
	h := fnv.New32a()
	_, _ = fmt.Fprintf(h, "%s\x00%s\x00%s", spec.InstanceType, spec.ResourcePool, spec.BillingMode)
	if spec.QueueClass != "" || spec.ActualProvisioning != "" {
		_, _ = fmt.Fprintf(h, "\x00%s\x00%s", spec.QueueClass, spec.ActualProvisioning)
	}
	variant := fmt.Sprintf("%08x", h.Sum32())
	parts := []string{cluster, spec.WorkloadKind, spec.WorkloadName, string(spec.Metric), variant}
	if spec.WorkloadName == "" {
		parts = []string{cluster, spec.WorkloadKind, string(spec.Metric), variant}
	}
	return fit(parts, spec.WindowStart.Time.UTC().Format(stampLayout))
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
