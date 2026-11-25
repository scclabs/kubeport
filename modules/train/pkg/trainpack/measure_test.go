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
	"math"
	"testing"

	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
)

// ncclOutput is the shape all_reduce_perf prints on rank 0, down to the
// trailing space nccl leaves where its OK/FAILED verdict goes when no
// NCCL_TESTS_MIN_BW gate was set (src/util.cu, writeResultFooter).
const ncclOutput = `# nThread 1 nGpus 1 minBytes 8 maxBytes 8589934592 step: 2(factor) warmup iters: 5 iters: 100
#
# Using devices
#  Rank  0 Group  0 Pid   1234 on node0 device  0 [0x01] NVIDIA H800
#
#                                                              out-of-place                       in-place
#       size         count      type   redop    root     time   algbw   busbw #wrong     time   algbw   busbw #wrong
#        (B)    (elements)                               (us)  (GB/s)  (GB/s)            (us)  (GB/s)  (GB/s)
     8388608      2097152     float     sum      -1    82.50  101.68  190.66      0    81.20  103.31  193.71
# Out of bounds values : 0 OK
# Avg bus bandwidth    : 190.66
#
# Collective test concluded: all_reduce_perf
`

// The number a scale-out ladder compares is the one nccl-tests prints in its
// footer, and it carries the unit nccl-tests prints it in. Without this the
// ladder has no channel at all: the suite used to read the job's checkpoint
// path as a throughput, which is always empty for a benchmark.
func TestMeasureMetricReadsNCCLSummary(t *testing.T) {
	got, ok := MeasureMetric(ncclOutput)
	if !ok {
		t.Fatal("nccl-tests summary not recognised")
	}
	if got.Name != trainv1alpha1.MetricBusBandwidth {
		t.Fatalf("name = %q, want %q", got.Name, trainv1alpha1.MetricBusBandwidth)
	}
	if math.Abs(got.Value-190.66) > 1e-9 {
		t.Fatalf("value = %v, want 190.66", got.Value)
	}
	if got.Unit != trainv1alpha1.UnitGigabytesPerSecond {
		t.Fatalf("unit = %q, want %q", got.Unit, trainv1alpha1.UnitGigabytesPerSecond)
	}
}

// A gated run appends the tool's own verdict after the number. It must not
// become part of the value, and it must not stop the number from being
// recorded: whether the gate held is the pod's exit code, which the controller
// already has.
func TestMeasureMetricAcceptsNCCLVerdictToken(t *testing.T) {
	for _, verdict := range []string{"OK", "FAILED"} {
		line := "# Avg bus bandwidth    : 312.45 " + verdict + "\n"
		got, ok := MeasureMetric(line)
		if !ok {
			t.Fatalf("summary with %s verdict not recognised", verdict)
		}
		if math.Abs(got.Value-312.45) > 1e-9 {
			t.Fatalf("%s: value = %v, want 312.45", verdict, got.Value)
		}
	}
}

// A payload that is not nccl-tests reports through one JSON line. The wrapper
// key is what distinguishes it from any other structured log line.
func TestMeasureMetricReadsJSONMarker(t *testing.T) {
	out := "step 100 loss 2.31\n" +
		"{\"metric\":{\"name\":\"tokens-per-second\",\"value\":1234.5,\"unit\":\"tok/s\"}}\n"
	got, ok := MeasureMetric(out)
	if !ok {
		t.Fatal("JSON marker not recognised")
	}
	if got.Name != "tokens-per-second" || math.Abs(got.Value-1234.5) > 1e-9 || got.Unit != "tok/s" {
		t.Fatalf("metric = %+v, want tokens-per-second 1234.5 tok/s", got)
	}
}

// A reported zero is a measurement, not an absence: a payload that measured 0
// tok/s is broken, and reporting "no measurement" would hide that.
func TestMeasureMetricKeepsReportedZero(t *testing.T) {
	got, ok := MeasureMetric("{\"metric\":{\"name\":\"tokens-per-second\",\"value\":0}}\n")
	if !ok {
		t.Fatal("zero-valued metric reported as no measurement")
	}
	if got.Value != 0 {
		t.Fatalf("value = %v, want 0", got.Value)
	}
}

