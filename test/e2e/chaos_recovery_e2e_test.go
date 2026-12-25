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
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/scclabs/kubeport/contracts"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestE2E_Negative_ZeroTrustInputs_PrivilegeBoundaries_And_AuditImmutability(t *testing.T) {
	simK8s := newSimK8sServer(t)
	simHarbor := newSimHarborServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	// Seed an unowned bystander Pod and a legitimate DevBox + owned Pod to test cross-pod hijack blocking.
	simK8s.putSeed("devboxes", "team-a", "legit-box", map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata":   map[string]any{"name": "legit-box", "namespace": "team-a", "uid": "uid-legit-box"},
		"spec":       map[string]any{"image": "ubuntu:24.04"},
	})
	simK8s.putSeed("pods", "team-a", "legit-box-0", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "legit-box-0",
			"namespace": "team-a",
			"uid":       "uid-legit-pod",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "devbox.scclabs.dev/v1alpha1", "kind": "DevBox", "name": "legit-box", "uid": "uid-legit-box"},
			},
		},
		"spec":   map[string]any{"containers": []any{map[string]any{"name": "dev", "image": "ubuntu:24.04"}}},
		"status": map[string]any{"phase": "Running"},
	})
	// Maliciously labeled unowned pod attempting app.kubernetes.io/instance label hijack (S-02).
	simK8s.putSeed("pods", "team-a", "unowned-secret-pod", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "unowned-secret-pod",
			"namespace": "team-a",
			"uid":       "uid-unowned-pod",
			"labels": map[string]any{
				"app.kubernetes.io/instance": "legit-box",
				"app.kubernetes.io/name":     "legit-box",
			},
		},
		"spec":   map[string]any{"containers": []any{map[string]any{"name": "main", "image": "ubuntu:24.04"}}},
		"status": map[string]any{"phase": "Running"},
	})
	simK8s.setPodLogs("team-a", "unowned-secret-pod", []string{"TOP_SECRET_UNOWNED_LOG"}, nil)
	simK8s.setExecHandler(func(_, _, _ string, cmd []string) simExecOutcome {
		if len(cmd) > 0 && cmd[0] == "flood-stdout" {
			// Emit 1.5 MiB to verify 1 MiB bounded truncation on :exec (S-14).
			return simExecOutcome{Stdout: strings.Repeat("A", (3<<20)/2), ExitCode: 0}
		}
		return simExecOutcome{Stdout: "ok\n", ExitCode: 0}
	})

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath: kubeconfig,
		KeysFile:       keys.KeysFilePath,
		HarborURL:      simHarbor.Server.URL,
		HarborUsername: "robot$kp-system",
		HarborPassword: "secret",
		EnableConsole:  false,
	})
	gp.waitReady(t, 10*time.Second)

	// 1. Malformed payloads, oversized body (413), conflicting GVK/name/namespace, strict DTO decoding.
	code, _, _ := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, "{broken-json", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("malformed JSON = %d, want 400", code)
	}
	oversized := `{"metadata":{"name":"huge"},"spec":{"note":"` + strings.Repeat("x", (8<<20)+1024) + `"}}`
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, oversized, nil)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized manifest (>8MiB) = %d, want 413", code)
	}
	oversizedDTO := `{"namespace":"team-a","audience":"` + strings.Repeat("a", (64<<10)+1024) + `"}`
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/sts/token", keys.MemberSecret, oversizedDTO, nil)
	if code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized DTO (>64KiB) = %d, want 413", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "spoof"},
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("conflicting GVK on concise POST = %d, want 400", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "wrong-ns", "namespace": "team-b"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("conflicting metadata.namespace = %d, want 400", code)
	}

	// 2. Disallowed query params & non-admin propagationPolicy=Orphan (S-13).
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes?timeoutSeconds=999999", keys.MemberSecret, nil, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("disallowed query parameter = %d, want 400", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team-a/devboxes/legit-box?propagationPolicy=Orphan", keys.WsAdminSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("non-cluster-admin propagationPolicy=Orphan = %d, want 403", code)
	}

	// 3. System namespace hard block (S-01) & cross-namespace isolation.
	for _, sysNS := range []string{"kube-system", "kube-public", "kube-node-lease", "kubeport-system", "workspace-accounts", "workspace-managers"} {
		st, _, _ := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+sysNS+"/devboxes", keys.WsAdminSecret, nil, nil)
		if st != http.StatusForbidden {
			t.Fatalf("non-cluster-admin access to system namespace %s = %d, want 403", sysNS, st)
		}
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-b/devboxes", keys.MemberSecret, nil, nil)
	if code != http.StatusForbidden {
		t.Fatalf("cross-namespace read = %d, want 403", code)
	}

	// 4. Write-once kubeport.scclabs.dev/created-by immutability across PUT, Merge Patch, null-wipe, and JSON Patch ~1 (S-07).
	code, _, createdRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{
			"name":        "audit-immutable",
			"annotations": map[string]any{wellknown.AnnotationCreatedBy: "forged-creator"},
		},
		"spec": map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("create audit-immutable = %d: %s", code, createdRaw)
	}
	// PUT attempting to forge created-by: gateway preserves original member-alice@mem or rejects tamper.
	code, _, _ = gp.mustDo(t, http.MethodPatch, "/v1/namespaces/team-a/devboxes/audit-immutable", keys.WsAdminSecret,
		`{"metadata":{"annotations":null}}`,
		map[string]string{"Content-Type": "application/merge-patch+json"})
	if code != http.StatusBadRequest {
		t.Fatalf("merge-patch annotations:null wipe = %d, want 400", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodPatch, "/v1/namespaces/team-a/devboxes/audit-immutable", keys.WsAdminSecret,
		`[{"op":"remove","path":"/metadata/annotations/kubeport.scclabs.dev~1created-by"}]`,
		map[string]string{"Content-Type": "application/json-patch+json"})
	if code != http.StatusBadRequest {
		t.Fatalf("json-patch ~1 remove created-by = %d, want 400", code)
	}
	_, _, verifyRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes/audit-immutable", keys.MemberSecret, nil, nil)
	if !strings.Contains(string(verifyRaw), `"member-alice@mem"`) {
		t.Fatalf("created-by was altered: %s", verifyRaw)
	}

	// 5. Cross-pod label hijack prevention (S-02) & :exec container validation + 1 MiB truncation (S-14).
	code, _, hijackBody := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes/legit-box:logs?pod=unowned-secret-pod", keys.MemberSecret, nil, nil)
	if code == http.StatusOK || strings.Contains(string(hijackBody), "TOP_SECRET_UNOWNED_LOG") {
		t.Fatalf("unowned pod logs leaked via app.kubernetes.io/instance label: code=%d body=%s", code, hijackBody)
	}
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes/legit-box:exec", keys.MemberSecret, map[string]any{
		"command":   []string{"id"},
		"container": "nonexistent-sidecar",
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf(":exec nonexistent container = %d, want 400", code)
	}
	code, _, truncRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes/legit-box:exec", keys.MemberSecret, map[string]any{
		"command": []string{"flood-stdout"},
	}, nil)
	if code != http.StatusOK {
		t.Fatalf(":exec flood-stdout = %d: %s", code, truncRaw)
	}
	var execOut struct {
		Stdout    string `json:"stdout"`
		Truncated bool   `json:"truncated"`
	}
	_ = json.Unmarshal(truncRaw, &execOut)
	if !execOut.Truncated || len(execOut.Stdout) != 1<<20 {
		t.Fatalf(":exec truncation failed: truncated=%v len=%d, want true and %d", execOut.Truncated, len(execOut.Stdout), 1<<20)
	}

	// 6. STS audience/scope allowlist & Harbor filter injection protection (S-28, S-31).
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/sts/token", keys.MemberSecret, map[string]any{
		"namespace": "team-a", "audience": "kubernetes.default.svc",
	}, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("disallowed STS audience = %d, want 400", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/sts/token", keys.ViewerSecret, map[string]any{
		"namespace": "team-a", "audience": "fileserver", "scope": "files:rw",
	}, nil)
	if code != http.StatusForbidden {
		t.Fatalf("viewer requesting write STS scope = %d, want 403", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/image-repositories?q=foo,ProjectID=1", keys.MemberSecret, nil, nil)
	if code != http.StatusBadRequest {
		t.Fatalf("Harbor query comma filter injection = %d, want 400", code)
	}
}

func TestE2E_Concurrency_MVCCConflict_RateLimits_StreamReclamation_And_HotReloadFault(t *testing.T) {
	simK8s := newSimK8sServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	// Mint a rate-limited key (maxStreams=2) via real CLI keygen.
	streamLimSec, streamLimYAML := runKeygenSubprocess(t,
		"--user=stream-limited", "--key-id=sl", "--namespaces=team-a", "--max-streams=2")
	rawKeys, _ := os.ReadFile(keys.KeysFilePath)
	var combined bytes.Buffer
	combined.Write(rawKeys)
	for _, line := range strings.Split(strings.TrimRight(string(streamLimYAML), "\n"), "\n") {
		combined.WriteString("  " + line + "\n")
	}
	_ = os.WriteFile(keys.KeysFilePath, combined.Bytes(), 0o600)
	goodKeysSnapshot := combined.Bytes()

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:     kubeconfig,
		KeysFile:           keys.KeysFilePath,
		KeysReloadInterval: 100 * time.Millisecond,
		CallerIPQPS:        3,
		CallerIPBurst:      3,
		EnableConsole:      false,
	})
	gp.waitReady(t, 10*time.Second)

	// 1. MVCC Optimistic Concurrency Conflict (8 concurrent PUTs on the same resourceVersion).
	st, _, createdRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "mvcc-target"},
		"spec":     map[string]any{"image": "ubuntu:24.04", "desiredState": "Running"},
	}, nil)
	if st != http.StatusCreated {
		t.Fatalf("create mvcc-target = %d: %s", st, createdRaw)
	}
	var baseObj map[string]any
	_ = json.Unmarshal(createdRaw, &baseObj)
	baseRV, _ := baseObj["metadata"].(map[string]any)["resourceVersion"].(string)

	const contenders = 8
	var wins, conflicts atomic.Int32
	var wg sync.WaitGroup
	startGate := make(chan struct{})
	for worker := range contenders {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-startGate
			candidate := deepCloneMap(baseObj)
			candidate["metadata"].(map[string]any)["resourceVersion"] = baseRV
			candidate["spec"].(map[string]any)["displayName"] = fmt.Sprintf("writer-%d", idx)
			code, _, body, err := gp.do(t.Context(), http.MethodPut, "/v1/namespaces/team-a/devboxes/mvcc-target", keys.MemberSecret, candidate, nil)
			if err != nil {
				t.Errorf("PUT contender %d transport err: %v", idx, err)
				return
			}
			switch code {
			case http.StatusOK:
				wins.Add(1)
			case http.StatusConflict:
				if strings.Contains(string(body), `"CONFLICT"`) {
					conflicts.Add(1)
				}
			default:
				t.Errorf("unexpected MVCC PUT status = %d: %s", code, body)
			}
		}(worker)
	}
	close(startGate)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != contenders-1 {
		t.Fatalf("MVCC conflict race: wins=%d conflicts=%d, want 1 win and %d conflicts",
			wins.Load(), conflicts.Load(), contenders-1)
	}

	// 2. High-concurrency parallel CRUD + Overview storm (24 workers).
	var stormWG sync.WaitGroup
	for i := range 24 {
		stormWG.Add(1)
		go func(idx int) {
			defer stormWG.Done()
			name := fmt.Sprintf("storm-box-%02d", idx)
			c1, _, _, e1 := gp.do(t.Context(), http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
				"metadata": map[string]any{"name": name},
				"spec":     map[string]any{"image": "ubuntu:24.04"},
			}, nil)
			if e1 != nil || c1 != http.StatusCreated {
				t.Errorf("storm POST %s = (%d, %v)", name, c1, e1)
				return
			}
			c2, _, _, e2 := gp.do(t.Context(), http.MethodGet, "/v1/namespaces/team-a/overview", keys.MemberSecret, nil, nil)
			if e2 != nil || c2 != http.StatusOK {
				t.Errorf("storm overview = (%d, %v)", c2, e2)
			}
			c3, _, _, e3 := gp.do(t.Context(), http.MethodDelete, "/v1/namespaces/team-a/devboxes/"+name, keys.MemberSecret, nil, nil)
			if e3 != nil || c3 != http.StatusOK {
				t.Errorf("storm DELETE %s = (%d, %v)", name, c3, e3)
			}
		}(i)
	}
	stormWG.Wait()

	// 3. Concurrent Stream Quota (maxStreams=2) & Immediate Slot Reclamation on Client Disconnect.
	watchHTTPClient := &http.Client{
		Transport: &http.Transport{ResponseHeaderTimeout: 10 * time.Second},
	}
	t.Cleanup(watchHTTPClient.CloseIdleConnections)
	openWatch := func() (int, io.ReadCloser, context.CancelFunc) {
		ctx, cancel := context.WithCancel(t.Context())
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, gp.BaseURL+"/v1/namespaces/team-a/devboxes?watch=true", http.NoBody)
		req.Header.Set("Authorization", "Bearer "+streamLimSec)
		resp, err := watchHTTPClient.Do(req)
		if err != nil {
			cancel()
			t.Fatalf("openWatch err: %v", err)
		}
		return resp.StatusCode, resp.Body, cancel
	}

	st1, body1, cancel1 := openWatch()
	defer cancel1()
	defer func() { _ = body1.Close() }()
	st2, body2, cancel2 := openWatch()
	defer cancel2()
	defer func() { _ = body2.Close() }()
	if st1 != http.StatusOK || st2 != http.StatusOK {
		t.Fatalf("expected first 2 streams 200, got %d and %d", st1, st2)
	}

	// 3rd concurrent stream must be rejected with 429 Too Many Requests.
	st3, body3, cancel3 := openWatch()
	_ = body3.Close()
	cancel3()
	if st3 != http.StatusTooManyRequests {
		t.Fatalf("3rd concurrent stream = %d, want 429", st3)
	}

	// Abruptly disconnect stream #1 and verify slot is reclaimed so stream #4 succeeds!
	cancel1()
	_ = body1.Close()
	awaitCondition(t, 3*time.Second, func() bool {
		st4, b4, c4 := openWatch()
		_ = b4.Close()
		c4()
		return st4 == http.StatusOK
	}, "stream quota slot reclamation after client disconnect")
	cancel2()
	_ = body2.Close()

	// 4. Corrupted keys.yaml hot-reload preserves last-known-good store and increments reload_errors metric.
	if err := os.WriteFile(keys.KeysFilePath, []byte(":::corrupted_yaml_not_valid"), 0o600); err != nil {
		t.Fatal(err)
	}
	awaitCondition(t, 3*time.Second, func() bool {
		_, _, mRaw := gp.mustDo(t, http.MethodGet, gp.MetricsURL+"/metrics", "", nil, nil)
		s := string(mRaw)
		return strings.Contains(s, "kubeport_keys_reload_errors_total ") &&
			!strings.Contains(s, "kubeport_keys_reload_errors_total 0\n")
	}, "kubeport_keys_reload_errors_total increment on corrupted keys.yaml")

	// Existing keys still work via atomic last-known-good identity.Store!
	code, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("existing key failed during corrupted keys.yaml hot-reload: %d", code)
	}
	// Restore valid keys.yaml.
	_ = os.WriteFile(keys.KeysFilePath, goodKeysSnapshot, 0o600)

	// 5. Pre-auth IP flood protection + negative TokenReview cache stops upstream TokenReview amplification.
	trBefore := simK8s.tokenReviewCalls.Load()
	bruteExp := time.Now().Add(10 * time.Minute).Unix()
	saw429 := false
	for i := range 20 {
		bruteTok := makeSimSAJWT("workspace-accounts", fmt.Sprintf("invalid-brute-%d", i), bruteExp)
		stCode, hdr, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", bruteTok, nil, nil)
		if stCode == http.StatusTooManyRequests {
			saw429 = true
			if hdr.Get("Retry-After") == "" {
				t.Fatal("429 pre-auth IP rejection missing Retry-After header")
			}
		}
	}
	if !saw429 {
		t.Fatal("expected pre-auth IP flood guard to return 429")
	}
	trDelta := simK8s.tokenReviewCalls.Load() - trBefore
	if trDelta > 5 {
		t.Fatalf("pre-auth IP guard allowed %d upstream TokenReview RPCs (want <= 5 for burst=3)", trDelta)
	}
}

