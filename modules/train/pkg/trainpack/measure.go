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

package trainpack

import (
	"encoding/json"
	"slices"
	"strconv"
	"strings"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
)

// ncclSummaryLabel is the label nccl-tests prints its average bus bandwidth
// under: `# Avg bus bandwidth    : 312.45 OK`.
//
// The format is not guesswork — nccl-tests' src/util.cu, writeResultFooter():
//
//	PRINT("# %-20s : %g %s\n", "Avg bus bandwidth", bw[0],
//	      check_avg_bw == -1 ? "" : (bw[0] < check_avg_bw*(0.9) ? "FAILED" : "OK"));
//
// which is why the value is the first field after the colon and the tool's own
// OK/FAILED verdict, when it checked a gate, is the second.
const ncclSummaryLabel = "Avg bus bandwidth"

// MeasureMetric reads the number a benchmark reported about itself out of its
// own output.
//
// The payload is a third-party binary: it has no field to write and no API to
// call, so its output is the only channel it has. Two shapes are understood and
// the last one in the output wins, because a run prints intermediate rows
// before its summary and only the final number is the run's result:
//
//  1. nccl-tests' summary, which needs no cooperation from the payload:
//     `# Avg bus bandwidth    : 312.45 OK`.
//  2. One JSON line, for a payload that is not nccl-tests:
//     `{"metric":{"name":"tokens-per-second","value":1234.5,"unit":"tok/s"}}`
//     The wrapping key is what makes it a marker rather than a coincidence: a
//     bare `{"name":...,"value":...}` would match any structured log line that
//     happens to use those names.
//
// A run that reported nothing returns false. That is not zero and not an
// error — it is the absence of a measurement, which the caller has to report
// as such rather than paper over with a fabricated number.
func MeasureMetric(output string) (*trainv1alpha1.TrainMetric, bool) {
	for _, raw := range slices.Backward(strings.Split(output, "\n")) {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "{") {
			if m, ok := parseMetricMarker(line); ok {
				return m, true
			}
			continue
		}
		if m, ok := parseNCCLSummary(line); ok {
			return m, true
		}
	}
	return nil, false
}

// parseMetricMarker decodes the one-line JSON a cooperating payload prints.
func parseMetricMarker(line string) (*trainv1alpha1.TrainMetric, bool) {
	var marker struct {
		Metric *trainv1alpha1.TrainMetric `json:"metric"`
	}
	// The decode is deliberately strict about the shape and not about the
	// numbers: a payload that prints `{"metric":{"name":"tps","value":0}}` did
	// measure zero, and zero is a result.
	if err := json.Unmarshal([]byte(line), &marker); err != nil {
		return nil, false
	}
	if marker.Metric == nil || marker.Metric.Name == "" {
		return nil, false
	}
	return marker.Metric, true
}

// parseNCCLSummary reads nccl-tests' `# Avg bus bandwidth : <value> [OK]`.
func parseNCCLSummary(line string) (*trainv1alpha1.TrainMetric, bool) {
	if !strings.HasPrefix(line, "#") || !strings.Contains(line, ncclSummaryLabel) {
		return nil, false
	}
	_, rest, ok := strings.Cut(line, ":")
	if !ok {
		return nil, false
	}
	fields := strings.Fields(rest)
	if len(fields) == 0 {
		return nil, false
	}
	value, err := strconv.ParseFloat(fields[0], 64)
	if err != nil {
		return nil, false
	}
	// The OK/FAILED token is dropped, not interpreted: nccl-tests already
	// exits non-zero when the average misses the NCCL_TESTS_MIN_BW gate
	// (src/common.cu: `if (errors[0] || bw[0] < check_avg_bw*(0.9))`), so the
	// verdict reaches the controller as the pod's exit code. Discarding the
	// number here would lose a measurement that was in fact taken.
	return &trainv1alpha1.TrainMetric{
		Name:  trainv1alpha1.MetricBusBandwidth,
		Value: value,
		Unit:  trainv1alpha1.UnitGigabytesPerSecond,
	}, true
}

// ScalingMetric picks the one number a ladder step is ranked by out of
// everything the step reported.
//
// A ladder compares one number across worker counts, so a step's result holds
// one metric even when the payload reported several. Bus bandwidth wins when it
// is there — it is what nccl-tests measures, which is what a scale-out ladder
// asks about — and otherwise the step's own first metric is taken, with the
// rest left on the TrainJob for whoever wants them.
func ScalingMetric(metrics []trainv1alpha1.TrainMetric) *trainv1alpha1.TrainMetric {
	for i := range metrics {
		if metrics[i].Name == trainv1alpha1.MetricBusBandwidth {
			m := metrics[i]
			return &m
		}
	}
	if len(metrics) == 0 {
		return nil
	}
	m := metrics[0]
	return &m
}

// ScalingEfficiency reports how much of the baseline's number survived at a
// step's scale: the step's metric over the baseline's, or nil when the ladder
// cannot be asked that question.
//
// Each of the four ways the question can be unanswerable leaves the efficiency
// unset rather than guessed at. A step or a baseline that measured nothing has
// no numbers to divide. Two different metrics, or the same metric in two units,
// are not a scale-out loss. A metric whose scaling law the platform does not own
// would make the ratio mean something else (see scalingLawKnown). A baseline of
// zero leaves nothing to divide by.
func ScalingEfficiency(baseline, step *trainv1alpha1.TrainMetric) *float64 {
	if baseline == nil || step == nil {
		return nil
	}
	if baseline.Name != step.Name || baseline.Unit != step.Unit {
		return nil
	}
	if !scalingLawKnown(step.Name) {
		return nil
	}
	if baseline.Value == 0 {
		return nil
	}
	eff := step.Value / baseline.Value
	return &eff
}

// scalingLawKnown reports whether the platform defines how a metric behaves as
// worker counts grow, which is the whole reason a ratio to the baseline can be
// read as an efficiency.
//
// Bus bandwidth qualifies because its definition carries the rank
// normalisation: nccl-tests reports 2(n-1)/n of the algorithmic bandwidth, i.e.
// bandwidth per rank, so an ideal fabric keeps it flat and a ratio below 1 is a
// real loss. A metric that arrives in a payload's own marker has no such
// definition — a token rate should climb with workers, so the same ratio would
// be a speedup, and one field cannot mean both. Adding a metric here means
// being able to say which of the two it is; guessing that from a name is what
// this guard exists to prevent.
func scalingLawKnown(name string) bool {
	return name == trainv1alpha1.MetricBusBandwidth
}
