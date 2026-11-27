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

package api

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/scclabs/kubeport/kubeport-cloud/pkg/auth"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/clusterclient"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/order"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/reconciler"
	"github.com/scclabs/kubeport/kubeport-cloud/pkg/store"
)

type stubCluster struct {
	name           string
	region         string
	jwksURL        string
	expectedIssuer string
	publicKey      ed25519.PublicKey

	mu              sync.Mutex
	sellable        int32
	wsComputeQuotas map[string][]map[string]any
	wsAnnotations   map[string]map[string]string
	lastSub         string
	lastGroups      []string
	proxiedPaths    []string
	invQueries      []string
	fetchJWKSOnce   sync.Once
}

func (sc *stubCluster) handler(t *testing.T) http.Handler {
	t.Helper()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Authenticate bearer token against cloud JWKS on protected routes.
		authz := strings.TrimSpace(r.Header.Get("Authorization"))
		if !strings.HasPrefix(authz, "Bearer ") {
			http.Error(w, `{"code":"UNAUTHENTICATED","message":"missing bearer JWT"}`, http.StatusUnauthorized)
			return
		}
		tok := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		sub, groups := sc.verifyJWT(t, tok)

		sc.mu.Lock()
		sc.lastSub = sub
		sc.lastGroups = groups
		sc.proxiedPaths = append(sc.proxiedPaths, r.Method+" "+r.URL.Path)
		sc.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/overview":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cluster":   sc.name,
				"region":    sc.region,
				"devboxes":  2,
				"trainjobs": 1,
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/resourcepools":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"metadata": map[string]any{"name": "shared-h800"},
						"spec":     map[string]any{"provisioning": "ondemand"},
						"status":   map[string]any{"phase": "Running"},
					},
					{
						"metadata": map[string]any{"name": "spot-h800"},
						"spec":     map[string]any{"provisioning": "iaas-spot"},
						"status":   map[string]any{"phase": "Running"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/inventory":
			sc.mu.Lock()
			s := sc.sellable
			sc.invQueries = append(sc.invQueries, r.URL.RawQuery)
			sc.mu.Unlock()
			ws := strings.TrimSpace(r.URL.Query().Get("workspace"))
			pool := strings.TrimSpace(r.URL.Query().Get("resourcePool"))
			resp := map[string]any{
				"availability": []map[string]any{{
					"pool":      "shared-h800",
					"flavor":    "gpu-h800-8x",
					"gpus":      8,
					"gpuType":   "NVIDIA-H800",
					"freeGPU":   s * 8,
					"startable": s,
				}},
			}
			if ws != "" && pool != "nonexistent" {
				startable := s
				if startable > 1 {
					startable = 1
				}
				resp["instanceTypes"] = []map[string]any{{
					"flavor":             "gpu-h800-8x",
					"hardwareFamily":     "h800",
					"gpus":               8,
					"gpuType":            "NVIDIA-H800",
					"freeGPU":            s * 8,
					"physicalStartable":  s,
					"quotaRemainingGPUs": 8,
					"quotaCeilingGPUs":   8,
					"startable":          startable,
					"state":              "available",
				}}
			}
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instancetypes/gpu-h800-8x":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": "gpu-h800-8x"},
				"spec": map[string]any{
					"displayName": "8x NVIDIA H800",
					"gpu":         8,
					"gpuType":     "NVIDIA-H800",
					"cpu":         96,
					"memory":      "1024Gi",
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instancetypes/cpu-8c":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": "cpu-8c"},
				"spec": map[string]any{
					"displayName": "8c CPU",
					"cpu":         8,
					"memory":      "32Gi",
				},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/workspaces/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/"):
			name := strings.TrimPrefix(r.URL.Path, "/v1/workspaces/")
			sc.mu.Lock()
			quotas := sc.wsComputeQuotas[name]
			annos := sc.wsAnnotations[name]
			sc.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": name, "annotations": annos},
				"spec":     map[string]any{"computeQuotas": quotas},
				"status":   map[string]any{"phase": "Running"},
			})
		case r.Method == http.MethodPatch && strings.HasPrefix(r.URL.Path, "/v1/workspaces/") && !strings.Contains(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/"):
			name := strings.TrimPrefix(r.URL.Path, "/v1/workspaces/")
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			sc.mu.Lock()
			if md, ok := body["metadata"].(map[string]any); ok {
				if annos, ok := md["annotations"].(map[string]any); ok {
					if sc.wsAnnotations == nil {
						sc.wsAnnotations = map[string]map[string]string{}
					}
					if sc.wsAnnotations[name] == nil {
						sc.wsAnnotations[name] = map[string]string{}
					}
					for k, v := range annos {
						if v == nil {
							delete(sc.wsAnnotations[name], k)
						} else if s, ok := v.(string); ok {
							sc.wsAnnotations[name][k] = s
						}
					}
				}
			}
			if spec, ok := body["spec"].(map[string]any); ok {
				if rawQ, exists := spec["computeQuotas"]; exists {
					var qs []map[string]any
					b, _ := json.Marshal(rawQ)
					_ = json.Unmarshal(b, &qs)
					if sc.wsComputeQuotas == nil {
						sc.wsComputeQuotas = map[string][]map[string]any{}
					}
					sc.wsComputeQuotas[name] = qs
				}
			}
			quotas := sc.wsComputeQuotas[name]
			annos := sc.wsAnnotations[name]
			sc.mu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": name, "annotations": annos},
				"spec":     map[string]any{"computeQuotas": quotas},
				"status":   map[string]any{"phase": "Running"},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/sharedvolumes/vip-other":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": "vip-other"},
				"spec":     map[string]any{"allowedWorkspaces": []string{"ws-other"}},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/resourcepools/"):
			name := strings.TrimPrefix(r.URL.Path, "/v1/resourcepools/")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"metadata": map[string]any{"name": name},
				"status":   map[string]any{"phase": "Running", "schedulableNodes": 2},
			})
		case strings.HasPrefix(r.URL.Path, "/v1/workspaces/") && strings.HasSuffix(r.URL.Path, "/devboxes"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items":   []any{},
				"cluster": sc.name,
				"caller":  sub,
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/workspaces/") && strings.HasSuffix(r.URL.Path, "/capacity"):
			ws := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/capacity")
			sc.mu.Lock()
			s := sc.sellable
			sc.mu.Unlock()
			startable := s
			if startable > 1 {
				startable = 1
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"cluster":     sc.name,
				"workspace":   ws,
				"cohort":      "default",
				"cohortPhase": "Ready",
				"synced":      true,
				"flavors": []map[string]any{{
					"flavor":                "h800",
					"gpuModel":              "h800",
					"guaranteedGPUs":        8,
					"allocatedGPUs":         0,
					"remainingGPUs":         8,
					"cohortElasticGPUs":     s * 8,
					"tidalSchedulableGPUs":  0,
					"iaasSpotCapGPUs":       s * 8,
					"sellableGuaranteeGPUs": 8,
				}},
				"instanceTypes": []map[string]any{{
					"flavor":             "gpu-h800-8x",
					"hardwareFamily":     "h800",
					"gpus":               8,
					"gpuType":            "NVIDIA-H800",
					"freeGPU":            s * 8,
					"physicalStartable":  s,
					"quotaRemainingGPUs": 8,
					"quotaCeilingGPUs":   8,
					"startable":          startable,
					"state":              "available",
				}},
			})
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/v1/workspaces/") && strings.HasSuffix(r.URL.Path, "/overview"):
			ws := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/v1/workspaces/"), "/overview")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"workspace": ws,
				"namespace": ws,
				"clusters": []map[string]any{
					{
						"cluster": sc.name,
						"ready":   true,
						"objects": map[string]any{
							"devboxes":   2,
							"clouddisks": 1,
						},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/devboxes":
			ws := strings.TrimSpace(r.URL.Query().Get("workspace"))
			items := []map[string]any{
				{
					"metadata": map[string]any{"name": "dev-shared", "namespace": "ws-a"},
					"spec":     map[string]any{"workspace": "ws-a", "resourcePool": "shared-h800"},
					"status":   map[string]any{"phase": "Running"},
				},
				{
					"metadata": map[string]any{"name": "dev-" + sc.name, "namespace": "ws-a"},
					"spec":     map[string]any{"workspace": "ws-a", "resourcePool": "shared-h800"},
					"status":   map[string]any{"phase": "Pending"},
				},
			}
			if ws == "" || ws == "ws-other" {
				items = append(items, map[string]any{
					"metadata": map[string]any{"name": "secret-box", "namespace": "ws-other"},
					"spec":     map[string]any{"workspace": "ws-other", "resourcePool": "vip-other"},
					"status":   map[string]any{"phase": "Running"},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(items)})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/clouddisks":
			ws := strings.TrimSpace(r.URL.Query().Get("workspace"))
			items := []map[string]any{
				{
					"metadata": map[string]any{"name": "disk-" + sc.name, "namespace": "ws-a"},
					"spec":     map[string]any{"workspace": "ws-a", "sizeGiB": 100},
					"status":   map[string]any{"phase": "Bound"},
				},
			}
			if ws == "" || ws == "ws-other" {
				items = append(items, map[string]any{
					"metadata": map[string]any{"name": "disk-other", "namespace": "ws-other"},
					"spec":     map[string]any{"workspace": "ws-other", "sizeGiB": 200},
					"status":   map[string]any{"phase": "Bound"},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items, "total": len(items)})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/instancetypes":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{
						"metadata": map[string]any{"name": "gpu-h800-8x"},
						"spec":     map[string]any{"gpu": 8, "cpu": 96, "memory": "1024Gi"},
					},
					{
						"metadata": map[string]any{"name": "cpu-" + sc.name},
						"spec":     map[string]any{"cpu": 8, "memory": "32Gi"},
					},
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/v1/workspaces":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"items": []map[string]any{
					{"name": "ws-a"},
					{"name": "ws-other"},
				},
				"total": 2,
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"path": r.URL.Path, "method": r.Method})
		}
	})
}

