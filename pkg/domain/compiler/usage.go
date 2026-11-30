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

package compiler

import (
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// AggregateUsage aggregates ResourceUsage records in ns within optional [from, to]
// window and groups metrics by workload, kind, or instanceType.
func AggregateUsage(ns string, usages []unstructured.Unstructured, from, to *time.Time, groupBy string) domainv1.UsageQueryResponse {
	switch groupBy {
	case "kind", "instanceType":
	default:
		groupBy = "workload"
	}

	buckets := map[string]*domainv1.UsageBucket{}
	var totals domainv1.UsageMetrics
	matched := 0

	for i := range usages {
		u := &usages[i]
		ws := usageWindowTime(u)
		if from != nil && !ws.IsZero() && ws.Before(*from) {
			continue
		}
		if to != nil && !ws.IsZero() && ws.After(*to) {
			continue
		}
		matched++

		cpuSec, _, _ := unstructured.NestedInt64(u.Object, "status", "cpuCoreSeconds")
		memSec, _, _ := unstructured.NestedInt64(u.Object, "status", "memoryByteSeconds")
		gpuSec, _, _ := unstructured.NestedInt64(u.Object, "status", "gpuSeconds")
		stoSec, _, _ := unstructured.NestedInt64(u.Object, "status", "storageByteSeconds")
		rdmaCnt, _, _ := unstructured.NestedInt64(u.Object, "status", "allocations", "rdma")
		runHrsStr, _, _ := unstructured.NestedString(u.Object, "status", "runningHours")
		runHrs, _ := strconv.ParseFloat(runHrsStr, 64)
		if runHrs == 0 {
			runHrs = calcWindowHours(u)
		}
		costStr, _, _ := unstructured.NestedString(u.Object, "status", "cost")
		costVal, _ := strconv.ParseFloat(costStr, 64)

		cpuHrs := float64(cpuSec) / 3600.0
		memHrs := float64(memSec) / (1024.0 * 1024.0 * 1024.0 * 3600.0)
		gpuHrs := float64(gpuSec) / 3600.0
		rdmaHrs := float64(rdmaCnt) * runHrs
		stoHrs := float64(stoSec) / (1024.0 * 1024.0 * 1024.0 * 3600.0)

		if stoHrs == 0 && runHrs > 0 {
			if stoStr, ok, _ := unstructured.NestedString(u.Object, "status", "allocations", "storage"); ok && stoStr != "" {
				if q, err := resource.ParseQuantity(stoStr); err == nil {
					stoHrs = (float64(q.Value()) / (1024.0 * 1024.0 * 1024.0)) * runHrs
				}
			}
		}

		addMetrics := func(m *domainv1.UsageMetrics) {
			m.CPUCoreHours = round4(m.CPUCoreHours + cpuHrs)
			m.MemoryGiBHours = round4(m.MemoryGiBHours + memHrs)
			m.GPUHours = round4(m.GPUHours + gpuHrs)
			m.RDMAHours = round4(m.RDMAHours + rdmaHrs)
			m.StorageGiBHours = round4(m.StorageGiBHours + stoHrs)
			m.RunningHours = round4(m.RunningHours + runHrs)
			m.EstimatedCost = round4(m.EstimatedCost + costVal)
		}
		addMetrics(&totals)

		resKind, _, _ := unstructured.NestedString(u.Object, "spec", "resourceRef", "kind")
		resName, _, _ := unstructured.NestedString(u.Object, "spec", "resourceRef", "name")
		itName, _, _ := unstructured.NestedString(u.Object, "status", "instanceType")

		key := resKind + "/" + resName
		switch groupBy {
		case "kind":
			if resKind != "" {
				key = resKind
			} else {
				key = "Unknown"
			}
		case "instanceType":
			if itName != "" {
				key = itName
			} else {
				key = "custom"
			}
		}

		b := buckets[key]
		if b == nil {
			b = &domainv1.UsageBucket{Key: key, Kind: resKind}
			buckets[key] = b
		}
		addMetrics(&b.Metrics)
		b.Records++
	}

	outBuckets := make([]domainv1.UsageBucket, 0, len(buckets))
	for _, b := range buckets {
		outBuckets = append(outBuckets, *b)
	}
	sort.Slice(outBuckets, func(i, j int) bool {
		return outBuckets[i].Key < outBuckets[j].Key
	})

	resp := domainv1.UsageQueryResponse{
		Namespace:   ns,
		GroupBy:     groupBy,
		Totals:      totals,
		Buckets:     outBuckets,
		RecordCount: matched,
	}
	if from != nil {
		resp.From = from.UTC().Format(time.RFC3339)
	}
	if to != nil {
		resp.To = to.UTC().Format(time.RFC3339)
	}
	return resp
}

func usageWindowTime(u *unstructured.Unstructured) time.Time {
	for _, path := range [][]string{
		{"spec", "windowStart"},
		{"spec", "timeRange", "startTime"},
	} {
		if raw, ok, _ := unstructured.NestedString(u.Object, path...); ok && strings.TrimSpace(raw) != "" {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(raw)); err == nil {
				return t
			}
		}
	}
	return u.GetCreationTimestamp().Time
}

func calcWindowHours(u *unstructured.Unstructured) float64 {
	startRaw, _, _ := unstructured.NestedString(u.Object, "spec", "timeRange", "startTime")
	endRaw, _, _ := unstructured.NestedString(u.Object, "spec", "timeRange", "endTime")
	if startRaw == "" || endRaw == "" {
		return 0
	}
	s, err1 := time.Parse(time.RFC3339, startRaw)
	e, err2 := time.Parse(time.RFC3339, endRaw)
	if err1 != nil || err2 != nil || !e.After(s) {
		return 0
	}
	return e.Sub(s).Hours()
}

func round4(v float64) float64 {
	return math.Round(v*10000) / 10000
}
