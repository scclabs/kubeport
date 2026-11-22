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

	// 3. Create wholesale parent tenant and 1-level sub-tenant.
	res := doReq(http.MethodPost, "/v1/tenants", adminToken, `{"id":"t-partner","slug":"partner-a","displayName":"Partner A","tenantType":"WHOLESALE","customDomain":"ai.partner.example"}`)
	if res.Code != http.StatusCreated {
		t.Fatalf("create wholesale = %d %s", res.Code, res.Body.String())
	}
	res = doReq(http.MethodPost, "/v1/tenants", adminToken, `{"id":"t-sub1","slug":"partner-sub1","parentTenantId":"t-partner","externalLabels":{"crm_id":"c-42"}}`)
	if res.Code != http.StatusCreated {
		t.Fatalf("create sub-tenant = %d %s", res.Code, res.Body.String())
	}
	// 2nd-level nesting under SUB_TENANT must fail with 400 INVALID_HIERARCHY.
	bad := doReq(http.MethodPost, "/v1/tenants", adminToken, `{"id":"t-too-deep","slug":"too-deep","parentTenantId":"t-sub1"}`)
	if bad.Code != http.StatusBadRequest || !strings.Contains(bad.Body.String(), "INVALID_HIERARCHY") {
		t.Fatalf("nested sub-tenant = %d %s, want 400 INVALID_HIERARCHY", bad.Code, bad.Body.String())
	}

	// 4. Bind workspace to tenant and test :suspend / :resume.
	_ = st.UpsertWorkspace(t.Context(), &store.WorkspaceRecord{Name: "acme", TenantID: "t-partner"})
	susp := doReq(http.MethodPost, "/v1/tenants/partner-a:suspend", adminToken, `{"reason":"arrearage"}`)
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
	resumed := doReq(http.MethodPost, "/v1/tenants/t-partner:resume", adminToken, `{}`)
	if resumed.Code != http.StatusOK || !strings.Contains(resumed.Body.String(), `"status":"ACTIVE"`) {
		t.Fatalf("resume tenant = %d %s", resumed.Code, resumed.Body.String())
	}

	// 5. Seed pure physical metering records and pull via tenant and global cursor endpoints.
	t0 := time.Date(2026, 7, 1, 10, 0, 0, 0, time.UTC)
	_ = st.UpsertMeteringRecord(t.Context(), &store.MeteringRecord{
		ID:             "rec-1",
		TenantID:       "t-partner",
		Workspace:      "acme",
		Cluster:        "beijing",
		Metric:         "gpu-hour",
		Quantity:       "4.000000",
		UsageSeconds:   3600,
		ExternalLabels: map[string]string{"order_id": "ord-1"},
		WindowStart:    t0,
		WindowEnd:      t0.Add(time.Hour),
		CreatedAt:      t0,
	})
	_ = st.UpsertMeteringRecord(t.Context(), &store.MeteringRecord{
		ID:             "rec-2",
		TenantID:       "t-sub1",
		ParentTenantID: "t-partner",
		Workspace:      "sub-ws",
		Cluster:        "ningxia",
		Metric:         "gpu-hour",
		Quantity:       "2.000000",
		UsageSeconds:   1800,
		WindowStart:    t0,
		WindowEnd:      t0.Add(30 * time.Minute),
		CreatedAt:      t0.Add(time.Second),
	})

	mRec := doReq(http.MethodGet, "/v1/tenants/t-partner/meteringRecords?include_sub_tenants=true&page_size=1", adminToken, "")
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
	}{
		{http.MethodGet, "/v1/tenants"},
		{http.MethodPost, "/v1/tenants/acme:suspend"},
		{http.MethodGet, "/v1/tenants/acme/meteringRecords"},
		{http.MethodGet, "/v1/workspaces/acme/routingQueues"},
	} {
		req := httptest.NewRequestWithContext(t.Context(), tc.method, tc.path, http.NoBody)
		req.Header.Set("Authorization", "Bearer "+testSecret)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotImplemented || !strings.Contains(rec.Body.String(), "STANDALONE_MODE") {
			t.Fatalf("%s %s = %d %s, want 501 STANDALONE_MODE", tc.method, tc.path, rec.Code, rec.Body.String())
		}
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