func (sc *stubCluster) verifyJWT(t *testing.T, tok string) (string, []string) {
	t.Helper()
	sc.fetchJWKSOnce.Do(func() {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, sc.jwksURL, nil)
		if err != nil {
			t.Fatalf("build jwks request: %v", err)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("fetch jwks: %v", err)
		}
		defer func() { _ = resp.Body.Close() }()
		var doc struct {
			Keys []struct {
				Kty string `json:"kty"`
				Crv string `json:"crv"`
				Alg string `json:"alg"`
				X   string `json:"x"`
			} `json:"keys"`
		}
		if err := json.NewDecoder(resp.Body).Decode(&doc); err != nil || len(doc.Keys) == 0 {
			t.Fatalf("invalid jwks doc: %+v err=%v", doc, err)
		}
		rawPub, err := base64.RawURLEncoding.DecodeString(doc.Keys[0].X)
		if err != nil || len(rawPub) != ed25519.PublicKeySize {
			t.Fatalf("invalid jwk x: %v", err)
		}
		sc.publicKey = ed25519.PublicKey(rawPub)
	})

	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatalf("decode signature: %v", err)
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(sc.publicKey, []byte(signingInput), sig) {
		t.Fatalf("JWT signature failed verification against cloud JWKS")
	}
	payBytes, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatalf("decode claims: %v", err)
	}
	var claims struct {
		Iss    string   `json:"iss"`
		Sub    string   `json:"sub"`
		Groups []string `json:"groups"`
		Exp    int64    `json:"exp"`
	}
	if err := json.Unmarshal(payBytes, &claims); err != nil {
		t.Fatalf("unmarshal claims: %v", err)
	}
	if claims.Iss != sc.expectedIssuer {
		t.Fatalf("claims.iss = %q, want %q", claims.Iss, sc.expectedIssuer)
	}
	if claims.Exp <= time.Now().Unix() {
		t.Fatalf("JWT expired")
	}
	return claims.Sub, claims.Groups
}

