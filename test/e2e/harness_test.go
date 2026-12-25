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
	"crypto/rand"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	authenticationv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/httpstream"
	"k8s.io/apimachinery/pkg/util/httpstream/spdy"
	"k8s.io/client-go/kubernetes/scheme"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/contracts"
)

var (
	buildOnce   sync.Once
	builtBinDir string
	builtBin    string
	errBuildBin error
)

func repoRootDir(t *testing.T) string {
	t.Helper()
	_, thisFile, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("runtime.Caller failed")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(thisFile), "..", ".."))
}

// kpApiserverBinary compiles cmd/kp-apiserver once into an isolated directory
// and returns the executable path for black-box OS subprocess E2E runs.
func kpApiserverBinary(t *testing.T) string {
	t.Helper()
	root := repoRootDir(t)
	buildOnce.Do(func() {
		dir, err := os.MkdirTemp("", "kubeport-e2e-bin-*")
		if err != nil {
			errBuildBin = err
			return
		}
		builtBinDir = dir
		binName := "kp-apiserver"
		if runtime.GOOS == "windows" {
			binName += ".exe"
		}
		builtBin = filepath.Join(dir, binName)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, "go", "build", "-trimpath",
			"-ldflags", "-X github.com/scclabs/kubeport/pkg/version.Version=v0.9.0-e2e -X github.com/scclabs/kubeport/pkg/version.Commit=e2ecommit",
			"-o", builtBin, "./cmd/kp-apiserver")
		cmd.Dir = root
		out, bErr := cmd.CombinedOutput()
		if bErr != nil {
			errBuildBin = fmt.Errorf("go build kp-apiserver: %w\n%s", bErr, string(out))
		}
	})
	if errBuildBin != nil {
		t.Fatal(errBuildBin)
	}
	return builtBin
}

func TestMain(m *testing.M) {
	code := m.Run()
	if builtBinDir != "" {
		_ = os.RemoveAll(builtBinDir)
	}
	os.Exit(code)
}

func freeLoopbackAddr(t *testing.T) string {
	t.Helper()
	var lc net.ListenConfig
	ln, err := lc.Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate loopback port: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

// generateEd25519PEM generates a PKCS#8 Ed25519 private key PEM block.
func generateEd25519PEM(t *testing.T) []byte {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatalf("ed25519.GenerateKey: %v", err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatalf("MarshalPKCS8PrivateKey: %v", err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})
}

// makeSimSAJWT encodes a synthetic Kubernetes bound ServiceAccount JWT so
// workspaceVerifier routes it to TokenReview against simK8sServer.
func makeSimSAJWT(saNamespace, saName string, expUnix int64) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, _ := json.Marshal(map[string]any{
		"sub":           "system:serviceaccount:" + saNamespace + ":" + saName,
		"exp":           expUnix,
		"kubernetes.io": map[string]any{"namespace": saNamespace},
	})
	return hdr + "." + base64.RawURLEncoding.EncodeToString(claims) + ".sim-k8s-sig"
}

// runKeygenSubprocess invokes `kp-apiserver keygen` as a real OS child process
// and returns the minted one-time kp_sk_* secret plus the YAML list entry.
func runKeygenSubprocess(t *testing.T, args ...string) (secret string, yamlSnippet []byte) {
	t.Helper()
	bin := kpApiserverBinary(t)
	cmdArgs := append([]string{"keygen"}, args...)
	cmd := exec.CommandContext(t.Context(), bin, cmdArgs...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("kp-apiserver keygen %v failed: %v\nstderr: %s", args, err, stderr.String())
	}
	for _, line := range strings.Split(stderr.String(), "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "#"))
		if strings.HasPrefix(trimmed, "kp_sk_") {
			secret = trimmed
			break
		}
	}
	if secret == "" {
		t.Fatalf("keygen stderr missing kp_sk_ token:\n%s", stderr.String())
	}
	return secret, stdout.Bytes()
}

// writeKubeconfigFile writes a minimal valid kubeconfig pointing at serverURL.
func writeKubeconfigFile(t *testing.T, dir, serverURL string) string {
	t.Helper()
	p := filepath.Join(dir, "kubeconfig.yaml")
	const bearerToken = "gateway-sa-bootstrap-token"
	content := fmt.Sprintf(`apiVersion: v1
kind: Config
clusters:
- name: e2e
  cluster:
    server: %s
contexts:
- name: e2e
  context:
    cluster: e2e
    user: gateway
current-context: e2e
users:
- name: gateway
  user:
    token: %s
`, serverURL, bearerToken)
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatalf("write kubeconfig: %v", err)
	}
	return p
}

type threadSafeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *threadSafeBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.buf.Len() > 2<<20 {
		// Bound captured subprocess log buffer to 2 MiB.
		b.buf.Reset()
	}
	return b.buf.Write(p)
}

