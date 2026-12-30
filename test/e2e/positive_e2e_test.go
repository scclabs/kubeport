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

package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/scclabs/kubeport/contracts"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

type mintedSuiteKeys struct {
	AdminSecret     string
	WsAdminSecret   string
	MemberSecret    string
	ViewerSecret    string
	DataPlaneSecret string
	KeysFilePath    string
}

func mintSuiteKeysViaCLI(t *testing.T, dir string) mintedSuiteKeys {
	t.Helper()
	adminSec, adminYAML := runKeygenSubprocess(t, "--user=root-admin", "--key-id=adm", "--role=cluster-admin", "--namespaces=*")
	wsAdmSec, wsAdmYAML := runKeygenSubprocess(t, "--user=ws-lead", "--key-id=wsa", "--role=workspace-admin", "--namespaces=team-a")
	memSec, memYAML := runKeygenSubprocess(t, "--user=member-alice", "--key-id=mem", "--role=workspace-member", "--namespaces=team-a")
	viewSec, viewYAML := runKeygenSubprocess(t, "--user=viewer-bob", "--key-id=vw", "--role=workspace-viewer", "--namespaces=team-a")
	dpSec, dpYAML := runKeygenSubprocess(t, "--user=metrics-agent", "--key-id=dp", "--namespaces=team-a", "--scopes=metrics:read")

	var combined bytes.Buffer
	combined.WriteString("anonymous: false\nkeys:\n")
	for _, chunk := range [][]byte{adminYAML, wsAdmYAML, memYAML, viewYAML, dpYAML} {
		for _, line := range strings.Split(strings.TrimRight(string(chunk), "\n"), "\n") {
			combined.WriteString("  " + line + "\n")
		}
	}
	keysPath := filepath.Join(dir, "keys.yaml")
	if err := os.WriteFile(keysPath, combined.Bytes(), 0o600); err != nil {
		t.Fatalf("write keys.yaml: %v", err)
	}
	return mintedSuiteKeys{
		AdminSecret:     adminSec,
		WsAdminSecret:   wsAdmSec,
		MemberSecret:    memSec,
		ViewerSecret:    viewSec,
		DataPlaneSecret: dpSec,
		KeysFilePath:    keysPath,
	}
}

