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
	"net/http"
	"strings"
	"testing"
)

// TestRoutesWireDeprecationAudit guards the production wiring of the write
// audit. The registry is built in New, but only Routes connects it to the
// router; dropping that field silently disables every Deprecation/Warning
// header, the event=deprecated_write log stream and both audit endpoints,
// which would invalidate the zero-traffic sunset window.
func TestRoutesWireDeprecationAudit(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:1")
	srv := newTestHTTPServer(t, s)

	code, body := getStatus(t, srv, "/metrics", "")
	if code != http.StatusOK {
		t.Fatalf("GET /metrics = %d (body: %s)", code, body)
	}
	if !strings.Contains(string(body), "kubeport_deprecated_write_requests_total") {
		t.Fatalf("/metrics is missing the deprecated write series:\n%s", body)
	}

	code, body = getStatus(t, srv, "/v1/deprecations", "")
	if code != http.StatusOK {
		t.Fatalf("GET /v1/deprecations = %d (body: %s)", code, body)
	}
	for _, want := range []string{`"windowStartedAt"`, `"families"`} {
		if !strings.Contains(string(body), want) {
			t.Fatalf("/v1/deprecations is missing %s:\n%s", want, body)
		}
	}
}