func doReq(t *testing.T, baseURL, token, method, path string, body any, headers map[string]string) (int, []byte) {
	t.Helper()
	var r io.Reader = http.NoBody
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal body: %v", err)
		}
		r = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, baseURL+path, r)
	if err != nil {
		t.Fatalf("new req: %v", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, raw
}

func TestCloudAPIJWKSProxyWalletAndPoolOrders(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	sessions := auth.NewSessionStore(time.Hour)
	signer, err := auth.NewSigner("https://cloud.kubeport.test", nil)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	client := clusterclient.New(signer)

	adminHash, _ := auth.HashPassword("admin-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "admin",
		Role:         "platform_admin",
		PasswordHash: adminHash,
	}); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	wutzHash, _ := auth.HashPassword("wutz-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "wutz",
		Role:         "user",
		Workspaces:   []string{"ws-a"},
		PasswordHash: wutzHash,
	}); err != nil {
		t.Fatalf("seed wutz: %v", err)
	}

	srv := &Server{
		Store:    st,
		Sessions: sessions,
		Signer:   signer,
		Client:   client,
		Version:  "test-1.0",
	}
	cloudTS := httptest.NewServer(srv.Handler())
	defer cloudTS.Close()

	// Create two stub clusters that verify cloud JWTs against cloudTS /.well-known/jwks.json.
	c1Stub := &stubCluster{name: "bj-1", region: "cn-beijing", jwksURL: cloudTS.URL + "/.well-known/jwks.json", expectedIssuer: "https://cloud.kubeport.test", sellable: 4}
	c1TS := httptest.NewServer(c1Stub.handler(t))
	defer c1TS.Close()

	c2Stub := &stubCluster{name: "sh-1", region: "cn-shanghai", jwksURL: cloudTS.URL + "/.well-known/jwks.json", expectedIssuer: "https://cloud.kubeport.test", sellable: 2}
	c2TS := httptest.NewServer(c2Stub.handler(t))
	defer c2TS.Close()

	// 1. Verify OpenAPI 3.1 + offline /docs.
	code, oaRaw := doReq(t, cloudTS.URL, "", http.MethodGet, "/v1/openapi.json", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(oaRaw), `"openapi":"3.1`) {
		t.Fatalf("openapi.json status=%d body=%s", code, string(oaRaw))
	}
	code, docsRaw := doReq(t, cloudTS.URL, "", http.MethodGet, "/docs", nil, nil)
	if code != http.StatusOK || strings.Contains(string(docsRaw), "https://") {
		t.Fatalf("/docs must be self-contained without external CDNs, status=%d", code)
	}

	// 2. Login as admin and wutz.
	code, loginRaw := doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/auth/login", map[string]string{"username": "admin", "password": "admin-secret"}, nil)
	if code != http.StatusOK {
		t.Fatalf("admin login status=%d body=%s", code, string(loginRaw))
	}
	var adminLogin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(loginRaw, &adminLogin)

	code, wutzLoginRaw := doReq(t, cloudTS.URL, "", http.MethodPost, "/api/v1/auth/login", map[string]string{"username": "wutz", "password": "wutz-secret"}, nil)
	if code != http.StatusOK {
		t.Fatalf("wutz login via /api/v1 status=%d body=%s", code, string(wutzLoginRaw))
	}
	var wutzLogin struct {
		Token string `json:"token"`
	}
	_ = json.Unmarshal(wutzLoginRaw, &wutzLogin)

	// Register both clusters as admin.
	for _, cl := range []map[string]any{
		{"name": "bj-1", "apiUrl": c1TS.URL, "region": "cn-beijing"},
		{"name": "sh-1", "apiUrl": c2TS.URL, "region": "cn-shanghai"},
	} {
		cCode, cRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPost, "/v1/clusters", cl, nil)
		if cCode != http.StatusOK {
			t.Fatalf("register cluster %v: status=%d body=%s", cl["name"], cCode, string(cRaw))
		}
	}

	// 3. Multi-cluster inventory fan-out as wutz -> sums both clusters & checks JWT delegation.
	code, invRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("inventory status=%d body=%s", code, string(invRaw))
	}
	var inv struct {
		Items []inventoryItem `json:"items"`
	}
	_ = json.Unmarshal(invRaw, &inv)
	if len(inv.Items) != 2 {
		t.Fatalf("expected 2 inventory items across 2 clusters, got %+v", inv.Items)
	}
	if c1Stub.lastSub != "wutz" {
		t.Fatalf("stub cluster received JWT sub = %q, want wutz", c1Stub.lastSub)
	}

	// Verify resourcePool / pool filtering on multi-cluster /v1/inventory.
	code, invFilteredRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory?resourcePool=shared-h800", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("inventory?resourcePool=shared-h800 status=%d body=%s", code, string(invFilteredRaw))
	}
	var invFiltered struct {
		Items        []inventoryItem `json:"items"`
		Availability []inventoryItem `json:"availability"`
	}
	_ = json.Unmarshal(invFilteredRaw, &invFiltered)
	if len(invFiltered.Items) != 2 || len(invFiltered.Availability) != 2 {
		t.Fatalf("expected 2 filtered inventory items, got %s", string(invFilteredRaw))
	}

	code, invAliasRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory?pool=shared-h800", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("inventory?pool=shared-h800 status=%d body=%s", code, string(invAliasRaw))
	}
	var invAlias struct {
		Items []inventoryItem `json:"items"`
	}
	_ = json.Unmarshal(invAliasRaw, &invAlias)
	if len(invAlias.Items) != 2 {
		t.Fatalf("expected 2 alias-filtered inventory items, got %s", string(invAliasRaw))
	}

	code, invNoneRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory?resourcePool=nonexistent", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(invNoneRaw), `"items":[]`) || !strings.Contains(string(invNoneRaw), `"availability":[]`) {
		t.Fatalf("expected 200 with empty items/availability for nonexistent pool, got %d %s", code, string(invNoneRaw))
	}

	if code, conflictRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory?resourcePool=a&pool=b", nil, nil); code != http.StatusBadRequest {
		t.Fatalf("expected 400 for conflicting resourcePool&pool, got %d %s", code, string(conflictRaw))
	}

	c1Stub.mu.Lock()
	invQ1 := append([]string(nil), c1Stub.invQueries...)
	c1Stub.mu.Unlock()
	if len(invQ1) < 4 || invQ1[1] != "resourcePool=shared-h800" || invQ1[2] != "resourcePool=shared-h800" || invQ1[3] != "resourcePool=nonexistent" {
		t.Fatalf("expected upstream cluster to receive resourcePool query params, got %v", invQ1)
	}

	// Verify workspace-aware /v1/inventory?workspace=... and /v1/workspaces/{ws}/capacity RBAC + payloads.
	code, wsInvRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory?workspace=ws-a", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("inventory?workspace=ws-a status=%d body=%s", code, string(wsInvRaw))
	}
	var wsInv struct {
		InstanceTypes []clusterclient.InstanceTypeAvailability `json:"instanceTypes"`
	}
	_ = json.Unmarshal(wsInvRaw, &wsInv)
	if len(wsInv.InstanceTypes) != 2 || wsInv.InstanceTypes[0].State != "available" || wsInv.InstanceTypes[0].QuotaRemainingGPUs == nil || *wsInv.InstanceTypes[0].QuotaRemainingGPUs != 8 {
		t.Fatalf("expected 2 workspace instanceTypes from 2 clusters, got %s", string(wsInvRaw))
	}
	if denyInvCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/inventory?workspace=ws-other", nil, nil); denyInvCode != http.StatusForbidden {
		t.Fatalf("expected 403 for inventory?workspace=ws-other, got %d", denyInvCode)
	}

	code, wsCapRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/workspaces/ws-a/capacity", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("workspaces/ws-a/capacity status=%d body=%s", code, string(wsCapRaw))
	}
	var wsCap struct {
		Workspace     string                                   `json:"workspace"`
		Synced        bool                                     `json:"synced"`
		Flavors       []clusterclient.WorkspaceFlavorCapacity  `json:"flavors"`
		InstanceTypes []clusterclient.InstanceTypeAvailability `json:"instanceTypes"`
		Clusters      []workspaceCapacityCluster               `json:"clusters"`
	}
	_ = json.Unmarshal(wsCapRaw, &wsCap)
	if wsCap.Workspace != "ws-a" || !wsCap.Synced || len(wsCap.Clusters) != 2 || len(wsCap.Flavors) != 2 || len(wsCap.InstanceTypes) != 2 {
		t.Fatalf("unexpected workspace capacity response: %s", string(wsCapRaw))
	}
	if denyCapCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/workspaces/ws-other/capacity", nil, nil); denyCapCode != http.StatusForbidden {
		t.Fatalf("expected 403 for /v1/workspaces/ws-other/capacity, got %d", denyCapCode)
	}

	// 4. Reverse proxy via /api/v1/workspaces/ws-a/devboxes targeting sh-1 via header,
	// plus verify wutz cannot access ws-other (403 PERMISSION_DENIED error envelope).
	code, pxRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/api/v1/workspaces/ws-a/devboxes", nil, map[string]string{"X-Kubeport-Cluster": "sh-1"})
	if code != http.StatusOK || !strings.Contains(string(pxRaw), `"cluster":"sh-1"`) {
		t.Fatalf("proxy /api/v1/workspaces/ws-a/devboxes status=%d body=%s", code, string(pxRaw))
	}
	code, denyRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/workspaces/ws-other/wallet", nil, nil)
	if code != http.StatusForbidden || !strings.Contains(string(denyRaw), `"code":"PERMISSION_DENIED"`) {
		t.Fatalf("expected 403 PERMISSION_DENIED for ws-other, got %d %s", code, string(denyRaw))
	}

	// 5. Credit ws-a wallet, transfer sub-wallet to wutz, quote order (with sellableNodes), purchase, reconcile, renew, cancel.
	code, credRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/wallet:credit", map[string]any{
		"amount":  "50000.00",
		"entryId": "topup-1",
		"reason":  "enterprise prepaid",
	}, nil)
	if code != http.StatusOK || !strings.Contains(string(credRaw), `"balance":"50000.00"`) {
		t.Fatalf("credit status=%d body=%s", code, string(credRaw))
	}

	code, xferRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/wallet:transfer", map[string]any{
		"toOwner": "wutz",
		"amount":  "2000.00",
		"entryId": "alloc-wutz-1",
		"reason":  "dev budget",
	}, nil)
	if code != http.StatusOK || !strings.Contains(string(xferRaw), `"balance":"48000.00"`) {
		t.Fatalf("transfer status=%d body=%s", code, string(xferRaw))
	}

	// Quote 2x gpu-h800-8x on bj-1 for 1 day (8 GPUs x 58 CNY x 24h x 2 = 22272.00 CNY, sellableNodes=4).
	code, qRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/resourcePoolOrders:quote", map[string]any{
		"cluster":      "bj-1",
		"instanceType": "gpu-h800-8x",
		"nodeCount":    2,
		"durationDays": 1,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("quote status=%d body=%s", code, string(qRaw))
	}
	var quote order.Quote
	_ = json.Unmarshal(qRaw, &quote)
	if quote.TotalPrice != "22272.00" || quote.SellableNodes != 4 || quote.WalletBalance != "48000.00" {
		t.Fatalf("unexpected quote: %+v", quote)
	}

	// CPU-only InstanceTypes cannot be reserved as GPU quota orders.
	code, cpuQRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/resourcePoolOrders:quote", map[string]any{
		"cluster":      "bj-1",
		"instanceType": "cpu-8c",
		"nodeCount":    1,
		"durationDays": 1,
	}, nil)
	if code != http.StatusBadRequest || !strings.Contains(string(cpuQRaw), `"code":"INVALID_ARGUMENT"`) {
		t.Fatalf("expected 400 INVALID_ARGUMENT for cpu-only quote, got %d %s", code, string(cpuQRaw))
	}

	// Asking for 10 nodes (> sellableNodes=4) is rejected cleanly with 409 CONFLICT.
	code, overRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/resourcePoolOrders", map[string]any{
		"cluster":      "bj-1",
		"instanceType": "gpu-h800-8x",
		"nodeCount":    10,
		"durationDays": 1,
	}, nil)
	if code != http.StatusConflict || !strings.Contains(string(overRaw), `"code":"INSUFFICIENT_SELLABLE_NODES"`) {
		t.Fatalf("expected 409 INSUFFICIENT_SELLABLE_NODES, got %d %s", code, string(overRaw))
	}

	// Purchase 2 nodes -> debits 22272.00 -> remaining 25728.00, status Pending -> reconciler provisions on bj-1 -> Active.
	code, ordRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/resourcePoolOrders", map[string]any{
		"cluster":      "bj-1",
		"instanceType": "gpu-h800-8x",
		"nodeCount":    2,
		"durationDays": 1,
		"entryId":      "buy-1",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("create order status=%d body=%s", code, string(ordRaw))
	}
	var created order.Record
	_ = json.Unmarshal(ordRaw, &created)

	rec := &reconciler.Reconciler{Store: st, Client: client}
	rec.Step(ctx)

	c1Stub.mu.Lock()
	quotasAfterOrder := append([]map[string]any(nil), c1Stub.wsComputeQuotas["ws-a"]...)
	c1Stub.mu.Unlock()
	if len(quotasAfterOrder) != 1 || quotasAfterOrder[0]["guaranteedGPUs"] != float64(16) {
		t.Fatalf("expected reconciler to grant 16 guaranteedGPUs on ws-a in bj-1, got %+v", quotasAfterOrder)
	}

	code, cancelRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/workspaces/ws-a/resourcePoolOrders/"+created.ID+":cancel", map[string]any{
		"reason": "done early",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("cancel status=%d body=%s", code, string(cancelRaw))
	}
	rec.Step(ctx)

	c1Stub.mu.Lock()
	quotasAfterCancel := append([]map[string]any(nil), c1Stub.wsComputeQuotas["ws-a"]...)
	c1Stub.mu.Unlock()
	if len(quotasAfterCancel) != 0 {
		t.Fatalf("expected reconciler to release guaranteedGPUs on ws-a after cancel, got %+v", quotasAfterCancel)
	}

	// 6. Verify PATCH /v1/users/{username}, /v1/overview, and /v1/workspaces/{ws}/metering responses.
	code, patchRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPatch, "/v1/users/wutz", map[string]any{
		"displayName": "Wu TZ",
	}, nil)
	if code != http.StatusOK || !strings.Contains(string(patchRaw), `"displayName":"Wu TZ"`) {
		t.Fatalf("patch user status=%d body=%s", code, string(patchRaw))
	}
	code, ovRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodGet, "/v1/overview", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(ovRaw), `"healthyClusters":2`) || !strings.Contains(string(ovRaw), `"cluster":`) {
		t.Fatalf("overview status=%d body=%s", code, string(ovRaw))
	}
	code, metRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/workspaces/ws-a/metering", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(metRaw), `"totalAmount":"0.00"`) {
		t.Fatalf("metering status=%d body=%s", code, string(metRaw))
	}

	// 7. Proxy RBAC boundaries: non-admin workspace list filtered, header/query workspace checked, cluster-scoped mutations blocked.
	code, wsListRaw := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/workspaces", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"})
	if code != http.StatusOK {
		t.Fatalf("wutz GET /v1/workspaces status=%d body=%s", code, string(wsListRaw))
	}
	var wsFiltered struct {
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
		Total int `json:"total"`
	}
	_ = json.Unmarshal(wsListRaw, &wsFiltered)
	if wsFiltered.Total != 1 || len(wsFiltered.Items) != 1 || wsFiltered.Items[0].Name != "ws-a" {
		t.Fatalf("expected wutz GET /v1/workspaces filtered to [ws-a], got %s", string(wsListRaw))
	}

	code, adminWSRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodGet, "/v1/workspaces", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"})
	if code != http.StatusOK {
		t.Fatalf("admin GET /v1/workspaces status=%d body=%s", code, string(adminWSRaw))
	}
	var adminWS struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(adminWSRaw, &adminWS)
	if adminWS.Total != 2 {
		t.Fatalf("expected admin GET /v1/workspaces total=2, got %s", string(adminWSRaw))
	}

	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/devboxes?workspace=ws-other", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz query ws-other devboxes = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/resourcepools", map[string]any{"name": "rogue"}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz POST /v1/resourcepools = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodDelete, "/v1/workspaces/ws-a", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz DELETE /v1/workspaces/ws-a = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPatch, "/v1/workspaces/ws-a", map[string]any{"spec": map[string]any{"displayName": "x"}}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz PATCH /v1/workspaces/ws-a = %d, want 403", cCode)
	}
	if cCode, cRaw := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodPatch, "/v1/workspaces/ws-a", map[string]any{"spec": map[string]any{"displayName": "WS A"}}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusOK {
		t.Fatalf("admin PATCH /v1/workspaces/ws-a = %d body=%s, want 200", cCode, string(cRaw))
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/sts/token", map[string]any{"workspace": "ws-other"}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz POST /v1/sts/token ws-other = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/apply", map[string]any{"manifest": "apiVersion: devbox.scclabs.dev/v1alpha1\nkind: DevBox\nmetadata:\n  name: x\n  namespace: ws-other\n"}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz POST /v1/apply ws-other = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/apply", map[string]any{"manifest": "apiVersion: workspace.scclabs.dev/v1alpha1\nkind: ResourcePool\nmetadata:\n  name: rogue\n"}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz POST /v1/apply ResourcePool = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/apply", map[string]any{"manifest": "apiVersion: workspace.scclabs.dev/v1alpha1\nkind: InstanceType\nmetadata:\n  name: rogue-it\n"}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz POST /v1/apply InstanceType = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/workspaces/ws-a/../ws-other/devboxes", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusBadRequest {
		t.Fatalf("wutz traversal GET /v1/workspaces/ws-a/../ws-other/devboxes = %d, want 400", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodGet, "/v1/sharedvolumes/vip-other", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusForbidden {
		t.Fatalf("wutz GET /v1/sharedvolumes/vip-other = %d, want 403", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, adminLogin.Token, http.MethodGet, "/v1/sharedvolumes/vip-other", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusOK {
		t.Fatalf("admin GET /v1/sharedvolumes/vip-other = %d, want 200", cCode)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzLogin.Token, http.MethodPost, "/v1/sts/token", map[string]any{"workspace": "ws-a"}, map[string]string{"X-Kubeport-Cluster": "bj-1"}); cCode != http.StatusOK {
		t.Fatalf("wutz POST /v1/sts/token ws-a = %d, want 200", cCode)
	}
}

func TestFleetResourcePoolsAndClusterLifecycle(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	sessions := auth.NewSessionStore(time.Hour)
	signer, err := auth.NewSigner("https://cloud.kubeport.test", nil)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	client := clusterclient.New(signer)

	adminHash, _ := auth.HashPassword("admin-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "admin",
		Role:         "platform_admin",
		PasswordHash: adminHash,
	}); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	wutzHash, _ := auth.HashPassword("wutz-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "wutz",
		Role:         "user",
		Workspaces:   []string{"ws-a"},
		PasswordHash: wutzHash,
	}); err != nil {
		t.Fatalf("seed wutz: %v", err)
	}

	srv := &Server{
		Store:    st,
		Sessions: sessions,
		Signer:   signer,
		Client:   client,
		Version:  "test-1.0",
	}
	cloudTS := httptest.NewServer(srv.Handler())
	defer cloudTS.Close()

	c1Stub := &stubCluster{name: "bj-1", region: "cn-beijing", jwksURL: cloudTS.URL + "/.well-known/jwks.json", expectedIssuer: "https://cloud.kubeport.test", sellable: 2}
	c1TS := httptest.NewServer(c1Stub.handler(t))
	defer c1TS.Close()

	c2Stub := &stubCluster{name: "sh-1", region: "cn-shanghai", jwksURL: cloudTS.URL + "/.well-known/jwks.json", expectedIssuer: "https://cloud.kubeport.test", sellable: 1}
	c2TS := httptest.NewServer(c2Stub.handler(t))
	defer c2TS.Close()

	login := func(u, p string) string {
		code, raw := doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/auth/login", map[string]string{"username": u, "password": p}, nil)
		if code != http.StatusOK {
			t.Fatalf("login %s failed: %d %s", u, code, string(raw))
		}
		var out struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.Token
	}
	adminTok := login("admin", "admin-secret")
	wutzTok := login("wutz", "wutz-secret")

	for _, cl := range []map[string]any{
		{"name": "bj-1", "displayName": "Beijing 1", "apiUrl": c1TS.URL, "region": "cn-beijing"},
		{"name": "sh-1", "displayName": "Shanghai 1", "apiUrl": c2TS.URL, "region": "cn-shanghai"},
	} {
		code, raw := doReq(t, cloudTS.URL, adminTok, http.MethodPost, "/v1/clusters", cl, nil)
		if code != http.StatusOK {
			t.Fatalf("register cluster %v: %d %s", cl["name"], code, string(raw))
		}
	}

	type fleetResp struct {
		Items []struct {
			Cluster string         `json:"cluster"`
			Region  string         `json:"region"`
			Object  map[string]any `json:"object"`
		} `json:"items"`
		Total  int               `json:"total"`
		Errors map[string]string `json:"errors"`
	}

	// 1. Admin gets all pools across bj-1 and sh-1 (2 pools * 2 clusters = 4).
	code, raw := doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/resourcepools", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("admin fleet resourcepools status=%d body=%s", code, string(raw))
	}
	var adminPools fleetResp
	_ = json.Unmarshal(raw, &adminPools)
	if adminPools.Total != 4 || len(adminPools.Items) != 4 {
		t.Fatalf("expected 4 pools for admin across 2 clusters, got %+v", adminPools)
	}

	// 2. Non-admin user wutz sees all shared physical pools across enabled clusters.
	code, raw = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/resourcepools", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"})
	if code != http.StatusOK {
		t.Fatalf("wutz fleet resourcepools status=%d body=%s", code, string(raw))
	}
	var wutzPools fleetResp
	_ = json.Unmarshal(raw, &wutzPools)
	if wutzPools.Total != 4 || len(wutzPools.Items) != 4 {
		t.Fatalf("expected 4 physical pools for wutz (ignoring X-Kubeport-Cluster header), got %s", string(raw))
	}

	// 3. Explicit ?cluster=bj-1 narrows fan-out to bj-1 only.
	code, raw = doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/resourcepools?cluster=bj-1", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("admin fleet resourcepools?cluster=bj-1 status=%d body=%s", code, string(raw))
	}
	var bjPools fleetResp
	_ = json.Unmarshal(raw, &bjPools)
	if bjPools.Total != 2 || bjPools.Items[0].Cluster != "bj-1" || bjPools.Items[1].Cluster != "bj-1" {
		t.Fatalf("expected 2 bj-1 pools, got %s", string(raw))
	}

	// 4. Unauthorized ?workspace=ws-other returns 403 PERMISSION_DENIED.
	code, _ = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/resourcepools?workspace=ws-other", nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("expected 403 for unauthorized workspace, got %d", code)
	}

	// 5. Unreachable cluster reports partial error without failing healthy clusters; disable & delete clean up.
	deadTS := httptest.NewServer(http.NotFoundHandler())
	deadURL := deadTS.URL
	deadTS.Close()

	code, raw = doReq(t, cloudTS.URL, adminTok, http.MethodPost, "/v1/clusters", map[string]any{
		"name":   "down-1",
		"apiUrl": deadURL,
		"region": "cn-hangzhou",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("register down-1 status=%d body=%s", code, string(raw))
	}

	code, raw = doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/resourcepools", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("fleet resourcepools with down-1 status=%d body=%s", code, string(raw))
	}
	var partialPools fleetResp
	_ = json.Unmarshal(raw, &partialPools)
	if partialPools.Total != 4 || partialPools.Errors["down-1"] == "" {
		t.Fatalf("expected 4 healthy pools and partial error for down-1, got %+v", partialPools)
	}

	// Disable down-1 -> excluded from fan-out.
	code, raw = doReq(t, cloudTS.URL, adminTok, http.MethodPost, "/v1/clusters", map[string]any{
		"name":    "down-1",
		"apiUrl":  deadURL,
		"region":  "cn-hangzhou",
		"enabled": false,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("disable down-1 status=%d body=%s", code, string(raw))
	}
	code, raw = doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/resourcepools", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("fleet resourcepools after disabling down-1 status=%d body=%s", code, string(raw))
	}
	var afterDisable fleetResp
	_ = json.Unmarshal(raw, &afterDisable)
	if afterDisable.Total != 4 || len(afterDisable.Errors) != 0 {
		t.Fatalf("expected no errors after disabling down-1, got %+v", afterDisable)
	}

	// Delete down-1.
	code, _ = doReq(t, cloudTS.URL, adminTok, http.MethodDelete, "/v1/clusters/down-1", nil, nil)
	if code != http.StatusNoContent && code != http.StatusOK {
		t.Fatalf("delete down-1 status=%d", code)
	}
}

