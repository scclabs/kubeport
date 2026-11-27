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
	"math/big"
	"sort"
	"time"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
)

// Interval is one span during which a subject held a fixed number of Units.
//
// Every measurement the collector makes lands here: a running pod is one
// interval holding its CPU cores or GPU cards, a bound PVC one holding its
// GiB, a claimed sandbox one holding a single unit. Because Units is constant
// by construction, "how much did this subject use" is exactly Units × the
// length of the interval's intersection with the window — no integration, no
// sampling error, and the answer does not depend on when the collector happen
// to run.
type Interval struct {
	Start time.Time
	End   time.Time
	Units int64
	// ResourceID identifies the concrete object (pod UID, PVC UID, claim UID)
	// that produced this span. Spans sharing a ResourceID (including empty) are
	// deduplicated via Union; spans with distinct non-empty ResourceIDs belong
	// to distinct concurrently held resources (for example multiple pods in a
	// TrainJob gang or multiple PVCs in a Workspace) and are summed.
	ResourceID string
}

// Duration is the interval's length, or zero for an empty one.
func (i Interval) Duration() time.Duration {
	if i.End.Before(i.Start) {
		return 0
	}
	return i.End.Sub(i.Start)
}

// Observation is everything one scan of the cluster learned about one
// subject and one metric.
type Observation struct {
	// Subject identifies the billed object.
	Subject Subject
	// Metric is the dimension being observed.
	Metric meteringv1alpha1.UsageMetric
	// Intervals are the spans the subject existed, each with its unit count.
	Intervals []Interval
	// Leftover is usage the intervals cannot express: storage capacity held
	// by something we never observed starting (a PVC that was already bound
	// before the collector was ever deployed). It is billed at this size for
	// every window until observation catches up. It stays separate from the
	// intervals so a later, better observation can supersede it instead of
	// being added on top of a guess.
	Leftover int64
}

// EarliestStart is the first moment the subject is known to have existed.
func EarliestStart(obs []Observation) (time.Time, bool) {
	var (
		first time.Time
		seen  bool
	)
	for i := range obs {
		for _, iv := range obs[i].Intervals {
			if !seen || iv.Start.Before(first) {
				first, seen = iv.Start, true
			}
		}
	}
	return first, seen
}

// Merge folds observations of the same subject and metric into one.
//
// Two pods of a training gang are one workload holding the gang's GPUs, not
// two workloads: merging is what makes the record name stable across a pod
// restart under the same controller.
func Merge(obs []Observation) []Observation {
	index := map[string]int{}
	out := make([]Observation, 0, len(obs))
	for i := range obs {
		o := &obs[i]
		key := o.Subject.Key() + "\x00" + string(o.Metric)
		i, ok := index[key]
		if !ok {
			index[key] = len(out)
			subj := o.Subject
			if len(subj.ExternalLabels) > 0 {
				cp := make(map[string]string, len(subj.ExternalLabels))
				for k, v := range subj.ExternalLabels {
					cp[k] = v
				}
				subj.ExternalLabels = cp
			}
			out = append(out, Observation{Subject: subj, Metric: o.Metric})
			i = len(out) - 1
		} else if len(o.Subject.ExternalLabels) > 0 {
			if out[i].Subject.ExternalLabels == nil {
				out[i].Subject.ExternalLabels = make(map[string]string, len(o.Subject.ExternalLabels))
			}
			for k, v := range o.Subject.ExternalLabels {
				if _, exists := out[i].Subject.ExternalLabels[k]; !exists {
					out[i].Subject.ExternalLabels[k] = v
				}
			}
		}
		out[i].Intervals = append(out[i].Intervals, o.Intervals...)
		out[i].Leftover += o.Leftover
	}
	return out
}