func (b *threadSafeBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

type gatewayProcessOpts struct {
	KubeconfigPath     string
	ClusterName        string
	KeysFile           string
	KeysReloadInterval time.Duration
	STSSigningKeyPEM   []byte
	TrustedJWKSURL     string
	TrustedJWTIssuer   string
	TrustedJWTAudience string
	TrustedJWTAdmin    bool
	OIDCIssuer         string
	OIDCClientID       string
	OIDCNSPrefix       string
	OIDCAdminGroup     string
	HarborURL          string
	HarborUsername     string
	HarborPassword     string
	EnableConsole      bool
	EnableImpersonate  bool
	CallerQPS          float64
	CallerBurst        int
	CallerMaxStreams   int
	CallerIPQPS        float64
	CallerIPBurst      int
	ExtraArgs          []string
}

type gatewayProcess struct {
	BaseURL    string
	MetricsURL string
	KeysFile   string
	WorkDir    string

	cmd    *exec.Cmd
	logs   *threadSafeBuffer
	doneCh chan error
	stopMu sync.Mutex
	exited atomic.Bool
	client *http.Client
}

func startGatewayProcess(t *testing.T, opts *gatewayProcessOpts) *gatewayProcess {
	t.Helper()
	bin := kpApiserverBinary(t)
	workDir := t.TempDir()
	listenAddr := freeLoopbackAddr(t)
	metricsAddr := freeLoopbackAddr(t)

	clusterName := opts.ClusterName
	if clusterName == "" {
		clusterName = "bz1-e2e"
	}
	reloadInterval := opts.KeysReloadInterval
	if reloadInterval == 0 {
		reloadInterval = 150 * time.Millisecond
	}
	maxStreams := opts.CallerMaxStreams
	if maxStreams == 0 {
		maxStreams = 16
	}

	args := []string{
		"--kubeconfig=" + opts.KubeconfigPath,
		"--cluster-name=" + clusterName,
		"--cluster-display-name=E2E GPU Cluster",
		"--cluster-region=cn-north-1",
		"--listen-addr=" + listenAddr,
		"--metrics-addr=" + metricsAddr,
		"--external-url=http://" + listenAddr,
		"--enable-console=" + strconv.FormatBool(opts.EnableConsole),
		"--enable-impersonation=" + strconv.FormatBool(opts.EnableImpersonate),
		"--keys-reload-interval=" + reloadInterval.String(),
		"--caller-max-streams=" + strconv.Itoa(maxStreams),
	}
	if opts.KeysFile != "" {
		args = append(args, "--keys-file="+opts.KeysFile)
	}
	if len(opts.STSSigningKeyPEM) > 0 {
		stsPath := filepath.Join(workDir, "sts.pem")
		if err := os.WriteFile(stsPath, opts.STSSigningKeyPEM, 0o600); err != nil {
			t.Fatalf("write sts key: %v", err)
		}
		args = append(args, "--sts-signing-key="+stsPath)
	}
	if opts.TrustedJWKSURL != "" {
		args = append(args, "--trusted-jwks-url="+opts.TrustedJWKSURL)
	}
	if opts.TrustedJWTIssuer != "" {
		args = append(args, "--trusted-jwt-issuer="+opts.TrustedJWTIssuer)
	}
	if opts.TrustedJWTAudience != "" {
		args = append(args, "--trusted-jwt-audience="+opts.TrustedJWTAudience)
	}
	if opts.TrustedJWTAdmin {
		args = append(args, "--trusted-jwt-allow-admin=true")
	}
	if opts.OIDCIssuer != "" {
		args = append(args, "--oidc-issuer="+opts.OIDCIssuer)
	}
	if opts.OIDCClientID != "" {
		args = append(args, "--oidc-client-id="+opts.OIDCClientID)
	}
	if opts.OIDCNSPrefix != "" {
		args = append(args, "--oidc-namespace-prefix="+opts.OIDCNSPrefix)
	}
	if opts.OIDCAdminGroup != "" {
		args = append(args, "--oidc-admin-group="+opts.OIDCAdminGroup)
	}
	if opts.HarborURL != "" {
		args = append(args,
			"--harbor-url="+opts.HarborURL,
			"--harbor-username="+opts.HarborUsername,
			"--harbor-password="+opts.HarborPassword,
		)
	}
	if opts.CallerQPS > 0 {
		args = append(args, "--caller-qps="+strconv.FormatFloat(opts.CallerQPS, 'f', -1, 64))
	}
	if opts.CallerBurst > 0 {
		args = append(args, "--caller-burst="+strconv.Itoa(opts.CallerBurst))
	}
	if opts.CallerIPQPS != 0 {
		args = append(args, "--caller-ip-qps="+strconv.FormatFloat(opts.CallerIPQPS, 'f', -1, 64))
	}
	if opts.CallerIPBurst > 0 {
		args = append(args, "--caller-ip-burst="+strconv.Itoa(opts.CallerIPBurst))
	}
	args = append(args, opts.ExtraArgs...)

	// Do not bind to t.Context() directly so explicit SIGTERM drain tests can
	// observe clean exit codes before t.Cleanup fires.
	cmd := exec.Command(bin, args...) //nolint:noctx // lifecycle explicitly managed and reaped in t.Cleanup
	cmd.Dir = workDir
	cmd.Env = cleanSubprocessEnv(workDir)
	logBuf := &threadSafeBuffer{}
	cmd.Stdout = logBuf
	cmd.Stderr = logBuf
	if err := cmd.Start(); err != nil {
		t.Fatalf("start kp-apiserver subprocess: %v", err)
	}

	gp := &gatewayProcess{
		BaseURL:    "http://" + listenAddr,
		MetricsURL: "http://" + metricsAddr,
		KeysFile:   opts.KeysFile,
		WorkDir:    workDir,
		cmd:        cmd,
		logs:       logBuf,
		doneCh:     make(chan error, 1),
		client: &http.Client{
			Timeout: 15 * time.Second,
			Transport: &http.Transport{
				MaxIdleConnsPerHost: 32,
			},
		},
	}
	go func() {
		err := cmd.Wait()
		gp.exited.Store(true)
		gp.doneCh <- err
		close(gp.doneCh)
	}()

	t.Cleanup(func() {
		gp.ensureStopped()
		gp.client.CloseIdleConnections()
		if t.Failed() {
			t.Logf("=== kp-apiserver subprocess logs ===\n%s", gp.logs.String())
		}
	})
	return gp
}

func cleanSubprocessEnv(homeDir string) []string {
	var env []string
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "KP_") || strings.HasPrefix(kv, "KUBECONFIG=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env, "HOME="+homeDir)
	return env
}

func (gp *gatewayProcess) waitReady(t *testing.T, timeout time.Duration) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var lastCode int
	var lastBody string
	for time.Now().Before(deadline) {
		if gp.exited.Load() {
			t.Fatalf("kp-apiserver exited prematurely while waiting for /readyz:\n%s", gp.logs.String())
		}
		req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, gp.BaseURL+"/readyz", http.NoBody)
		if err == nil {
			resp, rErr := gp.client.Do(req)
			if rErr == nil {
				raw, _ := io.ReadAll(resp.Body)
				_ = resp.Body.Close()
				lastCode = resp.StatusCode
				lastBody = string(raw)
				if resp.StatusCode == http.StatusOK {
					return
				}
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("kp-apiserver /readyz did not become 200 within %s (last=%d %s)\nlogs:\n%s",
		timeout, lastCode, lastBody, gp.logs.String())
}

func (gp *gatewayProcess) stopGraceful(timeout time.Duration) error {
	gp.stopMu.Lock()
	defer gp.stopMu.Unlock()
	if gp.exited.Load() || gp.cmd.Process == nil {
		return nil
	}
	_ = gp.cmd.Process.Signal(syscall.SIGTERM)
	select {
	case err := <-gp.doneCh:
		return err
	case <-time.After(timeout):
		_ = gp.cmd.Process.Kill()
		<-gp.doneCh
		return errors.New("kp-apiserver did not exit within SIGTERM drain timeout")
	}
}

func (gp *gatewayProcess) killHard() {
	gp.stopMu.Lock()
	defer gp.stopMu.Unlock()
	if gp.exited.Load() || gp.cmd.Process == nil {
		return
	}
	_ = gp.cmd.Process.Kill()
	<-gp.doneCh
}

func (gp *gatewayProcess) ensureStopped() {
	_ = gp.stopGraceful(4 * time.Second)
}

func (gp *gatewayProcess) isProcessAlive() bool {
	if gp.exited.Load() || gp.cmd.Process == nil {
		return false
	}
	return gp.cmd.Process.Signal(syscall.Signal(0)) == nil
}

func (gp *gatewayProcess) do(
	ctx context.Context,
	method, path, token string,
	body any,
	headers map[string]string,
) (status int, respHeaders http.Header, rawBody []byte, err error) {
	var bodyReader io.Reader = http.NoBody
	var contentType string
	switch v := body.(type) {
	case nil:
	case []byte:
		bodyReader = bytes.NewReader(v)
		contentType = "application/json"
	case string:
		bodyReader = strings.NewReader(v)
		contentType = "application/json"
	default:
		encoded, mErr := json.Marshal(v)
		if mErr != nil {
			return 0, nil, nil, mErr
		}
		bodyReader = bytes.NewReader(encoded)
		contentType = "application/json"
	}

	targetURL := gp.BaseURL + path
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		targetURL = path
	}
	req, err := http.NewRequestWithContext(ctx, method, targetURL, bodyReader)
	if err != nil {
		return 0, nil, nil, err
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := gp.client.Do(req)
	if err != nil {
		return 0, nil, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, readErr := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header.Clone(), raw, readErr
}

func (gp *gatewayProcess) mustDo(
	t *testing.T,
	method, path, token string,
	body any,
	headers map[string]string,
) (status int, respHeaders http.Header, rawBody []byte) {
	t.Helper()
	st, hdr, raw, err := gp.do(t.Context(), method, path, token, body, headers)
	if err != nil {
		t.Fatalf("%s %s failed: %v", method, path, err)
	}
	return st, hdr, raw
}

// ---------------------------------------------------------------------------
// Stateful MVCC + Watch + SPDY Exec + Fault-Injection Kubernetes Simulator
// ---------------------------------------------------------------------------

type k8sWatchEvent struct {
	Type   string         `json:"type"`
	Object map[string]any `json:"object"`
}

type k8sWatchSub struct {
	id       int
	resource string
	ns       string
	ch       chan k8sWatchEvent
}

type simTokenIdentity struct {
	Username      string
	UID           string
	Groups        []string
	Authenticated bool
}

type simExecOutcome struct {
	Stdout   string
	Stderr   string
	ExitCode int
	Delay    time.Duration
}

type k8sFaultConfig struct {
	Delay                   time.Duration
	ForceStatus             int
	DropTCPAll              bool
	DropTCPOnWatch          bool
	DropTCPOnLogs           bool
	OversizedJSONBytes      int
	OversizedWatchLineBytes int
}

type capturedImpersonation struct {
	Method string
	Path   string
	User   string
	Groups []string
}

type simK8sServer struct {
	Server *httptest.Server

	mu       sync.Mutex
	objs     map[string]map[string]any // resource|ns|name -> object
	rvSeq    int64
	uidSeq   int64
	subSeq   int
	watchers map[int]*k8sWatchSub
	tokens   map[string]simTokenIdentity
	podLogs  map[string][]string // ns/pod -> lines
	prevLogs map[string][]string // ns/pod -> previous crash lines
	execFn   func(ns, pod, container string, cmd []string) simExecOutcome
	fault    k8sFaultConfig
	lastImp  capturedImpersonation

	liveDescOverride map[string]string // group/version/kind -> custom description

	tokenReviewCalls atomic.Int64
	activeWatches    atomic.Int64
	activeLogFollows atomic.Int64
	logStreamGate    chan string
}

func newSimK8sServer(t *testing.T) *simK8sServer {
	t.Helper()
	sim := &simK8sServer{
		objs:             make(map[string]map[string]any),
		rvSeq:            1000,
		watchers:         make(map[int]*k8sWatchSub),
		tokens:           make(map[string]simTokenIdentity),
		podLogs:          make(map[string][]string),
		prevLogs:         make(map[string][]string),
		liveDescOverride: make(map[string]string),
		logStreamGate:    make(chan string, 64),
	}
	sim.seedDefaults()
	srv := httptest.NewServer(http.HandlerFunc(sim.serveHTTP))
	sim.Server = srv
	t.Cleanup(func() {
		sim.closeAllWatchers()
		srv.CloseClientConnections()
		srv.Close()
	})
	return sim
}

func (s *simK8sServer) seedDefaults() {
	for _, ns := range []string{
		"default", "kube-system", "kubeport-system",
		"workspace-accounts", "workspace-managers",
		"team-a", "team-b", "team",
	} {
		s.putSeed("namespaces", "", ns, map[string]any{
			"apiVersion": "v1",
			"kind":       "Namespace",
			"metadata":   map[string]any{"name": ns},
			"status":     map[string]any{"phase": "Active"},
		})
	}
	s.putSeed("configmaps", "kubeport-system", "workspace-platform", map[string]any{
		"apiVersion": "v1",
		"kind":       "ConfigMap",
		"metadata":   map[string]any{"name": "workspace-platform", "namespace": "kubeport-system"},
		"data": map[string]any{
			"config.yaml": "trashRetention: 168h\nstorage:\n  defaultStorageClass: block-nvme\n  sharedVolume:\n    storageClassName: shared-fs\n",
		},
	})
	s.putSeed("storageclasses", "", "block-nvme", map[string]any{
		"apiVersion":  "storage.k8s.io/v1",
		"kind":        "StorageClass",
		"provisioner": "rbd.csi.ceph.com",
		"parameters":  map[string]any{"clusterID": "top-secret-ceph-id", "pool": "internal-pool"},
		"metadata": map[string]any{
			"name":        "block-nvme",
			"annotations": map[string]any{"storageclass.kubernetes.io/is-default-class": "true"},
		},
		"allowVolumeExpansion": true,
		"reclaimPolicy":        "Delete",
		"volumeBindingMode":    "Immediate",
	})
	s.putSeed("storageclasses", "", "shared-fs", map[string]any{
		"apiVersion":           "storage.k8s.io/v1",
		"kind":                 "StorageClass",
		"provisioner":          "cephfs.csi.ceph.com",
		"parameters":           map[string]any{"fsName": "secret-cephfs"},
		"metadata":             map[string]any{"name": "shared-fs"},
		"allowVolumeExpansion": true,
		"reclaimPolicy":        "Retain",
		"volumeBindingMode":    "Immediate",
	})
	s.putSeed("instancetypes", "", "gpu-5090-1x", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "InstanceType",
		"metadata":   map[string]any{"name": "gpu-5090-1x"},
		"spec": map[string]any{
			"displayName": "RTX 5090 1x",
			"cpu":         "16",
			"memory":      "64Gi",
			"gpu":         int64(1),
			"gpuModel":    "NVIDIA-GeForce-RTX-5090",
			"rdma":        map[string]any{"mode": "IB"},
		},
	})
	s.putSeed("resourcepools", "", "pool-5090", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "ResourcePool",
		"metadata":   map[string]any{"name": "pool-5090"},
		"spec": map[string]any{
			"displayName": "RTX 5090 Pool",
			"gpuModel":    "NVIDIA-GeForce-RTX-5090",
			"rdma":        true,
		},
		"status": map[string]any{
			"totalNodes": int64(2),
			"totalGPU":   int64(16),
			"freeGPU":    int64(6),
			"nodeSlots": []any{
				map[string]any{"node": "gpu-worker-01", "freeCPU": int64(64), "freeMemoryGiB": int64(256), "freeGPU": int64(4)},
				map[string]any{"node": "gpu-worker-02", "freeCPU": int64(32), "freeMemoryGiB": int64(128), "freeGPU": int64(2)},
			},
		},
	})
	s.putSeed("workspaces", "", "team-a", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-a"},
		"spec": map[string]any{
			"displayName":   "Team A",
			"resourcePools": []any{"pool-5090"},
			"storagePools":  []any{"block-nvme", "shared-fs"},
		},
		"status": map[string]any{
			"namespace": "team-a",
			"phase":     "Active",
			"registry":  map[string]any{"project": "team-a"},
		},
	})
	s.putSeed("workspaces", "", "team-b", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team-b"},
		"spec":       map[string]any{"displayName": "Team B"},
		"status":     map[string]any{"namespace": "team-b", "phase": "Active"},
	})
	s.putSeed("workspaces", "", "team", map[string]any{
		"apiVersion": "workspace.scclabs.dev/v1alpha1",
		"kind":       "Workspace",
		"metadata":   map[string]any{"name": "team"},
		"spec":       map[string]any{"displayName": "Team Short"},
		"status": map[string]any{
			"namespace": "team",
			"phase":     "Active",
			"registry":  map[string]any{"project": "team"},
		},
	})
}

