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

package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/server"
	"github.com/scclabs/kubeport/hub/store"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestFleetTenantsQueuesAndMeteringRecords(t *testing.T) {
	adminToken := "kp_sk_admin_secret_value_00000000"
	wsToken := "kp_sk_ws_scoped_secret_00000000"
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "admin", KeyID: "k-admin"}, Hash: identity.HashToken(adminToken)},
		{Principal: identity.Principal{User: "bob", KeyID: "k-ws", Workspaces: []string{"acme"}}, Hash: identity.HashToken(wsToken)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	st := store.NewMemory()

	h, err := New(Config{
		Mode:      ModeFleet,
		KeysFile:  keysPath,
		Store:     st,
		BrandName: "paratera-ai",
		CLIBinary: "paractl",
	}, nil, discard)
	if err != nil {
		t.Fatalf("New fleet hub: %v", err)
	}
	defer func() { _ = h.Close() }()

	router := server.New(h.Routes(), discard).Handler()

	doReq := func(method, path, token, body string) *httptest.ResponseRecorder {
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

	// 1. Version advertises configured brand and 401 hint uses configured CLI binary.
	verRec := doReq(http.MethodGet, "/v1/version", "", "")
	if verRec.Code != http.StatusOK || !strings.Contains(verRec.Body.String(), `"brand":"paratera-ai"`) {
		t.Fatalf("version = %d %s", verRec.Code, verRec.Body.String())
	}
	unauthRec := doReq(http.MethodGet, "/v1/tenants", "", "")
	if unauthRec.Code != http.StatusUnauthorized || !strings.Contains(unauthRec.Body.String(), "paractl auth login") {
		t.Fatalf("unauth = %d %s", unauthRec.Code, unauthRec.Body.String())
	}

	// 2. Scoped credential is forbidden from managing fleet tenants.
	forbRec := doReq(http.MethodGet, "/v1/tenants", wsToken, "")
	if forbRec.Code != http.StatusForbidden {
		t.Fatalf("scoped tenant list = %d, want 403", forbRec.Code)
	}

	// 3. Create flat tenants with admins, allowedResourcePools, and externalLabels.
	res := doReq(http.MethodPost, "/v1/tenants", adminToken, `{"id":"t-acme","slug":"acme","displayName":"Acme AI","admins":["alice"],"allowedResourcePools":["h800"]}`)
	if res.Code != http.StatusCreated {
		t.Fatalf("create tenant acme = %d %s", res.Code, res.Body.String())
	}
	res = doReq(http.MethodPost, "/v1/tenants", adminToken, `{"id":"t-beta","slug":"beta","displayName":"Beta AI","externalLabels":{"crm_id":"c-42"}}`)
	if res.Code != http.StatusCreated {
		t.Fatalf("create tenant beta = %d %s", res.Code, res.Body.String())
	}

	// 4. Bind workspace to tenant and test :suspend / :resume.
	_ = st.UpsertWorkspace(t.Context(), &store.WorkspaceRecord{Name: "acme", TenantID: "t-acme"})
	susp := doReq(http.MethodPost, "/v1/tenants/acme:suspend", adminToken, `{"reason":"arrearage"}`)
	if susp.Code != http.StatusOK {
		t.Fatalf("suspend tenant = %d %s", susp.Code, susp.Body.String())
	}
	var suspOut struct {
		Tenant             store.TenantRecord `json:"tenant"`
		AffectedWorkspaces []string           `json:"affectedWorkspaces"`
	}
	if err := json.Unmarshal(susp.Body.Bytes(), &suspOut); err != nil {
		t.Fatal(err)
	}
	if suspOut.Tenant.Status != store.TenantStatusSuspended || suspOut.Tenant.SuspendReason != "arrearage" || len(suspOut.AffectedWorkspaces) != 1 || suspOut.AffectedWorkspaces[0] != "acme" {
		t.Fatalf("unexpected suspend response: %+v", suspOut)
	}
	resumed := doReq(http.MethodPost, "/v1/tenants/t-acme:resume", adminToken, `{}`)
	if resumed.Code != http.StatusOK || !strings.Contains(resumed.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("resume tenant = %d %s", resumed.Code, resumed.Body.String())
	}

	// 5. Seed pure physical metering records and pull via tenant and global cursor endpoints.
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	_ = st.UpsertMeteringRecord(t.Context(), &store.MeteringRecord{
		ID:             "rec-1",
		TenantID:       "t-acme",
		Workspace:      "acme",
		Cluster:        "beijing",
		InstanceType:   "gpu.h800.8x",
		Metric:         "gpu-hour",
		Quantity:       "4.000000",
		UsageSeconds:   3600,
		ExternalLabels: map[string]string{"order_id": "ord-1"},
		WindowStart:    t0,
		WindowEnd:      t0.Add(time.Hour),
		CreatedAt:      t0,
	})
	_ = st.UpsertMeteringRecord(t.Context(), &store.MeteringRecord{
		ID:           "rec-2",
		TenantID:     "t-acme",
		Workspace:    "acme-rl",
		Cluster:      "ningxia",
		InstanceType: "gpu.4090.1x",
		Metric:       "gpu-hour",
		Quantity:     "2.000000",
		UsageSeconds: 1800,
		WindowStart:  t0,
		WindowEnd:    t0.Add(30 * time.Minute),
		CreatedAt:    t0.Add(time.Second),
	})

	mRec := doReq(http.MethodGet, "/v1/tenants/t-acme/meteringRecords?page_size=1", adminToken, "")
	if mRec.Code != http.StatusOK {
		t.Fatalf("tenant meteringRecords = %d %s", mRec.Code, mRec.Body.String())
	}
	var mPage store.MeteringPage
	if err := json.Unmarshal(mRec.Body.Bytes(), &mPage); err != nil {
		t.Fatal(err)
	}
	if mPage.TotalSize != 2 || len(mPage.Items) != 1 || mPage.Items[0].ID != "rec-1" || mPage.NextPageToken == "" {
		t.Fatalf("unexpected metering page 1: %+v", mPage)
	}
	if strings.Contains(mRec.Body.String(), `"currency"`) || strings.Contains(mRec.Body.String(), `"amount"`) {
		t.Fatalf("pure metering response must not leak pricing fields: %s", mRec.Body.String())
	}

	wsMRec := doReq(http.MethodGet, "/v1/workspaces/acme/meteringRecords", wsToken, "")
	if wsMRec.Code != http.StatusOK || !strings.Contains(wsMRec.Body.String(), `"order_id":"ord-1"`) {
		t.Fatalf("workspace meteringRecords = %d %s", wsMRec.Code, wsMRec.Body.String())
	}

	// 6. Workspace-scoped caller manages its own cluster-anchored routing queues.
	qCreate := doReq(http.MethodPost, "/v1/workspaces/acme/routingQueues", wsToken, `{"name":"bj-h800","cluster":"beijing","resourcePool":"h800","guaranteedGpus":8,"burstGpus":16}`)
	if qCreate.Code != http.StatusCreated {
		t.Fatalf("create routing queue = %d %s", qCreate.Code, qCreate.Body.String())
	}
	qList := doReq(http.MethodGet, "/v1/workspaces/acme/routingQueues", wsToken, "")
	if qList.Code != http.StatusOK || !strings.Contains(qList.Body.String(), `"bj-h800"`) {
		t.Fatalf("list routing queues = %d %s", qList.Code, qList.Body.String())
	}
	qDel := doReq(http.MethodDelete, "/v1/workspaces/acme/routingQueues/bj-h800", wsToken, "")
	if qDel.Code != http.StatusOK {
		t.Fatalf("delete routing queue = %d %s", qDel.Code, qDel.Body.String())
	}
}

func TestStandaloneGatesFleetEndpointsWith501(t *testing.T) {
	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "alice", KeyID: "k-all"}, Hash: identity.HashToken(testSecret)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h, err := New(Config{
		Mode:        ModeStandalone,
		ClusterName: "gpu-single",
		LocalConfig: &rest.Config{Host: "http://127.0.0.1:1"},
		KeysFile:    keysPath,
	}, nil, discard)
	if err != nil {
		t.Fatalf("New standalone hub: %v", err)
	}
	defer func() { _ = h.Close() }()

	router := server.New(h.Routes(), discard).Handler()
	for _, tc := range []struct {
		method string
		path   string
		body   string
	}{
		{http.MethodGet, "/v1/workspaces/acme/routingQueues", ""},
	} {
		var rbody io.Reader = http.NoBody
		if tc.body != "" {
			rbody = strings.NewReader(tc.body)
		}
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, rbody)
		req.Header.Set("Authorization", "Bearer "+testSecret)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "STANDALONE_MODE") {
			t.Fatalf("%s %s = %d %s, want 501 STANDALONE_MODE", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}

func TestStandaloneNativeTenantsAndTenantAdminScoping(t *testing.T) {
	// Lightweight in-memory Kubernetes API fake serving Tenants, Workspaces, and UsageRecords.
	tenants := map[string]map[string]any{}
	workspaces := map[string]map[string]any{}
	usageRecords := map[string][]map[string]any{
		"acme-ml": {
			{
				"apiVersion": "metering.scclabs.dev/v1alpha1",
				"kind":       "UsageRecord",
				"metadata": map[string]any{
					"name":              "u-1",
					"namespace":         "acme-ml",
					"creationTimestamp": "2026-07-01T10:00:00Z",
				},
				"spec": map[string]any{
					"workspace":    "acme-ml",
					"workloadType": "TrainJob",
					"resourcePool": "h100-pool",
					"metric":       "gpu-hour",
					"quantity":     "8.000000",
					"amount":       "99.00",
					"currency":     "USD",
					"windowStart":  "2026-07-01T09:00:00Z",
					"windowEnd":    "2026-07-01T10:00:00Z",
				},
			},
		},
	}

	writeK8s := func(w http.ResponseWriter, code int, body any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(body)
	}
	notFoundK8s := func(w http.ResponseWriter, kind, name string) {
		writeK8s(w, http.StatusNotFound, map[string]any{
			"kind": "Status", "apiVersion": "v1", "status": "Failure",
			"reason": "NotFound", "code": http.StatusNotFound,
			"message": kind + " " + name + " not found",
		})
	}

	k8s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := r.URL.Path
		switch {
		case p == "/apis/workspace.scclabs.dev/v1alpha1/tenants":
			switch r.Method {
			case http.MethodGet:
				items := make([]map[string]any, 0, len(tenants))
				for _, v := range tenants {
					items = append(items, v)
				}
				writeK8s(w, http.StatusOK, map[string]any{
					"apiVersion": "workspace.scclabs.dev/v1alpha1",
					"kind":       "TenantList",
					"items":      items,
				})
			case http.MethodPost:
				var obj map[string]any
				_ = json.NewDecoder(r.Body).Decode(&obj)
				meta, _ := obj["metadata"].(map[string]any)
				name, _ := meta["name"].(string)
				meta["creationTimestamp"] = "2026-07-01T08:00:00Z"
				tenants[name] = obj
				writeK8s(w, http.StatusCreated, obj)
			}
		case strings.HasPrefix(p, "/apis/workspace.scclabs.dev/v1alpha1/tenants/"):
			name := strings.TrimPrefix(p, "/apis/workspace.scclabs.dev/v1alpha1/tenants/")
			obj, ok := tenants[name]
			if !ok {
				notFoundK8s(w, "Tenant", name)
				return
			}
			switch r.Method {
			case http.MethodGet:
				writeK8s(w, http.StatusOK, obj)
			case http.MethodPatch:
				var patch map[string]any
				_ = json.NewDecoder(r.Body).Decode(&patch)
				if specPatch, ok := patch["spec"].(map[string]any); ok {
					spec, _ := obj["spec"].(map[string]any)
					if spec == nil {
						spec = map[string]any{}
						obj["spec"] = spec
					}
					for k, v := range specPatch {
						spec[k] = v
					}
				}
				if metaPatch, ok := patch["metadata"].(map[string]any); ok {
					if annPatch, ok := metaPatch["annotations"].(map[string]any); ok {
						meta, _ := obj["metadata"].(map[string]any)
						ann, _ := meta["annotations"].(map[string]any)
						if ann == nil {
							ann = map[string]any{}
							meta["annotations"] = ann
						}
						for k, v := range annPatch {
							if v == nil {
								delete(ann, k)
							} else {
								ann[k] = v
							}
						}
					}
				}
				writeK8s(w, http.StatusOK, obj)
			case http.MethodDelete:
				delete(tenants, name)
				writeK8s(w, http.StatusOK, map[string]any{"status": "Success"})
			}
		case p == "/apis/workspace.scclabs.dev/v1alpha1/workspaces":
			switch r.Method {
			case http.MethodGet:
				items := make([]map[string]any, 0, len(workspaces))
				for _, v := range workspaces {
					items = append(items, v)
				}
				writeK8s(w, http.StatusOK, map[string]any{
					"apiVersion": "workspace.scclabs.dev/v1alpha1",
					"kind":       "WorkspaceList",
					"items":      items,
				})
			case http.MethodPost:
				var obj map[string]any
				_ = json.NewDecoder(r.Body).Decode(&obj)
				meta, _ := obj["metadata"].(map[string]any)
				name, _ := meta["name"].(string)
				workspaces[name] = obj
				writeK8s(w, http.StatusCreated, obj)
			}
		case strings.HasPrefix(p, "/apis/workspace.scclabs.dev/v1alpha1/workspaces/"):
			name := strings.TrimPrefix(p, "/apis/workspace.scclabs.dev/v1alpha1/workspaces/")
			obj, ok := workspaces[name]
			if !ok {
				notFoundK8s(w, "Workspace", name)
				return
			}
			switch r.Method {
			case http.MethodGet:
				writeK8s(w, http.StatusOK, obj)
			case http.MethodDelete:
				delete(workspaces, name)
				writeK8s(w, http.StatusOK, map[string]any{"status": "Success"})
			}
		case strings.HasPrefix(p, "/apis/metering.scclabs.dev/v1alpha1/namespaces/") && strings.HasSuffix(p, "/usagerecords"):
			ns := strings.TrimSuffix(strings.TrimPrefix(p, "/apis/metering.scclabs.dev/v1alpha1/namespaces/"), "/usagerecords")
			items := usageRecords[ns]
			if items == nil {
				items = []map[string]any{}
			}
			writeK8s(w, http.StatusOK, map[string]any{
				"apiVersion": "metering.scclabs.dev/v1alpha1",
				"kind":       "UsageRecordList",
				"items":      items,
			})
		default:
			writeK8s(w, http.StatusOK, map[string]any{"items": []any{}})
		}
	}))
	defer k8s.Close()

	adminTok := "kp_sk_standalone_admin_00000000"
	acmeAdminTok := "kp_sk_acme_tenant_admin_0000000"
	betaAdminTok := "kp_sk_beta_tenant_admin_0000000"
	wsUserTok := "kp_sk_ws_member_000000000000000"

	keysPath := writeTestKeysFile(t, []identity.Key{
		{Principal: identity.Principal{User: "ops", KeyID: "k-ops", Groups: []string{identity.GroupPlatformAdmin}}, Hash: identity.HashToken(adminTok)},
		{Principal: identity.Principal{User: "alice", KeyID: "k-acme", Tenant: "acme", Groups: []string{identity.GroupTenantAdmin}}, Hash: identity.HashToken(acmeAdminTok)},
		{Principal: identity.Principal{User: "bob", KeyID: "k-beta", Tenant: "beta", Groups: []string{identity.GroupTenantAdminPrefix + "beta"}}, Hash: identity.HashToken(betaAdminTok)},
		{Principal: identity.Principal{User: "dev", KeyID: "k-dev", Workspaces: []string{"acme-ml"}}, Hash: identity.HashToken(wsUserTok)},
	})
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	h, err := New(Config{
		Mode:        ModeStandalone,
		ClusterName: "gpu-single",
		LocalConfig: &rest.Config{Host: k8s.URL},
		KeysFile:    keysPath,
	}, nil, discard)
	if err != nil {
		t.Fatalf("New standalone hub: %v", err)
	}
	defer func() { _ = h.Close() }()

	router := server.New(h.Routes(), discard).Handler()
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

	// 1. whoami surfaces tenant, adminTenants, platformAdmin accurately.
	who := do(http.MethodGet, "/v1/whoami", acmeAdminTok, "")
	if who.Code != http.StatusOK || !strings.Contains(who.Body.String(), `"tenant":"acme"`) || !strings.Contains(who.Body.String(), `"platformAdmin":false`) {
		t.Fatalf("whoami(tenant-admin) = %d %s", who.Code, who.Body.String())
	}

	// 2. Platform Admin creates tenants acme (maxWorkspaces=1, allowedResourcePools=[h100-pool]) and beta.
	rec := do(http.MethodPost, "/v1/tenants", adminTok, `{"slug":"acme","displayName":"Acme AI","allowedResourcePools":["h100-pool"],"quota":{"maxWorkspaces":1}}`)
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"slug":"acme"`) {
		t.Fatalf("create tenant acme = %d %s", rec.Code, rec.Body.String())
	}
	rec = do(http.MethodPost, "/v1/tenants", adminTok, `{"slug":"beta","displayName":"Beta AI"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create tenant beta = %d %s", rec.Code, rec.Body.String())
	}

	// 3. Tenant Admin cannot create or delete Tenants, and sees only its own Tenant.
	if r := do(http.MethodPost, "/v1/tenants", acmeAdminTok, `{"slug":"rogue"}`); r.Code != http.StatusForbidden {
		t.Fatalf("tenant admin POST /v1/tenants = %d, want 403", r.Code)
	}
	if r := do(http.MethodGet, "/v1/tenants/beta", acmeAdminTok, ""); r.Code != http.StatusForbidden {
		t.Fatalf("tenant admin GET other tenant = %d, want 403", r.Code)
	}
	listRec := do(http.MethodGet, "/v1/tenants", acmeAdminTok, "")
	if listRec.Code != http.StatusOK || !strings.Contains(listRec.Body.String(), `"acme"`) || strings.Contains(listRec.Body.String(), `"beta"`) {
		t.Fatalf("tenant admin GET /v1/tenants = %d %s", listRec.Code, listRec.Body.String())
	}
	if r := do(http.MethodPost, "/api/v1/tenants", acmeAdminTok, `{"name":"rogue"}`); r.Code != http.StatusForbidden {
		t.Fatalf("tenant admin POST /api/v1/tenants = %d, want 403", r.Code)
	}

	// 4. Tenant Admin creates Workspace under acme: auto-fills spec.tenant, enforces allowedResourcePools & maxWorkspaces.
	if r := do(http.MethodPost, "/api/v1/workspaces", acmeAdminTok, `{"name":"bad-pool","displayName":"Bad","resourcePools":["b200-pool"]}`); r.Code != http.StatusForbidden {
		t.Fatalf("disallowed pool workspace create = %d %s, want 403", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/api/v1/workspaces", acmeAdminTok, `{"name":"wrong-tn","tenant":"beta","displayName":"Wrong"}`); r.Code != http.StatusForbidden {
		t.Fatalf("cross-tenant workspace create = %d %s, want 403", r.Code, r.Body.String())
	}
	wsCreated := do(http.MethodPost, "/api/v1/workspaces", acmeAdminTok, `{"name":"acme-ml","displayName":"Acme ML","resourcePools":["h100-pool"]}`)
	if wsCreated.Code != http.StatusCreated || !strings.Contains(wsCreated.Body.String(), `"tenant":"acme"`) {
		t.Fatalf("acme workspace create = %d %s", wsCreated.Code, wsCreated.Body.String())
	}
	// Exceeding maxWorkspaces=1 must be rejected with 403.
	if r := do(http.MethodPost, "/api/v1/workspaces", acmeAdminTok, `{"name":"acme-extra","displayName":"Extra","resourcePools":["h100-pool"]}`); r.Code != http.StatusForbidden {
		t.Fatalf("over-quota workspace create = %d %s, want 403", r.Code, r.Body.String())
	}

	// Beta tenant creates its own workspace and cannot see or delete acme-ml.
	if r := do(http.MethodPost, "/api/v1/workspaces", betaAdminTok, `{"name":"beta-ws","displayName":"Beta"}`); r.Code != http.StatusCreated {
		t.Fatalf("beta workspace create = %d %s", r.Code, r.Body.String())
	}
	wsList := do(http.MethodGet, "/api/v1/workspaces", acmeAdminTok, "")
	if wsList.Code != http.StatusOK || !strings.Contains(wsList.Body.String(), `"acme-ml"`) || strings.Contains(wsList.Body.String(), `"beta-ws"`) {
		t.Fatalf("acme workspace list = %d %s", wsList.Code, wsList.Body.String())
	}
	if r := do(http.MethodGet, "/api/v1/workspaces/beta-ws", acmeAdminTok, ""); r.Code != http.StatusForbidden {
		t.Fatalf("acme GET beta-ws = %d, want 403", r.Code)
	}
	if r := do(http.MethodDelete, "/api/v1/workspaces/beta-ws", acmeAdminTok, ""); r.Code != http.StatusForbidden {
		t.Fatalf("acme DELETE beta-ws = %d, want 403", r.Code)
	}

	// 5. Tenant Admin exports pure physical meteringRecords for own tenant (no amount/currency); other tenant & ws user get 403.
	mRec := do(http.MethodGet, "/v1/tenants/acme/meteringRecords", acmeAdminTok, "")
	if mRec.Code != http.StatusOK || !strings.Contains(mRec.Body.String(), `"quantity":"8.000000"`) || !strings.Contains(mRec.Body.String(), `"tenantId":"acme"`) {
		t.Fatalf("acme meteringRecords = %d %s", mRec.Code, mRec.Body.String())
	}
	if strings.Contains(mRec.Body.String(), `"amount"`) || strings.Contains(mRec.Body.String(), `"currency"`) {
		t.Fatalf("meteringRecords leaked billing fields: %s", mRec.Body.String())
	}
	if r := do(http.MethodGet, "/v1/tenants/acme/meteringRecords", betaAdminTok, ""); r.Code != http.StatusForbidden {
		t.Fatalf("beta meteringRecords for acme = %d, want 403", r.Code)
	}
	if r := do(http.MethodGet, "/v1/tenants/acme/meteringRecords", wsUserTok, ""); r.Code != http.StatusForbidden {
		t.Fatalf("ws user meteringRecords for acme = %d, want 403", r.Code)
	}

	// 6. Platform Admin suspends and resumes acme; Tenant Admin cannot suspend/resume.
	if r := do(http.MethodPost, "/v1/tenants/acme:suspend", acmeAdminTok, `{"reason":"self"}`); r.Code != http.StatusForbidden {
		t.Fatalf("tenant admin suspend = %d, want 403", r.Code)
	}
	susp := do(http.MethodPost, "/v1/tenants/acme:suspend", adminTok, `{"reason":"arrearage"}`)
	if susp.Code != http.StatusOK || !strings.Contains(susp.Body.String(), `"status":"SUSPENDED"`) || !strings.Contains(susp.Body.String(), `"acme-ml"`) {
		t.Fatalf("suspend acme = %d %s", susp.Code, susp.Body.String())
	}
	// While suspended, creating a new workspace under acme must be rejected.
	if r := do(http.MethodPost, "/api/v1/workspaces", adminTok, `{"name":"acme-new","tenant":"acme","displayName":"New"}`); r.Code != http.StatusForbidden {
		t.Fatalf("create workspace on suspended tenant = %d %s, want 403", r.Code, r.Body.String())
	}
	resumed := do(http.MethodPost, "/v1/tenants/acme:resume", adminTok, `{}`)
	if resumed.Code != http.StatusOK || !strings.Contains(resumed.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("resume acme = %d %s", resumed.Code, resumed.Body.String())
	}

	// 7. Tenant Admin cannot apply Tenant or cross-tenant Workspace via POST /api/v1/apply.
	if r := do(http.MethodPost, "/api/v1/apply", acmeAdminTok, `{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Tenant","metadata":{"name":"rogue-tn"}}`); r.Code != http.StatusForbidden {
		t.Fatalf("tenant admin apply Tenant = %d %s, want 403", r.Code, r.Body.String())
	}
	if r := do(http.MethodPost, "/api/v1/apply", acmeAdminTok, `{"apiVersion":"workspace.scclabs.dev/v1alpha1","kind":"Workspace","metadata":{"name":"beta-hijack"},"spec":{"tenant":"beta"}}`); r.Code != http.StatusForbidden {
		t.Fatalf("tenant admin apply cross-tenant Workspace = %d %s, want 403", r.Code, r.Body.String())
	}
}

