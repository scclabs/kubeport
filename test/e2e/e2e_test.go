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

//go:build e2e

// Package e2e asserts on a cluster that is already running the release
// artifacts, from the outside, the way an operator would.
//
// The split with the other two tiers is deliberate:
//
//	unit        the reconciler logic, no API object store
//	integration envtest: reconciler + real apiserver + the chart's CRDs, but
//	            an admin identity that bypasses RBAC
//	e2e         chart + image + RBAC + CRDs on a real kubelet
//
// That last row is the one no other tier covers: envtest's kubeconfig is
// cluster-admin, so a missing rule in the chart's ClusterRole is invisible
// there — and a missing rule is exactly what makes Workspace sit in Pending on
// a real cluster. The assertions below read status fields and objects, never
// logs.
//
// Chart installation belongs to the driver, hack/e2e/run.sh, because it needs
// docker, kind and helm. Once a cluster exists:
//
//	KP_E2E_KUBECONFIG=$HOME/.kube/config go test -tags=e2e ./test/e2e -v
//
// On the operator's own dev machine the cluster should be a vcluster on the
// existing dev cluster rather than a local kind, and any external Ingress
// there uses port 7443. hack/e2e/run.sh documents both paths.
package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"sigs.k8s.io/controller-runtime/pkg/client"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	imagev1alpha1 "github.com/scclabs/kubeport/apis/image/v1alpha1"
	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	trainv1alpha1 "github.com/scclabs/kubeport/apis/train/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// Names fixed by test/e2e/manifests/fixtures.yaml. Constants rather than a
// parsed copy of the fixture: if the two drift, the test fails instead of the
// fixture and the assertion agreeing on the same typo.
const (
	fixtureWorkspace    = "e2e"
	fixtureDevBox       = "e2e-box"
	fixtureImageBuild   = "e2e-snapshot"
	fixtureTrainJob     = "e2e-train"
	fixtureInferService = "e2e-serve"
	tenantQuotaName     = "kp-tenant-quota"
	tenantOwnerRoleName = "kp-owner"
)

// fixtureSnapshotImage is what the snapshot is told to push.
//
// The host comes from the driver, which owns the registry's namespace: spelled
// out here, the constant drifted from the release namespace the registry is
// actually deployed into, and the fixture then pointed at a namespace with no
// such Service. The fallback is the driver's default, so a hand-run test
// against a default install still asserts something real.
var fixtureSnapshotImage = func() string {
	host := os.Getenv("KP_E2E_REGISTRY_HOST")
	if host == "" {
		host = "kp-registry.kubeport-system.svc:5000"
	}
	return host + "/e2e/snapshot:1"
}()

// defaultBudget bounds the whole test. The CI job has its own job-level
// timeout; this one exists so a hung poll fails naming the assertion and the
// last observed state, rather than being SIGKILLed with no output.
var defaultBudget = 8 * time.Minute

