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
	"fmt"
	"math/big"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	meteringv1alpha1 "github.com/scclabs/kubeport/apis/metering/v1alpha1"
)

// MaxNameLength is the DNS-1123 length limit on an object name.
const MaxNameLength = 63

// stampLayout is the fixed-width window-start suffix of a record name. It is
// UTC, so a record name does not change when the operator moves the cluster's
// time zone, and it sorts lexicographically in time order.
const stampLayout = "20060102T150405"

// RecordNameFor is the object name of the record closing one window.
//
// The name is the idempotency key, so it must contain everything that makes
// two records different and nothing that makes the same record differ between
// two runs: cluster, kind, subject, metric and the window's start. The window
// end is deliberately absent — the open window is reopened and rewritten on
// every tick, and a name that moved with `now` would write a new record per
// sample and bill the same hours again under each.
//
// Storage is billed per tenant rather than per disk and carries no name, so
// its kind ("Workspace") and the cluster are what identify it.
//
// The result is a DNS-1123 label: lower case, dot-separated groups of
// alphanumerics and dashes, at most 63 characters. WindowKey — the format
// this module has always emitted — defines the stamp, so the two stay mutually
// recognizable.
func RecordNameFor(cluster, kind, name string, metric meteringv1alpha1.UsageMetric, start time.Time) string {
	parts := []string{cluster, kind, name, string(metric)}
	if name == "" {
		parts = []string{cluster, kind, string(metric)}
	}
	return fit(parts, start.UTC().Format(stampLayout))
}

// fit joins parts with the stamp and trims to a legal name length.
//
// The stamp is the only part that cannot be shortened without losing the
// idempotency key, so the trim comes off the variable middle (the subject's
// own name, usually) and never off the tail. A collision created by the trim
// is still a collision between two different subjects in the same hour, which
// is the same failure the schema would have if it allowed 250-character names.
func fit(parts []string, stamp string) string {
	// sanitize lower-cases, which is the DNS-1123 rule every record name must
	// satisfy anyway. The trim is measured against the sanitized stamp, since
	// lower case is what ends up in the name.
	stamp = sanitize(stamp)
	out := sanitize(strings.Join(append(parts, stamp), "-"))
	out = strings.Trim(out, "-")
	if len(out) <= MaxNameLength {
		return out
	}
	return strings.Trim(out[:MaxNameLength-len(stamp)-1], "-") + "-" + stamp
}

// ResourceUnits converts one container's requested quantity of a resource
// into whole units of the metric that prices it.
//
// CPU is requested in cores and fractions of a core; a milli-core is a real
// request, so it is carried in thousandths and scaled in the caller rather
// than rounded down to zero. GPUs are whole devices — a device plugin does not
// admit a fractional request in the kubeport API — so a fractional request is
// rounded up, because capacity that is held but not counted is capacity given
// away.
func ResourceUnits(res corev1.ResourceList, metric meteringv1alpha1.UsageMetric) int64 {
	switch metric {
	case meteringv1alpha1.MetricCPUHour:
		q, ok := res[corev1.ResourceCPU]
		if !ok {
			return 0
		}
		milli := q.MilliValue()
		if milli <= 0 {
			return 0
		}
		return milli
	case meteringv1alpha1.MetricGPUHour:
		var total int64
		for key, q := range res {
			if !isGPUResource(key) {
				continue
			}
			if v := q.Value(); v > 0 {
				total += v
			}
		}
		return total
	default:
		return 0
	}
}

// CPUScale is the divisor that turns ResourceUnits' milli-cores into cores.
const CPUScale = 1000

// ContainerUnits is the unit count of one pod's containers for a metric.
//
// In Kubernetes, both CPU requests and extended resources such as GPUs are
// allocated exclusively per container and summed across all regular containers
// in a pod.
func ContainerUnits(containers []corev1.Container, metric meteringv1alpha1.UsageMetric) int64 {
	var total int64
	for i := range containers {
		total += ResourceUnits(containers[i].Resources.Requests, metric)
	}
	return total
}

// PodUnits returns the effective pod-level resource reservation for a metric,
// following Kubernetes scheduling semantics:
//
//	effective = max(sum(regular containers) + sum(sidecar init containers),
//	                max over non-sidecar init container i of (sidecars_before_i + init_i))
func PodUnits(spec *corev1.PodSpec, metric meteringv1alpha1.UsageMetric) int64 {
	if spec == nil {
		return 0
	}
	regular := ContainerUnits(spec.Containers, metric)
	var sidecars, maxInit int64
	for i := range spec.InitContainers {
		ic := &spec.InitContainers[i]
		u := ResourceUnits(ic.Resources.Requests, metric)
		if ic.RestartPolicy != nil && *ic.RestartPolicy == corev1.ContainerRestartPolicyAlways {
			sidecars += u
			if sidecars > maxInit {
				maxInit = sidecars
			}
		} else if peak := sidecars + u; peak > maxInit {
			maxInit = peak
		}
	}
	if total := regular + sidecars; total > maxInit {
		return total
	}
	return maxInit
}

// isGPUResource reports whether a resource name is an accelerator request.
//
// Device plugins register accelerators as "<vendor>/gpu" (nvidia.com/gpu,
// amd.com/gpu) and the platform's own alias is the bare "gpu"; the flavor's
// GPU type is passed through verbatim when it contains a slash, which is why
// this matches on the suffix rather than on a fixed list of vendors.
func isGPUResource(name corev1.ResourceName) bool {
	s := string(name)
	if s == "gpu" {
		return true
	}
	vendor, base, ok := strings.Cut(s, "/")
	return ok && vendor != "" && (base == "gpu" || strings.HasSuffix(base, "-gpu"))
}

// GiB is the number of GiB a storage quantity holds, rounded up.
func GiB(q resource.Quantity) int64 {
	const gib = int64(1) << 30
	bytes := q.Value()
	g := bytes / gib
	if bytes%gib != 0 {
		g++
	}
	return g
}

// AtLeast reports whether decimal a is not smaller than decimal b.
//
// Quantities are decimal strings by API contract, so the comparison parses
// them; a stored value that does not parse is treated as smaller, which
// rewrites it with a value that does.
func AtLeast(a, b string) bool {
	ra, okA := new(big.Rat).SetString(a)
	rb, okB := new(big.Rat).SetString(b)
	if !okA || !okB {
		return false
	}
	return ra.Cmp(rb) >= 0
}

// unknownMetric keeps every switch over the metric set honest: a metric added
// to the API without a collector rule fails loudly instead of billing zero.
func unknownMetric(metric meteringv1alpha1.UsageMetric) error {
	return fmt.Errorf("unknown metric %q", metric)
}
