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

package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// TestForwardReportsUnreachableSpokeAsStatus is the regression test for the
// literal message "unknown".
//
// The agent forwards on behalf of a client-go client, which decodes a failure
// body only if it is a Kubernetes Status. The agent used to answer with the
// hub's own error shape, so the transport error — the only thing worth
// knowing — was replaced by "an error on the server (\"unknown\") has
// prevented the request from succeeding".
func TestForwardReportsUnreachableSpokeAsStatus(t *testing.T) {
	// A listener that is closed before the request, so the dial fails the way
	// a dead spoke does.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	host := strings.TrimPrefix(dead.URL, "http://")
	dead.Close()

	s := &spoke{client: &http.Client{}, host: host, scheme: "https"}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "https://hub.internal/api/v1/workspaces", http.NoBody)
	resp, err := s.forward(req)
	if err != nil {
		t.Fatalf("forward returned an error instead of a response: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want %d", resp.StatusCode, http.StatusBadGateway)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var st metav1.Status
	if err := json.Unmarshal(body, &st); err != nil {
		t.Fatalf("body is not a Kubernetes Status (%v): %s", err, body)
	}
	if st.Kind != "Status" || st.APIVersion != "v1" {
		t.Fatalf("body is not a typed Status: %s", body)
	}
	if st.Status != metav1.StatusFailure || st.Code != http.StatusBadGateway {
		t.Fatalf("status fields = %q/%d, want Failure/502", st.Status, st.Code)
	}
	// The message must carry the real cause. Asserting the host is present is
	// what distinguishes a preserved transport error from a placeholder: the
	// degraded form client-go produces for an undecodable body is "the server
	// rejected our request for an unknown reason", which contains no detail.
	if !strings.Contains(st.Message, host) {
		t.Fatalf("message does not name the spoke: %q", st.Message)
	}
	if strings.Contains(st.Message, "for an unknown reason") ||
		strings.Contains(st.Message, "has prevented the request from succeeding") {
		t.Fatalf("message degraded to the placeholder: %q", st.Message)
	}
	// A caller must be able to tell this apart from an authorization failure:
	// the spoke is unreachable, retrying may work.
	if st.Reason != metav1.StatusReasonInternalError {
		t.Fatalf("reason = %q, want InternalError", st.Reason)
	}
}

// TestForwardPassesThroughSpokeResponse keeps the happy path honest: a reachable
// spoke's response must arrive unmodified.
func TestForwardPassesThroughSpokeResponse(t *testing.T) {
	spokeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/workspaces" {
			t.Errorf("forwarded path = %q", r.URL.Path)
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer spokeSrv.Close()

	s := &spoke{
		client: &http.Client{},
		host:   strings.TrimPrefix(spokeSrv.URL, "http://"),
		scheme: "http",
	}
	req := httptest.NewRequestWithContext(context.Background(), http.MethodGet, "http://hub.internal/api/v1/workspaces", http.NoBody)
	resp, err := s.forward(req)
	if err != nil {
		t.Fatalf("forward: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusOK || string(body) != `{"items":[]}` {
		t.Fatalf("got %d %s", resp.StatusCode, body)
	}
}

func TestResolveServerName(t *testing.T) {
	if got := resolveServerName("https://hub.example.com:8443", ""); got != "hub.example.com" {
		t.Fatalf("resolveServerName default = %q, want hub.example.com", got)
	}
	if got := resolveServerName("https://hub.example.com:8443", "custom.internal"); got != "custom.internal" {
		t.Fatalf("resolveServerName override = %q, want custom.internal", got)
	}
}
