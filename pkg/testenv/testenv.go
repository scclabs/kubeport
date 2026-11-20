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

// Package testenv is the shared envtest harness the whole monorepo uses.
//
// It boots a real kube-apiserver + etcd, installs every *.scclabs.dev CRD from
// charts/kp-cluster/crds so contract tests run against the exact
// manifests that ship, and returns a configured controller-runtime client.
package testenv

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"testing"
	"time"

	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/config"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
	"sigs.k8s.io/controller-runtime/pkg/log/zap"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	apis "github.com/scclabs/kubeport/apis/scheme"
)

// Env is a running control plane plus its client.
type Env struct {
	Config *rest.Config
	Client client.Client
	// CRDDirectory is the directory whose CRDs were installed.
	CRDDirectory string

	env *envtest.Environment
}

// Start boots envtest, installs every platform CRD and returns the harness.
//
// Binary discovery follows envtest: KUBEBUILDER_ASSETS, or a setup-envtest
// download consulted by `make test-integration`. The CRD directory defaults
// to charts/kp-cluster/crds relative to the repository root and can be
// overridden with KP_TESTENV_CRDS.
func Start(t testing.TB) *Env {
	t.Helper()

	dir := os.Getenv("KP_TESTENV_CRDS")
	if dir == "" {
		dir = filepath.Join(RepoRoot(t), "charts", "kp-cluster", "crds")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("testenv: CRD directory %s: %v (run `make manifests` first)", dir, err)
	}

	// Without the API-server binaries envtest cannot run; skip rather than
	// fail so `go test ./...` stays usable on a laptop before `make tools` and
	// `make test-integration` have fetched them.
	if os.Getenv("KUBEBUILDER_ASSETS") == "" {
		if _, err := os.Stat("/usr/local/kubebuilder/bin/etcd"); err != nil {
			t.Skip("testenv: set KUBEBUILDER_ASSETS (run `make test-integration`) to run control-plane tests")
		}
	}

	env := &envtest.Environment{
		CRDDirectoryPaths:     []string{dir},
		ErrorIfCRDPathMissing: true,
		Scheme:                Scheme(),
	}

	cfg, err := env.Start()
	if err != nil {
		t.Fatalf("testenv: start control plane: %v", err)
	}

	c, err := client.New(cfg, client.Options{Scheme: env.Scheme})
	if err != nil {
		t.Fatalf("testenv: build client: %v", err)
	}

	e := &Env{Config: cfg, Client: c, CRDDirectory: dir, env: env}
	t.Cleanup(e.Stop)
	return e
}

// Stop tears the control plane down.
func (e *Env) Stop() {
	if e.env == nil {
		return
	}
	if err := e.env.Stop(); err != nil {
		// Cleanup cannot fail a test; surface through the process log only.
		_, _ = os.Stderr.WriteString("testenv: stop: " + err.Error() + "\n")
	}
}

// Scheme is the scheme containing client-go types plus every kubeport group.
func Scheme() *runtime.Scheme {
	s := runtime.NewScheme()
	if err := clientgoscheme.AddToScheme(s); err != nil {
		panic(err)
	}
	if err := apis.AddToScheme(s); err != nil {
		panic(err)
	}
	return s
}

// Manager boots a controller-runtime manager against the envtest control
// plane, registers the given controllers and returns once the cache has synced.
//
// It exists because every module's integration test needs the same six
// manager options and the same shutdown ordering, and a copy per module is how
// one of them ends up with a metrics server fighting another test for a port.
// The manager stops with the test.
func Manager(t testing.TB, env *Env, register func(ctrl.Manager) error) ctrl.Manager {
	t.Helper()
	// controller-runtime drops every reconcile error when no logger is set, so
	// a controller that is panicking or failing looks exactly like one that is
	// slow, and the test reports a timeout with nothing behind it.
	ctrl.SetLogger(zap.New(zap.UseDevMode(true), zap.WriteTo(os.Stderr)))
	mgr, err := ctrl.NewManager(env.Config, ctrl.Options{
		Scheme:                 Scheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: &[]bool{true}[0]},
	})
	if err != nil {
		t.Fatalf("testenv: manager: %v", err)
	}
	if err := register(mgr); err != nil {
		t.Fatalf("testenv: register controllers: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Log("testenv: manager did not stop within 10s")
		}
	})
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("testenv: cache did not sync")
	}
	return mgr
}

// WaitFor polls condition until it holds or the timeout elapses.
func WaitFor(ctx context.Context, t testing.TB, timeout time.Duration, condition func(context.Context) (bool, error)) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		ok, err := condition(ctx)
		if err != nil {
			t.Fatalf("testenv: wait: %v", err)
		}
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatalf("testenv: wait: %v", ctx.Err())
		case <-time.After(100 * time.Millisecond):
		}
	}
	t.Fatalf("testenv: condition not met within %s", timeout)
}

// GroupVersion returns the group version of a resource kind for REST mapping.
func GroupVersion(group, version string) schema.GroupVersion {
	return schema.GroupVersion{Group: group, Version: version}
}

// RepoRoot walks up from the caller's file until it finds go.mod.
func RepoRoot(t testing.TB) string {
	t.Helper()
	_, file, _, ok := goruntime.Caller(0)
	if !ok {
		t.Fatal("testenv: cannot determine caller")
	}
	dir := filepath.Dir(file)
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			t.Fatal("testenv: repository root not found")
		}
		dir = parent
	}
}