// Union sorts intervals and merges those that overlap or touch, so a subject
// that was observed by two sources — or observed twice after a restart
// recomputed from scratch — is still counted once.
func Union(in []Interval) []Interval {
	kept := make([]Interval, 0, len(in))
	for _, i := range in {
		if i.Units > 0 && i.Duration() > 0 {
			kept = append(kept, i)
		}
	}
	if len(kept) == 0 {
		return nil
	}
	sort.Slice(kept, func(a, b int) bool {
		if kept[a].Start.Equal(kept[b].Start) {
			return kept[a].End.Before(kept[b].End)
		}
		return kept[a].Start.Before(kept[b].Start)
	})
	out := []Interval{kept[0]}
	for _, i := range kept[1:] {
		last := &out[len(out)-1]
		if i.Start.After(last.End) || i.Units != last.Units {
			out = append(out, i)
			continue
		}
		if i.End.After(last.End) {
			last.End = i.End
		}
	}
	return out
}

// groupByResource partitions intervals by ResourceID so Union deduplicates
// repeated observations of the same concrete resource without collapsing
// distinct concurrent resources (e.g. multiple pods in a TrainJob or multiple
// PVCs in a Workspace) into one.
func groupByResource(obs []Observation) [][]Interval {
	index := map[string]int{}
	var groups [][]Interval
	for i := range obs {
		for _, iv := range obs[i].Intervals {
			idx, ok := index[iv.ResourceID]
			if !ok {
				idx = len(groups)
				index[iv.ResourceID] = idx
				groups = append(groups, nil)
			}
			groups[idx] = append(groups[idx], iv)
		}
	}
	return groups
}

// QuantityInWindow is the metric's amount for one window.
//
// Rate metrics (card-hours, core-hours, GiB-hours, claim-seconds) integrate
// Units over the part of the window each interval covers, so a window that
// samples a pod for 20 minutes bills 20 minutes and one that sees it for the
// whole hour bills the hour. Gauge metrics (the GiB dimensions, which are
// priced per unit held rather than per unit held per hour) take the largest
// simultaneous holding inside the window, never a sum across stale entries.
func QuantityInWindow(metric meteringv1alpha1.UsageMetric, obs []Observation, windowStart, windowEnd time.Time) (string, error) {
	if !windowEnd.After(windowStart) {
		return "", nil
	}

	switch metric {
	case meteringv1alpha1.MetricRegistryGiB, meteringv1alpha1.MetricObjectGiB:
		return formatRat(new(big.Rat).SetInt64(GaugeInWindow(obs, windowStart, windowEnd))), nil
	case meteringv1alpha1.MetricGPUHour, meteringv1alpha1.MetricCPUHour,
		meteringv1alpha1.MetricStorageGiBHour, meteringv1alpha1.MetricSandboxSecond,
		meteringv1alpha1.MetricGatewayHour:
	default:
		return "", unknownMetric(metric)
	}

	// Intervals are unioned per ResourceID before integration: duplicate
	// observations of the same pod/PVC count once, while distinct concurrent
	// pods or PVCs under one subject sum together.
	total := new(big.Rat)
	for _, spans := range groupByResource(obs) {
		u := Union(spans)
		for i := range u {
			overlap := overlapOf(u[i], windowStart, windowEnd)
			if overlap <= 0 {
				continue
			}
			part := new(big.Rat).Mul(rateUnits(metric, u[i].Units), inTimeUnit(metric, overlap))
			total.Add(total, part)
		}
	}
	for i := range obs {
		if obs[i].Leftover > 0 {
			total.Add(total, new(big.Rat).Mul(
				rateUnits(metric, obs[i].Leftover),
				inTimeUnit(metric, windowEnd.Sub(windowStart)),
			))
		}
	}
	return formatRat(total), nil
}

// rateUnits expresses an interval's raw unit count in the metric's own unit.
//
// CPU is carried as milli-cores so a 500m request is not rounded away, and
// claim-seconds are carried as seconds rather than hours because that is the
// unit the metric is declared and priced in; the other rate metrics count
// whole things already (cards, GiB) and are scaled by an hour-long window.
func rateUnits(metric meteringv1alpha1.UsageMetric, units int64) *big.Rat {
	if metric == meteringv1alpha1.MetricCPUHour {
		return new(big.Rat).SetFrac(big.NewInt(units), big.NewInt(CPUScale))
	}
	return new(big.Rat).SetInt64(units)
}

// scaleOf is the divisor that converts an overlap to the metric's time unit.
//
// Hours are the billing unit for everything except claim-seconds, which is
// priced per second and so must not be divided by 3600.
func scaleOf(metric meteringv1alpha1.UsageMetric) int64 {
	if metric == meteringv1alpha1.MetricSandboxSecond {
		return int64(time.Second)
	}
	return int64(time.Hour)
}

