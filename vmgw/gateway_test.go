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

package vmgw

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/apiserver/sts"
)

func TestGatewayAuthCacheExtraLabelAndGuardrails(t *testing.T) {
	var verifyCalls atomic.Int32
	kpIssuer, err := sts.NewIssuer("kubeport-test", nil)
	if err != nil {
		t.Fatal(err)
	}

	// Fake kp-apiserver serving /.well-known/jwks.json and /v1/auth/verify.
	kpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/jwks.json":
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(kpIssuer.JWKS())
		case "/v1/auth/verify":
			verifyCalls.Add(1)
			if r.URL.Query().Get("scope") != "metrics:read" || r.URL.Query().Get("require_namespace") != "true" {
				http.Error(w, "missing scope/require_namespace", http.StatusBadRequest)
				return
			}
			ns := r.URL.Query().Get("namespace")
			if r.Header.Get("Authorization") == "Bearer kp_sk_team_a_metrics" && ns == "team-a" {
				w.Header().Set("X-Kubeport-User", "acme-metrics@team-a")
				w.Header().Set("X-Kubeport-Namespace", "team-a")
				w.WriteHeader(http.StatusOK)
				return
			}
			http.Error(w, "forbidden", http.StatusForbidden)
		default:
			http.NotFound(w, r)
		}
	}))
	defer kpSrv.Close()

	// Fake VictoriaMetrics recording exact upstream path, query, form body, and headers.
	var lastPath, lastExtraLabel, lastFormExtraLabel, lastAuthHeader string
	vmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		lastExtraLabel = r.URL.Query().Get("extra_label")
		lastAuthHeader = r.Header.Get("Authorization")
		if r.Method == http.MethodPost {
			raw, _ := io.ReadAll(r.Body)
			vals, _ := url.ParseQuery(string(raw))
			lastFormExtraLabel = vals.Get("extra_label")
		} else {
			lastFormExtraLabel = ""
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer vmSrv.Close()

	auth, err := NewAuthenticator(AuthConfig{
		KubeportURL:      kpSrv.URL,
		ExpectedAudience: "metrics",
		RequiredScope:    "metrics:read",
		CacheTTL:         30 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	gw, err := New(&Config{
		UpstreamURL:               vmSrv.URL + "/select/0/prometheus",
		Auth:                      auth,
		MaxRange:                  24 * time.Hour,
		MaxPoints:                 100,
		MaxConcurrentPerNamespace: 2,
		UpstreamTimeout:           5 * time.Second,
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	// 1. Health endpoints require no auth.
	hReq, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+"/healthz", http.NoBody)
	resp, err := http.DefaultClient.Do(hReq)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("/healthz = %v %v", resp, err)
	}
	_ = resp.Body.Close()

	// 2. Scoped API key works, strips spoofed extra_label, enforces extra_label=namespace=team-a,
	//    strips Authorization header, and caches /v1/auth/verify across calls.
	for i := range 2 {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
			srv.URL+"/ns/team-a/prometheus/api/v1/query?query=up&extra_label=namespace=team-b", http.NoBody)
		req.Header.Set("Authorization", "Bearer kp_sk_team_a_metrics")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusOK {
			t.Fatalf("call #%d status = %d, want 200", i, r.StatusCode)
		}
		if lastPath != "/select/0/prometheus/api/v1/query" || lastExtraLabel != "namespace=team-a" || lastAuthHeader != "" {
			t.Fatalf("upstream mismatch: path=%q extra_label=%q auth=%q", lastPath, lastExtraLabel, lastAuthHeader)
		}
	}
	if got := verifyCalls.Load(); got != 1 {
		t.Fatalf("expected 1 cached /v1/auth/verify call, got %d", got)
	}

	// 3. POST form query injects extra_label into form body as well.
	postReq, _ := http.NewRequestWithContext(t.Context(), http.MethodPost,
		srv.URL+"/ns/team-a/prometheus/api/v1/query",
		strings.NewReader("query=up&extra_label=namespace=evil"))
	postReq.Header.Set("Authorization", "Bearer kp_sk_team_a_metrics")
	postReq.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	postResp, err := http.DefaultClient.Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK || lastFormExtraLabel != "namespace=team-a" {
		t.Fatalf("POST status=%d form extra_label=%q", postResp.StatusCode, lastFormExtraLabel)
	}

	// 4. Unauthorized namespace is rejected with 403.
	reqBadNS, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/ns/team-b/prometheus/api/v1/query?query=up", http.NoBody)
	reqBadNS.Header.Set("Authorization", "Bearer kp_sk_team_a_metrics")
	respBadNS, _ := http.DefaultClient.Do(reqBadNS)
	_ = respBadNS.Body.Close()
	if respBadNS.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong namespace = %d, want 403", respBadNS.StatusCode)
	}

	// 5. Blocked admin/export/federate paths return 403.
	for _, blocked := range []string{
		"/ns/team-a/prometheus/api/v1/admin/tsdb/delete_series",
		"/ns/team-a/prometheus/federate",
		"/ns/team-a/prometheus/api/v1/export",
		"/ns/team-a/prometheus/api/v1/write",
		"/ns/team-a/prometheus/graphite/metrics/find",
	} {
		req, _ := http.NewRequestWithContext(t.Context(), http.MethodGet, srv.URL+blocked, http.NoBody)
		req.Header.Set("Authorization", "Bearer kp_sk_team_a_metrics")
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("blocked path %s = %d, want 403", blocked, r.StatusCode)
		}
	}

	// 6. Query range guardrails reject excessive span and excessive points.
	reqSpan, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/ns/team-a/prometheus/api/v1/query_range?query=up&start=1700000000&end=1700200000&step=3600", http.NoBody)
	reqSpan.Header.Set("Authorization", "Bearer kp_sk_team_a_metrics")
	respSpan, _ := http.DefaultClient.Do(reqSpan)
	_ = respSpan.Body.Close()
	if respSpan.StatusCode != http.StatusBadRequest {
		t.Fatalf("excessive range span = %d, want 400", respSpan.StatusCode)
	}

	reqPts, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/ns/team-a/prometheus/api/v1/query_range?query=up&start=1700000000&end=1700001000&step=1s", http.NoBody)
	reqPts.Header.Set("Authorization", "Bearer kp_sk_team_a_metrics")
	respPts, _ := http.DefaultClient.Do(reqPts)
	_ = respPts.Body.Close()
	if respPts.StatusCode != http.StatusBadRequest {
		t.Fatalf("excessive points = %d, want 400", respPts.StatusCode)
	}

	// 7. STS JWT verified locally via JWKS: matching audience+scope succeeds, mismatched audience fails with 403.
	goodSTS, err := kpIssuer.Issue(&sts.TokenRequest{
		Subject:   "alice@team-a",
		Audience:  "metrics",
		Namespace: "team-a",
		Scope:     "metrics:read",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqSTS, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/ns/team-a/prometheus/api/v1/label/pod/values", http.NoBody)
	reqSTS.Header.Set("Authorization", "Bearer "+goodSTS.AccessToken)
	respSTS, err := http.DefaultClient.Do(reqSTS)
	if err != nil {
		t.Fatal(err)
	}
	_ = respSTS.Body.Close()
	if respSTS.StatusCode != http.StatusOK || lastExtraLabel != "namespace=team-a" {
		t.Fatalf("valid STS JWT = %d extra_label=%q, want 200", respSTS.StatusCode, lastExtraLabel)
	}

	wrongAudSTS, err := kpIssuer.Issue(&sts.TokenRequest{
		Subject:   "alice@team-a",
		Audience:  "fileserver",
		Namespace: "team-a",
		Scope:     "metrics:read",
	})
	if err != nil {
		t.Fatal(err)
	}
	reqWrongAud, _ := http.NewRequestWithContext(t.Context(), http.MethodGet,
		srv.URL+"/ns/team-a/prometheus/api/v1/query?query=up", http.NoBody)
	reqWrongAud.Header.Set("Authorization", "Bearer "+wrongAudSTS.AccessToken)
	respWrongAud, _ := http.DefaultClient.Do(reqWrongAud)
	_ = respWrongAud.Body.Close()
	if respWrongAud.StatusCode != http.StatusForbidden {
		t.Fatalf("STS wrong audience = %d, want 403", respWrongAud.StatusCode)
	}
}

func TestGatewayReviewHardening(t *testing.T) {
	var verifyCalls atomic.Int32
	kpSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		verifyCalls.Add(1)
		if r.Header.Get("Authorization") == "Bearer kp_good" {
			w.Header().Set("X-Kubeport-Namespace", r.URL.Query().Get("namespace"))
			return
		}
		http.Error(w, "forbidden", http.StatusForbidden)
	}))
	defer kpSrv.Close()
	var lastQuery url.Values
	vmSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		lastQuery = r.URL.Query()
		_, _ = w.Write([]byte(`{"status":"success"}`))
	}))
	defer vmSrv.Close()
	auth, err := NewAuthenticator(AuthConfig{KubeportURL: kpSrv.URL})
	if err != nil {
		t.Fatal(err)
	}
	gw, err := New(&Config{UpstreamURL: vmSrv.URL, Auth: auth, MaxRange: time.Hour})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(gw)
	defer srv.Close()

	do := func(method, path, token string, body io.Reader, contentType string) int {
		t.Helper()
		req, _ := http.NewRequestWithContext(t.Context(), method, srv.URL+path, body)
		req.Header.Set("Authorization", "Bearer "+token)
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}

	// /api/v1/metadata ignores extra_label upstream, so it must not be exposed.
	if st := do(http.MethodGet, "/ns/team-a/api/v1/metadata", "kp_good", http.NoBody, ""); st != http.StatusForbidden {
		t.Fatalf("metadata = %d, want 403", st)
	}
	// Every extra_* tenant filter is stripped, including extra_filters[].
	if st := do(http.MethodGet, "/ns/team-a/api/v1/series?match[]=up&extra_filters[]=%7Bnamespace%3D%22b%22%7D&Extra_Label=namespace=b", "kp_good", http.NoBody, ""); st != http.StatusOK {
		t.Fatalf("series = %d", st)
	}
	for k := range lastQuery {
		if strings.HasPrefix(strings.ToLower(k), "extra_") && k != "extra_label" {
			t.Fatalf("client filter %q leaked upstream: %v", k, lastQuery)
		}
	}
	if got := lastQuery["extra_label"]; len(got) != 1 || got[0] != "namespace=team-a" {
		t.Fatalf("extra_label = %v", got)
	}
	// start without end is measured against now, so start=0 cannot bypass maxRange.
	if st := do(http.MethodGet, "/ns/team-a/api/v1/query_range?query=up&start=0&step=60", "kp_good", http.NoBody, ""); st != http.StatusBadRequest {
		t.Fatalf("start-only range = %d, want 400", st)
	}
	// Chunked (unknown-length) non-form POST bodies are rejected.
	if st := do(http.MethodPost, "/ns/team-a/api/v1/query", "kp_good", io.MultiReader(strings.NewReader("query=up")), "text/plain"); st != http.StatusBadRequest {
		t.Fatalf("chunked non-form POST = %d, want 400", st)
	}
	// Denials are cached briefly so a bad key does not hammer kp-apiserver.
	before := verifyCalls.Load()
	for range 3 {
		if st := do(http.MethodGet, "/ns/team-a/api/v1/query?query=up", "kp_bad", http.NoBody, ""); st != http.StatusForbidden {
			t.Fatalf("bad key = %d, want 403", st)
		}
	}
	if got := verifyCalls.Load() - before; got != 1 {
		t.Fatalf("bad key hit /v1/auth/verify %d times, want 1", got)
	}
}