func (s *simK8sServer) objKey(res, ns, name string) string {
	return res + "|" + ns + "|" + name
}

func (s *simK8sServer) putSeed(res, ns, name string, obj map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	_ = s.upsertLocked(res, ns, name, obj)
}

func (s *simK8sServer) upsertLocked(res, ns, name string, obj map[string]any) map[string]any {
	cp := deepCloneMap(obj)
	meta, _ := cp["metadata"].(map[string]any)
	if meta == nil {
		meta = make(map[string]any)
		cp["metadata"] = meta
	}
	meta["name"] = name
	if ns != "" {
		meta["namespace"] = ns
	}
	s.rvSeq++
	meta["resourceVersion"] = strconv.FormatInt(s.rvSeq, 10)
	if uid, _ := meta["uid"].(string); uid == "" {
		s.uidSeq++
		meta["uid"] = fmt.Sprintf("uid-%s-%d", name, s.uidSeq)
	}
	if _, ok := meta["creationTimestamp"]; !ok {
		meta["creationTimestamp"] = "2026-12-25T00:00:00Z"
	}
	// Inject realistic managedFields so gateway response sanitization is continuously exercised.
	if _, hasMF := meta["managedFields"]; !hasMF {
		meta["managedFields"] = []any{
			map[string]any{"manager": "kube-apiserver", "operation": "Update", "apiVersion": cp["apiVersion"]},
		}
	}
	key := s.objKey(res, ns, name)
	_, existed := s.objs[key]
	s.objs[key] = cp
	evType := "ADDED"
	if existed {
		evType = "MODIFIED"
	}
	s.broadcastLocked(res, ns, k8sWatchEvent{Type: evType, Object: deepCloneMap(cp)})
	return deepCloneMap(cp)
}

func (s *simK8sServer) deleteObject(res, ns, name string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := s.objKey(res, ns, name)
	existing, ok := s.objs[key]
	if !ok {
		return false
	}
	delete(s.objs, key)
	s.rvSeq++
	s.broadcastLocked(res, ns, k8sWatchEvent{Type: "DELETED", Object: deepCloneMap(existing)})
	return true
}

func (s *simK8sServer) getObject(res, ns, name string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	obj, ok := s.objs[s.objKey(res, ns, name)]
	if !ok {
		return nil
	}
	return deepCloneMap(obj)
}

func (s *simK8sServer) countByLabel(labelKey, labelVal string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := 0
	for _, obj := range s.objs {
		meta, _ := obj["metadata"].(map[string]any)
		labels, _ := meta["labels"].(map[string]any)
		if labels != nil && labels[labelKey] == labelVal {
			n++
		}
	}
	return n
}

func (s *simK8sServer) registerSAToken(token string, id simTokenIdentity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens[token] = id
}

func (s *simK8sServer) setPodLogs(ns, pod string, current, previous []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.podLogs[ns+"/"+pod] = append([]string(nil), current...)
	if previous != nil {
		s.prevLogs[ns+"/"+pod] = append([]string(nil), previous...)
	}
}

func (s *simK8sServer) setExecHandler(fn func(ns, pod, container string, cmd []string) simExecOutcome) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.execFn = fn
}

func (s *simK8sServer) setFault(cfg k8sFaultConfig) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fault = cfg
}

func (s *simK8sServer) lastImpersonation() capturedImpersonation {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := s.lastImp
	cp.Groups = append([]string(nil), cp.Groups...)
	return cp
}