// The last number printed is the run's result, whichever shape it arrives in:
// nccl-tests prints a row per message size before its footer, and a payload may
// report progress before its final number.
func TestMeasureMetricLastLineWins(t *testing.T) {
	markerAfterSummary := ncclOutput + "{\"metric\":{\"name\":\"tokens-per-second\",\"value\":42}}\n"
	if got, ok := MeasureMetric(markerAfterSummary); !ok || got.Name != "tokens-per-second" {
		t.Fatalf("metric after an earlier summary = %+v (ok=%v), want the later one", got, ok)
	}
	summaryAfterMarker := "{\"metric\":{\"name\":\"tokens-per-second\",\"value\":42}}\n" +
		"# Avg bus bandwidth    : 95.5 OK\n"
	if got, ok := MeasureMetric(summaryAfterMarker); !ok || got.Name != trainv1alpha1.MetricBusBandwidth {
		t.Fatalf("summary after an earlier marker = %+v (ok=%v), want the later one", got, ok)
	}
}

// Absence is reported as absence. A job that finished without printing a number
// must not be given a fabricated one, and unrelated log lines — including JSON
// that is not a marker, a bare brace, and nccl's own "Writing JSON output"
// notice — must not be mistaken for one.
func TestMeasureMetricFindsNothingInOrdinaryOutput(t *testing.T) {
	cases := map[string]string{
		"empty":             "",
		"plain logs":        "epoch 1 loss 2.31\nepoch 2 loss 2.28\n",
		"unwrapped json":    "{\"name\":\"tokens-per-second\",\"value\":1234.5}\n",
		"bare brace":        "{\n  \"name\": \"tokens-per-second\",\n  \"value\": 1234.5\n}\n",
		"broken json":       "{\"metric\":{\"name\":\"tps\",\"value\":\n",
		"unrelated summary": "# Out of bounds values : 0 OK\n",
		"nccl json notice":  "# Writing JSON output to /tmp/all_reduce_perf.json\n",
		"summary no value":  "# Avg bus bandwidth    : pending\n",
		"summary no colon":  "# Avg bus bandwidth 190.66\n",
	}
	for name, out := range cases {
		if got, ok := MeasureMetric(out); ok {
			t.Fatalf("%s: parsed %+v out of output that reports nothing", name, got)
		}
	}
}

// A marker without a name is not a measurement: the name is what makes the
// number readable, so a nameless one is dropped rather than stored as an
// anonymous value.
func TestMeasureMetricRejectsNamelessMarker(t *testing.T) {
	if got, ok := MeasureMetric("{\"metric\":{\"value\":1234.5}}\n"); ok {
		t.Fatalf("nameless marker accepted as %+v", got)
	}
}

// A ladder compares one number per step even when the payload reported several,
// and bus bandwidth is the number a scale-out ladder is asking about.
func TestScalingMetricPrefersBusBandwidth(t *testing.T) {
	metrics := []trainv1alpha1.TrainMetric{
		{Name: "tokens-per-second", Value: 1234.5, Unit: "tok/s"},
		{Name: trainv1alpha1.MetricBusBandwidth, Value: 190.66, Unit: trainv1alpha1.UnitGigabytesPerSecond},
	}
	got := ScalingMetric(metrics)
	if got == nil || got.Name != trainv1alpha1.MetricBusBandwidth {
		t.Fatalf("ScalingMetric = %+v, want the bus-bandwidth metric", got)
	}
	if got == &metrics[1] {
		t.Fatal("ScalingMetric aliases the caller's slice element")
	}
	if one := ScalingMetric(metrics[:1]); one == nil || one.Name != "tokens-per-second" {
		t.Fatalf("ScalingMetric of a lone metric = %+v, want it", one)
	}
	if none := ScalingMetric(nil); none != nil {
		t.Fatalf("ScalingMetric of no metrics = %+v, want nil", none)
	}
}
