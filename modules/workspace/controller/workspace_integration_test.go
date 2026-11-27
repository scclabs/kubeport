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
	"fmt"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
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
// workspace provisioning: one Workspace object yields a namespace, an
// authorized_keys secret (from SSHKey CRs in that namespace) and a status phase.
func TestWorkspaceMaterializesTenant(t *testing.T) {
	env := testenv.Start(t)
	startManager(t, env)
	ctx := context.Background()

	const testPubKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "ACME",
			Quota:       workspacev1alpha1.WorkspaceQuota{MaxPods: 4},
		},
	}
	if err := env.Client.Create(ctx, ws); err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	eventually(t, 30*time.Second, func() error {
		var ns corev1.Namespace
		return env.Client.Get(ctx, types.NamespacedName{Name: wellknown.WorkspaceNamespace("acme")}, &ns)
	})

	sk := &workspacev1alpha1.SSHKey{
		ObjectMeta: metav1.ObjectMeta{Name: "zhangsan-key", Namespace: "acme"},
		Spec: workspacev1alpha1.SSHKeySpec{
			Owner:     "zhangsan",
			PublicKey: testPubKey + " owner-key",
		},
	}
	if err := env.Client.Create(ctx, sk); err != nil {
		t.Fatalf("create sshkey: %v", err)
	}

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

type keysError struct{ got string }
type phaseError struct{ got string }
type namespaceError struct{ got string }
type stillExists struct{}

func (e *keysError) Error() string      { return "unexpected authorized_keys: " + e.got }
func (e *phaseError) Error() string     { return "phase = " + e.got }
func (e *namespaceError) Error() string { return "namespace = " + e.got }
func (e *stillExists) Error() string    { return "namespace still exists" }

type statusError struct{ msg string }

func (e *statusError) Error() string { return e.msg }

func ptr[T any](v T) *T { return &v }

// TestTidalResourcePoolLifecycleEnvtest verifies Tidal ResourcePool CRD schema
// validation, warming taint clearance, drain transition with PoolDrained condition,
// and Offline phase convergence against a real kube-apiserver.
func TestTidalResourcePoolLifecycleEnvtest(t *testing.T) {
	env := testenv.Start(t)
	startManager(t, env)
	ctx := context.Background()

	node := &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{
			Name: "tidal-envtest-node-1",
			Labels: map[string]string{
				wellknown.LabelNodePool:      "tidal-envtest",
				wellknown.LabelNodeLifecycle: wellknown.NodeLifecycleTidal,
				"nvidia.com/gpu.product":     "NVIDIA-H800",
				"kubeport.scclabs.dev/rdma":  "true",
			},
		},
		Spec: corev1.NodeSpec{
			Taints: []corev1.Taint{
				{Key: wellknown.TaintTidalPool, Value: "tidal-envtest", Effect: corev1.TaintEffectNoSchedule},
				{Key: wellknown.TaintNodeWarming, Value: "true", Effect: corev1.TaintEffectNoSchedule},
			},
		},
	}
	if err := env.Client.Create(ctx, node); err != nil {
		t.Fatalf("create tidal node: %v", err)
	}
	node.Status = corev1.NodeStatus{
		Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
		Capacity: corev1.ResourceList{
			corev1.ResourceCPU:                    resource.MustParse("64"),
			corev1.ResourceMemory:                 resource.MustParse("512Gi"),
			corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
		},
		Allocatable: corev1.ResourceList{
			corev1.ResourceCPU:                    resource.MustParse("64"),
			corev1.ResourceMemory:                 resource.MustParse("512Gi"),
			corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
		},
	}
	if err := env.Client.Status().Update(ctx, node); err != nil {
		t.Fatalf("update tidal node status: %v", err)
	}

	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{Name: "tidal-envtest"},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			DisplayName:  "Envtest Tidal H800",
			BillingMode:  wellknown.BillingElastic,
			RDMAEnabled:  true,
			NodeSelector: map[string]string{wellknown.LabelNodePool: "tidal-envtest"},
			Availability: &workspacev1alpha1.ResourcePoolAvailabilitySpec{
				Kind:         workspacev1alpha1.ResourcePoolAvailabilityTidal,
				DesiredState: workspacev1alpha1.ResourcePoolDesiredOnline,
			},
		},
	}
	if err := env.Client.Create(ctx, pool); err != nil {
		t.Fatalf("create tidal pool: %v", err)
	}

	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.ResourcePool
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "tidal-envtest"}, &got); err != nil {
			return err
		}
		if got.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateOnline || got.Status.SchedulableGPU != 8 {
			return &statusError{msg: "pool not online with 8 schedulable GPUs yet"}
		}
		if !meta.IsStatusConditionTrue(got.Status.Conditions, "TidalWindowOpen") {
			return &statusError{msg: "TidalWindowOpen not True"}
		}
		return nil
	})

	// Switch desiredState to Drain and verify PoolDrained=True and draining taint applied.
	var live workspacev1alpha1.ResourcePool
	if err := env.Client.Get(ctx, types.NamespacedName{Name: "tidal-envtest"}, &live); err != nil {
		t.Fatal(err)
	}
	live.Spec.Availability.DesiredState = workspacev1alpha1.ResourcePoolDesiredDrain
	if err := env.Client.Update(ctx, &live); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.ResourcePool
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "tidal-envtest"}, &got); err != nil {
			return err
		}
		if got.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateDrained ||
			!meta.IsStatusConditionTrue(got.Status.Conditions, "PoolDrained") {
			return &statusError{msg: "pool not drained yet"}
		}
		var n corev1.Node
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "tidal-envtest-node-1"}, &n); err != nil {
			return err
		}
		for _, taint := range n.Spec.Taints {
			if taint.Key == wellknown.TaintTidalDraining {
				return nil
			}
		}
		return &statusError{msg: "draining taint not yet applied on node"}
	})

	// Delete the node -> pool transitions to Phase=Offline without Degraded/Pending alarm.
	if err := env.Client.Delete(ctx, node); err != nil {
		t.Fatal(err)
	}
	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.ResourcePool
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "tidal-envtest"}, &got); err != nil {
			return err
		}
		if got.Status.Phase != wellknown.PhaseOffline || got.Status.AvailabilityState != workspacev1alpha1.ResourcePoolAvailabilityStateOffline {
			return &statusError{msg: "pool phase/state not Offline yet: " + got.Status.Phase}
		}
		return nil
	})
}