func (s *simK8sServer) broadcastLocked(res, ns string, ev k8sWatchEvent) {
	for _, sub := range s.watchers {
		if sub.resource != res {
			continue
		}
		if sub.ns != "" && sub.ns != ns {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
		}
	}
}

func (s *simK8sServer) closeAllWatchers() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, sub := range s.watchers {
		close(sub.ch)
		delete(s.watchers, id)
	}
}

func hijackAndReset(w http.ResponseWriter) bool {
	hj, ok := w.(http.Hijacker)
	if !ok {
		return false
	}
	conn, _, err := hj.Hijack()
	if err != nil {
		return false
	}
	if tcpConn, ok := conn.(*net.TCPConn); ok {
		_ = tcpConn.SetLinger(0)
	}
	_ = conn.Close()
	return true
}

func (s *simK8sServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	fault := s.fault
	if impUser := r.Header.Get("Impersonate-User"); impUser != "" {
		s.lastImp = capturedImpersonation{
			Method: r.Method,
			Path:   r.URL.Path,
			User:   impUser,
			Groups: append([]string(nil), r.Header.Values("Impersonate-Group")...),
		}
	}
	s.mu.Unlock()

	if fault.DropTCPAll {
		if hijackAndReset(w) {
			return
		}
	}
	if fault.Delay > 0 {
		select {
		case <-time.After(fault.Delay):
		case <-r.Context().Done():
			return
		}
	}
	if fault.ForceStatus > 0 && r.URL.Path != "/version" {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(fault.ForceStatus)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"kind":       "Status",
			"apiVersion": "v1",
			"status":     "Failure",
			"reason":     http.StatusText(fault.ForceStatus),
			"code":       fault.ForceStatus,
			"message":    "simulated upstream kubernetes error",
		})
		return
	}

	// Discovery & OpenAPI v3 endpoints.
	switch {
	case r.URL.Path == "/version":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"major":"1","minor":"32","gitVersion":"v1.32.5"}`)
		return
	case r.URL.Path == "/api":
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"kind":"APIVersions","versions":["v1"]}`)
		return
	case r.URL.Path == "/api/v1":
		s.serveCoreV1Discovery(w)
		return
	case r.URL.Path == "/apis":
		s.serveAPIGroupsDiscovery(w)
		return
	case r.URL.Path == "/openapi/v3":
		s.serveOpenAPIV3Index(w, r)
		return
	case strings.HasPrefix(r.URL.Path, "/openapi/v3/apis/"):
		s.serveOpenAPIV3Group(w, strings.TrimPrefix(r.URL.Path, "/openapi/v3/apis/"))
		return
	case r.URL.Path == "/apis/authentication.k8s.io/v1/tokenreviews" && r.Method == http.MethodPost:
		s.serveTokenReview(w, r)
		return
	}

	// GroupVersion discovery `/apis/<group>/<version>` (exactly 3 segments).
	trimmed := strings.Trim(r.URL.Path, "/")
	segs := strings.Split(trimmed, "/")
	if len(segs) == 3 && segs[0] == "apis" {
		s.serveGroupVersionDiscovery(w, segs[1], segs[2])
		return
	}

	// Pod subresources: `/api/v1/namespaces/{ns}/pods/{name}/log` or `/exec`.
	if len(segs) == 7 && segs[0] == "api" && segs[1] == "v1" && segs[2] == "namespaces" && segs[4] == "pods" {
		ns, podName, sub := segs[3], segs[5], segs[6]
		switch sub {
		case "log":
			s.servePodLogs(w, r, ns, podName, fault)
			return
		case "exec":
			s.servePodExecSPDY(w, r, ns, podName)
			return
		}
	}

	res, apiVer, kindName, ns, name := resolveResourceRoute(r.URL.Path)
	if res == "" {
		http.NotFound(w, r)
		return
	}

	if r.Method == http.MethodGet && isWatchQuery(r) {
		s.serveWatch(w, r, res, ns, fault)
		return
	}

	if fault.OversizedJSONBytes > 0 && r.Method == http.MethodGet {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":["`)
		chunk := bytes.Repeat([]byte("x"), 64*1024)
		written := 0
		for written < fault.OversizedJSONBytes {
			n, wErr := w.Write(chunk)
			if wErr != nil {
				return
			}
			written += n
		}
		_, _ = io.WriteString(w, `"]}`)
		return
	}

	s.serveCRUD(w, r, res, apiVer, kindName, ns, name)
}

func isWatchQuery(r *http.Request) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("watch")))
	return v == "true" || v == "1"
}

func (s *simK8sServer) serveTokenReview(w http.ResponseWriter, r *http.Request) {
	s.tokenReviewCalls.Add(1)
	raw, _ := io.ReadAll(r.Body)
	var token string
	var tr authenticationv1.TokenReview
	if _, _, err := scheme.Codecs.UniversalDeserializer().Decode(raw, nil, &tr); err == nil && tr.Spec.Token != "" {
		token = tr.Spec.Token
	} else {
		var req struct {
			Spec struct {
				Token string `json:"token"`
			} `json:"spec"`
		}
		_ = json.Unmarshal(raw, &req)
		token = req.Spec.Token
	}

	s.mu.Lock()
	id, ok := s.tokens[token]
	s.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if !ok || !id.Authenticated {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "authentication.k8s.io/v1",
			"kind":       "TokenReview",
			"status":     map[string]any{"authenticated": false},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "authentication.k8s.io/v1",
		"kind":       "TokenReview",
		"status": map[string]any{
			"authenticated": true,
			"user": map[string]any{
				"username": id.Username,
				"uid":      id.UID,
				"groups":   id.Groups,
			},
		},
	})
}