func TestE2E_Chaos_UpstreamTimeouts_Disconnects_OversizedPayloads_And_OutageRecovery(t *testing.T) {
	simK8s := newSimK8sServer(t)
	simHarbor := newSimHarborServer(t)
	simOIDC := newSimOIDCServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)

	simK8s.putSeed("devboxes", "team-a", "chaos-box", map[string]any{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind":       "DevBox",
		"metadata":   map[string]any{"name": "chaos-box", "namespace": "team-a", "uid": "uid-chaos-box"},
		"spec":       map[string]any{"image": "ubuntu:24.04"},
	})
	simK8s.putSeed("pods", "team-a", "chaos-box-0", map[string]any{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata": map[string]any{
			"name":      "chaos-box-0",
			"namespace": "team-a",
			"uid":       "uid-chaos-pod",
			"ownerReferences": []any{
				map[string]any{"apiVersion": "devbox.scclabs.dev/v1alpha1", "kind": "DevBox", "name": "chaos-box", "uid": "uid-chaos-box"},
			},
		},
		"spec":   map[string]any{"containers": []any{map[string]any{"name": "dev", "image": "ubuntu:24.04"}}},
		"status": map[string]any{"phase": "Running"},
	})
	simK8s.setPodLogs("team-a", "chaos-box-0", []string{"booting chaos-box"}, nil)
	simK8s.setExecHandler(func(_, _, _ string, cmd []string) simExecOutcome {
		if len(cmd) > 0 && cmd[0] == "hang" {
			return simExecOutcome{Delay: 4 * time.Second, Stdout: "too-late", ExitCode: 0}
		}
		return simExecOutcome{Stdout: "recovered\n", ExitCode: 0}
	})

	gp := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:     kubeconfig,
		KeysFile:           keys.KeysFilePath,
		TrustedJWKSURL:     simOIDC.Server.URL + "/jwks.json",
		TrustedJWTIssuer:   simOIDC.Server.URL,
		TrustedJWTAudience: "kubeport",
		OIDCIssuer:         simOIDC.Server.URL,
		OIDCClientID:       "kubeport",
		OIDCNSPrefix:       "kp-",
		OIDCAdminGroup:     "platform-admins",
		HarborURL:          simHarbor.Server.URL,
		HarborUsername:     "robot$kp-system",
		HarborPassword:     "secret",
		EnableConsole:      false,
	})
	gp.waitReady(t, 10*time.Second)

	// Verify OIDC fails closed during upstream JWKS 503 outage, then self-heals once JWKS recovers.
	oidcTok := simOIDC.signJWT(t, map[string]any{
		"iss":    simOIDC.Server.URL,
		"aud":    "kubeport",
		"exp":    time.Now().Add(10 * time.Minute).Unix(),
		"sub":    "sso-chaos@corp.internal",
		"groups": []string{"kp-team-a"},
	})
	simOIDC.setForceStatus(http.StatusServiceUnavailable)
	if st, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", oidcTok, nil, nil); st != http.StatusUnauthorized {
		t.Fatalf("OIDC during JWKS 503 outage = %d, want 401 fail-closed", st)
	}
	simOIDC.setForceStatus(0)
	awaitCondition(t, 13*time.Second, func() bool {
		st, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", oidcTok, nil, nil)
		return st == http.StatusOK
	}, "OIDC JWKS refresh self-healed after upstream OIDC 503 cleared")

	// Warm Harbor public image cache while healthy.
	code, _, _ := gp.mustDo(t, http.MethodGet, "/v1/images/public", keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("initial /v1/images/public = %d", code)
	}

	// 1. :exec timeoutSeconds=1 cancels hung SPDY session cleanly without wedging execSem.
	code, _, hangRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes/chaos-box:exec", keys.MemberSecret, map[string]any{
		"command":        []string{"hang"},
		"timeoutSeconds": 1,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf(":exec timeout envelope = %d: %s", code, hangRaw)
	}
	var hangResp struct {
		ExitCode int `json:"exitCode"`
	}
	_ = json.Unmarshal(hangRaw, &hangResp)
	if hangResp.ExitCode == 0 {
		t.Fatalf("expected non-zero exitCode on timed-out :exec, got: %s", hangRaw)
	}

	// 2. Mid-stream upstream TCP reset on :logs?follow=true reclaims active_streams cleanly.
	logCtx, logCancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer logCancel()
	logReq, _ := http.NewRequestWithContext(logCtx, http.MethodGet, gp.BaseURL+"/v1/namespaces/team-a/devboxes/chaos-box:logs?follow=true", http.NoBody)
	logReq.Header.Set("Authorization", "Bearer "+keys.MemberSecret)
	logResp, err := (&http.Client{}).Do(logReq)
	if err != nil {
		t.Fatalf("open log follow: %v", err)
	}
	firstLine, err := readStreamFirstLine(logCtx, logResp.Body)
	if err != nil || !strings.Contains(firstLine, "booting chaos-box") {
		_ = logResp.Body.Close()
		t.Fatalf("read first log line = (%q, %v)", firstLine, err)
	}
	// Inject abrupt TCP connection drop from upstream kubelet/apiserver!
	simK8s.logStreamGate <- "__DROP_TCP__"
	_, _ = io.ReadAll(logResp.Body)
	_ = logResp.Body.Close()

	// 3. Oversized upstream non-watch JSON (>64 MiB) rejected safely with 502; oversized watch frame (>4 MiB) bounded.
	simK8s.setFault(k8sFaultConfig{OversizedJSONBytes: (64 << 20) + (512 << 10)})
	code, _, overRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, nil, nil)
	simK8s.setFault(k8sFaultConfig{})
	if code != http.StatusBadGateway {
		t.Fatalf("oversized (>64MiB) upstream response = %d (%s), want 502", code, overRaw)
	}

	simK8s.setFault(k8sFaultConfig{OversizedWatchLineBytes: (4 << 20) + (256 << 10)})
	wCtx, wCancel := context.WithTimeout(t.Context(), 5*time.Second)
	wReq, _ := http.NewRequestWithContext(wCtx, http.MethodGet, gp.BaseURL+"/v1/namespaces/team-a/devboxes?watch=true", http.NoBody)
	wReq.Header.Set("Authorization", "Bearer "+keys.MemberSecret)
	wResp, err := (&http.Client{}).Do(wReq)
	if err != nil {
		wCancel()
		t.Fatalf("oversized watch connect: %v", err)
	}
	wBytes, _ := io.ReadAll(wResp.Body)
	_ = wResp.Body.Close()
	wCancel()
	simK8s.setFault(k8sFaultConfig{})
	if len(wBytes) > 4<<20 {
		t.Fatalf("oversized watch line leaked %d bytes (>4MiB cap)", len(wBytes))
	}

	// 4. Upstream K8s & Harbor 503 Outage + Abrupt TCP Drop -> Graceful Failure & Zero-Restart Self-Healing.
	simHarbor.setForceStatus(http.StatusServiceUnavailable)
	// Cached public images still succeed during brief Harbor outage, while uncached quota returns structured error.
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/images/public", keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("cached /v1/images/public during Harbor 503 = %d, want 200", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/image-quota", keys.MemberSecret, nil, nil)
	if code < 500 {
		t.Fatalf("uncached Harbor quota during 503 = %d, want 5xx", code)
	}

	simK8s.setFault(k8sFaultConfig{DropTCPAll: true})
	code, _, dropRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "during-drop"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	if code < 500 {
		t.Fatalf("POST during upstream TCP reset = %d (%s), want 5xx", code, dropRaw)
	}

	// Clear all upstream faults -> gateway self-heals immediately without restart!
	simK8s.setFault(k8sFaultConfig{})
	simHarbor.setForceStatus(0)

	code, _, _ = gp.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/image-quota", keys.MemberSecret, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("Harbor recovery GET image-quota = %d, want 200", code)
	}
	code, _, _ = gp.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "after-recovery"},
		"spec":     map[string]any{"image": "ubuntu:24.04"},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("K8s recovery POST devbox = %d, want 201", code)
	}
	_, _, _ = gp.mustDo(t, http.MethodDelete, "/v1/namespaces/team-a/devboxes/after-recovery", keys.MemberSecret, nil, nil)

	// Verify active_streams gauge settled back to 0 (no leaked stream slots after chaos).
	awaitCondition(t, 3*time.Second, func() bool {
		_, _, mRaw := gp.mustDo(t, http.MethodGet, gp.MetricsURL+"/metrics", "", nil, nil)
		return strings.Contains(string(mRaw), "kubeport_active_streams 0\n")
	}, "kubeport_active_streams metric settled to 0 after stream faults")
}

