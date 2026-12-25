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

package apiserver

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
)

var latencyBucketBoundsMs = [8]int64{5, 10, 25, 50, 100, 250, 1000, 5000}
var latencyBucketLabels = [8]string{"0.005", "0.01", "0.025", "0.05", "0.1", "0.25", "1", "5"}

// gatewayMetrics records zero-lock atomic counters and histograms exposed in
// Prometheus text exposition format (0.0.4) at GET /metrics.
type gatewayMetrics struct {
	req2xx   atomic.Uint64
	req3xx   atomic.Uint64
	req4xx   atomic.Uint64
	req5xx   atomic.Uint64
	reqCount atomic.Uint64
	reqSumUs atomic.Uint64
	buckets  [8]atomic.Uint64

	activeStreams       atomic.Int64
	rateRejectedQPS     atomic.Uint64
	rateRejectedStreams atomic.Uint64
	rateRejectedPreAuth atomic.Uint64
	authFailures        atomic.Uint64
	panicsRecovered     atomic.Uint64
}

func (m *gatewayMetrics) observeRequest(status int, d time.Duration) {
	switch {
	case status >= 500:
		m.req5xx.Add(1)
	case status >= 400:
		m.req4xx.Add(1)
	case status >= 300:
		m.req3xx.Add(1)
	default:
		m.req2xx.Add(1)
	}
	m.reqCount.Add(1)
	if us := d.Microseconds(); us > 0 {
		m.reqSumUs.Add(uint64(us))
	}
	ms := d.Milliseconds()
	for i, bound := range latencyBucketBoundsMs {
		if ms <= bound {
			m.buckets[i].Add(1)
		}
	}
}

// MetricsHandler returns an http.Handler serving Prometheus text metrics.
func (s *Server) MetricsHandler() http.Handler {
	return http.HandlerFunc(s.serveMetrics)
}

func (s *Server) serveMetrics(w http.ResponseWriter, _ *http.Request) {
	m := &s.metrics
	var b strings.Builder
	b.Grow(2048)

	b.WriteString("# HELP kubeport_http_requests_total Total HTTP requests processed by status class.\n")
	b.WriteString("# TYPE kubeport_http_requests_total counter\n")
	fmt.Fprintf(&b, "kubeport_http_requests_total{code=\"2xx\"} %d\n", m.req2xx.Load())
	fmt.Fprintf(&b, "kubeport_http_requests_total{code=\"3xx\"} %d\n", m.req3xx.Load())
	fmt.Fprintf(&b, "kubeport_http_requests_total{code=\"4xx\"} %d\n", m.req4xx.Load())
	fmt.Fprintf(&b, "kubeport_http_requests_total{code=\"5xx\"} %d\n", m.req5xx.Load())

	b.WriteString("# HELP kubeport_http_request_duration_seconds HTTP request latency histogram.\n")
	b.WriteString("# TYPE kubeport_http_request_duration_seconds histogram\n")
	for i, le := range latencyBucketLabels {
		fmt.Fprintf(&b, "kubeport_http_request_duration_seconds_bucket{le=%q} %d\n", le, m.buckets[i].Load())
	}
	totalCount := m.reqCount.Load()
	fmt.Fprintf(&b, "kubeport_http_request_duration_seconds_bucket{le=\"+Inf\"} %d\n", totalCount)
	fmt.Fprintf(&b, "kubeport_http_request_duration_seconds_sum %.6f\n", float64(m.reqSumUs.Load())/1e6)
	fmt.Fprintf(&b, "kubeport_http_request_duration_seconds_count %d\n", totalCount)

	b.WriteString("# HELP kubeport_active_streams Current open watch, log-follow, and exec streams.\n")
	b.WriteString("# TYPE kubeport_active_streams gauge\n")
	fmt.Fprintf(&b, "kubeport_active_streams %d\n", m.activeStreams.Load())

	b.WriteString("# HELP kubeport_rate_limit_rejections_total Requests rejected with HTTP 429.\n")
	b.WriteString("# TYPE kubeport_rate_limit_rejections_total counter\n")
	fmt.Fprintf(&b, "kubeport_rate_limit_rejections_total{reason=\"caller_qps\"} %d\n", m.rateRejectedQPS.Load())
	fmt.Fprintf(&b, "kubeport_rate_limit_rejections_total{reason=\"caller_streams\"} %d\n", m.rateRejectedStreams.Load())
	fmt.Fprintf(&b, "kubeport_rate_limit_rejections_total{reason=\"preauth_ip\"} %d\n", m.rateRejectedPreAuth.Load())

	b.WriteString("# HELP kubeport_auth_failures_total Failed Bearer credential verifications.\n")
	b.WriteString("# TYPE kubeport_auth_failures_total counter\n")
	fmt.Fprintf(&b, "kubeport_auth_failures_total %d\n", m.authFailures.Load())

	var reloadErrs uint64
	if s.keys != nil {
		reloadErrs = s.keys.ReloadErrorCount()
	}
	b.WriteString("# HELP kubeport_keys_reload_errors_total Static API key file hot-reload failures.\n")
	b.WriteString("# TYPE kubeport_keys_reload_errors_total counter\n")
	fmt.Fprintf(&b, "kubeport_keys_reload_errors_total %d\n", reloadErrs)

	b.WriteString("# HELP kubeport_panics_recovered_total HTTP handler panics recovered by gateway.\n")
	b.WriteString("# TYPE kubeport_panics_recovered_total counter\n")
	fmt.Fprintf(&b, "kubeport_panics_recovered_total %d\n", m.panicsRecovered.Load())

	synced := 0
	if s.cache != nil && s.cache.HasSynced() {
		synced = 1
	}
	b.WriteString("# HELP kubeport_informer_synced Whether background Kubernetes informers have synced (1=yes, 0=no).\n")
	b.WriteString("# TYPE kubeport_informer_synced gauge\n")
	fmt.Fprintf(&b, "kubeport_informer_synced %d\n", synced)

	readyVal := 0
	if s.isReady() {
		readyVal = 1
	}
	b.WriteString("# HELP kubeport_ready Whether kp-apiserver is ready to serve traffic (1=yes, 0=draining/syncing).\n")
	b.WriteString("# TYPE kubeport_ready gauge\n")
	fmt.Fprintf(&b, "kubeport_ready %d\n", readyVal)

	out := b.String()
	w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(out)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(out))
}