func (s *simK8sServer) servePodLogs(w http.ResponseWriter, r *http.Request, ns, pod string, fault k8sFaultConfig) {
	if fault.DropTCPOnLogs {
		if hijackAndReset(w) {
			return
		}
	}
	s.mu.Lock()
	lines := s.podLogs[ns+"/"+pod]
	if r.URL.Query().Get("previous") == "true" {
		lines = s.prevLogs[ns+"/"+pod]
	}
	cpLines := append([]string(nil), lines...)
	s.mu.Unlock()

	if tailStr := r.URL.Query().Get("tailLines"); tailStr != "" {
		if n, err := strconv.Atoi(tailStr); err == nil && n > 0 && n < len(cpLines) {
			cpLines = cpLines[len(cpLines)-n:]
		}
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	for _, line := range cpLines {
		_, _ = io.WriteString(w, line+"\n")
	}
	if flusher != nil {
		flusher.Flush()
	}

	if r.URL.Query().Get("follow") != "true" {
		return
	}
	s.activeLogFollows.Add(1)
	defer s.activeLogFollows.Add(-1)

	for {
		select {
		case <-r.Context().Done():
			return
		case extra := <-s.logStreamGate:
			if extra == "__DROP_TCP__" {
				hijackAndReset(w)
				return
			}
			if _, err := io.WriteString(w, extra+"\n"); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (s *simK8sServer) servePodExecSPDY(w http.ResponseWriter, r *http.Request, ns, pod string) {
	q := r.URL.Query()
	container := q.Get("container")
	command := q["command"]

	s.mu.Lock()
	fn := s.execFn
	s.mu.Unlock()

	outcome := simExecOutcome{
		Stdout:   fmt.Sprintf("exec-ok pod=%s container=%s cmd=%s\n", pod, container, strings.Join(command, " ")),
		ExitCode: 0,
	}
	if fn != nil {
		outcome = fn(ns, pod, container, command)
	}

	streamCh := make(chan httpstream.Stream, 8)
	upgrader := spdy.NewResponseUpgrader()
	conn := upgrader.UpgradeResponse(w, r, func(stream httpstream.Stream, replySent <-chan struct{}) error {
		go func() {
			<-replySent
			streamCh <- stream
		}()
		return nil
	})
	if conn == nil {
		return
	}
	defer func() { _ = conn.Close() }()

	var stdoutStream, stderrStream, errorStream httpstream.Stream
	timeout := time.After(3 * time.Second)
	expected := 0
	if q.Get("stdout") == "true" {
		expected++
	}
	if q.Get("stderr") == "true" {
		expected++
	}
	expected++ // error stream is always opened by remotecommand

	for collected := 0; collected < expected; {
		select {
		case st := <-streamCh:
			switch st.Headers().Get(corev1.StreamType) {
			case corev1.StreamTypeStdout:
				stdoutStream = st
			case corev1.StreamTypeStderr:
				stderrStream = st
			case corev1.StreamTypeError:
				errorStream = st
			}
			collected++
		case <-timeout:
			return
		}
	}

	if outcome.Delay > 0 {
		select {
		case <-time.After(outcome.Delay):
		case <-conn.CloseChan():
			return
		}
	}

	if stdoutStream != nil {
		writeSPDYStreamAll(stdoutStream, outcome.Stdout)
		_ = stdoutStream.Close()
	}
	if stderrStream != nil {
		writeSPDYStreamAll(stderrStream, outcome.Stderr)
		_ = stderrStream.Close()
	}
	if errorStream != nil {
		if outcome.ExitCode == 0 {
			_, _ = io.WriteString(errorStream, `{"status":"Success"}`)
		} else {
			errJSON := fmt.Sprintf(
				`{"status":"Failure","message":"command terminated with non-zero exit code","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"%d"}]}}`,
				outcome.ExitCode,
			)
			_, _ = io.WriteString(errorStream, errJSON)
		}
		_ = errorStream.Close()
	}
	<-conn.CloseChan()
}

func writeSPDYStreamAll(dst io.Writer, data string) {
	const chunkSize = 32 << 10
	for off := 0; off < len(data); off += chunkSize {
		end := min(off+chunkSize, len(data))
		if _, err := io.WriteString(dst, data[off:end]); err != nil {
			return
		}
		if len(data) > chunkSize {
			time.Sleep(150 * time.Microsecond)
		}
	}
}

func (s *simK8sServer) serveWatch(w http.ResponseWriter, r *http.Request, res, ns string, fault k8sFaultConfig) {
	if fault.DropTCPOnWatch {
		if hijackAndReset(w) {
			return
		}
	}
	s.mu.Lock()
	s.subSeq++
	sub := &k8sWatchSub{
		id:       s.subSeq,
		resource: res,
		ns:       ns,
		ch:       make(chan k8sWatchEvent, 128),
	}
	s.watchers[sub.id] = sub
	s.mu.Unlock()

	s.activeWatches.Add(1)
	defer func() {
		s.activeWatches.Add(-1)
		s.mu.Lock()
		delete(s.watchers, sub.id)
		s.mu.Unlock()
	}()

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	if fault.OversizedWatchLineBytes > 0 {
		_, _ = io.WriteString(w, `{"type":"ADDED","object":{"payload":"`)
		chunk := bytes.Repeat([]byte("w"), 64*1024)
		for written := 0; written < fault.OversizedWatchLineBytes; {
			n, err := w.Write(chunk)
			if err != nil {
				return
			}
			written += n
		}
		_, _ = io.WriteString(w, `"}}`+"\n")
		if flusher != nil {
			flusher.Flush()
		}
		return
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case ev, ok := <-sub.ch:
			if !ok {
				return
			}
			raw, err := json.Marshal(ev)
			if err != nil {
				continue
			}
			if _, wErr := w.Write(append(raw, '\n')); wErr != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}

func (s *simK8sServer) serveCRUD(w http.ResponseWriter, r *http.Request, res, apiVer, kindName, ns, name string) {
	w.Header().Set("Content-Type", "application/json")

	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.mu.Lock()
		curRV := strconv.FormatInt(s.rvSeq, 10)
		if name != "" {
			obj, ok := s.objs[s.objKey(res, ns, name)]
			s.mu.Unlock()
			if !ok {
				writeSimK8sStatus(w, http.StatusNotFound, "NotFound", res+" \""+name+"\" not found")
				return
			}
			_ = json.NewEncoder(w).Encode(obj)
			return
		}
		var items []map[string]any
		for k, obj := range s.objs {
			parts := strings.SplitN(k, "|", 3)
			if parts[0] != res {
				continue
			}
			if ns != "" && parts[1] != ns {
				continue
			}
			if !matchesLabelSelector(obj, r.URL.Query().Get("labelSelector")) {
				continue
			}
			items = append(items, deepCloneMap(obj))
		}
		s.mu.Unlock()

		sort.Slice(items, func(i, j int) bool {
			mi, _ := items[i]["metadata"].(map[string]any)
			mj, _ := items[j]["metadata"].(map[string]any)
			ni, _ := mi["name"].(string)
			nj, _ := mj["name"].(string)
			return ni < nj
		})

		// Support ?limit=&continue= pagination.
		startIdx := 0
		if cont := r.URL.Query().Get("continue"); cont != "" {
			if idx, err := strconv.Atoi(cont); err == nil && idx >= 0 && idx <= len(items) {
				startIdx = idx
			}
		}
		nextContinue := ""
		page := items[startIdx:]
		if limStr := r.URL.Query().Get("limit"); limStr != "" {
			if lim, err := strconv.Atoi(limStr); err == nil && lim > 0 && len(page) > lim {
				page = page[:lim]
				nextContinue = strconv.Itoa(startIdx + lim)
			}
		}
		rawItems := make([]any, 0, len(page))
		for _, it := range page {
			rawItems = append(rawItems, it)
		}
		listMeta := map[string]any{"resourceVersion": curRV}
		if nextContinue != "" {
			listMeta["continue"] = nextContinue
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": apiVer,
			"kind":       kindName + "List",
			"metadata":   listMeta,
			"items":      rawItems,
		})

	case http.MethodPost:
		raw, _ := io.ReadAll(r.Body)
		obj, err := decodeJSONOrYAMLMap(raw)
		if err != nil {
			writeSimK8sStatus(w, http.StatusBadRequest, "BadRequest", err.Error())
			return
		}
		if _, ok := obj["apiVersion"].(string); !ok || obj["apiVersion"] == "" {
			obj["apiVersion"] = apiVer
		}
		if _, ok := obj["kind"].(string); !ok || obj["kind"] == "" {
			obj["kind"] = kindName
		}
		meta, _ := obj["metadata"].(map[string]any)
		if meta == nil {
			meta = make(map[string]any)
			obj["metadata"] = meta
		}
		objName, _ := meta["name"].(string)
		if objName == "" {
			writeSimK8sStatus(w, http.StatusUnprocessableEntity, "Invalid", "metadata.name is required")
			return
		}

		s.mu.Lock()
		if _, exists := s.objs[s.objKey(res, ns, objName)]; exists {
			s.mu.Unlock()
			writeSimK8sStatus(w, http.StatusConflict, "AlreadyExists", res+" \""+objName+"\" already exists")
			return
		}
		created := s.upsertLocked(res, ns, objName, obj)
		s.mu.Unlock()

		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(created)

	case http.MethodPut:
		raw, _ := io.ReadAll(r.Body)
		obj, err := decodeJSONOrYAMLMap(raw)
		if err != nil {
			writeSimK8sStatus(w, http.StatusBadRequest, "BadRequest", err.Error())
			return
		}
		s.mu.Lock()
		existing, exists := s.objs[s.objKey(res, ns, name)]
		if !exists {
			s.mu.Unlock()
			writeSimK8sStatus(w, http.StatusNotFound, "NotFound", res+" \""+name+"\" not found")
			return
		}
		exMeta, _ := existing["metadata"].(map[string]any)
		inMeta, _ := obj["metadata"].(map[string]any)
		exRV, _ := exMeta["resourceVersion"].(string)
		inRV, _ := inMeta["resourceVersion"].(string)
		if inRV != "" && exRV != "" && inRV != exRV {
			s.mu.Unlock()
			writeSimK8sStatus(w, http.StatusConflict, "Conflict",
				fmt.Sprintf("Operation cannot be fulfilled on %s %q: the object has been modified (have rv=%s, got rv=%s)", res, name, exRV, inRV))
			return
		}
		if inMeta == nil {
			inMeta = make(map[string]any)
			obj["metadata"] = inMeta
		}
		if uid, ok := exMeta["uid"]; ok {
			inMeta["uid"] = uid
		}
		updated := s.upsertLocked(res, ns, name, obj)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(updated)

	case http.MethodPatch:
		raw, _ := io.ReadAll(r.Body)
		ct := r.Header.Get("Content-Type")
		s.mu.Lock()
		existing, exists := s.objs[s.objKey(res, ns, name)]
		if !exists {
			if !strings.Contains(ct, "apply-patch") {
				s.mu.Unlock()
				writeSimK8sStatus(w, http.StatusNotFound, "NotFound", res+" \""+name+"\" not found")
				return
			}
			existing = map[string]any{
				"apiVersion": apiVer,
				"kind":       kindName,
				"metadata":   map[string]any{"name": name},
			}
		}
		var merged map[string]any
		if strings.Contains(ct, "json-patch+json") {
			var ops []map[string]any
			if err := json.Unmarshal(raw, &ops); err != nil {
				s.mu.Unlock()
				writeSimK8sStatus(w, http.StatusBadRequest, "BadRequest", err.Error())
				return
			}
			merged = applySimpleJSONPatch(deepCloneMap(existing), ops)
		} else {
			patchObj, err := decodeJSONOrYAMLMap(raw)
			if err != nil {
				s.mu.Unlock()
				writeSimK8sStatus(w, http.StatusBadRequest, "BadRequest", err.Error())
				return
			}
			merged = deepMergeMaps(deepCloneMap(existing), patchObj)
		}
		updated := s.upsertLocked(res, ns, name, merged)
		s.mu.Unlock()
		_ = json.NewEncoder(w).Encode(updated)

	case http.MethodDelete:
		if !s.deleteObject(res, ns, name) {
			writeSimK8sStatus(w, http.StatusNotFound, "NotFound", res+" \""+name+"\" not found")
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"apiVersion": "v1",
			"kind":       "Status",
			"status":     "Success",
			"details":    map[string]any{"name": name, "kind": res},
		})

	default:
		writeSimK8sStatus(w, http.StatusMethodNotAllowed, "MethodNotAllowed", r.Method)
	}
}

func (s *simK8sServer) serveCoreV1Discovery(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	allVerbs := []string{"create", "delete", "get", "list", "patch", "update", "watch"}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind":         "APIResourceList",
		"groupVersion": "v1",
		"resources": []map[string]any{
			{"name": "namespaces", "singularName": "namespace", "namespaced": false, "kind": "Namespace", "verbs": allVerbs},
			{"name": "pods", "singularName": "pod", "namespaced": true, "kind": "Pod", "verbs": allVerbs},
			{"name": "pods/log", "singularName": "", "namespaced": true, "kind": "Pod", "verbs": []string{"get"}},
			{"name": "pods/exec", "singularName": "", "namespaced": true, "kind": "Pod", "verbs": []string{"create", "get"}},
			{"name": "events", "singularName": "event", "namespaced": true, "kind": "Event", "verbs": allVerbs},
			{"name": "configmaps", "singularName": "configmap", "namespaced": true, "kind": "ConfigMap", "verbs": allVerbs},
			{"name": "serviceaccounts", "singularName": "serviceaccount", "namespaced": true, "kind": "ServiceAccount", "verbs": allVerbs},
			{"name": "persistentvolumeclaims", "singularName": "persistentvolumeclaim", "namespaced": true, "kind": "PersistentVolumeClaim", "verbs": allVerbs},
		},
	})
}