func TestMultiClusterFleetKindAndWorkspaceOverview(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryStore()
	sessions := auth.NewSessionStore(time.Hour)
	signer, err := auth.NewSigner("https://cloud.kubeport.test", nil)
	if err != nil {
		t.Fatalf("signer: %v", err)
	}
	client := clusterclient.New(signer)

	adminHash, _ := auth.HashPassword("admin-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "admin",
		Role:         "platform_admin",
		PasswordHash: adminHash,
	}); err != nil {
		t.Fatalf("seed admin: %v", err)
	}
	wutzHash, _ := auth.HashPassword("wutz-secret")
	if _, err := st.UpsertUser(ctx, auth.User{
		Username:     "wutz",
		Role:         "user",
		Workspaces:   []string{"ws-a"},
		PasswordHash: wutzHash,
	}); err != nil {
		t.Fatalf("seed wutz: %v", err)
	}

	srv := &Server{
		Store:    st,
		Sessions: sessions,
		Signer:   signer,
		Client:   client,
		Version:  "test-1.0",
	}
	cloudTS := httptest.NewServer(srv.Handler())
	defer cloudTS.Close()

	c1Stub := &stubCluster{name: "bj-1", region: "cn-beijing", jwksURL: cloudTS.URL + "/.well-known/jwks.json", expectedIssuer: "https://cloud.kubeport.test"}
	c1TS := httptest.NewServer(c1Stub.handler(t))
	defer c1TS.Close()

	c2Stub := &stubCluster{name: "sh-1", region: "cn-shanghai", jwksURL: cloudTS.URL + "/.well-known/jwks.json", expectedIssuer: "https://cloud.kubeport.test"}
	c2TS := httptest.NewServer(c2Stub.handler(t))
	defer c2TS.Close()

	login := func(u, p string) string {
		code, raw := doReq(t, cloudTS.URL, "", http.MethodPost, "/v1/auth/login", map[string]string{"username": u, "password": p}, nil)
		if code != http.StatusOK {
			t.Fatalf("login %s failed: %d %s", u, code, string(raw))
		}
		var out struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(raw, &out)
		return out.Token
	}
	adminTok := login("admin", "admin-secret")
	wutzTok := login("wutz", "wutz-secret")

	for _, cl := range []map[string]any{
		{"name": "bj-1", "displayName": "Beijing 1", "apiUrl": c1TS.URL, "region": "cn-beijing"},
		{"name": "sh-1", "displayName": "Shanghai 1", "apiUrl": c2TS.URL, "region": "cn-shanghai"},
	} {
		code, raw := doReq(t, cloudTS.URL, adminTok, http.MethodPost, "/v1/clusters", cl, nil)
		if code != http.StatusOK {
			t.Fatalf("register cluster %v: %d %s", cl["name"], code, string(raw))
		}
	}

	type fleetResp struct {
		Items []struct {
			Cluster string         `json:"cluster"`
			Region  string         `json:"region"`
			Object  map[string]any `json:"object"`
		} `json:"items"`
		Total  int               `json:"total"`
		Errors map[string]string `json:"errors"`
	}

	// 1. Admin gets all DevBoxes across both clusters (3 per cluster = 6), ignoring X-Kubeport-Cluster.
	code, raw := doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/devboxes", nil, map[string]string{"X-Kubeport-Cluster": "bj-1"})
	if code != http.StatusOK {
		t.Fatalf("admin fleet devboxes status=%d body=%s", code, string(raw))
	}
	var adminDevs fleetResp
	_ = json.Unmarshal(raw, &adminDevs)
	if adminDevs.Total != 6 || len(adminDevs.Items) != 6 {
		t.Fatalf("expected 6 devboxes across 2 clusters, got %+v", adminDevs)
	}
	if adminDevs.Items[0].Cluster != "bj-1" || adminDevs.Items[3].Cluster != "sh-1" {
		t.Fatalf("expected deterministic cluster sort (bj-1 then sh-1), got %+v", adminDevs.Items)
	}

	// 2. Non-admin wutz querying ?workspace=ws-a gets ws-a objects across both clusters (2*2=4).
	code, raw = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/devboxes?workspace=ws-a", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("wutz fleet devboxes ws-a status=%d body=%s", code, string(raw))
	}
	var wutzDevs fleetResp
	_ = json.Unmarshal(raw, &wutzDevs)
	if wutzDevs.Total != 4 || len(wutzDevs.Items) != 4 {
		t.Fatalf("expected 4 ws-a devboxes across 2 clusters, got %s", string(raw))
	}

	// 3. Non-admin omitting workspace on namespaced kind gets 400 WORKSPACE_REQUIRED.
	if cCode, body := doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/devboxes", nil, nil); cCode != http.StatusBadRequest || !strings.Contains(string(body), "WORKSPACE_REQUIRED") {
		t.Fatalf("wutz fleet devboxes without workspace = %d %s, want 400 WORKSPACE_REQUIRED", cCode, string(body))
	}

	// 4. Non-admin querying unauthorized workspace gets 403 PERMISSION_DENIED.
	if cCode, _ := doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/devboxes?workspace=ws-other", nil, nil); cCode != http.StatusForbidden {
		t.Fatalf("wutz fleet devboxes ws-other = %d, want 403", cCode)
	}

	// 5. ?cluster=sh-1 narrows fan-out for clouddisks.
	code, raw = doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/clouddisks?cluster=sh-1&workspace=ws-a", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("admin fleet clouddisks sh-1 status=%d body=%s", code, string(raw))
	}
	var shDisks fleetResp
	_ = json.Unmarshal(raw, &shDisks)
	if shDisks.Total != 1 || shDisks.Items[0].Cluster != "sh-1" {
		t.Fatalf("expected 1 sh-1 clouddisk, got %s", string(raw))
	}

	// 6. Cluster-scoped kinds (instancetypes, workspaces): non-admin sees allowed items across both clusters.
	code, raw = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/instancetypes", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("wutz fleet instancetypes status=%d body=%s", code, string(raw))
	}
	var itResp fleetResp
	_ = json.Unmarshal(raw, &itResp)
	if itResp.Total != 4 {
		t.Fatalf("expected 4 instancetypes across 2 clusters, got %s", string(raw))
	}

	code, raw = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/workspaces", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("wutz fleet workspaces status=%d body=%s", code, string(raw))
	}
	var wsResp fleetResp
	_ = json.Unmarshal(raw, &wsResp)
	if wsResp.Total != 2 || wsResp.Items[0].Object["name"] != "ws-a" || wsResp.Items[1].Object["name"] != "ws-a" {
		t.Fatalf("expected wutz to see only ws-a across both clusters, got %s", string(raw))
	}

	// 7. Unknown fleet kind returns 400 INVALID_ARGUMENT.
	if cCode, body := doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/unknownkind", nil, nil); cCode != http.StatusBadRequest || !strings.Contains(string(body), "INVALID_ARGUMENT") {
		t.Fatalf("unknown fleet kind = %d %s, want 400 INVALID_ARGUMENT", cCode, string(body))
	}
	if cCode, _ := doReq(t, cloudTS.URL, adminTok, http.MethodGet, "/v1/fleet/..%2Fsecrets", nil, nil); cCode == http.StatusOK {
		t.Fatalf("expected traversal path to be rejected, got 200")
	}

	// 8. Unreachable cluster reports partial error in errors{} while returning healthy items.
	deadTS := httptest.NewServer(http.NotFoundHandler())
	deadURL := deadTS.URL
	deadTS.Close()
	if cCode, raw := doReq(t, cloudTS.URL, adminTok, http.MethodPost, "/v1/clusters", map[string]any{
		"name":   "down-1",
		"apiUrl": deadURL,
		"region": "cn-hangzhou",
	}, nil); cCode != http.StatusOK {
		t.Fatalf("register down-1 failed: %d %s", cCode, string(raw))
	}
	code, raw = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/fleet/devboxes?workspace=ws-a", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("fleet devboxes with down-1 failed: %d %s", code, string(raw))
	}
	var partial fleetResp
	_ = json.Unmarshal(raw, &partial)
	if partial.Total != 4 || partial.Errors["down-1"] == "" {
		t.Fatalf("expected 4 healthy devboxes + partial error for down-1, got %s", string(raw))
	}

	// 9. Multi-cluster workspace overview merges clusters and records down-1 error gracefully.
	code, raw = doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/workspaces/ws-a/overview", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("wutz workspace overview status=%d body=%s", code, string(raw))
	}
	var wsOv struct {
		Workspace string `json:"workspace"`
		Clusters  []struct {
			Cluster string         `json:"cluster"`
			Ready   bool           `json:"ready"`
			Objects map[string]any `json:"objects"`
			Error   string         `json:"error"`
		} `json:"clusters"`
	}
	_ = json.Unmarshal(raw, &wsOv)
	if wsOv.Workspace != "ws-a" || len(wsOv.Clusters) != 3 {
		t.Fatalf("expected 3 cluster rows in workspace overview, got %+v", wsOv)
	}
	if !wsOv.Clusters[0].Ready || wsOv.Clusters[0].Cluster != "bj-1" || wsOv.Clusters[1].Ready || wsOv.Clusters[1].Cluster != "down-1" || wsOv.Clusters[1].Error == "" || !wsOv.Clusters[2].Ready || wsOv.Clusters[2].Cluster != "sh-1" {
		t.Fatalf("unexpected workspace overview cluster states: %+v", wsOv.Clusters)
	}
	if cCode, _ := doReq(t, cloudTS.URL, wutzTok, http.MethodGet, "/v1/workspaces/ws-other/overview", nil, nil); cCode != http.StatusForbidden {
		t.Fatalf("wutz unauthorized workspace overview = %d, want 403", cCode)
	}

	// 10. OpenAPI 3.1 schema advertises the generalized fleet & workspace overview endpoints.
	code, oaRaw := doReq(t, cloudTS.URL, "", http.MethodGet, "/v1/openapi.json", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("openapi.json status=%d", code)
	}
	if !strings.Contains(string(oaRaw), `"/v1/fleet/{kind}"`) || !strings.Contains(string(oaRaw), `"/v1/workspaces/{workspace}/overview"`) {
		t.Fatalf("expected openapi schema to include /v1/fleet/{kind} and /v1/workspaces/{workspace}/overview")
	}
}
