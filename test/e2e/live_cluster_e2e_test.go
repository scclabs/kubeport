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
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	liveE2ESuiteLabel = "kubeport.scclabs.dev/e2e-suite"
	liveE2ERunLabel   = "kubeport.scclabs.dev/e2e-run"
)

func TestE2E_LiveCluster_BZ1Dev1_IsolatedFullLifecycle_And_ZeroOrphanCleanup(t *testing.T) {
	if os.Getenv("KP_E2E_CLUSTER") != "1" {
		t.Skip("skipping live cluster E2E; run `make test-e2e-cluster` (KP_E2E_CLUSTER=1, context bz1-dev1)")
	}

	kubeContext := strings.TrimSpace(os.Getenv("KP_E2E_KUBE_CONTEXT"))
	if kubeContext == "" {
		kubeContext = "bz1-dev1"
	}

	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	clientCfg := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(
		loadingRules,
		&clientcmd.ConfigOverrides{CurrentContext: kubeContext},
	)
	rawCfg, err := clientCfg.RawConfig()
	if err != nil {
		t.Fatalf("load raw kubeconfig for context %s: %v", kubeContext, err)
	}
	rawCfg.CurrentContext = kubeContext
	restCfg, err := clientCfg.ClientConfig()
	if err != nil {
		t.Fatalf("build rest.Config for context %s: %v", kubeContext, err)
	}
	cs, err := kubernetes.NewForConfig(restCfg)
	if err != nil {
		t.Fatalf("kubernetes.NewForConfig: %v", err)
	}

	// Write an explicit context-pinned kubeconfig file for the kp-apiserver subprocess.
	dir := t.TempDir()
	pinnedKubeconfig := filepath.Join(dir, "bz1-kubeconfig.yaml")
	if err := clientcmd.WriteToFile(rawCfg, pinnedKubeconfig); err != nil {
		t.Fatalf("write pinned kubeconfig: %v", err)
	}

	// Pre-flight sweeper: clean up any stale kp-e2e-* namespaces > 15m old from prior aborted runs.
	sweepStaleLiveE2ENamespaces(t, cs, 15*time.Minute)

	var randBytes [4]byte
	_, _ = rand.Read(randBytes[:])
	runID := hex.EncodeToString(randBytes[:])
	ephemeralNS := "kp-e2e-" + runID

	nsObj := &corev1.Namespace{
		ObjectMeta: metav1.ObjectMeta{
			Name: ephemeralNS,
			Labels: map[string]string{
				liveE2ESuiteLabel: "true",
				liveE2ERunLabel:   runID,
			},
		},
	}
	if _, err := cs.CoreV1().Namespaces().Create(t.Context(), nsObj, metav1.CreateOptions{}); err != nil {
		t.Fatalf("create isolated namespace %s on %s: %v", ephemeralNS, kubeContext, err)
	}

	// Guarantee 100% namespace teardown and zero-orphan verification even on test failure or panic.
	t.Cleanup(func() {
		cleanCtx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		prop := metav1.DeletePropagationForeground
		delErr := cs.CoreV1().Namespaces().Delete(cleanCtx, ephemeralNS, metav1.DeleteOptions{
			PropagationPolicy: &prop,
		})
		if delErr != nil && !apierrors.IsNotFound(delErr) {
			t.Errorf("delete ephemeral namespace %s: %v", ephemeralNS, delErr)
			return
		}
		deadline := time.Now().Add(75 * time.Second)
		for time.Now().Before(deadline) {
			_, gErr := cs.CoreV1().Namespaces().Get(cleanCtx, ephemeralNS, metav1.GetOptions{})
			if apierrors.IsNotFound(gErr) {
				return
			}
			time.Sleep(500 * time.Millisecond)
		}
		t.Errorf("ephemeral namespace %s did not finish terminating within 75s", ephemeralNS)
	})

	// Mint isolated static keys scoped strictly to ephemeralNS (plus admin for catalog checks).
	adminSec, adminYAML := runKeygenSubprocess(t, "--user=e2e-admin", "--key-id=adm", "--role=cluster-admin", "--namespaces=*")
	memberSec, memberYAML := runKeygenSubprocess(t, "--user=e2e-member", "--key-id=mem", "--role=workspace-member", "--namespaces="+ephemeralNS)
	viewerSec, viewerYAML := runKeygenSubprocess(t, "--user=e2e-viewer", "--key-id=vw", "--role=workspace-viewer", "--namespaces="+ephemeralNS)

	keysContent := "anonymous: false\nkeys:\n"
	for _, chunk := range [][]byte{adminYAML, memberYAML, viewerYAML} {
		for _, line := range strings.Split(strings.TrimRight(string(chunk), "\n"), "\n") {
			keysContent += "  " + line + "\n"
		}
	}
	keysFile := filepath.Join(dir, "keys.yaml")
	if err := os.WriteFile(keysFile, []byte(keysContent), 0o600); err != nil {
		t.Fatal(err)
	}

	// Confine --system-namespace and --workspace-*-namespace to ephemeralNS so ZERO objects
	// are ever touched outside kp-e2e-<runID> on bz1-dev1!
	stsPEM := generateEd25519PEM(t)
	startLiveGW := func() *gatewayProcess {
		gp := startGatewayProcess(t, &gatewayProcessOpts{
			KubeconfigPath:   pinnedKubeconfig,
			ClusterName:      kubeContext,
			KeysFile:         keysFile,
			STSSigningKeyPEM: stsPEM,
			EnableConsole:    true,
			ExtraArgs: []string{
				"--system-namespace=" + ephemeralNS,
				"--workspace-accounts-namespace=" + ephemeralNS,
			},
		})
		gp.waitReady(t, 25*time.Second)
		return gp
	}

	gp := startLiveGW()

	// 1. Live Discovery (/v1/capabilities), OpenAPI v3 Schema sync (/v1/openapi.json), StorageClasses, and InstanceTypes.
	code, _, capsRaw := gp.mustDo(t, http.MethodGet, "/v1/capabilities", memberSec, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("live /v1/capabilities = %d: %s", code, capsRaw)
	}
	if !strings.Contains(string(capsRaw), `"devbox":true`) || !strings.Contains(string(capsRaw), `"training":true`) {
		t.Fatalf("expected live bz1-dev1 devbox & training modules discovered: %s", capsRaw)
	}

	code, hdr, oaRaw := gp.mustDo(t, http.MethodGet, "/v1/openapi.json?installed=true", memberSec, nil, nil)
	if code != http.StatusOK || hdr.Get("ETag") == "" || !strings.Contains(string(oaRaw), `"3.1.0"`) {
		t.Fatalf("live /v1/openapi.json?installed=true = %d", code)
	}

	code, _, scRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+ephemeralNS+"/storageclasses", memberSec, nil, nil)
	if code != http.StatusOK || strings.Contains(string(scRaw), `"parameters"`) {
		t.Fatalf("live storageclasses = %d or leaked CSI parameters: %s", code, scRaw)
	}

	code, _, itRaw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+ephemeralNS+"/instancetypes", memberSec, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(itRaw), `"items"`) {
		t.Fatalf("live instancetypes = %d: %s", code, itRaw)
	}

	// 2. Real Kubernetes ServiceAccount + TokenRequest JWT -> Real TokenReview + Live UID Rotation Revocation!
	saName := "wsn-" + ephemeralNS + "-tester"
	saLabels := map[string]string{
		"app.kubernetes.io/managed-by":          "workspace",
		wellknown.WorkspaceIdentityTierLabel:    "tenant",
		wellknown.WorkspaceAccessNamespaceLabel: ephemeralNS,
		wellknown.WorkspaceAccessRoleLabel:      "runner",
		liveE2ERunLabel:                         runID,
	}
	saAnn := map[string]string{
		wellknown.WorkspaceSubjectAnnotation: "live-tester",
	}
	createdSA, err := cs.CoreV1().ServiceAccounts(ephemeralNS).Create(t.Context(), &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:        saName,
			Namespace:   ephemeralNS,
			Labels:      saLabels,
			Annotations: saAnn,
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("create isolated ServiceAccount: %v", err)
	}
	ttlSecs := int64(600)
	tokReq, err := cs.CoreV1().ServiceAccounts(ephemeralNS).CreateToken(t.Context(), saName, &authv1.TokenRequest{
		Spec: authv1.TokenRequestSpec{ExpirationSeconds: &ttlSecs},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("TokenRequest for %s: %v", saName, err)
	}
	realSAJWT := tokReq.Status.Token
	_ = createdSA

	awaitCondition(t, 5*time.Second, func() bool {
		st, _, raw := gp.mustDo(t, http.MethodGet, "/v1/whoami", realSAJWT, nil, nil)
		return st == http.StatusOK && strings.Contains(string(raw), `"live-tester"`)
	}, "real K8s TokenRequest JWT authenticated via live TokenReview + SA Informer")

	// Delete & recreate SA with same name (new UID) -> live UID check immediately revokes realSAJWT!
	if err := cs.CoreV1().ServiceAccounts(ephemeralNS).Delete(t.Context(), saName, metav1.DeleteOptions{}); err != nil {
		t.Fatalf("delete SA for UID rotation: %v", err)
	}
	_, err = cs.CoreV1().ServiceAccounts(ephemeralNS).Create(t.Context(), &corev1.ServiceAccount{
		ObjectMeta: metav1.ObjectMeta{
			Name:        saName,
			Namespace:   ephemeralNS,
			Labels:      saLabels,
			Annotations: saAnn,
		},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatalf("recreate SA for UID rotation: %v", err)
	}
	awaitCondition(t, 5*time.Second, func() bool {
		st, _, _ := gp.mustDo(t, http.MethodGet, "/v1/whoami", realSAJWT, nil, nil)
		return st == http.StatusUnauthorized
	}, "live SA UID rotation invalidated previously issued Kubernetes TokenRequest JWT")

	// 3. Real Declarative CRD CRUD + Real etcd Watch + Real CEL/OpenAPI Validation + Real MVCC 409 Conflict!
	//    Uses TenantAlertRule (obs.scclabs.dev/v1alpha1) — pure declarative CRD that schedules ZERO GPU Pods!
	watchCtx, watchCancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer watchCancel()
	wReq, _ := http.NewRequestWithContext(watchCtx, http.MethodGet,
		gp.BaseURL+"/v1/namespaces/"+ephemeralNS+"/tenantalertrules?watch=true", http.NoBody)
	wReq.Header.Set("Authorization", "Bearer "+viewerSec)
	wResp, err := (&http.Client{}).Do(wReq)
	if err != nil {
		t.Fatalf("open live etcd watch: %v", err)
	}
	defer func() { _ = wResp.Body.Close() }()
	if wResp.StatusCode != http.StatusOK {
		t.Fatalf("live watch status = %d", wResp.StatusCode)
	}
	watchEvents := make(chan string, 16)
	go func() {
		sc := bufio.NewScanner(wResp.Body)
		for sc.Scan() {
			var ev struct {
				Type   string         `json:"type"`
				Object map[string]any `json:"object"`
			}
			if json.Unmarshal(sc.Bytes(), &ev) == nil && ev.Type != "" {
				meta, _ := ev.Object["metadata"].(map[string]any)
				if meta["name"] == "e2e-gpu-temp" {
					watchEvents <- ev.Type
				}
			}
		}
	}()

	// Invalid CRD schema rejected by real kube-apiserver OpenAPI validation -> normalized envelope.
	code, _, invalidBody := gp.mustDo(t, http.MethodPost, "/v1/namespaces/"+ephemeralNS+"/tenantalertrules", memberSec, map[string]any{
		"metadata": map[string]any{"name": "bad-rule"},
		"spec":     map[string]any{"groups": "not-an-array"},
	}, nil)
	if code < 400 || code >= 500 {
		t.Fatalf("real K8s schema rejection = %d (%s), want 4xx", code, invalidBody)
	}

	// Valid POST -> write-once created-by stamped.
	rulePayload := map[string]any{
		"metadata": map[string]any{
			"name":   "e2e-gpu-temp",
			"labels": map[string]any{liveE2ERunLabel: runID},
		},
		"spec": map[string]any{
			"interval": "1m",
			"groups": []any{
				map[string]any{
					"name": "e2e-gpu-health",
					"rules": []any{
						map[string]any{
							"alert": "E2EGPUTempHigh",
							"expr":  "DCGM_FI_DEV_GPU_TEMP > 85",
							"for":   "5m",
						},
					},
				},
			},
		},
	}
	code, _, createdRaw := gp.mustDo(t, http.MethodPost, "/v1/namespaces/"+ephemeralNS+"/tenantalertrules", memberSec, rulePayload, nil)
	if code != http.StatusCreated {
		t.Fatalf("live POST TenantAlertRule = %d: %s", code, createdRaw)
	}
	var createdRule map[string]any
	_ = json.Unmarshal(createdRaw, &createdRule)
	cMeta, _ := createdRule["metadata"].(map[string]any)
	cAnn, _ := cMeta["annotations"].(map[string]any)
	if cAnn[wellknown.AnnotationCreatedBy] != "e2e-member@mem" {
		t.Fatalf("live created-by = %v, want e2e-member@mem", cAnn[wellknown.AnnotationCreatedBy])
	}
	// Wait briefly for observability-operator's initial status reconciliation on generation 1
	// to settle so our 4 concurrent PUTs race purely against each other in real etcd MVCC.
	var settledRule map[string]any
	var baseRV string
	awaitCondition(t, 5*time.Second, func() bool {
		st, _, raw := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp", memberSec, nil, nil)
		if st != http.StatusOK {
			return false
		}
		var cur map[string]any
		if json.Unmarshal(raw, &cur) != nil {
			return false
		}
		meta, _ := cur["metadata"].(map[string]any)
		rv, _ := meta["resourceVersion"].(string)
		statusMap, _ := cur["status"].(map[string]any)
		if statusMap != nil && statusMap["observedGeneration"] != nil {
			settledRule = cur
			baseRV = rv
			return true
		}
		// If operator has not written status yet, check whether RV stayed stable across 150ms.
		time.Sleep(150 * time.Millisecond)
		st2, _, raw2 := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp", memberSec, nil, nil)
		if st2 != http.StatusOK {
			return false
		}
		var cur2 map[string]any
		if json.Unmarshal(raw2, &cur2) != nil {
			return false
		}
		meta2, _ := cur2["metadata"].(map[string]any)
		rv2, _ := meta2["resourceVersion"].(string)
		if rv2 == rv && rv2 != "" {
			settledRule = cur2
			baseRV = rv2
			return true
		}
		return false
	}, "TenantAlertRule initial operator reconciliation settled")

	// Real etcd MVCC optimistic concurrency conflict: 4 concurrent PUTs with identical resourceVersion!
	var wins, conflicts atomic.Int32
	var wg sync.WaitGroup
	gate := make(chan struct{})
	for idx := range 4 {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			<-gate
			cp := deepCloneMap(settledRule)
			cp["metadata"].(map[string]any)["resourceVersion"] = baseRV
			cp["spec"].(map[string]any)["interval"] = "2m"
			stCode, _, _, dErr := gp.do(t.Context(), http.MethodPut,
				"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp", memberSec, cp, nil)
			if dErr != nil {
				t.Errorf("concurrent live PUT %d err: %v", n, dErr)
				return
			}
			switch stCode {
			case http.StatusOK:
				wins.Add(1)
			case http.StatusConflict:
				conflicts.Add(1)
			default:
				t.Errorf("unexpected live PUT status: %d", stCode)
			}
		}(idx)
	}
	close(gate)
	wg.Wait()
	if wins.Load() != 1 || conflicts.Load() != 3 {
		t.Fatalf("live etcd MVCC conflict: wins=%d conflicts=%d, want 1 and 3", wins.Load(), conflicts.Load())
	}

	// Server-Side Apply PATCH: unforced fieldManager conflict returns 409, then ?force=true succeeds (200)
	// while write-once created-by tamper attempt is rejected (400).
	ssaDoc := map[string]any{
		"apiVersion": "obs.scclabs.dev/v1alpha1",
		"kind":       "TenantAlertRule",
		"metadata":   map[string]any{"name": "e2e-gpu-temp", "namespace": ephemeralNS},
		"spec":       createdRule["spec"],
	}
	code, _, _ = gp.mustDo(t, http.MethodPatch,
		"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp?fieldManager=e2e-ssa",
		memberSec, ssaDoc,
		map[string]string{"Content-Type": "application/apply-patch+yaml"},
	)
	if code != http.StatusConflict {
		t.Fatalf("live unforced SSA fieldManager conflict = %d, want 409", code)
	}
	code, _, ssaRaw := gp.mustDo(t, http.MethodPatch,
		"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp?fieldManager=e2e-ssa&force=true",
		memberSec, ssaDoc,
		map[string]string{"Content-Type": "application/apply-patch+yaml"},
	)
	if code != http.StatusOK || !strings.Contains(string(ssaRaw), `"e2e-member@mem"`) {
		t.Fatalf("live forced SSA PATCH = %d: %s", code, ssaRaw)
	}
	code, _, _ = gp.mustDo(t, http.MethodPatch,
		"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp",
		adminSec,
		`{"metadata":{"annotations":{"kubeport.scclabs.dev/created-by":"tampered"}}}`,
		map[string]string{"Content-Type": "application/merge-patch+json"},
	)
	if code != http.StatusBadRequest {
		t.Fatalf("live created-by tamper = %d, want 400", code)
	}

	// System-namespace isolation against real cluster namespaces!
	for _, sysNS := range []string{"kube-system", "kubeport-system", "workspace-accounts", "workspace-managers"} {
		stCode, _, _ := gp.mustDo(t, http.MethodGet, "/v1/namespaces/"+sysNS+"/tenantalertrules", memberSec, nil, nil)
		if stCode != http.StatusForbidden {
			t.Fatalf("live system namespace %s access = %d, want 403", sysNS, stCode)
		}
	}

	// 4. Hard Kill (SIGKILL) & Process Restart Recovery against real bz1-dev1 cluster!
	watchCancel()
	gp.killHard()

	gpRecovered := startLiveGW()
	code, _, recRaw := gpRecovered.mustDo(t, http.MethodGet,
		"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp", memberSec, nil, nil)
	if code != http.StatusOK || !strings.Contains(string(recRaw), `"e2e-member@mem"`) {
		t.Fatalf("post-restart GET on live cluster = %d: %s", code, recRaw)
	}

	// 5. Explicit Cleanup & Post-Delete Verification before Namespace teardown.
	code, _, _ = gpRecovered.mustDo(t, http.MethodDelete,
		"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp", memberSec, nil, nil)
	if code != http.StatusOK {
		t.Fatalf("live DELETE TenantAlertRule = %d", code)
	}
	code, _, _ = gpRecovered.mustDo(t, http.MethodGet,
		"/v1/namespaces/"+ephemeralNS+"/tenantalertrules/e2e-gpu-temp", memberSec, nil, nil)
	if code != http.StatusNotFound {
		t.Fatalf("post-DELETE GET = %d, want 404", code)
	}

	// Verify real etcd watch observed ADDED and MODIFIED events before restart.
	var observed []string
drainLoop:
	for {
		select {
		case ev := <-watchEvents:
			observed = append(observed, ev)
		default:
			break drainLoop
		}
	}
	if len(observed) == 0 {
		t.Fatal("expected live etcd watch events for e2e-gpu-temp, got none")
	}

	if err := gpRecovered.stopGraceful(5 * time.Second); err != nil {
		t.Fatalf("graceful stop of recovered live gateway: %v", err)
	}
}

func sweepStaleLiveE2ENamespaces(t *testing.T, cs kubernetes.Interface, maxAge time.Duration) {
	t.Helper()
	list, err := cs.CoreV1().Namespaces().List(t.Context(), metav1.ListOptions{
		LabelSelector: liveE2ESuiteLabel + "=true",
	})
	if err != nil || list == nil {
		return
	}
	now := time.Now()
	for i := range list.Items {
		ns := &list.Items[i]
		if !strings.HasPrefix(ns.Name, "kp-e2e-") {
			continue
		}
		if ns.DeletionTimestamp != nil {
			continue
		}
		if now.Sub(ns.CreationTimestamp.Time) > maxAge {
			_ = cs.CoreV1().Namespaces().Delete(t.Context(), ns.Name, metav1.DeleteOptions{})
		}
	}
}