type gvKey struct {
	group   string
	version string
}

func (s *simK8sServer) allGroupResources() map[gvKey][]map[string]any {
	allVerbs := []string{"create", "delete", "get", "list", "patch", "update", "watch"}
	groups := map[gvKey][]map[string]any{
		{group: "storage.k8s.io", version: "v1"}: {
			{"name": "storageclasses", "singularName": "storageclass", "namespaced": false, "kind": "StorageClass", "verbs": allVerbs},
		},
		{group: "apps", version: "v1"}: {
			{"name": "deployments", "singularName": "deployment", "namespaced": true, "kind": "Deployment", "verbs": allVerbs},
			{"name": "replicasets", "singularName": "replicaset", "namespaced": true, "kind": "ReplicaSet", "verbs": allVerbs},
			{"name": "statefulsets", "singularName": "statefulset", "namespaced": true, "kind": "StatefulSet", "verbs": allVerbs},
		},
		{group: "batch", version: "v1"}: {
			{"name": "jobs", "singularName": "job", "namespaced": true, "kind": "Job", "verbs": allVerbs},
		},
		{group: "kueue.x-k8s.io", version: "v1beta1"}: {
			{"name": "workloads", "singularName": "workload", "namespaced": true, "kind": "Workload", "verbs": allVerbs},
			{"name": "clusterqueues", "singularName": "clusterqueue", "namespaced": false, "kind": "ClusterQueue", "verbs": allVerbs},
		},
		{group: "jobset.x-k8s.io", version: "v1alpha2"}: {
			{"name": "jobsets", "singularName": "jobset", "namespaced": true, "kind": "JobSet", "verbs": allVerbs},
		},
		{group: "trainer.kubeflow.org", version: "v1alpha1"}: {
			{"name": "trainjobs", "singularName": "trainjob", "namespaced": true, "kind": "TrainJob", "verbs": allVerbs},
		},
		{group: "leaderworkerset.x-k8s.io", version: "v1"}: {
			{"name": "leaderworkersets", "singularName": "leaderworkerset", "namespaced": true, "kind": "LeaderWorkerSet", "verbs": allVerbs},
		},
		{group: "gateway.networking.k8s.io", version: "v1"}: {
			{"name": "gateways", "singularName": "gateway", "namespaced": true, "kind": "Gateway", "verbs": allVerbs},
			{"name": "httproutes", "singularName": "httproute", "namespaced": true, "kind": "HTTPRoute", "verbs": allVerbs},
		},
		{group: "inference.networking.k8s.io", version: "v1"}: {
			{"name": "inferencepools", "singularName": "inferencepool", "namespaced": true, "kind": "InferencePool", "verbs": allVerbs},
		},
	}

	policies := contracts.Resources()
	for i := range policies {
		p := &policies[i]
		if p.Group == "" {
			continue
		}
		k := gvKey{group: p.Group, version: p.Version}
		groups[k] = append(groups[k], map[string]any{
			"name":         p.Resource,
			"singularName": strings.ToLower(p.Kind),
			"namespaced":   p.Namespaced,
			"kind":         p.Kind,
			"verbs":        allVerbs,
		})
	}
	return groups
}

func (s *simK8sServer) serveAPIGroupsDiscovery(w http.ResponseWriter) {
	w.Header().Set("Content-Type", "application/json")
	groups := s.allGroupResources()
	var list []map[string]any
	for k := range groups {
		gv := k.group + "/" + k.version
		list = append(list, map[string]any{
			"name": k.group,
			"versions": []map[string]any{
				{"groupVersion": gv, "version": k.version},
			},
			"preferredVersion": map[string]any{"groupVersion": gv, "version": k.version},
		})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i]["name"].(string) < list[j]["name"].(string)
	})
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind":       "APIGroupList",
		"apiVersion": "v1",
		"groups":     list,
	})
}

func (s *simK8sServer) serveGroupVersionDiscovery(w http.ResponseWriter, group, version string) {
	w.Header().Set("Content-Type", "application/json")
	groups := s.allGroupResources()
	resList, ok := groups[gvKey{group: group, version: version}]
	if !ok {
		writeSimK8sStatus(w, http.StatusNotFound, "NotFound", group+"/"+version+" not found")
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"kind":         "APIResourceList",
		"apiVersion":   "v1",
		"groupVersion": group + "/" + version,
		"resources":    resList,
	})
}

func (s *simK8sServer) serveOpenAPIV3Index(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	s.mu.Lock()
	defer s.mu.Unlock()
	paths := make(map[string]any)
	for gvkKey := range s.liveDescOverride {
		parts := strings.Split(gvkKey, "/")
		if len(parts) == 3 {
			gv := "apis/" + parts[0] + "/" + parts[1]
			paths[gv] = map[string]any{
				"serverRelativeURL": "/openapi/v3/" + gv,
			}
		}
	}
	_ = r
	_ = json.NewEncoder(w).Encode(map[string]any{"paths": paths})
}