func TestActionPatchFreezeAndDecodeExternalLabels(t *testing.T) {
	// :freeze with reason emits spec.suspend=true and suspend-reason annotation.
	req := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/acme:freeze", bytes.NewBufferString(`{"reason":"arrearage"}`))
	patch, err := actionPatch(req, "freeze")
	if err != nil {
		t.Fatalf("freeze actionPatch: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(patch, &doc); err != nil {
		t.Fatal(err)
	}
	spec := doc["spec"].(map[string]any)
	ann := doc["metadata"].(map[string]any)["annotations"].(map[string]any)
	if spec["suspend"] != true || ann[wellknown.AnnotationSuspendReason] != "arrearage" {
		t.Fatalf("freeze patch = %s", string(patch))
	}

	// :unfreeze emits spec.suspend=false and clears suspend-reason annotation via null.
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/workspaces/acme:unfreeze", http.NoBody)
	patch2, err := actionPatch(req2, "unfreeze")
	if err != nil {
		t.Fatalf("unfreeze actionPatch: %v", err)
	}
	if !strings.Contains(string(patch2), `"suspend":false`) || !strings.Contains(string(patch2), `"`+wellknown.AnnotationSuspendReason+`":null`) {
		t.Fatalf("unfreeze patch = %s", string(patch2))
	}

	// decodeObject lifts externalLabels into annotations and strips it from spec.
	kind, err := kinds.LookupKind("devbox")
	if err != nil {
		t.Fatal(err)
	}
	obj, err := decodeObject([]byte(`{"name":"nb-1","image":"pytorch:2.4","externalLabels":{"order_id":"ord-9","user_id":"u-7"}}`), &kind, "idem-1")
	if err != nil {
		t.Fatalf("decodeObject: %v", err)
	}
	ext := wellknown.ExtractExternalLabels(obj.GetAnnotations())
	if ext["order_id"] != "ord-9" || ext["user_id"] != "u-7" {
		t.Fatalf("extracted externalLabels = %+v", ext)
	}
	if _, leaked := obj.Object["spec"].(map[string]any)["externalLabels"]; leaked {
		t.Fatalf("externalLabels must not leak into spec: %+v", obj.Object["spec"])
	}

	// projectList surfaces externalLabels and diagnosisCode when present.
	u := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":      "job-1",
			"namespace": "acme",
			"annotations": map[string]any{
				wellknown.ExternalLabelAnnotationPrefix + "cost_center": "rd",
				wellknown.AnnotationDiagnosisCode:                       wellknown.DiagOOMKilled,
			},
		},
		"status": map[string]any{"phase": "Failed"},
	}}
	proj := projectList(&kind, u).(map[string]any)
	if proj["diagnosisCode"] != wellknown.DiagOOMKilled {
		t.Fatalf("diagnosisCode = %v, want %s", proj["diagnosisCode"], wellknown.DiagOOMKilled)
	}
	projExt := proj["externalLabels"].(map[string]string)
	if projExt["cost_center"] != "rd" {
		t.Fatalf("projected externalLabels = %+v", projExt)
	}
}