func TestE2E_Positive_AuthMatrix_DynamicLifecycle_And_Impersonation(t *testing.T) {
	simK8s := newSimK8sServer(t)
	simOIDC := newSimOIDCServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	// Seed Tier-1 (workspace-managers) & Tier-2 (workspace-accounts) ServiceAccounts.
	saExp := time.Now().Add(1 * time.Hour).Unix()
	tier1JWT := makeSimSAJWT("workspace-managers", "wsm-platform-ops", saExp)
	simK8s.putSeed("serviceaccounts", "workspace-managers", "wsm-platform-ops", map[string]any{
		"apiVersion": "v1",
		"kind":       "ServiceAccount",
		"metadata": map[string]any{
			"name":      "wsm-platform-ops",
			"namespace": "workspace-managers",
			"uid":       "uid-wsm-ops-v1",
			"labels": map[string]any{
				"app.kubernetes.io/managed-by":       "workspace",
				wellknown.WorkspaceIdentityTierLabel: "platform",
			},
			"annotations": map[string]any{
				wellknown.WorkspaceSubjectAnnotation: "platform-ops",
			},
		},
	})
	simK8s.registerSAToken(tier1JWT, simTokenIdentity{
		Username:      "system:serviceaccount:workspace-managers:wsm-platform-ops",
		UID:           "uid-wsm-ops-v1",
		Authenticated: true,
	})

	tier2JWT := makeSimSAJWT("workspace-accounts", "wsn-team-a-researcher", saExp)
	simK8s.putSeed("serviceaccounts", "workspace-accounts", "wsn-team-a-researcher", map[string]any{
		"apiVersion": "v1",
		"kind":       "ServiceAccount",
		"metadata": map[string]any{
			"name":      "wsn-team-a-researcher",
			"namespace": "workspace-accounts",
			"uid":       "uid-wsn-res-v1",
			"labels": map[string]any{
				"app.kubernetes.io/managed-by":          "workspace",
				wellknown.WorkspaceIdentityTierLabel:    "tenant",
				wellknown.LabelWorkspaceName:            "team-a",
				wellknown.WorkspaceAccessNamespaceLabel: "team-a",
				wellknown.WorkspaceAccessRoleLabel:      "runner",
			},
			"annotations": map[string]any{
				wellknown.WorkspaceSubjectAnnotation: "researcher",
			},
		},
	})
	simK8s.registerSAToken(tier2JWT, simTokenIdentity{
		Username:      "system:serviceaccount:workspace-accounts:wsn-team-a-researcher",
		UID:           "uid-wsn-res-v1",
		Authenticated: true,
	})

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:     kubeconfig,
		KeysFile:           keys.KeysFilePath,
		KeysReloadInterval: 100 * time.Millisecond,
		TrustedJWKSURL:     simOIDC.Server.URL + "/jwks.json",
		TrustedJWTIssuer:   simOIDC.Server.URL,
		TrustedJWTAudience: "kubeport-e2e",
		OIDCIssuer:         simOIDC.Server.URL,
		OIDCClientID:       "kubeport-console",
		OIDCNSPrefix:       "kp-ns-",
		OIDCAdminGroup:     "kp-super-admins",
		EnableImpersonate:  true,
		EnableConsole:      false,
	})
	gp.waitReady(t, 10*time.Second)

	// 1. Verify all 5 static keys & data-plane scope isolation.
	for _, tc := range []struct {
		token     string
		wantRole  string
		wantAdmin bool
	}{
		{keys.AdminSecret, "cluster-admin", true},
		{keys.WsAdminSecret, "workspace-admin", false},
		{keys.MemberSecret, "workspace-member", false},
		{keys.ViewerSecret, "workspace-viewer", false},
	} {
		code, _, body := gp.mustDo(t, http.MethodGet, "/v1/whoami", tc.token, nil, nil)
		if code != http.StatusOK {
			t.Fatalf("whoami (%s) = %d: %s", tc.wantRole, code, body)
		}
		var who map[string]any
		_ = json.Unmarshal(body, &who)
		if who["role"] != tc.wantRole || who["isClusterAdmin"] != tc.wantAdmin {
			t.Fatalf("whoami mismatch: got %+v, want role=%s admin=%v", who, tc.wantRole, tc.wantAdmin)
		}
	}

	// Data-plane scoped key can call /v1/whoami and /v1/version, but is 403 on control-plane routes.
	code, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", keys.DataPlaneSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("scoped key /v1/whoami = %d, want 200", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes", keys.DataPlaneSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("scoped key control-plane access = %d, want 403", code)
	}

	// 2. Verify Kubernetes Impersonation headers sent to upstream kube-apiserver.
	code, _, body := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "imp-check-box"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("member POST devbox = %d: %s", code, body)
	}
	imp := simK8s.lastImpersonation()
	if !strings.HasPrefix(imp.User, "kubeport:") {
		t.Fatalf("Impersonate-User = %q, want kubeport:* prefix", imp.User)
	}
	if !slices.Contains(imp.Groups, "kubeport:tenants") || !slices.Contains(imp.Groups, "kubeport:ns:team-a") {
		t.Fatalf("Impersonate-Group = %v, want kubeport:tenants and kubeport:ns:team-a", imp.Groups)
	}

	// 3. Tier-1 & Tier-2 Workspace SA TokenReview + dynamic Workspace Hold -> HoldAndDrain -> SA UID Revocation.
	code, _, body = gp.mustDo(t, http.MethodGet, "/v1/whoami", tier1JWT, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"cluster-admin"`) {
		t.Fatalf("tier-1 SA whoami = %d: %s", code, body)
	}
	code, _, body = gp.mustDo(t, http.MethodGet, "/v1/whoami", tier2JWT, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"workspace-member"`) {
		t.Fatalf("tier-2 SA active whoami = %d: %s", code, body)
	}

	// Transition Workspace team-a to Suspended (Hold) -> Tier-2 SA downgrades to workspace-viewer (read-only).
	simK8s.putSeed("workspaces", "", "team-a", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-a"},
		"spec":       map[string]any{"displayName": "Team A", "suspend": true, "resourcePools": []any{"pool-5090"}},
		"status":     map[string]any{"namespace": "team-a", "phase": "Suspended"},
	})
	awaitCondition(t, 3*time.Second, func() bool {
		st, _, raw := gp.mustDo(t, http.MethodGet, "/v1/whoami", tier2JWT, nil, nil)
		return st == http.StatusOK && strings.Contains(string(raw), `"workspace-viewer"`)
	}, "tier-2 SA downgrade to workspace-viewer on Workspace Hold")

	// While in Hold, Tier-2 SA can still inspect existing DevBox, but cannot create new workloads.
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes/imp-check-box", tier2JWT, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("tier-2 SA read during Hold = %d, want 200", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", tier2JWT, map[string]any{
		"metadata": map[string]any{"name": "blocked-in-hold"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("tier-2 SA write during Hold = %d, want 403", code)
	}

	// Escalate Workspace team-a to HoldAndDrain -> Tier-2 SA is completely denied (401).
	simK8s.putSeed("workspaces", "", "team-a", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-a"},
		"spec":       map[string]any{"displayName": "Team A", "suspend": true, "suspendPolicy": "HoldAndDrain", "resourcePools": []any{"pool-5090"}},
		"status":     map[string]any{"namespace": "team-a", "phase": "Suspended"},
	})
	awaitCondition(t, 3*time.Second, func() bool {
		st, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", tier2JWT, nil, nil)
		return st == http.StatusUnauthorized
	}, "tier-2 SA immediate 401 revocation on Workspace HoldAndDrain")

	// Restore Workspace to Active, then rotate ServiceAccount UID (`kubectl ws access revoke`) -> instant 401!
	simK8s.putSeed("workspaces", "", "team-a", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-a"},
		"spec":       map[string]any{"displayName": "Team A", "resourcePools": []any{"pool-5090"}},
		"status":     map[string]any{"namespace": "team-a", "phase": "Active"},
	})
	simK8s.putSeed("serviceaccounts", "workspace-accounts", "wsn-team-a-researcher", map[string]any{
		"apiVersion": "v1",
		"kind":       "ServiceAccount",
		"metadata": map[string]any{
			"name":      "wsn-team-a-researcher",
			"namespace": "workspace-accounts",
			"uid":       "uid-wsn-res-ROTATED-v2",
			"labels": map[string]any{
				"app.kubernetes.io/managed-by":          "workspace",
				wellknown.WorkspaceIdentityTierLabel:    "tenant",
				wellknown.LabelWorkspaceName:            "team-a",
				wellknown.WorkspaceAccessNamespaceLabel: "team-a",
				wellknown.WorkspaceAccessRoleLabel:      "runner",
			},
			"annotations": map[string]any{
				wellknown.WorkspaceSubjectAnnotation: "researcher",
			},
		},
	})
	awaitCondition(t, 3*time.Second, func() bool {
		st, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", tier2JWT, nil, nil)
		return st == http.StatusUnauthorized
	}, "instant JWT revocation upon ServiceAccount UID rotation")

	// 4. OIDC / Delegated JWKS JWTs (group mapping + live JWKS key rotation).
	exp := time.Now().Add(15 * time.Minute).Unix()
	groupMappedJWT := simOIDC.signJWT(t, map[string]any{
		"iss":    simOIDC.Server.URL,
		"sub":    "carol@corp.example",
		"aud":    "kubeport-e2e",
		"exp":    exp,
		"groups": []string{"kp-ns-team-b"},
	})
	code, _, body = gp.mustDo(t, http.MethodGet, "/v1/whoami", groupMappedJWT, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"team-b"`) {
		t.Fatalf("OIDC group-mapped JWT whoami = %d: %s", code, body)
	}

	simOIDC.rotateKey(t, "idp-ed-rotated-2")
	rotatedAdminJWT := simOIDC.signJWT(t, map[string]any{
		"iss":    simOIDC.Server.URL,
		"sub":    "sre@corp.example",
		"aud":    "kubeport-e2e",
		"exp":    exp,
		"groups": []string{"kp-super-admins"},
	})
	awaitCondition(t, 13*time.Second, func() bool {
		st, _, raw := gp.mustDo(t, http.MethodGet, "/v1/whoami", rotatedAdminJWT, nil, nil)
		return st == http.StatusOK && strings.Contains(string(raw), `"cluster-admin"`)
	}, "OIDC rotated-JWKS admin JWT whoami after unknown-kid refresh throttle")

	// 5. Hot-reload of keys.yaml on disk without restarting kp-apiserver.
	hotSec, hotYAML := runKeygenSubprocess(t, "--user=hot-reloaded-ci", "--key-id=hot", "--namespaces=team-b")
	existingKeys, err := os.ReadFile(keys.KeysFilePath)
	if err != nil {
		t.Fatal(err)
	}
	var appended bytes.Buffer
	appended.Write(existingKeys)
	for _, line := range strings.Split(strings.TrimRight(string(hotYAML), "\n"), "\n") {
		appended.WriteString("  " + line + "\n")
	}
	if err := os.WriteFile(keys.KeysFilePath, appended.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, 3*time.Second, func() bool {
		st, _, raw := gp.mustDo(t, http.MethodGet, "/v1/whoami", hotSec, nil, nil)
		return st == http.StatusOK && strings.Contains(string(raw), `"hot-reloaded-ci"`)
	}, "hot reload of newly appended static API key")
}

func TestE2E_Positive_Probes_OpenAPI31_Metrics_And_MultiKeySTS(t *testing.T) {
	simK8s := newSimK8sServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	// Multi-key Ed25519 PEM bundle (primary signing key + previous verification key).
	key1 := generateEd25519PEM(t)
	key2 := generateEd25519PEM(t)
	bundlePEM := append(append([]byte(nil), key1...), key2...)

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:   kubeconfig,
		KeysFile:         keys.KeysFilePath,
		STSSigningKeyPEM: bundlePEM,
		EnableConsole:    false,
	})
	gp.waitReady(t, 10*time.Second)

	// 1. Probes & Version.
	code, _, body := gp.mustDo(t, http.MethodGet, "/healthz", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("/healthz = %d: %s", code, body)
	}
	code, _, body = gp.mustDo(t, http.MethodGet, "/v1/version", "", nil, nil)
	if code != http.StatusOK || !strings.Contains(string(body), `"v0.9.0-e2e"`) {
		t.Fatalf("/v1/version = %d: %s", code, body)
	}

	// 2. Prometheus /metrics on dedicated --metrics-addr (unauthenticated internal port)
	//    and main port (cluster-admin only).
	code, _, metricsRaw := gp.mustDo(t, http.MethodGet, gp.MetricsURL+"/metrics", "", nil, nil)
	if code != http.StatusOK ||
		!strings.Contains(string(metricsRaw), "kubeport_http_requests_total") ||
		!strings.Contains(string(metricsRaw), "kubeport_informer_synced 1\n") ||
		!strings.Contains(string(metricsRaw), "kubeport_ready 1\n") {
		t.Fatalf("dedicated /metrics = %d:\n%s", code, metricsRaw)
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/metrics", keys.MemberSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("non-admin GET /metrics on main port = %d, want 403", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/metrics", keys.AdminSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("cluster-admin GET /metrics on main port = %d, want 200", code)
	}

	// 3. OpenAPI 3.1 ETag / 304 Not Modified.
	code, hdr, oaRaw := gp.mustDo(t, http.MethodGet, "/v1/openapi.json", "", nil, nil)
	if code != http.StatusOK {
		t.Fatalf("GET /v1/openapi.json = %d", code)
	}
	etag := hdr.Get("ETag")
	if etag == "" || !strings.Contains(string(oaRaw), `"openapi":"3.1.0"`) {
		t.Fatalf("missing ETag or OpenAPI 3.1 version (etag=%q)", etag)
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/openapi.json", "", nil, map[string]string{"If-None-Match": etag})
	if code != http.StatusNotModified {
		t.Fatalf("GET /v1/openapi.json with If-None-Match = %d, want 304", code)
	}

	// 4. Multi-key JWKS publication & cryptographic verification of minted STS JWT.
	for _, jwksPath := range []string{"/.well-known/jwks.json", "/v1/.well-known/jwks.json"} {
		code, _, jwksRaw := gp.mustDo(t, http.MethodGet, jwksPath, "", nil, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d", jwksPath, code)
		}
		var jwks struct {
			Keys []struct {
				KID string `json:"kid"`
				KTY string `json:"kty"`
				CRV string `json:"crv"`
				X   string `json:"x"`
			} `json:"keys"`
		}
		if err := json.Unmarshal(jwksRaw, &jwks); err != nil {
			t.Fatal(err)
		}
		if len(jwks.Keys) != 2 {
			t.Fatalf("%s published %d keys, want 2 rotated keys", jwksPath, len(jwks.Keys))
		}

		if jwksPath == "/.well-known/jwks.json" {
			code, _, stsRaw := gp.mustDo(t, http.MethodPost, "/v1/sts/token", keys.MemberSecret, map[string]any{
				"namespace":   "team-a",
				"audience":    "ssh-gateway",
				"scope":       "ssh:connect",
				"ttl_seconds": 300,
			}, nil)
			if code != http.StatusOK {
				t.Fatalf("POST /v1/sts/token = %d: %s", code, stsRaw)
			}
			var tokResp struct {
				AccessToken string `json:"access_token"`
				KID         string `json:"kid"`
			}
			_ = json.Unmarshal(stsRaw, &tokResp)
			parts := strings.Split(tokResp.AccessToken, ".")
			if len(parts) != 3 {
				t.Fatalf("invalid STS JWT format: %q", tokResp.AccessToken)
			}
			pubBytes, err := base64.RawURLEncoding.DecodeString(jwks.Keys[0].X)
			if err != nil {
				t.Fatal(err)
			}
			sigBytes, err := base64.RawURLEncoding.DecodeString(parts[2])
			if err != nil {
				t.Fatal(err)
			}
			if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(parts[0]+"."+parts[1]), sigBytes) {
				t.Fatal("Ed25519 signature verification against published JWKS failed")
			}
		}
	}
}

func TestE2E_Positive_All36WhitelistedResources_CRUD_Watch_And_RBAC(t *testing.T) {
	simK8s := newSimK8sServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	// Seed read-only metering CRDs so GET/LIST on strictly read-only policies are verified too.
	simK8s.putSeed("resourcemeters", "", "cluster-default", map[string]any{
		"apiVersion": "metering.scclabs.dev/v1alpha1",
		"kind":       "ResourceMeter",
		"metadata":   map[string]any{"name": "cluster-default"},
		"spec":       map[string]any{"windowDuration": "1h"},
	})
	simK8s.putSeed("resourceusages", "team-a", "ru-sample", map[string]any{
		"apiVersion": "metering.scclabs.dev/v1alpha1",
		"kind":       "ResourceUsage",
		"metadata":   map[string]any{"name": "ru-sample", "namespace": "team-a"},
		"spec":       map[string]any{"meterRef": "cluster-default", "windowStart": "2026-12-25T00:00:00Z", "windowEnd": "2026-12-25T01:00:00Z"},
	})
	simK8s.putSeed("resourceusagesummaries", "team-a", "rus-sample", map[string]any{
		"apiVersion": "metering.scclabs.dev/v1alpha1",
		"kind":       "ResourceUsageSummary",
		"metadata":   map[string]any{"name": "rus-sample", "namespace": "team-a"},
		"spec":       map[string]any{"meterRef": "cluster-default", "windowStart": "2026-12-25T00:00:00Z", "windowEnd": "2026-12-25T01:00:00Z"},
	})

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath: kubeconfig,
		KeysFile:       keys.KeysFilePath,
		EnableConsole:  false,
	})
	gp.waitReady(t, 10*time.Second)

	loadedCRDs, err := contracts.LoadCRDs()
	if err != nil {
		t.Fatalf("contracts.LoadCRDs: %v", err)
	}
	crdByPlural := make(map[string]contracts.CRDContract, len(loadedCRDs))
	for i := range loadedCRDs {
		crdByPlural[loadedCRDs[i].Plural] = loadedCRDs[i]
	}

	policies := contracts.Resources()
	if len(policies) != 36 {
		t.Fatalf("contracts.Resources() count = %d, want 36", len(policies))
	}

	for i := range policies {
		p := policies[i]
		var collPath string
		if p.Namespaced {
			collPath = "/v1/namespaces/team-a/" + p.Resource
		} else {
			collPath = "/v1/" + p.Resource
		}

		// Case A: Strictly read-only resources (metering CRDs).
		if !p.Writes {
			readToken := keys.ViewerSecret
			if !p.Namespaced {
				readToken = keys.AdminSecret
				// Non-admin must be denied cluster-scoped ResourceMeter.
				st, _, _ := gp.mustDo(t, http.MethodGet, collPath, keys.MemberSecret, nil, nil)
				if st != http.StatusForbidden {
					t.Fatalf("%s: non-admin GET cluster read-only = %d, want 403", p.Resource, st)
				}
			}
			st, _, raw := gp.mustDo(t, http.MethodGet, collPath, readToken, nil, nil)
			if st != http.StatusOK || strings.Contains(string(raw), `"managedFields"`) {
				t.Fatalf("%s: GET read-only list = %d (managedFields leaked?): %s", p.Resource, st, raw)
			}
			// Opt-in ?includeManagedFields=true preserves managedFields.
			st, _, rawMF := gp.mustDo(t, http.MethodGet, collPath+"?includeManagedFields=true", readToken, nil, nil)
			if st != http.StatusOK || !strings.Contains(string(rawMF), `"managedFields"`) {
				t.Fatalf("%s: GET ?includeManagedFields=true did not preserve managedFields", p.Resource)
			}
			// Writes to ReadOnly resources must be rejected.
			st, _, _ = gp.mustDo(t, http.MethodPost, collPath, keys.AdminSecret, map[string]any{
				"metadata": map[string]any{"name": "illegal-write"},
			}, nil)
			if st != http.StatusMethodNotAllowed && st != http.StatusForbidden {
				t.Fatalf("%s: POST on ReadOnly resource = %d, want 405 or 403", p.Resource, st)
			}
			continue
		}

		// Build valid manifest for writable / AdminWriteOnly resource.
		objName := "e2e-" + p.Resource
		if len(objName) > 36 {
			objName = objName[:36]
		}
		if p.Resource == "fileservers" || p.Resource == "metricstenants" {
			objName = "default"
		}
		var manifest map[string]any
		if c, ok := crdByPlural[p.Resource]; ok {
			manifest = contracts.ExampleObject(&c)
		} else {
			manifest = map[string]any{
				"apiVersion": "v1",
				"kind":       "PersistentVolumeClaim",
				"metadata":   map[string]any{"name": objName, "namespace": "team-a"},
				"spec": map[string]any{
					"accessModes":      []string{"ReadWriteOnce"},
					"storageClassName": "block-nvme",
					"resources":        map[string]any{"requests": map[string]any{"storage": "20Gi"}},
				},
			}
		}
		meta, _ := manifest["metadata"].(map[string]any)
		if meta == nil {
			meta = make(map[string]any)
			manifest["metadata"] = meta
		}
		meta["name"] = objName
		if p.Namespaced {
			meta["namespace"] = "team-a"
		} else {
			delete(meta, "namespace")
		}

		// Verify RBAC boundaries before writing.
		var writerToken, expectedCreatedBy string
		switch {
		case !p.Namespaced:
			writerToken = keys.AdminSecret
			expectedCreatedBy = "root-admin@adm"
			if st, _, _ := gp.mustDo(t, http.MethodPost, collPath, keys.WsAdminSecret, manifest, nil); st != http.StatusForbidden {
				t.Fatalf("%s: workspace-admin POST cluster resource = %d, want 403", p.Resource, st)
			}
		case p.AdminWriteOnly:
			writerToken = keys.WsAdminSecret
			expectedCreatedBy = "ws-lead@wsa"
			if st, _, _ := gp.mustDo(t, http.MethodPost, collPath, keys.MemberSecret, manifest, nil); st != http.StatusForbidden {
				t.Fatalf("%s: workspace-member POST AdminWriteOnly resource = %d, want 403", p.Resource, st)
			}
		default:
			writerToken = keys.MemberSecret
			expectedCreatedBy = "member-alice@mem"
			if st, _, _ := gp.mustDo(t, http.MethodPost, collPath, keys.ViewerSecret, manifest, nil); st != http.StatusForbidden {
				t.Fatalf("%s: workspace-viewer POST writable resource = %d, want 403", p.Resource, st)
			}
		}

		// 1. POST (omit apiVersion/kind on concise route to test auto-completion).
		conciseCreate := deepCloneMap(manifest)
		delete(conciseCreate, "apiVersion")
		delete(conciseCreate, "kind")
		st, _, createdRaw := gp.mustDo(t, http.MethodPost, collPath, writerToken, conciseCreate, nil)
		if st != http.StatusCreated {
			t.Fatalf("%s: POST %s = %d: %s", p.Resource, collPath, st, createdRaw)
		}
		var createdObj map[string]any
		_ = json.Unmarshal(createdRaw, &createdObj)
		cMeta, _ := createdObj["metadata"].(map[string]any)
		cAnn, _ := cMeta["annotations"].(map[string]any)
		if cAnn[wellknown.AnnotationCreatedBy] != expectedCreatedBy {
			t.Fatalf("%s: created-by = %v, want %s", p.Resource, cAnn[wellknown.AnnotationCreatedBy], expectedCreatedBy)
		}
		if _, leaked := cMeta["managedFields"]; leaked {
			t.Fatalf("%s: POST response leaked managedFields", p.Resource)
		}

		itemPath := collPath + "/" + objName
		if p.Resource == "instancetypes" {
			itemPath += "?raw=true"
		}

		// 2. GET item.
		st, _, getRaw := gp.mustDo(t, http.MethodGet, itemPath, writerToken, nil, nil)
		if st != http.StatusOK {
			t.Fatalf("%s: GET %s = %d: %s", p.Resource, itemPath, st, getRaw)
		}

		// 3. PATCH (Merge Patch) by cluster-admin must NOT overwrite original created-by!
		patchTarget := collPath + "/" + objName
		st, _, patchRaw := gp.mustDo(t, http.MethodPatch, patchTarget, keys.AdminSecret, map[string]any{
			"metadata": map[string]any{"labels": map[string]any{"e2e-stage": "patched"}},
		}, map[string]string{"Content-Type": "application/merge-patch+json"})
		if st != http.StatusOK {
			t.Fatalf("%s: PATCH %s = %d: %s", p.Resource, patchTarget, st, patchRaw)
		}
		var patchedObj map[string]any
		_ = json.Unmarshal(patchRaw, &patchedObj)
		pAnn, _ := patchedObj["metadata"].(map[string]any)["annotations"].(map[string]any)
		if pAnn[wellknown.AnnotationCreatedBy] != expectedCreatedBy {
			t.Fatalf("%s: admin PATCH overwrote created-by: got %v, want %s", p.Resource, pAnn[wellknown.AnnotationCreatedBy], expectedCreatedBy)
		}

		// 4. DELETE & confirm 404 NOT_FOUND unified envelope.
		st, _, delRaw := gp.mustDo(t, http.MethodDelete, patchTarget, writerToken, nil, nil)
		if st != http.StatusOK {
			t.Fatalf("%s: DELETE %s = %d: %s", p.Resource, patchTarget, st, delRaw)
		}
		st, _, nfRaw := gp.mustDo(t, http.MethodGet, itemPath, writerToken, nil, nil)
		if st != http.StatusNotFound || !strings.Contains(string(nfRaw), `"code":"NOT_FOUND"`) {
			t.Fatalf("%s: GET after DELETE = %d (%s), want 404 NOT_FOUND envelope", p.Resource, st, nfRaw)
		}
	}

	// Live NDJSON ?watch=true stream test + ?limit=&continue= pagination test.
	watchCtx, watchCancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer watchCancel()
	watchReq, err := http.NewRequestWithContext(watchCtx, http.MethodGet, gp.BaseURL+"/v1/namespaces/team-a/devboxes?watch=true", http.NoBody)
	if err != nil {
		t.Fatal(err)
	}
	watchReq.Header.Set("Authorization", "Bearer "+keys.MemberSecret)
	watchResp, err := (&http.Client{}).Do(watchReq)
	if err != nil {
		t.Fatalf("open watch stream: %v", err)
	}
	defer func() { _ = watchResp.Body.Close() }()
	if watchResp.StatusCode != http.StatusOK {
		t.Fatalf("watch status = %d, want 200", watchResp.StatusCode)
	}

	eventsCh := make(chan k8sWatchEvent, 8)
	go func() {
		scanner := bufio.NewScanner(watchResp.Body)
		for scanner.Scan() {
			var ev k8sWatchEvent
			if json.Unmarshal(scanner.Bytes(), &ev) == nil && ev.Type != "" {
				eventsCh <- ev
			}
		}
	}()

	// Trigger ADDED -> MODIFIED -> DELETED while also checking ?limit=1 pagination.
	gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "watch-box-1"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "watch-box-2"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)

	st, _, page1Raw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes?limit=1", keys.MemberSecret, nil, nil)
	if st != http.StatusOK {
		t.Fatalf("paginated list page 1 = %d", st)
	}
	var page1 struct {
		Metadata struct {
			Continue string `json:"continue"`
		} `json:"metadata"`
		Items []map[string]any `json:"items"`
	}
	_ = json.Unmarshal(page1Raw, &page1)
	if len(page1.Items) != 1 || page1.Metadata.Continue == "" {
		t.Fatalf("pagination page 1 expected 1 item and continue token, got items=%d continue=%q", len(page1.Items), page1.Metadata.Continue)
	}
	st, _, page2Raw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes?limit=1&continue="+page1.Metadata.Continue, keys.MemberSecret, nil, nil)
	if st != http.StatusOK || !strings.Contains(string(page2Raw), `"watch-box-2"`) {
		t.Fatalf("pagination page 2 = %d: %s", st, page2Raw)
	}

	gp.mustDo(t, http.MethodPatch, "/v1/namespaces/team-a/devboxes/watch-box-1", keys.MemberSecret, map[string]any{
		"spec": map[string]any{"desiredState": "Stopped"},
	}, map[string]string{"Content-Type": "application/merge-patch+json"})
	gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team-a/devboxes/watch-box-1", keys.MemberSecret, nil, nil)
	gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team-a/devboxes/watch-box-2", keys.MemberSecret, nil, nil)

	seenTypes := make(map[string]bool)
	deadline := time.After(4 * time.Second)
	for len(seenTypes) < 3 {
		select {
		case ev := <-eventsCh:
			meta, _ := ev.Object["metadata"].(map[string]any)
			if _, leaked := meta["managedFields"]; leaked {
				t.Fatalf("watch event %s leaked managedFields", ev.Type)
			}
			if meta["name"] == "watch-box-1" {
				seenTypes[ev.Type] = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for ADDED/MODIFIED/DELETED watch events; saw %v", seenTypes)
		}
	}
}

func TestE2E_Positive_Catalogs_8HopTroubleshooting_Harbor_FileSession_And_FullStackWeb(t *testing.T) {
	simK8s := newSimK8sServer(t)
	simHarbor := newSimHarborServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	// Seed FileServer/default, PVC, ResourceUsageSummary, and a 5-hop TrainTask -> TrainJob -> JobSet -> Job -> Pod chain!
	simK8s.putSeed("fileservers", "team-a", "default", map[string]any{
		"apiVersion": "fileserver.scclabs.dev/v1alpha1",
		"kind":       "FileServer",
		"metadata":   map[string]any{"name": "default", "namespace": "team-a"},
		"spec":       map[string]any{"authMode": "External", "volumes": []any{"shared-data"}},
		"status":     map[string]any{"phase": "Running", "url": "https://files.bz1.example.com/team-a"},
	})
	simK8s.putSeed("persistentvolumeclaims", "team-a", "shared-data", map[string]any{
		"apiVersion": "v1",
		"kind":       "PersistentVolumeClaim",
		"metadata":   map[string]any{"name": "shared-data", "namespace": "team-a"},
		"spec": map[string]any{
			"accessModes":      []any{"ReadWriteOnce"},
			"storageClassName": "block-nvme",
			"resources":        map[string]any{"requests": map[string]any{"storage": "200Gi"}},
		},
		"status": map[string]any{"phase": "Bound"},
	})
	simK8s.putSeed("resourceusagesummaries", "team-a", "rus-sft", map[string]any{
		"apiVersion": "metering.scclabs.dev/v1alpha1",
		"kind":       "ResourceUsageSummary",
		"metadata":   map[string]any{"name": "rus-sft", "namespace": "team-a"},
		"spec": map[string]any{
			"meterRef":    "default",
			"windowStart": "2026-12-25T00:00:00Z",
			"windowEnd":   "2026-12-25T02:00:00Z",
			"workloadRef": map[string]any{"kind": "TrainTask", "name": "sft-run"},
		},
		"status": map[string]any{
			"recordCount":   int64(2),
			"activeSeconds": int64(7200),
			"usage": map[string]any{
				"cpuMilliCoreSeconds": int64(32 * 1000 * 3600),
				"extendedSeconds":     map[string]any{"nvidia.com/gpu": int64(8 * 3600)},
			},
		},
	})

	simK8s.putSeed("traintasks", "team-a", "sft-run", map[string]any{
		"apiVersion": "training.scclabs.dev/v1alpha1",
		"kind":       "TrainTask",
		"metadata":   map[string]any{"name": "sft-run", "namespace": "team-a", "uid": "uid-tt-sft"},
		"spec":       map[string]any{"image": "nvcr.io/nvidia/pytorch:25.08-py3", "workers": int64(2), "command": []any{"torchrun", "train.py"}},
		"status": map[string]any{
			"phase": "Running",
			"conditions": []any{
				map[string]any{"type": "Ready", "status": "True", "reason": "WorkersRunning", "message": "2/2 workers running"},
			},
		},
	})
	simK8s.putSeed("trainjobs", "team-a", "sft-run-tj", map[string]any{
		"apiVersion": "trainer.kubeflow.org/v1alpha1",
		"kind":       "TrainJob",
		"metadata": map[string]any{
			"name":      "sft-run-tj",
			"namespace": "team-a",
			"uid":       "uid-tj-sft",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "training.scclabs.dev/v1alpha1", "kind": "TrainTask", "name": "sft-run", "uid": "uid-tt-sft"},
			},
		},
	})
	simK8s.putSeed("jobsets", "team-a", "sft-run-js", map[string]any{
		"apiVersion": "jobset.x-k8s.io/v1alpha2",
		"kind":       "JobSet",
		"metadata": map[string]any{
			"name":      "sft-run-js",
			"namespace": "team-a",
			"uid":       "uid-js-sft",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "trainer.kubeflow.org/v1alpha1", "kind": "TrainJob", "name": "sft-run-tj", "uid": "uid-tj-sft"},
			},
		},
	})
	simK8s.putSeed("jobs", "team-a", "sft-run-worker", map[string]any{
		"apiVersion": "batch/v1",
		"kind":       "Job",
		"metadata": map[string]any{
			"name":      "sft-run-worker",
			"namespace": "team-a",
			"uid":       "uid-job-sft",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "jobset.x-k8s.io/v1alpha2", "kind": "JobSet", "name": "sft-run-js", "uid": "uid-js-sft"},
			},
		},
	})
	simK8s.putSeed("workloads", "team-a", "jobset-sft-run", map[string]any{
		"apiVersion": "kueue.x-k8s.io/v1beta1",
		"kind":       "Workload",
		"metadata": map[string]any{
			"name":      "jobset-sft-run",
			"namespace": "team-a",
			"uid":       "uid-kueue-wl",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "jobset.x-k8s.io/v1alpha2", "kind": "JobSet", "name": "sft-run-js", "uid": "uid-js-sft"},
			},
		},
		"spec": map[string]any{"queueName": "ondemand"},
		"status": map[string]any{
			"conditions": []any{
				map[string]any{"type": "Admitted", "status": "True", "reason": "Admitted", "message": "Quota reserved"},
			},
		},
	})
	for rank, node := range []string{"gpu-worker-01", "gpu-worker-02"} {
		podName := "sft-run-worker-" + string(rune('0'+rank))
		simK8s.putSeed("pods", "team-a", podName, map[string]any{
			"apiVersion": "v1",
			"kind":       "Pod",
			"metadata": map[string]any{
				"name":      podName,
				"namespace": "team-a",
				"uid":       "uid-pod-" + podName,
				"labels": map[string]any{
					"batch.kubernetes.io/job-completion-index": string(rune('0' + rank)),
					wellknown.LabelPodRole:                     "worker",
				},
				"ownerReferences": []any{
					map[string]any{"apiVersion": "batch/v1", "kind": "Job", "name": "sft-run-worker", "uid": "uid-job-sft"},
				},
			},
			"spec": map[string]any{
				"nodeName":   node,
				"containers": []any{map[string]any{"name": "trainer", "image": "pytorch:25.08"}},
				"volumes": []any{
					map[string]any{"name": "data", "persistentVolumeClaim": map[string]any{"claimName": "shared-data"}},
				},
			},
			"status": map[string]any{
				"phase": "Running",
				"containerStatuses": []any{
					map[string]any{
						"name":         "trainer",
						"ready":        true,
						"restartCount": int64(1),
						"state":        map[string]any{"running": map[string]any{"startedAt": "2026-12-25T00:05:00Z"}},
					},
				},
			},
		})
		simK8s.setPodLogs("team-a", podName,
			[]string{"rank=" + string(rune('0'+rank)) + " step=99 loss=1.12", "rank=" + string(rune('0'+rank)) + " step=100 loss=0.98"},
			[]string{"NCCL WARN previous crash trace"},
		)
	}
	simK8s.putSeed("events", "team-a", "ev-warn-1", map[string]any{
		"apiVersion":     "v1",
		"kind":           "Event",
		"metadata":       map[string]any{"name": "ev-warn-1", "namespace": "team-a"},
		"type":           "Warning",
		"reason":         "BackOff",
		"message":        "Transient NCCL retry",
		"count":          int64(1),
		"involvedObject": map[string]any{"kind": "Pod", "name": "sft-run-worker-0", "namespace": "team-a"},
	})

	// Add a second admin key scoped to "team" so we verify Harbor robot collision immunity ("team-a" vs "team").
	teamShortSec, teamShortYAML := runKeygenSubprocess(t, "--user=short-lead", "--key-id=sh", "--role=workspace-admin", "--namespaces=team")
	rawKeys, _ := os.ReadFile(keys.KeysFilePath)
	var updatedKeys bytes.Buffer
	updatedKeys.Write(rawKeys)
	for _, line := range strings.Split(strings.TrimRight(string(teamShortYAML), "\n"), "\n") {
		updatedKeys.WriteString("  " + line + "\n")
	}
	_ = os.WriteFile(keys.KeysFilePath, updatedKeys.Bytes(), 0o600)

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath: kubeconfig,
		KeysFile:       keys.KeysFilePath,
		HarborURL:      simHarbor.Server.URL,
		HarborUsername: "robot$kp-system",
		HarborPassword: "secret",
		EnableConsole:  true,
	})
	gp.waitReady(t, 10*time.Second)

	// 1. O(1) Overview counts & RWO multi-consumer PVC diagnosis.
	code, _, ovRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/overview", keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("namespace overview = %d: %s", code, ovRaw)
	}
	var nsOv map[string]any
	_ = json.Unmarshal(ovRaw, &nsOv)
	podsMap, _ := nsOv["pods"].(map[string]any)
	if podsMap["running"] != float64(2) || nsOv["volumes"] != float64(1) {
		t.Fatalf("unexpected O(1) overview counts: %s", ovRaw)
	}

	code, _, pvcDiagRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/persistentvolumeclaims/shared-data:diagnose", keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("PVC :diagnose = %d: %s", code, pvcDiagRaw)
	}
	if !strings.Contains(string(pvcDiagRaw), "ReadWriteOnce") {
		t.Fatalf("expected RWO multi-consumer hint when 2 pods on 2 nodes mount shared-data: %s", pvcDiagRaw)
	}

	// 2. FileServer :file-session read-only (viewer -> zero mutation) vs read-write (member -> patches last-active).
	code, _, fsRoRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/volumes:file-session", keys.ViewerSecret, map[string]any{
		"scope": "files:ro",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("viewer files:ro file-session = %d: %s", code, fsRoRaw)
	}
	fsObjBefore := simK8s.getObject("fileservers", "team-a", "default")
	annBefore, _ := fsObjBefore["metadata"].(map[string]any)["annotations"].(map[string]any)
	if annBefore != nil && annBefore[wellknown.AnnotationFileServerLastAct] != nil {
		t.Fatalf("viewer files:ro mutated FileServer annotations: %+v", annBefore)
	}

	code, _, fsRwRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/volumes:file-session", keys.MemberSecret, map[string]any{
		"scope": "files:rw",
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("member files:rw file-session = %d: %s", code, fsRwRaw)
	}
	fsObjAfter := simK8s.getObject("fileservers", "team-a", "default")
	annAfter, _ := fsObjAfter["metadata"].(map[string]any)["annotations"].(map[string]any)
	if annAfter[wellknown.AnnotationFileServerLastAct] == "" {
		t.Fatalf("member files:rw did not stamp last-active annotation: %+v", fsObjAfter)
	}

	// 3. Harbor collision-free robot isolation ("team-a" + "bot" vs "team" + "a-bot") & IDOR protection.
	code, _, r1Raw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/image-robots", keys.MemberSecret, map[string]any{
		"name": "bot", "access": "write", "durationDays": 14,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create robot in team-a = %d: %s", code, r1Raw)
	}
	var r1 struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(r1Raw, &r1)

	code, _, r2Raw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team/image-robots", teamShortSec, map[string]any{
		"name": "a-bot", "access": "read", "durationDays": 14,
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create robot in team = %d: %s", code, r2Raw)
	}
	var r2 struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(r2Raw, &r2)

	// Cross-tenant IDOR attempt: team cannot delete team-a's robot ID!
	code, _, _ = gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team/image-robots/"+jsonNumber(r1.ID), teamShortSec, nil, nil)
	if code != http.StatusNotFound {
		t.Fatalf("cross-project robot delete IDOR = %d, want 404", code)
	}
	// Clean up both robots.
	code, _, _ = gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team-a/image-robots/"+jsonNumber(r1.ID), keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("delete robot r1 = %d", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team/image-robots/"+jsonNumber(r2.ID), teamShortSec, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("delete robot r2 = %d", code)
	}

	// 4. Embedded SPA Console (/ and /docs) & strict CSP headers.
	for _, htmlPath := range []string{"/", "/docs"} {
		code, hdr, htmlRaw := gp.mustDo(t, http.MethodGet, htmlPath, "", nil, nil)
		if code != http.StatusOK || !strings.Contains(string(htmlRaw), `<div id="app"></div>`) {
			t.Fatalf("GET %s = %d, missing SPA root", htmlPath, code)
		}
		csp := hdr.Get("Content-Security-Policy")
		if !strings.Contains(csp, "script-src 'self';") || strings.Contains(csp, "script-src 'self' 'unsafe-inline'") {
			t.Fatalf("GET %s CSP = %q, must enforce script-src 'self' without 'unsafe-inline'", htmlPath, csp)
		}
		if hdr.Get("Cross-Origin-Opener-Policy") != "same-origin" || hdr.Get("X-Frame-Options") != "DENY" {
			t.Fatalf("GET %s missing COOP or X-Frame-Options headers: %+v", htmlPath, hdr)
		}
	}

	// 5. Run real Full-Stack TypeScript Console Client E2E against this live Go subprocess!
	webDir := filepath.Join(repoRootDir(t), "web")
	bunCmd := exec.CommandContext(t.Context(), "bun", "test", "./test/e2e_live_gateway.test.ts")
	bunCmd.Dir = webDir
	bunCmd.Env = append(os.Environ(),
		"KP_E2E_GATEWAY_URL="+gp.BaseURL,
		"KP_E2E_MEMBER_TOKEN="+keys.MemberSecret,
		"KP_E2E_ADMIN_TOKEN="+keys.AdminSecret,
	)
	bunOut, err := bunCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("full-stack TypeScript client E2E failed: %v\n%s", err, string(bunOut))
	}
}

func jsonNumber(id int64) string {
	raw, _ := json.Marshal(id)
	return string(raw)
}

func awaitCondition(t *testing.T, timeout time.Duration, cond func() bool, desc string) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(35 * time.Millisecond)
	}
	t.Fatalf("timed out after %s waiting for: %s", timeout, desc)
}

func readStreamFirstLine(ctx context.Context, r io.Reader) (string, error) {
	br := bufio.NewReader(r)
	type res struct {
		line string
		err  error
	}
	ch := make(chan res, 1)
	go func() {
		s, err := br.ReadString('\n')
		ch <- res{line: s, err: err}
	}()
	select {
	case out := <-ch:
		return out.line, out.err
	case <-ctx.Done():
		return "", ctx.Err()
	}
}