func (s *simK8sServer) serveOpenAPIV3Group(w http.ResponseWriter, gv string) {
	w.Header().Set("Content-Type", "application/json")
	parts := strings.Split(strings.Trim(gv, "/"), "/")
	if len(parts) != 2 {
		http.NotFound(w, nil)
		return
	}
	group, ver := parts[0], parts[1]
	s.mu.Lock()
	schemas := make(map[string]any)
	for k, desc := range s.liveDescOverride {
		kp := strings.Split(k, "/")
		if len(kp) == 3 && kp[0] == group && kp[1] == ver {
			kind := kp[2]
			schemas["dev.scclabs."+kind] = map[string]any{
				"type":        "object",
				"description": desc,
				"properties": map[string]any{
					"apiVersion": map[string]any{"type": "string"},
					"kind":       map[string]any{"type": "string"},
					"metadata":   map[string]any{"type": "object"},
					"spec":       map[string]any{"type": "object", "description": desc},
				},
				"x-kubernetes-group-version-kind": []any{
					map[string]any{"group": group, "version": ver, "kind": kind},
				},
			}
		}
	}
	s.mu.Unlock()
	_ = json.NewEncoder(w).Encode(map[string]any{
		"openapi":    "3.0.0",
		"components": map[string]any{"schemas": schemas},
	})
}

func resolveResourceRoute(urlPath string) (res, apiVer, kindName, ns, name string) {
	segs := strings.Split(strings.Trim(urlPath, "/"), "/")
	switch {
	case len(segs) >= 2 && segs[0] == "api" && segs[1] == "v1":
		apiVer = "v1"
		segs = segs[2:]
	case len(segs) >= 3 && segs[0] == "apis":
		apiVer = segs[1] + "/" + segs[2]
		segs = segs[3:]
	default:
		return "", "", "", "", ""
	}
	if len(segs) >= 2 && segs[0] == "namespaces" {
		if len(segs) == 2 {
			// `/api/v1/namespaces/{name}`
			return "namespaces", "v1", "Namespace", "", segs[1]
		}
		ns = segs[1]
		segs = segs[2:]
	}
	if len(segs) == 0 {
		return "", "", "", "", ""
	}
	res = segs[0]
	if len(segs) >= 2 {
		name = segs[1]
	}
	kindName = lookupKindForPlural(res)
	return res, apiVer, kindName, ns, name
}

func lookupKindForPlural(plural string) string {
	policies := contracts.Resources()
	for i := range policies {
		if policies[i].Resource == plural {
			return policies[i].Kind
		}
	}
	switch plural {
	case "namespaces":
		return "Namespace"
	case "pods":
		return "Pod"
	case "events":
		return "Event"
	case "configmaps":
		return "ConfigMap"
	case "serviceaccounts":
		return "ServiceAccount"
	case "storageclasses":
		return "StorageClass"
	case "jobs":
		return "Job"
	case "jobsets":
		return "JobSet"
	case "trainjobs":
		return "TrainJob"
	case "workloads":
		return "Workload"
	case "leaderworkersets":
		return "LeaderWorkerSet"
	case "deployments":
		return "Deployment"
	case "replicasets":
		return "ReplicaSet"
	default:
		return "Unstructured"
	}
}

func writeSimK8sStatus(w http.ResponseWriter, code int, reason, msg string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"apiVersion": "v1",
		"kind":       "Status",
		"status":     "Failure",
		"reason":     reason,
		"code":       code,
		"message":    msg,
	})
}

func matchesLabelSelector(obj map[string]any, sel string) bool {
	sel = strings.TrimSpace(sel)
	if sel == "" {
		return true
	}
	meta, _ := obj["metadata"].(map[string]any)
	labels, _ := meta["labels"].(map[string]any)
	for _, term := range strings.Split(sel, ",") {
		term = strings.TrimSpace(term)
		if term == "" {
			continue
		}
		if k, v, ok := strings.Cut(term, "="); ok {
			if labels == nil || fmt.Sprint(labels[strings.TrimSpace(k)]) != strings.TrimSpace(v) {
				return false
			}
		} else if labels == nil {
			return false
		} else if _, exists := labels[term]; !exists {
			return false
		}
	}
	return true
}

func decodeJSONOrYAMLMap(raw []byte) (map[string]any, error) {
	j, err := yaml.YAMLToJSON(raw)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(j, &out); err != nil {
		return nil, err
	}
	if out == nil {
		out = make(map[string]any)
	}
	return out, nil
}

func deepCloneMap(in map[string]any) map[string]any {
	raw, _ := json.Marshal(in)
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	if out == nil {
		return make(map[string]any)
	}
	return out
}

func deepMergeMaps(dst, src map[string]any) map[string]any {
	if dst == nil {
		dst = make(map[string]any)
	}
	for k, v := range src {
		if v == nil {
			delete(dst, k)
			continue
		}
		sm, sOK := v.(map[string]any)
		dm, dOK := dst[k].(map[string]any)
		if sOK && dOK {
			dst[k] = deepMergeMaps(dm, sm)
			continue
		}
		dst[k] = v
	}
	return dst
}

func applySimpleJSONPatch(doc map[string]any, ops []map[string]any) map[string]any {
	for _, op := range ops {
		action, _ := op["op"].(string)
		rawPath, _ := op["path"].(string)
		parts := strings.Split(strings.TrimPrefix(rawPath, "/"), "/")
		for i := range parts {
			parts[i] = strings.ReplaceAll(strings.ReplaceAll(parts[i], "~1", "/"), "~0", "~")
		}
		if len(parts) == 0 || parts[0] == "" {
			continue
		}
		cur := doc
		for i := 0; i < len(parts)-1; i++ {
			next, ok := cur[parts[i]].(map[string]any)
			if !ok {
				next = make(map[string]any)
				cur[parts[i]] = next
			}
			cur = next
		}
		leaf := parts[len(parts)-1]
		switch action {
		case "add", "replace":
			cur[leaf] = op["value"]
		case "remove":
			delete(cur, leaf)
		}
	}
	return doc
}

// ---------------------------------------------------------------------------
// Stateful OIDC / JWKS Simulator
// ---------------------------------------------------------------------------

type simOIDCKey struct {
	kid  string
	pub  ed25519.PublicKey
	priv ed25519.PrivateKey
}

type simOIDCServer struct {
	Server *httptest.Server

	mu          sync.Mutex
	keys        []simOIDCKey
	forceStatus int
}

func newSimOIDCServer(t *testing.T) *simOIDCServer {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s := &simOIDCServer{
		keys: []simOIDCKey{{kid: "idp-ed-1", pub: pub, priv: priv}},
	}
	srv := httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	s.Server = srv
	t.Cleanup(srv.Close)
	return s
}

func (s *simOIDCServer) rotateKey(t *testing.T, newKID string) {
	t.Helper()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	s.keys = append([]simOIDCKey{{kid: newKID, pub: pub, priv: priv}}, s.keys...)
	s.mu.Unlock()
}

func (s *simOIDCServer) setForceStatus(code int) {
	s.mu.Lock()
	s.forceStatus = code
	s.mu.Unlock()
}

