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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

func TestAddDecimalExactArithmetic(t *testing.T) {
	if got := addDecimal("0.1", "0.2"); got != "0.3" {
		t.Fatalf("addDecimal(0.1, 0.2) = %q, want 0.3", got)
	}
	total := "0"
	for range 1000 {
		total = addDecimal(total, "0.000125")
	}
	if total != "0.125" {
		t.Fatalf("1000 * 0.000125 = %q, want 0.125", total)
	}
	if got := addDecimal("-5", "1.25"); got != "1.25" {
		t.Fatalf("negative input should be ignored, got %q", got)
	}
	if got := addDecimal("1000000.123456", "0.000004"); got != "1000000.12346" {
		t.Fatalf("large decimal sum = %q, want 1000000.12346", got)
	}
}

func TestOverlapsHalfOpenInterval(t *testing.T) {
	t0 := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(time.Hour)
	t2 := t0.Add(2 * time.Hour)
	t3 := t0.Add(3 * time.Hour)

	// Adjacent [00:00, 01:00) and [01:00, 02:00) against query [01:00, 02:00).
	if overlaps(&t0, &t1, &t1, &t2) {
		t.Fatal("earlier adjacent hour [00:00, 01:00) must not overlap [01:00, 02:00)")
	}
	if !overlaps(&t1, &t2, &t1, &t2) {
		t.Fatal("exact window [01:00, 02:00) must overlap itself")
	}
	if overlaps(&t2, &t3, &t1, &t2) {
		t.Fatal("later adjacent hour [02:00, 03:00) must not overlap [01:00, 02:00)")
	}
	// Open-ended active record overlapping query boundary.
	if !overlaps(&t1, nil, &t1, &t2) {
		t.Fatal("open record starting at 01:00 must overlap [01:00, 02:00)")
	}
	if overlaps(&t2, nil, &t1, &t2) {
		t.Fatal("open record starting at 02:00 must not overlap [01:00, 02:00)")
	}
	// Point-in-time query (from == to == t1).
	if overlaps(&t0, &t1, &t1, &t1) {
		t.Fatal("ended record [00:00, 01:00) must not match point query at 01:00")
	}
	if !overlaps(&t1, &t2, &t1, &t1) {
		t.Fatal("active record [01:00, 02:00) must match point query at 01:00")
	}
}

