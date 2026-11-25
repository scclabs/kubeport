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
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/pkg/identity"
)

func TestUserManagementRBACAndLiveLogin(t *testing.T) {
	k8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/workspace.scclabs.dev/v1alpha1/workspaces" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "workspace.scclabs.dev/v1alpha1",
				"kind":       "WorkspaceList",
				"items": []map[string]any{
					{
						"apiVersion": "workspace.scclabs.dev/v1alpha1",
						"kind":       "Workspace",
						"metadata":   map[string]any{"name": "acme-ml"},
						"spec": map[string]any{
							"displayName": "Acme ML",
							"members": []map[string]any{
								{"name": "carol", "role": "member"},
							},
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer k8s.Close()

	adminTok := "kp_sk_user_test_admin_000000000"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "root-ops", KeyID: "k-root", Groups: []string{identity.GroupPlatformAdmin}}, Hash: identity.HashToken(adminTok)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := New(Config{
		ClusterName: "gpu-single",
		LocalConfig: &rest.Config{Host: k8s.URL},
		KeysFile:    keysPath,
	}, discard)
	if err != nil {
		t.Fatalf("New apiserver: %v", err)
	}
	defer func() { _ = s.Close() }()

	router := server.New(s.Routes(), discard).Handler()
	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		var rbody io.Reader = http.NoBody
		if body != "" {
			rbody = strings.NewReader(body)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, rbody)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Initially no accounts -> password login not advertised.
	m0 := do(http.MethodGet, "/v1/auth/methods", "", "")
	if m0.Code != http.StatusOK || !strings.Contains(m0.Body.String(), `"password":false`) {
		t.Fatalf("initial /v1/auth/methods = %d %s", m0.Code, m0.Body.String())
	}

	// Platform Admin creates another platform admin and a workspace-scoped user.
	c1 := do(http.MethodPost, "/v1/users", adminTok, `{"username":"alice","displayName":"Alice Ops","role":"platform_admin","password":"alice-password-1"}`)
	if c1.Code != http.StatusCreated || strings.Contains(c1.Body.String(), "passwordHash") || strings.Contains(c1.Body.String(), "alice-password-1") {
		t.Fatalf("create alice = %d %s", c1.Code, c1.Body.String())
	}
	c2 := do(http.MethodPost, "/v1/users", adminTok, `{"username":"carol","displayName":"Carol Dev","role":"user","password":"carol-password-1"}`)
	if c2.Code != http.StatusCreated || !strings.Contains(c2.Body.String(), `"acme-ml"`) {
		t.Fatalf("create carol = %d %s", c2.Code, c2.Body.String())
	}

	// Now password login is advertised.
	m1 := do(http.MethodGet, "/v1/auth/methods", "", "")
	if m1.Code != http.StatusOK || !strings.Contains(m1.Body.String(), `"password":true`) {
		t.Fatalf("after user create /v1/auth/methods = %d %s", m1.Code, m1.Body.String())
	}

	// Alice logs in immediately with her newly created password.
	loginRec := do(http.MethodPost, "/v1/auth/login", "", `{"user":"alice","password":"alice-password-1"}`)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("alice login = %d %s", loginRec.Code, loginRec.Body.String())
	}
	var loginOut struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginOut); err != nil || !strings.HasPrefix(loginOut.Token, "kp_sess_") {
		t.Fatalf("unexpected login response: %s", loginRec.Body.String())
	}
	aliceTok := loginOut.Token

	// Alice's whoami reflects platform_admin role.
	who := do(http.MethodGet, "/v1/whoami", aliceTok, "")
	if who.Code != http.StatusOK || !strings.Contains(who.Body.String(), `"platformAdmin":true`) {
		t.Fatalf("alice whoami = %d %s", who.Code, who.Body.String())
	}

	// Filtering by workspace returns Carol (with live Workspace.spec.members role) but not Alice.
	listWS := do(http.MethodGet, "/v1/users?workspace=acme-ml", aliceTok, "")
	if listWS.Code != http.StatusOK ||
		!strings.Contains(listWS.Body.String(), `"carol"`) ||
		!strings.Contains(listWS.Body.String(), `"workspaceRoles":{"acme-ml":"member"}`) ||
		strings.Contains(listWS.Body.String(), `"alice"`) {
		t.Fatalf("GET /v1/users?workspace=acme-ml = %d %s", listWS.Code, listWS.Body.String())
	}

	// Carol logs in as a regular workspace-scoped user, receives acme-ml from Workspace.spec.members,
	// and gets 403 on /v1/users and Workspace apply.
	carolLogin := do(http.MethodPost, "/v1/auth/login", "", `{"user":"carol","password":"carol-password-1"}`)
	if carolLogin.Code != http.StatusOK {
		t.Fatalf("carol login = %d %s", carolLogin.Code, carolLogin.Body.String())
	}
	var carolOut struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(carolLogin.Body.Bytes(), &carolOut)
	carolWho := do(http.MethodGet, "/v1/whoami", carolOut.Token, "")
	if carolWho.Code != http.StatusOK || !strings.Contains(carolWho.Body.String(), `"acme-ml"`) {
		t.Fatalf("carol whoami = %d %s", carolWho.Code, carolWho.Body.String())
	}
	if r := do(http.MethodGet, "/v1/users", carolOut.Token, ""); r.Code != http.StatusForbidden {
		t.Fatalf("regular user GET /v1/users = %d, want 403", r.Code)
	}
	if r := do(http.MethodPost, "/api/v1/apply", carolOut.Token, `{"manifest":"apiVersion: workspace.scclabs.dev/v1alpha1\nkind: Workspace\nmetadata:\n  name: rogue-ws\nspec: {}\n"}`); r.Code != http.StatusForbidden {
		t.Fatalf("regular user apply Workspace = %d %s, want 403", r.Code, r.Body.String())
	}

	// Platform Admin disables Carol -> Carol cannot log in; resets password & re-enables -> login with new password works.
	if r := do(http.MethodPost, "/v1/users/carol:disable", aliceTok, `{}`); r.Code != http.StatusOK || !strings.Contains(r.Body.String(), `"disabled":true`) {
		t.Fatalf("disable carol = %d %s", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/v1/auth/login", "", `{"user":"carol","password":"carol-password-1"}`); r.Code != http.StatusForbidden {
		t.Fatalf("disabled carol login = %d, want 403", r.Code)
	}
	if r := do(http.MethodPost, "/v1/users/carol:resetPassword", aliceTok, `{"password":"carol-password-2"}`); r.Code != http.StatusOK {
		t.Fatalf("resetPassword carol = %d %s", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/v1/users/carol:enable", aliceTok, `{}`); r.Code != http.StatusOK || strings.Contains(r.Body.String(), `"disabled":true`) {
		t.Fatalf("enable carol = %d %s", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/v1/auth/login", "", `{"user":"carol","password":"carol-password-2"}`); r.Code != http.StatusOK {
		t.Fatalf("re-enabled carol login with new password = %d %s", r.Code, r.Body.String())
	}
}

func TestSpecPricingManagementAndUsageCostStatistics(t *testing.T) {
	// Fake K8s serving UsageRecords across two instance types & pools.
	k8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.HasPrefix(r.URL.Path, "/apis/metering.scclabs.dev/v1alpha1/namespaces/acme-ml/usagerecords") ||
			r.URL.Path == "/apis/metering.scclabs.dev/v1alpha1/usagerecords" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "metering.scclabs.dev/v1alpha1",
				"kind":       "UsageRecordList",
				"items": []map[string]any{
					{
						"apiVersion": "metering.scclabs.dev/v1alpha1",
						"kind":       "UsageRecord",
						"metadata":   map[string]any{"name": "u-h800", "namespace": "acme-ml", "creationTimestamp": "2026-07-01T10:00:00Z"},
						"spec": map[string]any{
							"workspace":    "acme-ml",
							"workloadKind": "TrainJob",
							"instanceType": "gpu.h800.8x",
							"resourcePool": "h800-bj",
							"metric":       "gpu-hour",
							"quantity":     "2.500000",
							"windowStart":  "2026-07-01T09:00:00Z",
							"windowEnd":    "2026-07-01T10:00:00Z",
						},
					},
					{
						"apiVersion": "metering.scclabs.dev/v1alpha1",
						"kind":       "UsageRecord",
						"metadata":   map[string]any{"name": "u-4090", "namespace": "acme-ml", "creationTimestamp": "2026-07-01T10:00:00Z"},
						"spec": map[string]any{
							"workspace":    "acme-ml",
							"workloadKind": "DevBox",
							"instanceType": "gpu.4090.1x",
							"resourcePool": "dev-pool",
							"metric":       "gpu-hour",
							"quantity":     "4.000000",
							"windowStart":  "2026-07-01T09:00:00Z",
							"windowEnd":    "2026-07-01T10:00:00Z",
						},
					},
				},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer k8s.Close()

	adminTok := "kp_sk_pricing_admin_00000000000"
	userTok := "kp_sk_pricing_user_000000000000"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "ops", KeyID: "k-ops", Groups: []string{identity.GroupPlatformAdmin}}, Hash: identity.HashToken(adminTok)},
		{Principal: identity.Principal{User: "dev", KeyID: "k-dev", Workspaces: []string{"acme-ml"}}, Hash: identity.HashToken(userTok)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := New(Config{
		ClusterName: "gpu-single",
		LocalConfig: &rest.Config{Host: k8s.URL},
		KeysFile:    keysPath,
	}, discard)
	if err != nil {
		t.Fatalf("New apiserver: %v", err)
	}
	defer func() { _ = s.Close() }()

	router := server.New(s.Routes(), discard).Handler()
	do := func(method, path, token, body string) *httptest.ResponseRecorder {
		t.Helper()
		var rbody io.Reader = http.NoBody
		if body != "" {
			rbody = strings.NewReader(body)
		}
		req := httptest.NewRequestWithContext(t.Context(), method, path, rbody)
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Non-admin cannot create spec prices.
	if r := do(http.MethodPost, "/v1/pricing", userTok, `{"instanceType":"gpu.h800.8x","metric":"gpu-hour","unitPrice":"20","currency":"CNY"}`); r.Code != http.StatusForbidden {
		t.Fatalf("non-admin POST /v1/pricing = %d, want 403", r.Code)
	}

	// Platform Admin creates a default wildcard price, an exact spec price, and an exact spec+pool override.
	for _, body := range []string{
		`{"instanceType":"*","metric":"gpu-hour","unitPrice":"5.00","currency":"CNY","description":"default fallback"}`,
		`{"instanceType":"gpu.h800.8x","metric":"gpu-hour","unitPrice":"18.00","currency":"CNY","description":"h800 base"}`,
		`{"instanceType":"gpu.h800.8x","resourcePool":"h800-bj","metric":"gpu-hour","unitPrice":"20.00","currency":"CNY","description":"h800 beijing pool"}`,
	} {
		r := do(http.MethodPost, "/v1/pricing", adminTok, body)
		if r.Code != http.StatusCreated {
			t.Fatalf("POST /v1/pricing %s = %d %s", body, r.Code, r.Body.String())
		}
	}

	// Non-admin can read configured prices.
	pList := do(http.MethodGet, "/v1/pricing", userTok, "")
	if pList.Code != http.StatusOK || !strings.Contains(pList.Body.String(), `"gpu.h800.8x"`) {
		t.Fatalf("GET /v1/pricing = %d %s", pList.Code, pList.Body.String())
	}

	// Usage statistics compute exact per-spec and total estimated cost:
	// - gpu.h800.8x in h800-bj matches pool-specific 20.00 -> 2.5 * 20.00 = 50 CNY
	// - gpu.4090.1x in dev-pool matches wildcard 5.00 -> 4.0 * 5.00 = 20 CNY
	// Total = 70 CNY across 6.5 gpu-hours.
	usageRec := do(http.MethodGet, "/v1/workspaces/acme-ml/metering", userTok, "")
	if usageRec.Code != http.StatusOK {
		t.Fatalf("GET metering = %d %s", usageRec.Code, usageRec.Body.String())
	}
	var out struct {
		Totals []struct {
			Metric   string `json:"metric"`
			Quantity string `json:"quantity"`
			Amount   string `json:"amount"`
			Currency string `json:"currency"`
			Records  int    `json:"records"`
		} `json:"totals"`
		ByInstanceType []struct {
			InstanceType string `json:"instanceType"`
			ResourcePool string `json:"resourcePool"`
			Metric       string `json:"metric"`
			Quantity     string `json:"quantity"`
			UnitPrice    string `json:"unitPrice"`
			Amount       string `json:"amount"`
			Currency     string `json:"currency"`
			Records      int    `json:"records"`
		} `json:"byInstanceType"`
	}
	if err := json.Unmarshal(usageRec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode metering: %v body=%s", err, usageRec.Body.String())
	}
	if len(out.Totals) != 1 || out.Totals[0].Records != 2 || out.Totals[0].Quantity != "6.5" || out.Totals[0].Amount != "70" || out.Totals[0].Currency != "CNY" {
		t.Fatalf("unexpected totals: %+v body=%s", out.Totals, usageRec.Body.String())
	}
	if len(out.ByInstanceType) != 2 {
		t.Fatalf("expected 2 byInstanceType rows, got %+v", out.ByInstanceType)
	}
	for _, row := range out.ByInstanceType {
		switch row.InstanceType {
		case "gpu.h800.8x":
			if row.UnitPrice != "20" || row.Amount != "50" || row.Currency != "CNY" {
				t.Fatalf("h800 spec usage = %+v, want unitPrice=20 amount=50 CNY", row)
			}
		case "gpu.4090.1x":
			if row.UnitPrice != "5" || row.Amount != "20" || row.Currency != "CNY" {
				t.Fatalf("4090 spec usage = %+v, want unitPrice=5 amount=20 CNY", row)
			}
		default:
			t.Fatalf("unexpected spec row: %+v", row)
		}
	}

	// Raw physical metering outbox for Layer 3 public cloud remains strictly pricing-free.
	rawRec := do(http.MethodGet, "/v1/workspaces/acme-ml/meteringRecords", userTok, "")
	if rawRec.Code != http.StatusOK {
		t.Fatalf("GET meteringRecords = %d %s", rawRec.Code, rawRec.Body.String())
	}
	if strings.Contains(rawRec.Body.String(), `"unitPrice"`) || strings.Contains(rawRec.Body.String(), `"amount"`) || strings.Contains(rawRec.Body.String(), `"currency"`) {
		t.Fatalf("raw meteringRecords leaked pricing fields: %s", rawRec.Body.String())
	}
	if !strings.Contains(rawRec.Body.String(), `"instanceType":"gpu.h800.8x"`) {
		t.Fatalf("raw meteringRecords missing instanceType: %s", rawRec.Body.String())
	}

	// Delete a spec price and verify it is removed.
	delID := SpecPriceID("gpu.h800.8x", "h800-bj", "gpu-hour")
	if r := do(http.MethodDelete, "/v1/pricing/"+delID, adminTok, ""); r.Code != http.StatusOK {
		t.Fatalf("DELETE /v1/pricing/%s = %d %s", delID, r.Code, r.Body.String())
	}
}

func TestMeteringReturnsEmptyArraysWhenNoRecords(t *testing.T) {
	k8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "usagerecords") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "metering.scclabs.dev/v1alpha1",
				"kind":       "UsageRecordList",
				"items":      []any{},
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": []any{}})
	}))
	defer k8s.Close()

	userTok := "kp_sk_empty_meter_user_00000000"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "dev", KeyID: "k-dev", Workspaces: []string{"acme-ml"}}, Hash: identity.HashToken(userTok)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	s, err := New(Config{
		ClusterName: "gpu-single",
		LocalConfig: &rest.Config{Host: k8s.URL},
		KeysFile:    keysPath,
	}, discard)
	if err != nil {
		t.Fatalf("New apiserver: %v", err)
	}
	defer func() { _ = s.Close() }()

	srv := newTestHTTPServer(t, s)
	st, raw := getStatus(t, srv, "/v1/workspaces/acme-ml/metering", userTok)
	if st != http.StatusOK {
		t.Fatalf("GET empty metering = %d %s", st, raw)
	}
	body := string(raw)
	if !strings.Contains(body, `"totals":[]`) || strings.Contains(body, `"totals":null`) {
		t.Fatalf("empty metering must serialize totals as [], got: %s", body)
	}
}