func (s *simOIDCServer) signJWT(t *testing.T, claims map[string]any) string {
	t.Helper()
	s.mu.Lock()
	active := s.keys[0]
	s.mu.Unlock()

	hdrRaw, _ := json.Marshal(map[string]string{
		"alg": "EdDSA",
		"typ": "JWT",
		"kid": active.kid,
	})
	claimsRaw, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrRaw) + "." + base64.RawURLEncoding.EncodeToString(claimsRaw)
	sig := ed25519.Sign(active.priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func (s *simOIDCServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	code := s.forceStatus
	keys := append([]simOIDCKey(nil), s.keys...)
	s.mu.Unlock()

	if code > 0 {
		w.WriteHeader(code)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/.well-known/openid-configuration":
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                 s.Server.URL,
			"jwks_uri":               s.Server.URL + "/jwks.json",
			"authorization_endpoint": s.Server.URL + "/authorize",
			"token_endpoint":         s.Server.URL + "/token",
		})
	case "/jwks.json":
		jwkList := make([]map[string]any, 0, len(keys))
		for _, k := range keys {
			jwkList = append(jwkList, map[string]any{
				"kty": "OKP",
				"crv": "Ed25519",
				"alg": "EdDSA",
				"use": "sig",
				"kid": k.kid,
				"x":   base64.RawURLEncoding.EncodeToString(k.pub),
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": jwkList})
	default:
		http.NotFound(w, r)
	}
}

// ---------------------------------------------------------------------------
// Stateful Harbor v2 Registry API Simulator
// ---------------------------------------------------------------------------

type simHarborRobot struct {
	ID          int64            `json:"id"`
	Name        string           `json:"name"`
	Description string           `json:"description"`
	Duration    int              `json:"duration"`
	Level       string           `json:"level"`
	Disable     bool             `json:"disable"`
	CreationAt  string           `json:"creation_time"`
	ExpiresAt   int64            `json:"expires_at"`
	Permissions []map[string]any `json:"permissions"`
}

type simHarborServer struct {
	Server *httptest.Server

	mu          sync.Mutex
	forceStatus int
	robotSeq    int64
	projects    map[string]int64            // projectName -> projectID
	artifacts   map[string][]map[string]any // project/repo -> artifacts
	robots      map[int64]simHarborRobot
}

func newSimHarborServer(t *testing.T) *simHarborServer {
	t.Helper()
	h := &simHarborServer{
		robotSeq: 100,
		projects: map[string]int64{
			"public": 1,
			"team-a": 2,
			"team":   3,
		},
		artifacts: map[string][]map[string]any{
			"public/pytorch-cuda": {
				{
					"digest":    "sha256:1111111111111111111111111111111111111111111111111111111111111111",
					"size":      int64(4294967296),
					"push_time": "2026-12-20T08:00:00Z",
					"tags":      []map[string]any{{"name": "2.6-cu124"}},
					"annotations": map[string]any{
						"image.scclabs.dev/display-name": "PyTorch 2.6 CUDA 12.4",
						"image.scclabs.dev/category":     "train",
						"image.scclabs.dev/framework":    "pytorch",
						"image.scclabs.dev/cuda":         "12.4",
						"image.scclabs.dev/python":       "3.12",
					},
					"scan_overview": map[string]any{
						"application/vnd.security.vulnerability.report; version=1.1": map[string]any{
							"scan_status": "Success",
							"summary": map[string]any{
								"total":   2,
								"summary": map[string]any{"Low": 2},
							},
						},
					},
				},
			},
			"team-a/sft-runner": {
				{
					"digest":    "sha256:2222222222222222222222222222222222222222222222222222222222222222",
					"size":      int64(2147483648),
					"push_time": "2026-12-24T10:00:00Z",
					"tags":      []map[string]any{{"name": "v1"}},
				},
			},
		},
		robots: make(map[int64]simHarborRobot),
	}
	srv := httptest.NewServer(http.HandlerFunc(h.serveHTTP))
	h.Server = srv
	t.Cleanup(srv.Close)
	return h
}

func (h *simHarborServer) setForceStatus(code int) {
	h.mu.Lock()
	h.forceStatus = code
	h.mu.Unlock()
}

func (h *simHarborServer) robotCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.robots)
}

func (h *simHarborServer) serveHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.forceStatus > 0 {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(h.forceStatus)
		_, _ = io.WriteString(w, `{"errors":[{"code":"INTERNAL_ERROR","message":"harbor unavailable"}]}`)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	p := strings.TrimPrefix(r.URL.Path, "/api/v2.0")

	switch {
	case strings.HasPrefix(p, "/projects/") && !strings.Contains(strings.TrimPrefix(p, "/projects/"), "/"):
		proj := strings.TrimPrefix(p, "/projects/")
		id, ok := h.projects[proj]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errors":[{"code":"NOT_FOUND","message":"project not found"}]}`)
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"project_id": id, "name": proj})

	case p == "/quotas":
		refID := r.URL.Query().Get("reference_id")
		var projName string
		for name, id := range h.projects {
			if strconv.FormatInt(id, 10) == refID {
				projName = name
				break
			}
		}
		if projName == "" {
			_ = json.NewEncoder(w).Encode([]any{})
			return
		}
		_ = json.NewEncoder(w).Encode([]map[string]any{
			{
				"hard": map[string]any{"storage": int64(107374182400), "count": int64(500)},
				"used": map[string]any{"storage": int64(2147483648), "count": int64(len(h.artifacts[projName+"/sft-runner"]))},
			},
		})

	case strings.HasPrefix(p, "/projects/") && strings.HasSuffix(p, "/repositories"):
		proj := strings.TrimSuffix(strings.TrimPrefix(p, "/projects/"), "/repositories")
		var list []map[string]any
		prefix := proj + "/"
		for fullRepo, arts := range h.artifacts {
			if strings.HasPrefix(fullRepo, prefix) && len(arts) > 0 {
				list = append(list, map[string]any{
					"name":           fullRepo,
					"artifact_count": len(arts),
					"pull_count":     7,
					"update_time":    "2026-12-24T10:00:00Z",
				})
			}
		}
		w.Header().Set("X-Total-Count", strconv.Itoa(len(list)))
		_ = json.NewEncoder(w).Encode(list)

	case strings.HasPrefix(p, "/projects/") && strings.Contains(p, "/repositories/") && strings.Contains(p, "/artifacts"):
		rest := strings.TrimPrefix(p, "/projects/")
		proj, afterProj, _ := strings.Cut(rest, "/repositories/")
		repoEnc, tail, foundArtifacts := strings.Cut(afterProj, "/artifacts")
		if !foundArtifacts {
			http.NotFound(w, r)
			return
		}
		repoName := strings.ReplaceAll(repoEnc, "%252F", "/")
		repoName = strings.ReplaceAll(repoName, "%2F", "/")
		key := proj + "/" + repoName
		arts := h.artifacts[key]

		if tail == "" || tail == "/" {
			w.Header().Set("X-Total-Count", strconv.Itoa(len(arts)))
			_ = json.NewEncoder(w).Encode(arts)
			return
		}
		ref := strings.TrimPrefix(tail, "/")
		foundIdx := -1
		for i, a := range arts {
			if a["digest"] == ref {
				foundIdx = i
				break
			}
			if tags, ok := a["tags"].([]map[string]any); ok {
				for _, tg := range tags {
					if tg["name"] == ref {
						foundIdx = i
						break
					}
				}
			}
		}
		if foundIdx < 0 {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errors":[{"code":"NOT_FOUND","message":"artifact not found"}]}`)
			return
		}
		if r.Method == http.MethodDelete {
			h.artifacts[key] = append(arts[:foundIdx], arts[foundIdx+1:]...)
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(arts[foundIdx])

	case p == "/robots" && r.Method == http.MethodGet:
		var out []simHarborRobot
		q := r.URL.Query().Get("q")
		var wantProjID string
		for _, part := range strings.Split(q, ",") {
			if after, ok := strings.CutPrefix(part, "ProjectID="); ok {
				wantProjID = after
			}
		}
		for _, rb := range h.robots {
			if wantProjID != "" {
				var projName string
				for n, id := range h.projects {
					if strconv.FormatInt(id, 10) == wantProjID {
						projName = n
						break
					}
				}
				if len(rb.Permissions) == 0 || rb.Permissions[0]["namespace"] != projName {
					continue
				}
			}
			out = append(out, rb)
		}
		_ = json.NewEncoder(w).Encode(out)

	case p == "/robots" && r.Method == http.MethodPost:
		raw, _ := io.ReadAll(r.Body)
		var req struct {
			Name        string           `json:"name"`
			Description string           `json:"description"`
			Duration    int              `json:"duration"`
			Level       string           `json:"level"`
			Permissions []map[string]any `json:"permissions"`
		}
		_ = json.Unmarshal(raw, &req)
		for _, existing := range h.robots {
			if existing.Name == "robot$"+req.Name {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"errors":[{"code":"CONFLICT","message":"robot already exists"}]}`)
				return
			}
		}
		h.robotSeq++
		rb := simHarborRobot{
			ID:          h.robotSeq,
			Name:        "robot$" + req.Name,
			Description: req.Description,
			Duration:    req.Duration,
			Level:       req.Level,
			CreationAt:  time.Now().UTC().Format(time.RFC3339),
			ExpiresAt:   time.Now().Add(time.Duration(req.Duration) * 24 * time.Hour).Unix(),
			Permissions: req.Permissions,
		}
		h.robots[rb.ID] = rb
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":            rb.ID,
			"name":          rb.Name,
			"secret":        "harbor_robot_secret_" + strconv.FormatInt(rb.ID, 10),
			"creation_time": rb.CreationAt,
			"expires_at":    rb.ExpiresAt,
		})

	case strings.HasPrefix(p, "/robots/"):
		idStr := strings.TrimPrefix(p, "/robots/")
		id, err := strconv.ParseInt(idStr, 10, 64)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		rb, ok := h.robots[id]
		if !ok {
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"errors":[{"code":"NOT_FOUND","message":"robot not found"}]}`)
			return
		}
		if r.Method == http.MethodDelete {
			delete(h.robots, id)
			w.WriteHeader(http.StatusOK)
			return
		}
		_ = json.NewEncoder(w).Encode(rb)

	default:
		http.NotFound(w, r)
	}
}