func TestMeteringNonAdminScopingKeysetPaginationAndMultiCurrency(t *testing.T) {
	var sawClusterScoped atomicInt32ForTest
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/metering.scclabs.dev/v1alpha1/usagerecords" {
			sawClusterScoped.Inc()
			http.Error(w, "cluster-wide UsageRecord list forbidden for non-admin", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/apis/metering.scclabs.dev/v1alpha1/namespaces/team-a/usagerecords" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "metering.scclabs.dev/v1alpha1",
				"kind":       "UsageRecordList",
				"items": []map[string]any{
					{
						"apiVersion": "metering.scclabs.dev/v1alpha1",
						"kind":       "UsageRecord",
						"metadata": map[string]any{
							"name":              "u1",
							"namespace":         "team-a",
							"creationTimestamp": "2026-11-20T10:00:00Z",
						},
						"spec": map[string]any{
							"workspace":    "team-a",
							"metric":       "gpu-hour",
							"quantity":     "1",
							"unitPrice":    "10",
							"amount":       "10",
							"currency":     "CNY",
							"instanceType": "gpu-cny",
							"windowStart":  "2026-11-20T09:00:00Z",
							"windowEnd":    "2026-11-20T10:00:00Z",
						},
					},
					{
						"apiVersion": "metering.scclabs.dev/v1alpha1",
						"kind":       "UsageRecord",
						"metadata": map[string]any{
							"name":              "u2",
							"namespace":         "team-a",
							"creationTimestamp": "2026-11-20T11:00:00Z",
						},
						"spec": map[string]any{
							"workspace":    "team-a",
							"metric":       "gpu-hour",
							"quantity":     "2",
							"unitPrice":    "3",
							"amount":       "6",
							"currency":     "USD",
							"instanceType": "gpu-usd",
							"windowStart":  "2026-11-20T10:00:00Z",
							"windowEnd":    "2026-11-20T11:00:00Z",
						},
					},
					{
						"apiVersion": "metering.scclabs.dev/v1alpha1",
						"kind":       "UsageRecord",
						"metadata": map[string]any{
							"name":              "u3",
							"namespace":         "team-a",
							"creationTimestamp": "2026-11-20T12:00:00Z",
						},
						"spec": map[string]any{
							"workspace":    "team-a",
							"metric":       "gpu-hour",
							"quantity":     "1",
							"unitPrice":    "5",
							"amount":       "5",
							"currency":     "CNY",
							"instanceType": "gpu-cny",
							"windowStart":  "2026-11-20T11:00:00Z",
							"windowEnd":    "2026-11-20T12:00:00Z",
						},
					},
				},
			})
			return
		}
		_, _ = w.Write([]byte(`{"items":[]}`))
	}))
	defer k8sSrv.Close()

	multiTok := "kp_sk_multi_ws_0000000000000000"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "all"}, Hash: identity.HashToken(testSecret)},
		{Principal: identity.Principal{User: "dev", KeyID: "k-multi", Workspaces: []string{"team-a", "team-b"}}, Hash: identity.HashToken(multiTok)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(c *Config) { c.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// Non-admin with multiple workspaces omitting workspace gets 400 instead of cluster-wide 403.
	st, _ := getStatus(t, srv, "/v1/metering/records", multiTok)
	if st != http.StatusBadRequest {
		t.Fatalf("GET /v1/metering/records without workspace = %d, want 400", st)
	}

	// Non-admin with explicit workspace hits namespaced path and keeps CNY and USD totals distinct.
	var summary usageTotals
	getJSON(t, srv, "/v1/workspaces/team-a/metering", multiTok, &summary)
	if sawClusterScoped.Load() != 0 {
		t.Fatal("non-admin query must scope to workspace namespace, not cluster-wide list")
	}
	if len(summary.Totals) != 2 {
		t.Fatalf("expected 2 totals split by (metric, currency), got %+v", summary.Totals)
	}
	if summary.Totals[0].Currency != "CNY" || summary.Totals[0].Amount != "15" ||
		summary.Totals[1].Currency != "USD" || summary.Totals[1].Amount != "6" {
		t.Fatalf("unexpected multi-currency totals: %+v", summary.Totals)
	}

	// Malformed page_token rejected with 400.
	stBadTok, _ := getStatus(t, srv, "/v1/workspaces/team-a/meteringRecords?page_token=not-valid!!", multiTok)
	if stBadTok != http.StatusBadRequest {
		t.Fatalf("malformed page_token status = %d, want 400", stBadTok)
	}

	// Keyset cursor pagination returns distinct slices across pages.
	var page1 MeteringPage
	getJSON(t, srv, "/v1/workspaces/team-a/meteringRecords?metric=gpu-hour&page_size=2", multiTok, &page1)
	if len(page1.Items) != 2 || page1.NextPageToken == "" {
		t.Fatalf("unexpected page1: %+v", page1)
	}
	var page2 MeteringPage
	getJSON(t, srv, "/v1/workspaces/team-a/meteringRecords?metric=gpu-hour&page_size=2&page_token="+page1.NextPageToken, multiTok, &page2)
	if len(page2.Items) != 1 || page2.Items[0].ID != "team-a/u3" {
		t.Fatalf("unexpected page2: %+v", page2)
	}
}

type atomicInt32ForTest struct{ n int32 }

func (a *atomicInt32ForTest) Inc()        { a.n++ }
func (a *atomicInt32ForTest) Load() int32 { return a.n }

func TestClusterMetersScopesNonAdminWorkspaces(t *testing.T) {
	k8sSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = w.Write([]byte(`{"major":"1","minor":"31","gitVersion":"v1.31.2"}`))
		case "/apis/metering.scclabs.dev/v1alpha1/usagerecords":
			http.Error(w, `{"status":"Failure","message":"forbidden cluster-wide list","code":403}`, http.StatusForbidden)
		case "/apis/metering.scclabs.dev/v1alpha1/namespaces/team-a/usagerecords":
			_, _ = w.Write([]byte(`{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecordList","items":[` +
				`{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecord","metadata":{"name":"u1","namespace":"team-a"},"spec":{"workspace":"team-a","metric":"gpu-hour","quantity":"2","windowStart":"2026-04-01T00:00:00Z","windowEnd":"2026-04-01T02:00:00Z"}}` +
				`]}`))
		case "/apis/metering.scclabs.dev/v1alpha1/namespaces/team-b/usagerecords":
			_, _ = w.Write([]byte(`{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecordList","items":[` +
				`{"apiVersion":"metering.scclabs.dev/v1alpha1","kind":"UsageRecord","metadata":{"name":"u2","namespace":"team-b"},"spec":{"workspace":"team-b","metric":"gpu-hour","quantity":"3","windowStart":"2026-04-01T00:00:00Z","windowEnd":"2026-04-01T03:00:00Z"}}` +
				`]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer k8sSrv.Close()

	memberTok := "member-multi-ws-secret-0123456789"
	zeroWSTok := "member-zero-ws-secret-0123456789"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "bob", KeyID: "multi", Workspaces: []string{"team-a", "team-b"}}, Hash: identity.HashToken(memberTok)},
		{Principal: identity.Principal{User: "eve", KeyID: "empty", Workspaces: nil}, Hash: identity.HashToken(zeroWSTok)},
	})
	s := newStandaloneTestServer(t, k8sSrv.URL, func(cfg *Config) { cfg.KeysFile = keysPath })
	srv := newTestHTTPServer(t, s)

	// Direct clusterMeters check with unscoped multi-workspace non-admin caller:
	// must NOT call cluster-wide /usagerecords (which returns 403 here), and must
	// aggregate across the caller's authorized workspace namespaces.
	pMulti := &identity.Principal{User: "bob", KeyID: "multi", Workspaces: []string{"team-a", "team-b"}}
	cm := s.clusterMeters(t.Context(), pMulti, s.cfg.ClusterName, "", nil, nil, nil)
	if cm.Error != "" {
		t.Fatalf("unexpected clusterMeters error: %q", cm.Error)
	}
	if len(cm.Totals) != 1 || cm.Totals[0].Metric != "gpu-hour" || cm.Totals[0].Quantity != "5" || cm.RecordCount != 2 {
		t.Fatalf("unexpected clusterMeters totals/records: totals=%+v recordCount=%d", cm.Totals, cm.RecordCount)
	}

	// Zero-workspace non-admin caller must see zero records without cluster list.
	pZero := &identity.Principal{User: "eve", KeyID: "empty", Groups: []string{identity.GroupUser}}
	cmEmpty := s.clusterMeters(t.Context(), pZero, s.cfg.ClusterName, "", nil, nil, nil)
	if cmEmpty.Error != "" || cmEmpty.RecordCount != 0 {
		t.Fatalf("unexpected zero-workspace clusterMeters: %+v", cmEmpty)
	}

	// Over HTTP, /v1/metering still requires explicit workspace for multi-workspace
	// non-admin callers (400) and succeeds when workspace is specified (200).
	if st, _ := getStatus(t, srv, "/v1/metering", memberTok); st != http.StatusBadRequest {
		t.Fatalf("GET /v1/metering without workspace = %d, want 400", st)
	}
	var out struct {
		Totals   []metricTotal   `json:"totals"`
		Clusters []clusterMeters `json:"clusters"`
	}
	getJSON(t, srv, "/v1/metering?workspace=team-a", memberTok, &out)
	if len(out.Clusters) != 1 || out.Clusters[0].Error != "" || len(out.Totals) != 1 || out.Totals[0].Quantity != "2" || out.Clusters[0].RecordCount != 1 {
		t.Fatalf("unexpected GET /v1/metering?workspace=team-a: %+v", out)
	}
}
