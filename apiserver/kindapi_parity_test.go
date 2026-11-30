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
	"strings"
	"testing"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/raw"
	"github.com/scclabs/kubeport/apiserver/server"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func TestDecodeObjectCoreV1AndFlatSpec(t *testing.T) {
	pvc, err := kinds.LookupCoreKind("pvc")
	if err != nil {
		t.Fatal(err)
	}
	obj, err := raw.DecodeObject([]byte(`{"name":"data-1","accessModes":["ReadWriteOnce"]}`), &pvc, "idem-1")
	if err != nil {
		t.Fatalf("DecodeObject: %v", err)
	}
	if obj.GetAPIVersion() != "v1" || obj.GetKind() != "PersistentVolumeClaim" || obj.GetName() != "data-1" {
		t.Fatalf("unexpected decoded object: apiVersion=%q kind=%q name=%q", obj.GetAPIVersion(), obj.GetKind(), obj.GetName())
	}
	if obj.GetAnnotations()["kubeport.scclabs.dev/idempotency-key"] != "idem-1" {
		t.Fatalf("missing idempotency annotation: %v", obj.GetAnnotations())
	}
}

func TestResolveRequestedNamespacePrecedence(t *testing.T) {
	req := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/pods?cluster=gpu-bj-1&workspace=team-alpha", http.NoBody)
	if ns := raw.ResolveRequestedNamespace(req); ns != "team-alpha" {
		t.Fatalf("ResolveRequestedNamespace query workspace = %q, want team-alpha", ns)
	}

	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/pods?namespace=team-alpha", http.NoBody)
	req2.Header.Set(api.HeaderNamespace, "team-beta")
	req2.Header.Set(api.HeaderWorkspace, "team-gamma")
	if ns := raw.ResolveRequestedNamespace(req2); ns != "team-beta" {
		t.Fatalf("header precedence broken: %q", ns)
	}
}

func TestV1JWKSAndMintScopedTokenAliases(t *testing.T) {
	s := newStandaloneTestServer(t, "http://127.0.0.1:6443")
	handler := server.New(s.Routes(), s.log).Handler()

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/.well-known/jwks.json", http.NoBody))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/.well-known/jwks.json = %d, body=%s", rec.Code, rec.Body.String())
	}

	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/iam:mintScopedToken",
		strings.NewReader(`{"cluster":"gpu-bj-1","namespace":"team-a","scope":"files:read"}`))
	req2.Header.Set("Authorization", "Bearer "+testSecret)
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("POST /v1/iam:mintScopedToken = %d, body=%s", rec2.Code, rec2.Body.String())
	}
	var tok map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &tok); err != nil {
		t.Fatalf("decode token response: %v", err)
	}
	if tok["access_token"] == "" || tok["access_token"] == nil {
		t.Fatalf("expected access_token: %+v", tok)
	}
}

func TestActionPatchGenericSuspendAndScale(t *testing.T) {
	reqSuspend := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/namespaces/team-a/devboxes/box-1:suspend",
		strings.NewReader(`{"reason":"maintenance"}`))
	patchBytes, err := raw.ActionPatch(reqSuspend, "suspend")
	if err != nil {
		t.Fatalf("ActionPatch(suspend): %v", err)
	}
	if !strings.Contains(string(patchBytes), `"suspend":true`) || !strings.Contains(string(patchBytes), `"maintenance"`) {
		t.Fatalf("unexpected suspend patch: %s", patchBytes)
	}

	reqStart := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/namespaces/team-a/devboxes/box-1:start", http.NoBody)
	startPatch, err := raw.ActionPatch(reqStart, "start")
	if err != nil {
		t.Fatalf("ActionPatch(start): %v", err)
	}
	if !strings.Contains(string(startPatch), `"suspend":false`) || !strings.Contains(string(startPatch), `"kubeport.scclabs.dev/suspend-reason":null`) {
		t.Fatalf("unexpected start patch: %s", startPatch)
	}

	reqScale := httptest.NewRequestWithContext(t.Context(), http.MethodPost, "/v1/namespaces/team-a/inferservices/svc:scale",
		strings.NewReader(`{"replicas":3}`))
	scalePatch, err := raw.ActionPatch(reqScale, "scale")
	if err != nil {
		t.Fatalf("ActionPatch(scale): %v", err)
	}
	if !strings.Contains(string(scalePatch), `"replicas":3`) {
		t.Fatalf("unexpected scale patch: %s", scalePatch)
	}
}