// TestComputeCohortAndManagedQueuesIntegration verifies ComputeCohort N+1 capacity
// accounting and WorkspaceReconciler automatic managed queue creation in envtest.
func TestComputeCohortAndManagedQueuesIntegration(t *testing.T) {
	env := testenv.Start(t)
	startManager(t, env)
	ctx := context.Background()

	cohort := &workspacev1alpha1.ComputeCohort{
		ObjectMeta: metav1.ObjectMeta{Name: wellknown.DefaultComputeCohort},
		Spec: workspacev1alpha1.ComputeCohortSpec{
			DisplayName:      "Root GPU Pool",
			HotSpareDefaults: &workspacev1alpha1.ComputeCohortHotSpareSpec{DefaultNodes: 1},
		},
	}
	if err := env.Client.Create(ctx, cohort); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"cohort-n1", "cohort-n2", "cohort-n3"} {
		n := &corev1.Node{
			ObjectMeta: metav1.ObjectMeta{
				Name: name,
				Labels: map[string]string{
					wellknown.LabelGPUModel:             "h800",
					wellknown.LabelNetworkRDMA:          "true",
					wellknown.LabelCapacityProvisioning: wellknown.ProvisioningOnDemand,
				},
			},
		}
		if err := env.Client.Create(ctx, n); err != nil {
			t.Fatal(err)
		}
		n.Status = corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                    resource.MustParse("64"),
				corev1.ResourceMemory:                 resource.MustParse("512Gi"),
				corev1.ResourceName("nvidia.com/gpu"): resource.MustParse("8"),
			},
		}
		if err := env.Client.Status().Update(ctx, n); err != nil {
			t.Fatal(err)
		}
	}

	borrow := int32(16)
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "cohort-ws"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "Cohort Workspace",
			ComputeQuotas: []workspacev1alpha1.WorkspaceComputeQuota{
				{GPUModel: "h800", RDMA: true, GuaranteedGPUs: 8, BorrowLimitGPUs: &borrow},
			},
		},
	}
	if err := env.Client.Create(ctx, ws); err != nil {
		t.Fatal(err)
	}

	eventually(t, 30*time.Second, func() error {
		var got workspacev1alpha1.ComputeCohort
		if err := env.Client.Get(ctx, types.NamespacedName{Name: wellknown.DefaultComputeCohort}, &got); err != nil {
			return err
		}
		if got.Status.Phase != "Ready" || len(got.Status.Flavors) == 0 {
			return &statusError{msg: fmt.Sprintf("cohort status not ready yet: %+v", got.Status)}
		}
		var foundH800 bool
		for _, fl := range got.Status.Flavors {
			if fl.Flavor == "h800-rdma-ondemand" {
				foundH800 = true
				// 24 GPUs across 3 nodes - 8 hot-spare = 16 usable; 8 guaranteed -> 8 additional sellable / elastic.
				if fl.SellableGuaranteeGPUs != 8 || fl.EffectiveCohortGPUs != 8 {
					return &statusError{msg: fmt.Sprintf("unexpected h800-rdma-ondemand accounting: %+v", fl)}
				}
			}
		}
		if !foundH800 {
			return &statusError{msg: "h800-rdma-ondemand flavor missing in status"}
		}
		var qOD, qSpot workspacev1alpha1.Queue
		if err := env.Client.Get(ctx, types.NamespacedName{Namespace: "cohort-ws", Name: wellknown.QueueOnDemand}, &qOD); err != nil {
			return err
		}
		if err := env.Client.Get(ctx, types.NamespacedName{Namespace: "cohort-ws", Name: wellknown.QueueSpot}, &qSpot); err != nil {
			return err
		}
		var gotWS workspacev1alpha1.Workspace
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "cohort-ws"}, &gotWS); err != nil {
			return err
		}
		if gotWS.Status.EffectiveCohort != wellknown.DefaultComputeCohort {
			return &statusError{msg: fmt.Sprintf("workspace EffectiveCohort = %q", gotWS.Status.EffectiveCohort)}
		}
		if len(gotWS.Status.ManagedQueues) != 2 || gotWS.Status.ManagedQueues[0].State == "" {
			return &statusError{msg: fmt.Sprintf("workspace ManagedQueues status not populated: %+v", gotWS.Status.ManagedQueues)}
		}
		var nsObj corev1.Namespace
		if err := env.Client.Get(ctx, types.NamespacedName{Name: "cohort-ws"}, &nsObj); err != nil {
			return err
		}
		if nsObj.Labels[wellknown.LabelCohort] != wellknown.DefaultComputeCohort {
			return &statusError{msg: fmt.Sprintf("workspace namespace missing cohort label: %v", nsObj.Labels)}
		}
		return nil
	})
}
