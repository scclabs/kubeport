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

//go:build integration

// These tests boot a real kube-apiserver + etcd through pkg/testenv. They are
// behind a build tag, not merely skipped, because the skip is invisible: a
// plain `go test ./...` would still pay the envtest bootstrap when the assets
// happen to be installed, and CI would report "ok" having run nothing. The tag
// makes the selection explicit — `make test` never sees this file, and
// `make test-integration` is the only thing that does.

package controller_test

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/config"
	metricsserver "sigs.k8s.io/controller-runtime/pkg/metrics/server"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/controller"
	"github.com/scclabs/kubeport/pkg/testenv"
)

// startManager boots the workspace controllers against the envtest control
// plane and returns a stop function.
func startManager(t *testing.T, env *testenv.Env) {
	t.Helper()
	mgr, err := ctrl.NewManager(env.Config, ctrl.Options{
		Scheme:                 testenv.Scheme(),
		Metrics:                metricsserver.Options{BindAddress: "0"},
		HealthProbeBindAddress: "0",
		Controller:             config.Controller{SkipNameValidation: &[]bool{true}[0]},
	})
	if err != nil {
		t.Fatalf("manager: %v", err)
	}
	if err := controller.Register(mgr); err != nil {
		t.Fatalf("register: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- mgr.Start(ctx) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Log("manager did not stop within 10s")
		}
	})
	if !mgr.GetCache().WaitForCacheSync(ctx) {
		t.Fatal("cache did not sync")
	}
}

// eventually polls fn until it stops returning an error or the deadline hits.
func eventually(t *testing.T, timeout time.Duration, fn func() error) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	var last error
	for time.Now().Before(deadline) {
		if last = fn(); last == nil {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("condition not met within %s: %v", timeout, last)
}

// TestWorkspaceMaterializesTenant is the acceptance test for stage 2
// workspace provisioning: one Workspace object yields a namespace, a role
// binding per role, an authorized_keys secret and a status phase.
func TestWorkspaceMaterializesTenant(t *testing.T) {
	env := testenv.Start(t)
	startManager(t, env)
	ctx := context.Background()

	const testPubKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "ACME",
			Members: []workspacev1alpha1.WorkspaceMember{
				{Name: "zhangsan", Role: "owner", SSHPublicKeys: []string{testPubKey + " owner-key"}},
				{Name: "lisi", Role: "member"},
			},
			Quota: workspacev1alpha1.WorkspaceQuota{MaxConcurrentJobs: 4},
		},
	}
	if err := env.Client.Create(ctx, ws); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	eventually(t, 30*time.Second, func() error {
		var ns corev1.Namespace
		return env.Client.Get(ctx, types.NamespacedName{Name: wellknown.WorkspaceNamespace("acme")}, &ns)
	})

	eventually(t, 30*time.Second, func() error {
		var rb rbacv1.RoleBinding
		err := env.Client.Get(ctx, types.NamespacedName{Namespace: "acme", Name: "kp-owner"}, &rb)
		if err != nil {
			return err
		}
		if len(rb.Subjects) != 1 || rb.Subjects[0].Name != "zhangsan" {
			return &subjectError{got: rb.Subjects}
		}
		return nil
	})

	eventually(t, 30*time.Second, func() error {
		var sec corev1.Secret
		err := env.Client.Get(ctx, types.NamespacedName{Namespace: "acme", Name: wellknown.DevBoxAuthorizedKeysSecret}, &sec)
		if err != nil {
			return err
		}
		if string(sec.Data["authorized_keys"]) != testPubKey+"\n" {
			return &keysError{got: string(sec.Data["authorized_keys"])}
		}
		return nil
	})

	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.Workspace
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "acme"}, &got); err != nil {
			return err
		}
		if got.Status.Phase != wellknown.PhaseRunning {
			return &phaseError{got: got.Status.Phase}
		}
		if got.Status.Namespace != "acme" {
			return &namespaceError{got: got.Status.Namespace}
		}
		return nil
	})
}

// TestWorkspaceDeleteRemovesTenantNamespace proves the finalizer cleans up
// rather than leaking a namespace behind a deleted tenant.
func TestWorkspaceDeleteRemovesTenantNamespace(t *testing.T) {
	env := testenv.Start(t)
	startManager(t, env)
	ctx := context.Background()

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "globex"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "Globex"},
	}
	if err := env.Client.Create(ctx, ws); err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	eventually(t, 30*time.Second, func() error {
		var ns corev1.Namespace
		return env.Client.Get(ctx, types.NamespacedName{Name: "globex"}, &ns)
	})

	if err := env.Client.Delete(ctx, ws); err != nil {
		t.Fatalf("delete workspace: %v", err)
	}
	eventually(t, 60*time.Second, func() error {
		var ns corev1.Namespace
		err := env.Client.Get(ctx, types.NamespacedName{Name: "globex"}, &ns)
		if apierrors.IsNotFound(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if ns.Status.Phase == corev1.NamespaceTerminating {
			// envtest runs no namespace controller, so a finally-deleted
			// namespace lingers in Terminating; that is the correct end state.
			return nil
		}
		return &stillExists{}
	})
}

// TestInstanceTypeValidation records an invalid flavor without failing the loop.
func TestInstanceTypeValidation(t *testing.T) {
	env := testenv.Start(t)
	startManager(t, env)
	ctx := context.Background()

	it := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "4c8g"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 4, Memory: "8Gi"},
	}
	if err := env.Client.Create(ctx, it); err != nil {
		t.Fatalf("create instancetype: %v", err)
	}
	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.InstanceType
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "4c8g"}, &got); err != nil {
			return err
		}
		if got.Status.Phase != "Ready" {
			return &phaseError{got: got.Status.Phase}
		}
		return nil
	})

	// cpu=0 is rejected by the CRD schema at admission; that is the first line
	// of defence and needs no controller.
	rejected := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "zero-cpu"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 0, Memory: "8Gi"},
	}
	if err := env.Client.Create(ctx, rejected); err == nil {
		t.Fatal("a flavor with cpu=0 must be rejected by the CRD schema")
	}

	// A flavor that passes the schema but cannot be converted (unparseable
	// memory, GPU without a type) is caught by the validator instead.
	bad := &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "broken"},
		Spec:       workspacev1alpha1.InstanceTypeSpec{CPU: 8, Memory: "not-a-quantity", GPU: ptr(int32(8))},
	}
	if err := env.Client.Create(ctx, bad); err != nil {
		t.Fatalf("create invalid instancetype: %v", err)
	}
	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.InstanceType
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "broken"}, &got); err != nil {
			return err
		}
		if got.Status.Phase != "Invalid" {
			return &phaseError{got: got.Status.Phase}
		}
		return nil
	})
}

type subjectError struct{ got []rbacv1.Subject }
type keysError struct{ got string }
type phaseError struct{ got string }
type namespaceError struct{ got string }
type stillExists struct{}

func (e *subjectError) Error() string   { return "unexpected subjects: " + subjectNames(e.got) }
func (e *keysError) Error() string      { return "unexpected authorized_keys: " + e.got }
func (e *phaseError) Error() string     { return "phase = " + e.got }
func (e *namespaceError) Error() string { return "namespace = " + e.got }
func (e *stillExists) Error() string    { return "namespace still exists" }

func subjectNames(subjects []rbacv1.Subject) string {
	out := ""
	for _, s := range subjects {
		out += s.Name + " "
	}
	return out
}

func ptr[T any](v T) *T { return &v }