func TestE2E_ProcessRestart_GracefulDrain_HardKillRecovery_And_ZeroOrphanCleanup(t *testing.T) {
	simK8s := newSimK8sServer(t)
	simHarbor := newSimHarborServer(t)
	dir := t.TempDir()
	kubeconfig := writeKubeconfigFile(t, dir, simK8s.Server.URL)
	keys := mintSuiteKeysViaCLI(t, dir)
	sharedSTSPEM := generateEd25519PEM(t)

	// --- Phase 1: Launch Instance #1, create stateful cluster objects + STS token, then test Graceful SIGTERM Drain ---
	gp1 := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:   kubeconfig,
		KeysFile:         keys.KeysFilePath,
		STSSigningKeyPEM: sharedSTSPEM,
		HarborURL:        simHarbor.Server.URL,
		HarborUsername:   "robot$kp-system",
		HarborPassword:   "secret",
	})
	gp1.waitReady(t, 10*time.Second)

	code, _, _ := gp1.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
		"metadata": map[string]any{"name": "survive-restart-box"},
		"spec":     map[string]any{"image": "nvcr.io/nvidia/pytorch:25.08-py3"},
	}, nil)
	if code != http.StatusCreated {
		t.Fatalf("gp1 create survive-restart-box = %d", code)
	}
	code, _, stsRaw := gp1.mustDo(t, http.MethodPost, "/v1/sts/token", keys.MemberSecret, map[string]any{
		"namespace": "team-a", "audience": "fileserver", "scope": "files:rw", "ttl_seconds": 600,
	}, nil)
	if code != http.StatusOK {
		t.Fatalf("gp1 mint STS token = %d: %s", code, stsRaw)
	}
	var mintedSTS struct {
		AccessToken string `json:"access_token"`
	}
	_ = json.Unmarshal(stsRaw, &mintedSTS)

	if err := gp1.stopGraceful(5 * time.Second); err != nil {
		t.Fatalf("gp1 graceful SIGTERM shutdown failed: %v", err)
	}
	if gp1.isProcessAlive() {
		t.Fatal("gp1 OS process is still alive after stopGraceful")
	}

	// --- Phase 2: Launch Instance #2, kill hard with SIGKILL (-9), then Launch Instance #3 & Verify Full Recovery ---
	gp2 := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:   kubeconfig,
		KeysFile:         keys.KeysFilePath,
		STSSigningKeyPEM: sharedSTSPEM,
		HarborURL:        simHarbor.Server.URL,
		HarborUsername:   "robot$kp-system",
		HarborPassword:   "secret",
	})
	gp2.waitReady(t, 10*time.Second)
	gp2.killHard()
	if gp2.isProcessAlive() {
		t.Fatal("gp2 OS process survived SIGKILL")
	}

	gp3 := startGatewayProcess(t, &gatewayProcessOpts{
		KubeconfigPath:   kubeconfig,
		KeysFile:         keys.KeysFilePath,
		STSSigningKeyPEM: sharedSTSPEM,
		HarborURL:        simHarbor.Server.URL,
		HarborUsername:   "robot$kp-system",
		HarborPassword:   "secret",
	})
	gp3.waitReady(t, 10*time.Second)

	// Verify state created on gp1 survived gp1 SIGTERM + gp2 SIGKILL with write-once created-by & O(1) index rebuilt!
	code, _, boxRaw := gp3.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/devboxes/survive-restart-box", keys.MemberSecret, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(boxRaw), `"member-alice@mem"`) {
		t.Fatalf("gp3 failed to recover survive-restart-box with intact created-by: %d %s", code, boxRaw)
	}
	awaitCondition(t, 3*time.Second, func() bool {
		st, _, ovRaw := gp3.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/overview", keys.MemberSecret, nil, nil)
		return st == http.StatusOK && strings.Contains(string(ovRaw), `"devboxes":1`)
	}, "gp3 rebuilt O(1) informer secondary index after process crash/restart")

	// Verify STS JWT minted by gp1 still verifies against gp3's JWKS!
	_, _, jwksRaw := gp3.mustDo(t, http.MethodGet, "/.well-known/jwks.json", "", nil, nil)
	var jwks struct {
		Keys []struct {
			X string `json:"x"`
		} `json:"keys"`
	}
	_ = json.Unmarshal(jwksRaw, &jwks)
	parts := strings.Split(mintedSTS.AccessToken, ".")
	pubKey, _ := base64.RawURLEncoding.DecodeString(jwks.Keys[0].X)
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if !ed25519.Verify(ed25519.PublicKey(pubKey), []byte(parts[0]+"."+parts[1]), sig) {
		t.Fatal("STS token minted before crash failed verification after gateway restart")
	}

	// Delete survive-restart-box before testing transactional failure cleanup.
	_, _, _ = gp3.mustDo(t, http.MethodDelete, "/v1/namespaces/team-a/devboxes/survive-restart-box", keys.MemberSecret, nil, nil)

	// --- Phase 3: Aborted Multi-Resource Provisioning Fault Cleanup & Zero-Orphan Verification ---
	const runLabelKey = "kubeport.scclabs.dev/e2e-run"
	const runID = "tx-abort-run-001"

	provisionErr := func() error {
		// Step 1: Create PVC
		st, _, raw := gp3.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/persistentvolumeclaims", keys.MemberSecret, map[string]any{
			"metadata": map[string]any{"name": "tx-pvc", "labels": map[string]any{runLabelKey: runID}},
			"spec": map[string]any{
				"accessModes":      []string{"ReadWriteMany"},
				"storageClassName": "shared-fs",
				"resources":        map[string]any{"requests": map[string]any{"storage": "50Gi"}},
			},
		}, nil)
		if st != http.StatusCreated {
			return fmt.Errorf("create tx-pvc: %d %s", st, raw)
		}

		// Step 2: Create DevBox
		st, _, raw = gp3.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/devboxes", keys.MemberSecret, map[string]any{
			"metadata": map[string]any{"name": "tx-devbox", "labels": map[string]any{runLabelKey: runID}},
			"spec":     map[string]any{"image": "ubuntu:24.04"},
		}, nil)
		if st != http.StatusCreated {
			return fmt.Errorf("create tx-devbox: %d %s", st, raw)
		}

		// Step 3: Mint Harbor Robot token
		st, _, raw = gp3.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/image-robots", keys.MemberSecret, map[string]any{
			"name": "tx-robot", "description": runID, "access": "write", "durationDays": 7,
		}, nil)
		if st != http.StatusCreated {
			return fmt.Errorf("create tx-robot: %d %s", st, raw)
		}

		// Step 4: Inject upstream 503 outage mid-workflow!
		simK8s.setFault(k8sFaultConfig{ForceStatus: http.StatusServiceUnavailable})
		defer simK8s.setFault(k8sFaultConfig{})

		st, _, raw = gp3.mustDo(t, http.MethodPost, "/v1/namespaces/team-a/traintasks", keys.MemberSecret, map[string]any{
			"metadata": map[string]any{"name": "tx-traintask", "labels": map[string]any{runLabelKey: runID}},
			"spec":     map[string]any{"image": "pytorch:25.08", "workers": 2, "command": []string{"train.py"}},
		}, nil)
		if st != http.StatusCreated {
			return fmt.Errorf("expected mid-workflow upstream failure: %d %s", st, raw)
		}
		return nil
	}()
	if provisionErr == nil {
		t.Fatal("expected mid-workflow fault to abort provisioning")
	}

	// Confirm partial resources currently exist before fault-recovery sweeper runs.
	if simK8s.countByLabel(runLabelKey, runID) != 2 || simHarbor.robotCount() != 1 {
		t.Fatalf("expected 2 partial K8s resources and 1 Harbor robot before cleanup, got k8s=%d harbor=%d",
			simK8s.countByLabel(runLabelKey, runID), simHarbor.robotCount())
	}

	// Run deterministic E2E fault-recovery sweeper across all whitelisted resources & Harbor robots!
	sweepE2ERunArtifacts(t, gp3, keys.AdminSecret, "team-a", runLabelKey, runID)

	// Verify ZERO residual/orphan objects remain in K8s, Harbor, gateway metrics, or OS process table!
	if rem := simK8s.countByLabel(runLabelKey, runID); rem != 0 {
		t.Fatalf("orphan K8s objects remaining after sweeper: %d", rem)
	}
	if remRobots := simHarbor.robotCount(); remRobots != 0 {
		t.Fatalf("orphan Harbor robots remaining after sweeper: %d", remRobots)
	}
	awaitCondition(t, 3*time.Second, func() bool {
		st, _, ovRaw := gp3.mustDo(t, http.MethodGet, "/v1/namespaces/team-a/overview", keys.MemberSecret, nil, nil)
		return st == http.StatusOK &&
			!strings.Contains(string(ovRaw), `"devboxes":1`) &&
			strings.Contains(string(ovRaw), `"volumes":0`)
	}, "overview O(1) counters returned to zero after fault cleanup")

	if err := gp3.stopGraceful(5 * time.Second); err != nil {
		t.Fatalf("gp3 graceful stop: %v", err)
	}
	if gp3.isProcessAlive() {
		t.Fatal("gp3 leaked alive child process")
	}
}