func TestWorkspaceAndDevBoxReconcile(t *testing.T) {
	cfg := kubeconfig(t)
	c := newClient(t, cfg)

	budget := defaultBudget
	if v := os.Getenv("KP_E2E_BUDGET"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil {
			t.Fatalf("KP_E2E_BUDGET=%q: %v", v, err)
		}
		budget = d
	}
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()

	ns := wellknown.WorkspaceNamespace(fixtureWorkspace)

	// 1. The Workspace reaches Running. status.phase is the one field kpctl,
	// the console and an agent read; the conditions are only consulted to say
	// which step failed.
	t.Logf("waiting for Workspace/%s to reach %s", fixtureWorkspace, wellknown.PhaseRunning)
	waitFor(t, ctx, "Workspace phase", func(ctx context.Context) (bool, error) {
		var ws workspacev1alpha1.Workspace
		if err := c.Get(ctx, client.ObjectKey{Name: fixtureWorkspace}, &ws); err != nil {
			return false, err
		}
		// ObservedGeneration lagging means the status is from before the spec
		// that is in the cluster now; do not trust a stale Running.
		if ws.Status.ObservedGeneration != ws.Generation {
			return false, fmt.Errorf("observedGeneration %d behind generation %d; %s",
				ws.Status.ObservedGeneration, ws.Generation, describeConditions(ws.Status.Conditions))
		}
		if ws.Status.Phase != wellknown.PhaseRunning {
			return false, fmt.Errorf("phase=%s; %s", ws.Status.Phase, describeConditions(ws.Status.Conditions))
		}
		return true, nil
	})

	// 2. The tenant exists and is bound to the workspace.
	var tenantNS corev1.Namespace
	if err := c.Get(ctx, client.ObjectKey{Name: ns}, &tenantNS); err != nil {
		t.Fatalf("namespace %s: %v", ns, err)
	}
	if got := tenantNS.Labels[wellknown.LabelWorkspace]; got != fixtureWorkspace {
		t.Fatalf("namespace %s has %s=%q, want %q", ns, wellknown.LabelWorkspace, got, fixtureWorkspace)
	}

	// 3. Every tenancy object the reconciler promises, asserted individually
	// so a change that keeps phase=Runnning while dropping one is still
	// caught. These are the objects the chart's ClusterRole must permit
	// writing — the check envtest structurally cannot make.
	var keys corev1.Secret
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: wellknown.DevBoxAuthorizedKeysSecret}, &keys); err != nil {
		t.Fatalf("authorized-keys secret: %v", err)
	}
	var quota corev1.ResourceQuota
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: tenantQuotaName}, &quota); err != nil {
		t.Fatalf("tenant resourcequota: %v", err)
	}
	if pods := quota.Spec.Hard.Pods(); pods.IsZero() {
		t.Fatalf("tenant resourcequota has no pod cap: %v", quota.Spec.Hard)
	}
	var binding rbacv1.RoleBinding
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: tenantOwnerRoleName}, &binding); err != nil {
		t.Fatalf("owner rolebinding: %v", err)
	}
	// The subject is the member name verbatim, and a member is "{user}@{tenant}":
	// that is the string kp-apiserver impersonates, so any other spelling binds a
	// user no request ever carries.
	if len(binding.Subjects) != 1 || binding.Subjects[0].Name != "e2e-user@e2e" {
		t.Fatalf("owner rolebinding subjects = %v, want exactly e2e-user@e2e", binding.Subjects)
	}

	// 4. Workload: a DevBox reaches Running, which means the operator created
	// the pod, the PVC bound, the pod scheduled on a real kubelet and its
	// readiness gate passed.
	t.Logf("waiting for DevBox/%s to reach %s", fixtureDevBox, wellknown.PhaseRunning)
	waitFor(t, ctx, "DevBox phase", func(ctx context.Context) (bool, error) {
		var db devboxv1alpha1.DevBox
		// DevBox is namespaced and lives in the tenant namespace. A bare
		// ObjectKey here would fail client-side with "an empty namespace may
		// not be set when a resource name is provided" and never issue a
		// request — which looks like the reconciler misbehaving, not the test.
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureDevBox}, &db); err != nil {
			return false, err
		}
		if db.Status.Phase == wellknown.PhaseFailed {
			// Failed is terminal; waiting out the budget only delays the report.
			return false, fmt.Errorf("DevBox is Failed: %s", describeConditions(db.Status.Conditions))
		}
		if db.Status.Phase != wellknown.PhaseRunning {
			return false, fmt.Errorf("phase=%s; %s", db.Status.Phase, describeConditions(db.Status.Conditions))
		}
		return true, nil
	})

	var db devboxv1alpha1.DevBox
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureDevBox}, &db); err != nil {
		t.Fatalf("get devbox %s/%s: %v", ns, fixtureDevBox, err)
	}
	if db.Status.PodName == "" {
		t.Fatal("DevBox reports Running but status.podName is empty")
	}
	var pod corev1.Pod
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: db.Status.PodName}, &pod); err != nil {
		t.Fatalf("devbox pod %s/%s: %v", ns, db.Status.PodName, err)
	}
	if pod.DeletionTimestamp != nil {
		t.Fatalf("devbox pod %s/%s is terminating", ns, pod.Name)
	}
	if !podReady(&pod) {
		t.Fatalf("devbox pod %s/%s: %s", ns, pod.Name, describePodConditions(pod.Status.Conditions))
	}

	// 5. The export leg: the running box becomes an image. A snapshot is the
	// only mode whose source is another module's object, so this is where the
	// claim naming contract (wellknown.DevBoxSystemDiskClaim) and the helper's
	// registry access are both proven on a real kubelet.
	t.Logf("waiting for ImageBuild/%s to reach %s", fixtureImageBuild, wellknown.PhaseSucceeded)
	waitFor(t, ctx, "ImageBuild phase", func(ctx context.Context) (bool, error) {
		var ib imagev1alpha1.ImageBuild
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureImageBuild}, &ib); err != nil {
			return false, err
		}
		if ib.Status.Phase == wellknown.PhaseFailed {
			return false, fmt.Errorf("ImageBuild is Failed: %s", describeConditions(ib.Status.Conditions))
		}
		if ib.Status.Phase != wellknown.PhaseSucceeded {
			return false, fmt.Errorf("phase=%s; %s", ib.Status.Phase, describeConditions(ib.Status.Conditions))
		}
		if ib.Status.Digest == "" {
			return false, fmt.Errorf("succeeded without a digest, so nothing was pushed")
		}
		return true, nil
	})
	var ib imagev1alpha1.ImageBuild
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureImageBuild}, &ib); err != nil {
		t.Fatalf("get imagebuild %s: %v", fixtureImageBuild, err)
	}
	if ib.Status.Image != fixtureSnapshotImage {
		t.Fatalf("ImageBuild reports image %q, want %q", ib.Status.Image, fixtureSnapshotImage)
	}

	// 6. Train: the same operator build turns an image reference into workers
	// and a master address, and reports Succeeded only once the workers' own
	// exit is observed.
	t.Logf("waiting for TrainJob/%s to reach %s", fixtureTrainJob, wellknown.PhaseSucceeded)
	waitFor(t, ctx, "TrainJob phase", func(ctx context.Context) (bool, error) {
		var tj trainv1alpha1.TrainJob
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureTrainJob}, &tj); err != nil {
			return false, err
		}
		switch tj.Status.Phase {
		case wellknown.PhaseSucceeded:
			return true, nil
		case wellknown.PhaseFailed:
			return false, fmt.Errorf("TrainJob is Failed: %s", describeConditions(tj.Status.Conditions))
		}
		return false, fmt.Errorf("phase=%s activeWorkers=%d; %s",
			tj.Status.Phase, tj.Status.ActiveWorkers, describeConditions(tj.Status.Conditions))
	})
	var tj trainv1alpha1.TrainJob
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureTrainJob}, &tj); err != nil {
		t.Fatalf("get trainjob %s: %v", fixtureTrainJob, err)
	}
	if tj.Status.MasterAddr == "" {
		t.Fatal("TrainJob succeeded but status.masterAddr is empty: the workers never agreed on a rendezvous point")
	}

	// 7. Serve: readyReplicas counts pods whose HTTP probe passed, so this is
	// an endpoint that answers rather than a pod that exists.
	t.Logf("waiting for InferService/%s to report a ready replica", fixtureInferService)
	waitFor(t, ctx, "InferService ready replicas", func(ctx context.Context) (bool, error) {
		var is inferv1alpha1.InferService
		if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureInferService}, &is); err != nil {
			return false, err
		}
		if is.Status.Phase == wellknown.PhaseFailed {
			return false, fmt.Errorf("InferService is Failed: %s", describeConditions(is.Status.Conditions))
		}
		if is.Status.ReadyReplicas < 1 {
			return false, fmt.Errorf("readyReplicas=%d/%d phase=%s; %s",
				is.Status.ReadyReplicas, is.Status.TotalReplicas, is.Status.Phase, describeConditions(is.Status.Conditions))
		}
		return true, nil
	})
	var is inferv1alpha1.InferService
	if err := c.Get(ctx, client.ObjectKey{Namespace: ns, Name: fixtureInferService}, &is); err != nil {
		t.Fatalf("get inferservice %s: %v", fixtureInferService, err)
	}
	if is.Status.URL == "" {
		t.Fatal("InferService is ready but reports no URL, so nothing could call it")
	}

	// 8. Operator health, last: a Running workload with a crash-looping
	// operator means something the workload assertion could not explain.
	// Deployment readiness is a status field; nothing here reads logs.
	assertDeploymentsReady(t, ctx, c)

	t.Logf("e2e satisfied: workspace=%s namespace=%s devbox=%s pod=%s image=%s train=%s serve=%s",
		fixtureWorkspace, ns, fixtureDevBox, pod.Name, ib.Status.Image, fixtureTrainJob, is.Status.URL)
}