// inTimeUnit is d expressed as a fraction of the metric's billing unit.
func inTimeUnit(metric meteringv1alpha1.UsageMetric, d time.Duration) *big.Rat {
	return new(big.Rat).SetFrac(big.NewInt(int64(d)), big.NewInt(scaleOf(metric)))
}

// overlapOf is how much of interval i falls inside [start, end).
func overlapOf(i Interval, start, end time.Time) time.Duration {
	from := i.Start
	if from.Before(start) {
		from = start
	}
	to := i.End
	if to.After(end) {
		to = end
	}
	if !to.After(from) {
		return 0
	}
	return to.Sub(from)
}

// GaugeInWindow is the peak holding for a gauge metric inside a window.
func GaugeInWindow(obs []Observation, windowStart, windowEnd time.Time) int64 {
	type edge struct {
		at    time.Time
		delta int64
	}
	var edges []edge
	for _, group := range groupByResource(obs) {
		spans := Union(group)
		for j := range spans {
			if overlapOf(spans[j], windowStart, windowEnd) <= 0 {
				continue
			}
			edges = append(edges, edge{at: spans[j].Start, delta: spans[j].Units},
				edge{at: spans[j].End, delta: -spans[j].Units})
		}
	}
	sort.SliceStable(edges, func(a, b int) bool {
		if edges[a].at.Equal(edges[b].at) {
			return edges[a].delta < edges[b].delta
		}
		return edges[a].at.Before(edges[b].at)
	})

	var (
		live, peak int64
	)
	for _, e := range edges {
		live += e.delta
		if live > peak {
			peak = live
		}
	}
	for i := range obs {
		if obs[i].Leftover > peak {
			peak = obs[i].Leftover
		}
	}
	return peak
}

// PeriodStart floors t to the start of the metering period that contains it.
//
// Periods are hour-aligned in UTC because an hour is the unit every rate
// metric is priced in: a window that is exactly one hour long makes the
// quantity a record states equal to the units it held, which is the form an
// operator can check against a bill by hand.
func PeriodStart(t time.Time) time.Time {
	return t.UTC().Truncate(time.Hour)
}

// PeriodEnd is the end of the period that starts at t.
func PeriodEnd(t time.Time) time.Time {
	return PeriodStart(t).Add(time.Hour)
}

// PeriodsBetween lists the periods that a subject observed from first may
// have been active in, up to and including the one containing now.
//
// The collector needs this after a restart: periods it missed are recomputed
// from live cluster state rather than left as a hole in the bill.
func PeriodsBetween(first, now time.Time) []time.Time {
	if now.Before(first) {
		return nil
	}
	var out []time.Time
	for p := PeriodStart(first); !p.After(PeriodStart(now)); p = p.Add(time.Hour) {
		out = append(out, p)
	}
	return out
}

// Subject identifies the object a record bills.
type Subject struct {
	// Workspace is the tenant.
	Workspace string
	// Kind and Name are the CRD kind and object name. For storage, which is
	// billed per tenant rather than per disk, Kind is "Workspace" and Name is
	// empty.
	Kind string
	Name string
	// InstanceType, ResourcePool, BillingMode, QueueClass and ActualProvisioning
	// are dimension labels attached to the physical UsageRecord for downstream rating.
	InstanceType       string
	ResourcePool       string
	BillingMode        string
	QueueClass         string
	ActualProvisioning string
	// ExternalLabels carries opaque upstream product metadata passed through
	// from workload/storage annotations into UsageRecord.Spec.ExternalLabels.
	ExternalLabels map[string]string
}

// Key is a stable join key for observations of one subject.
func (s *Subject) Key() string {
	return s.Workspace + "\x00" + s.Kind + "\x00" + s.Name +
		"\x00" + s.InstanceType + "\x00" + s.ResourcePool + "\x00" + s.BillingMode +
		"\x00" + s.QueueClass + "\x00" + s.ActualProvisioning
}

// Empty reports whether the subject names no billable object at all.
func (s *Subject) Empty() bool {
	return s.Workspace == "" || s.Kind == ""
}