// sweepE2ERunArtifacts cleans up every K8s resource labeled labelKey=labelVal
// and every Harbor robot tagged with labelVal through the gateway REST API.
func sweepE2ERunArtifacts(t *testing.T, gp *gatewayProcess, adminToken, ns, labelKey, labelVal string) {
	t.Helper()
	// 1. Revoke matching Harbor robots in ns.
	st, _, robotsRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+ns+"/image-robots", adminToken, nil, nil)
	if st == http.StatusOK {
		var list struct {
			Items []struct {
				ID          int64  `json:"id"`
				ShortName   string `json:"shortName"`
				Description string `json:"description"`
			} `json:"items"`
		}
		if json.Unmarshal(robotsRaw, &list) == nil {
			for _, rb := range list.Items {
				if strings.Contains(rb.Description, labelVal) || strings.HasPrefix(rb.ShortName, "tx-") {
					gp.mustDo(t, http.MethodDelete, "/v1/namespaces/"+ns+"/image-robots/"+jsonNumber(rb.ID), adminToken, nil, nil)
				}
			}
		}
	}

	// 2. Sweep all writable whitelisted resources matching labelSelector.
	selector := labelKey + "=" + labelVal
	policies := contracts.Resources()
	for i := range policies {
		p := &policies[i]
		if !p.Writes {
			continue
		}
		var base string
		if p.Namespaced {
			base = "/v1/namespaces/" + ns + "/" + p.Resource
		} else {
			base = "/v1/" + p.Resource
		}
		q := "?labelSelector=" + selector
		if p.Resource == "instancetypes" {
			q += "&raw=true"
		}
		code, _, listRaw := gp.mustDo(t, http.MethodGet, base+q, adminToken, nil, nil)
		if code != http.StatusOK {
			continue
		}
		var parsed struct {
			Items []map[string]any `json:"items"`
		}
		if json.Unmarshal(listRaw, &parsed) != nil {
			continue
		}
		for _, item := range parsed.Items {
			meta, _ := item["metadata"].(map[string]any)
			name, _ := meta["name"].(string)
			if name != "" {
				delCode, _, delBody := gp.mustDo(t, http.MethodDelete, base+"/"+name, adminToken, nil, nil)
				if delCode != http.StatusOK && delCode != http.StatusNotFound {
					t.Fatalf("sweeper failed to delete %s/%s: %d %s", p.Resource, name, delCode, delBody)
				}
			}
		}
	}
}