// kubeconfig resolves the cluster under test.
func kubeconfig(t *testing.T) *rest.Config {
	t.Helper()
	path := os.Getenv("KP_E2E_KUBECONFIG")
	if path == "" {
		// The driver always exports it. Falling back to the default kubeconfig
		// is a convenience for a hand-run against a vcluster. If there is no
		// kubeconfig at all, skip rather than fail: `go test -tags=e2e ./...`
		// on a laptop with no cluster should not be an error.
		home, err := os.UserHomeDir()
		if err != nil {
			t.Fatalf("resolve home: %v", err)
		}
		path = filepath.Join(home, ".kube", "config")
	}
	if _, err := os.Stat(path); err != nil {
		t.Skipf("no kubeconfig at %s (set KP_E2E_KUBECONFIG); see hack/e2e/run.sh", path)
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", path)
	if err != nil {
		t.Fatalf("kubeconfig %s: %v", path, err)
	}
	if cfg.Host == "" {
		t.Fatalf("kubeconfig %s has no server", path)
	}
	return cfg
}

func newClient(t *testing.T, cfg *rest.Config) client.Client {
	t.Helper()
	c, err := client.New(cfg, client.Options{Scheme: testenv.Scheme()})
	if err != nil {
		t.Fatalf("build client: %v", err)
	}
	return c
}

// waitFor polls check until it reports ready.
//
// check returns (ready, observed): observed is the state to quote if the poll
// runs out of time, and is reported as the failure rather than swallowed —
// wrapping it in an error and also returning it is what the nilerr linter
// rightly flags.
func waitFor(t *testing.T, ctx context.Context, what string, check func(context.Context) (bool, error)) {
	t.Helper()
	deadline, _ := ctx.Deadline()
	var last error
	for {
		ok, err := check(ctx)
		if err != nil {
			last = err
		}
		if ok {
			return
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("%s: not satisfied before %s; last state: %v", what, deadline.Format(time.RFC3339), last)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("%s: %v; last state: %v", what, ctx.Err(), last)
		case <-time.After(2 * time.Second):
		}
	}
}

// assertDeploymentsReady requires at least one kubeport deployment and every
// one of them to have a ready replica.
func assertDeploymentsReady(t *testing.T, ctx context.Context, c client.Client) {
	t.Helper()
	var deps appsv1.DeploymentList
	if err := c.List(ctx, &deps, client.MatchingLabels{"app.kubernetes.io/name": "kubeport"}); err != nil {
		t.Fatalf("list operator deployments: %v", err)
	}
	if len(deps.Items) == 0 {
		t.Fatal("no kubeport deployments found: the chart did not install the operator")
	}
	var bad []string
	for i := range deps.Items {
		d := &deps.Items[i]
		if d.Status.ReadyReplicas < 1 {
			bad = append(bad, fmt.Sprintf("%s (%d/%d ready)", d.Name, d.Status.ReadyReplicas, d.Status.Replicas))
		}
	}
	if len(bad) > 0 {
		t.Fatalf("operator deployments not ready: %s", strings.Join(bad, ", "))
	}
}

func podReady(pod *corev1.Pod) bool {
	for _, cond := range pod.Status.Conditions {
		if cond.Type == corev1.PodReady {
			return cond.Status == corev1.ConditionTrue
		}
	}
	return false
}

func describeConditions(conds []metav1.Condition) string {
	if len(conds) == 0 {
		return "no conditions"
	}
	parts := make([]string, 0, len(conds))
	for _, c := range conds {
		parts = append(parts, fmt.Sprintf("%s=%s(%s)", c.Type, c.Status, c.Reason))
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}

// describePodConditions is the PodCondition twin of describeConditions: the
// core types predate metav1.Condition and do not unify with it.
func describePodConditions(conds []corev1.PodCondition) string {
	if len(conds) == 0 {
		return "no conditions"
	}
	parts := make([]string, 0, len(conds))
	for _, c := range conds {
		parts = append(parts, fmt.Sprintf("%s=%s(%s)", c.Type, c.Status, c.Reason))
	}
	sort.Strings(parts)
	return strings.Join(parts, " ")
}
