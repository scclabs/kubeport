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

package controller

import (
	"context"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/pkg/kubeutil"
	"github.com/scclabs/kubeport/pkg/poolorder"
)

func billingTestClient(t *testing.T, objs ...client.Object) client.Client {
	t.Helper()
	return fake.NewClientBuilder().
		WithScheme(workspaceTestScheme(t)).
		WithStatusSubresource(&workspacev1alpha1.WorkspaceWallet{}).
		WithStatusSubresource(&workspacev1alpha1.ResourcePoolOrder{}).
		WithObjects(objs...).
		Build()
}

// testWorkspaceName is the one workspace every billing test uses.
const testWorkspaceName = "team-a"

func testWorkspace() *workspacev1alpha1.Workspace {
	return &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: testWorkspaceName},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: testWorkspaceName},
	}
}

func testFlavor() *workspacev1alpha1.InstanceType {
	return &workspacev1alpha1.InstanceType{
		ObjectMeta: metav1.ObjectMeta{Name: "gpu-h100-8x"},
		Spec: workspacev1alpha1.InstanceTypeSpec{
			CPU:            64,
			Memory:         "512Gi",
			GPU:            ptr.To[int32](8),
			GPUType:        "NVIDIA H100 80GB",
			IsResourceSpec: true,
			ReferencePrice: &workspacev1alpha1.InstanceTypeReferencePrice{
				Metric:    "gpu-hour",
				UnitPrice: "1.00",
				Currency:  "CNY",
			},
		},
	}
}

func sellableNode(name string) *corev1.Node {
	return &corev1.Node{
		ObjectMeta: metav1.ObjectMeta{Name: name, Labels: map[string]string{
			wellknown.LabelAutoPool:  "elastic-h100",
			"nvidia.com/gpu.product": "NVIDIA H100 80GB",
		}},
		Status: corev1.NodeStatus{
			Conditions: []corev1.NodeCondition{{Type: corev1.NodeReady, Status: corev1.ConditionTrue}},
			Allocatable: corev1.ResourceList{
				corev1.ResourceCPU:                           resource.MustParse("64"),
				corev1.ResourceMemory:                        resource.MustParse("512Gi"),
				corev1.ResourceName(kubeutil.ResourceNVIDIA): resource.MustParse("8"),
			},
		},
	}
}

func testOrder(name string) *workspacev1alpha1.ResourcePoolOrder {
	return &workspacev1alpha1.ResourcePoolOrder{
		ObjectMeta: metav1.ObjectMeta{Name: name},
		Spec: workspacev1alpha1.ResourcePoolOrderSpec{
			Workspace:    "team-a",
			InstanceType: "gpu-h100-8x",
			NodeCount:    1,
			DurationDays: 2,
			Payer:        workspacev1alpha1.ResourcePoolOrderPayerWorkspace,
			RequestedBy:  "alice@team-a",
			Quote: workspacev1alpha1.ResourcePoolOrderQuote{
				Currency:     "CNY",
				Metric:       "gpu-hour",
				UnitPrice:    "1.00",
				UnitsPerNode: "8",
				HoursPerDay:  24,
				DurationDays: 2,
				NodeCount:    1,
				TotalPrice:   "384.00",
			},
		},
	}
}

func testWallet(balance string) *workspacev1alpha1.WorkspaceWallet {
	return &workspacev1alpha1.WorkspaceWallet{
		ObjectMeta: metav1.ObjectMeta{
			Name:   testWorkspaceName,
			Labels: map[string]string{wellknown.LabelWorkspace: testWorkspaceName},
		},
		Spec: workspacev1alpha1.WorkspaceWalletSpec{
			Workspace: testWorkspaceName,
			Currency:  "CNY",
			Balance:   balance,
		},
	}
}

func getOrder(t *testing.T, c client.Client, name string) workspacev1alpha1.ResourcePoolOrder {
	t.Helper()
	var out workspacev1alpha1.ResourcePoolOrder
	if err := c.Get(context.Background(), types.NamespacedName{Name: name}, &out); err != nil {
		t.Fatalf("get order %s: %v", name, err)
	}
	return out
}

func getWallet(t *testing.T, c client.Client) workspacev1alpha1.WorkspaceWallet {
	t.Helper()
	var out workspacev1alpha1.WorkspaceWallet
	if err := c.Get(context.Background(), types.NamespacedName{Name: testWorkspaceName}, &out); err != nil {
		t.Fatalf("get wallet %s: %v", testWorkspaceName, err)
	}
	return out
}

func reconciler(c client.Client, now time.Time) *ResourcePoolOrderReconciler {
	return &ResourcePoolOrderReconciler{Client: c, Now: func() time.Time { return now }}
}

func reconcileOrder(t *testing.T, r *ResourcePoolOrderReconciler, name string) ctrl.Result {
	t.Helper()
	res, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: name}})
	if err != nil {
		t.Fatalf("reconcile order: %v", err)
	}
	return res
}

func TestResourcePoolOrderProvisionsDedicatedPool(t *testing.T) {
	ctx := context.Background()
	ws := testWorkspace()
	it := testFlavor()
	node := sellableNode("worker-a")
	order := testOrder("po-team-a-1")
	c := billingTestClient(t, ws, it, node, order)

	r := reconciler(c, time.Date(2026, 11, 25, 10, 0, 0, 0, time.UTC))
	// First pass adds the finalizer and asks for a requeue.
	if res := reconcileOrder(t, r, order.Name); res.RequeueAfter == 0 {
		t.Fatalf("first reconcile = %+v, want a requeue", res)
	}
	reconcileOrder(t, r, order.Name)

	got := getOrder(t, c, order.Name)
	if got.Status.Phase != workspacev1alpha1.ResourcePoolOrderActive {
		t.Fatalf("phase = %q (%s: %s), want Active", got.Status.Phase, got.Status.Reason, got.Status.Message)
	}
	if got.Status.ChargedAmount != "384.00" || got.Status.Wallet != "team-a" {
		t.Fatalf("status charged/wallet = %q/%q", got.Status.ChargedAmount, got.Status.Wallet)
	}
	if len(got.Status.Nodes) != 1 || got.Status.Nodes[0] != "worker-a" {
		t.Fatalf("nodes = %v", got.Status.Nodes)
	}
	if got.Status.StartedAt == nil || got.Status.ExpiresAt == nil {
		t.Fatal("startedAt/expiresAt not set")
	}
	if d := got.Status.ExpiresAt.Sub(got.Status.StartedAt.Time); d != 48*time.Hour {
		t.Fatalf("reservation length = %v, want 48h", d)
	}

	poolName := poolorder.OrderPoolName(order.Name)
	var pool workspacev1alpha1.ResourcePool
	if err := c.Get(ctx, types.NamespacedName{Name: poolName}, &pool); err != nil {
		t.Fatalf("get generated pool: %v", err)
	}
	if pool.Spec.Mode != workspacev1alpha1.ResourcePoolModeDedicated {
		t.Fatalf("mode = %q", pool.Spec.Mode)
	}
	if pool.Spec.BillingMode != wellknown.BillingSubscription {
		t.Fatalf("billingMode = %q", pool.Spec.BillingMode)
	}
	if pool.Spec.NodeSelector[wellknown.LabelNodePool] != poolName {
		t.Fatalf("nodeSelector = %v", pool.Spec.NodeSelector)
	}
	if len(pool.Spec.Taints) != 1 || pool.Spec.Taints[0].Key != wellknown.TaintDedicatedPool || pool.Spec.Taints[0].Value != "team-a" {
		t.Fatalf("taints = %+v", pool.Spec.Taints)
	}
	if len(pool.Spec.ReservedForWorkspaces) != 1 || pool.Spec.ReservedForWorkspaces[0] != "team-a" {
		t.Fatalf("reservedForWorkspaces = %v", pool.Spec.ReservedForWorkspaces)
	}
	if pool.Spec.PricePerGPUHour != "1.00" {
		t.Fatalf("pricePerGPUHour = %q", pool.Spec.PricePerGPUHour)
	}
	if pool.Annotations[wellknown.AnnotationPoolOrder] != order.Name {
		t.Fatalf("pool order annotation = %q", pool.Annotations[wellknown.AnnotationPoolOrder])
	}

	var reserved corev1.Node
	if err := c.Get(ctx, types.NamespacedName{Name: "worker-a"}, &reserved); err != nil {
		t.Fatal(err)
	}
	if reserved.Labels[wellknown.LabelNodePool] != poolName {
		t.Fatalf("node pool label = %q, want %q", reserved.Labels[wellknown.LabelNodePool], poolName)
	}
	if reserved.Labels[wellknown.LabelAutoPool] != "" {
		t.Fatal("reserved node must leave the elastic pool")
	}

	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(ctx, types.NamespacedName{Name: "team-a"}, &gotWS); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, p := range gotWS.Spec.ResourcePools {
		if p == poolName {
			found = true
		}
	}
	if !found {
		t.Fatalf("workspace allowlist = %v, want %s", gotWS.Spec.ResourcePools, poolName)
	}
}

func TestResourcePoolOrderFailsAndRefundsWhenCapacityIsShort(t *testing.T) {
	ctx := context.Background()
	ws := testWorkspace()
	it := testFlavor()
	order := testOrder("po-team-a-2")
	wallet := testWallet("0.00")
	c := billingTestClient(t, ws, it, order, wallet)

	r := reconciler(c, time.Now())
	reconcileOrder(t, r, order.Name)
	reconcileOrder(t, r, order.Name)

	got := getOrder(t, c, order.Name)
	if got.Status.Phase != workspacev1alpha1.ResourcePoolOrderFailed {
		t.Fatalf("phase = %q, want Failed", got.Status.Phase)
	}
	if got.Status.Reason != "InsufficientCapacity" {
		t.Fatalf("reason = %q", got.Status.Reason)
	}
	if got.Status.RefundedAmount != "384.00" {
		t.Fatalf("refunded = %q, want 384.00", got.Status.RefundedAmount)
	}
	if !kubeutil.IsConditionTrue(got.Status.Conditions, condOrderReleased) {
		t.Fatal("Released condition not true")
	}

	w := getWallet(t, c)
	if w.Spec.Balance != "384.00" {
		t.Fatalf("wallet balance = %q, want 384.00", w.Spec.Balance)
	}
	var txns workspacev1alpha1.WalletTransactionList
	if err := c.List(ctx, &txns); err != nil {
		t.Fatal(err)
	}
	if len(txns.Items) != 1 || txns.Items[0].Spec.Type != workspacev1alpha1.WalletEntryRefund || txns.Items[0].Spec.Amount != "384.00" {
		t.Fatalf("transactions = %+v", txns.Items)
	}
	if txns.Items[0].Spec.OrderRef != order.Name {
		t.Fatalf("transaction orderRef = %q", txns.Items[0].Spec.OrderRef)
	}

	// A second settle must not pay twice.
	reconcileOrder(t, r, order.Name)
	if w := getWallet(t, c); w.Spec.Balance != "384.00" {
		t.Fatalf("wallet balance after replay = %q, want 384.00", w.Spec.Balance)
	}
}

func TestResourcePoolOrderCancelBeforeStartRefundsInFull(t *testing.T) {
	ws := testWorkspace()
	order := testOrder("po-team-a-3")
	order.Status.Phase = workspacev1alpha1.ResourcePoolOrderProvisioning
	order.Status.ChargedAmount = "384.00"
	order.Status.Wallet = "team-a"
	order.Status.ResourcePool = poolorder.OrderPoolName(order.Name)
	order.Spec.CancelRequested = true
	wallet := testWallet("0.00")
	c := billingTestClient(t, ws, order, wallet)

	r := reconciler(c, time.Now())
	reconcileOrder(t, r, order.Name)

	got := getOrder(t, c, order.Name)
	if got.Status.Phase != workspacev1alpha1.ResourcePoolOrderCancelled {
		t.Fatalf("phase = %q, want Cancelled", got.Status.Phase)
	}
	if got.Status.RefundedAmount != "384.00" {
		t.Fatalf("refunded = %q", got.Status.RefundedAmount)
	}
	if w := getWallet(t, c); w.Spec.Balance != "384.00" {
		t.Fatalf("wallet balance = %q", w.Spec.Balance)
	}
}

func TestResourcePoolOrderActiveCancelProratesRefund(t *testing.T) {
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	ws := testWorkspace()
	order := testOrder("po-team-a-4")
	order.Spec.CancelRequested = true
	started := metav1.NewTime(now.Add(-12 * time.Hour))
	expires := metav1.NewTime(now.Add(36 * time.Hour))
	order.Status = workspacev1alpha1.ResourcePoolOrderStatus{
		Phase:         workspacev1alpha1.ResourcePoolOrderActive,
		ChargedAmount: "384.00",
		Wallet:        "team-a",
		ResourcePool:  poolorder.OrderPoolName(order.Name),
		StartedAt:     &started,
		ExpiresAt:     &expires,
	}
	wallet := testWallet("0.00")
	c := billingTestClient(t, ws, order, wallet)

	r := reconciler(c, now)
	reconcileOrder(t, r, order.Name)

	// 36 of 48 hours remain, so three quarters of 384.00 comes back.
	if w := getWallet(t, c); w.Spec.Balance != "288.00" {
		t.Fatalf("wallet balance = %q, want 288.00", w.Spec.Balance)
	}
	got := getOrder(t, c, order.Name)
	if got.Status.Phase != workspacev1alpha1.ResourcePoolOrderCancelled || got.Status.RefundedAmount != "288.00" {
		t.Fatalf("phase/refunded = %q/%q", got.Status.Phase, got.Status.RefundedAmount)
	}
}

func TestResourcePoolOrderExpiryReleasesWithoutRefund(t *testing.T) {
	ctx := context.Background()
	now := time.Date(2026, 11, 25, 12, 0, 0, 0, time.UTC)
	ws := testWorkspace()
	order := testOrder("po-team-a-5")
	order.Status = workspacev1alpha1.ResourcePoolOrderStatus{
		Phase:         workspacev1alpha1.ResourcePoolOrderActive,
		ChargedAmount: "384.00",
		Wallet:        "team-a",
		ResourcePool:  poolorder.OrderPoolName(order.Name),
		StartedAt:     &metav1.Time{Time: now.Add(-48 * time.Hour)},
		ExpiresAt:     &metav1.Time{Time: now.Add(-time.Minute)},
		Nodes:         []string{"worker-a"},
	}
	ws.Spec.ResourcePools = []string{order.Status.ResourcePool}
	pool := &workspacev1alpha1.ResourcePool{
		ObjectMeta: metav1.ObjectMeta{
			Name:        order.Status.ResourcePool,
			Annotations: map[string]string{wellknown.AnnotationPoolOrder: order.Name},
		},
		Spec: workspacev1alpha1.ResourcePoolSpec{
			NodeSelector: map[string]string{wellknown.LabelNodePool: order.Status.ResourcePool},
		},
	}
	node := sellableNode("worker-a")
	node.Labels[wellknown.LabelNodePool] = order.Status.ResourcePool
	delete(node.Labels, wellknown.LabelAutoPool)
	wallet := testWallet("0.00")
	c := billingTestClient(t, ws, order, pool, node, wallet)

	r := reconciler(c, now)
	reconcileOrder(t, r, order.Name)

	got := getOrder(t, c, order.Name)
	if got.Status.Phase != workspacev1alpha1.ResourcePoolOrderExpired {
		t.Fatalf("phase = %q, want Expired", got.Status.Phase)
	}
	if got.Status.RefundedAmount != "" {
		t.Fatalf("expired order refunded %q", got.Status.RefundedAmount)
	}
	if !kubeutil.IsConditionTrue(got.Status.Conditions, condOrderReleased) {
		t.Fatal("Released condition not true")
	}
	if w := getWallet(t, c); w.Spec.Balance != "0.00" {
		t.Fatalf("wallet balance = %q, want 0.00", w.Spec.Balance)
	}
	if err := c.Get(ctx, types.NamespacedName{Name: order.Status.ResourcePool}, &workspacev1alpha1.ResourcePool{}); err == nil {
		t.Fatal("generated pool still exists")
	}
	var released corev1.Node
	if err := c.Get(ctx, types.NamespacedName{Name: "worker-a"}, &released); err != nil {
		t.Fatal(err)
	}
	if released.Labels[wellknown.LabelNodePool] != "" {
		t.Fatalf("node still labeled %q", released.Labels[wellknown.LabelNodePool])
	}
	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(ctx, types.NamespacedName{Name: "team-a"}, &gotWS); err != nil {
		t.Fatal(err)
	}
	if len(gotWS.Spec.ResourcePools) != 0 {
		t.Fatalf("workspace allowlist = %v", gotWS.Spec.ResourcePools)
	}
}

func TestWalletCreatedForWorkspace(t *testing.T) {
	c := billingTestClient(t, testWorkspace())
	r := &WalletReconciler{Client: c}
	if _, err := r.Reconcile(context.Background(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "team-a"}}); err != nil {
		t.Fatal(err)
	}

	w := getWallet(t, c)
	if w.Spec.Workspace != "team-a" || w.Spec.Currency != "CNY" || w.Spec.Balance != "0.00" {
		t.Fatalf("wallet spec = %+v", w.Spec)
	}
	if w.Labels[wellknown.LabelWorkspace] != "team-a" {
		t.Fatalf("wallet labels = %v", w.Labels)
	}
}

func TestWalletStatusDerivedFromSpecAndLedger(t *testing.T) {
	ctx := context.Background()
	w := testWallet("50.00")
	w.Spec.LowBalanceThreshold = "100.00"
	credit := &workspacev1alpha1.WalletTransaction{
		ObjectMeta: metav1.ObjectMeta{Name: "wtx-1"},
		Spec: workspacev1alpha1.WalletTransactionSpec{
			Wallet: "team-a", Workspace: "team-a", Type: workspacev1alpha1.WalletEntryCredit,
			Amount: "100.00", BalanceAfter: "150.00",
		},
	}
	debit := &workspacev1alpha1.WalletTransaction{
		ObjectMeta: metav1.ObjectMeta{Name: "wtx-2"},
		Spec: workspacev1alpha1.WalletTransactionSpec{
			Wallet: "team-a", Workspace: "team-a", Type: workspacev1alpha1.WalletEntryDebit,
			Amount: "50.00", BalanceAfter: "50.00",
		},
	}
	other := &workspacev1alpha1.WalletTransaction{
		ObjectMeta: metav1.ObjectMeta{Name: "wtx-other"},
		Spec: workspacev1alpha1.WalletTransactionSpec{
			Wallet: "team-b", Workspace: "team-b", Type: workspacev1alpha1.WalletEntryCredit, Amount: "999.00",
		},
	}
	c := billingTestClient(t, w, credit, debit, other)

	r := &WalletReconciler{Client: c}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "team-a"}}); err != nil {
		t.Fatal(err)
	}

	got := getWallet(t, c)
	if got.Status.Balance != "50.00" || got.Status.Available != "50.00" {
		t.Fatalf("balance/available = %q/%q", got.Status.Balance, got.Status.Available)
	}
	if got.Status.TotalCredited != "100.00" || got.Status.TotalDebited != "50.00" {
		t.Fatalf("totals = %q/%q", got.Status.TotalCredited, got.Status.TotalDebited)
	}
	if got.Status.Phase != workspacev1alpha1.WorkspaceWalletLowBalance {
		t.Fatalf("phase = %q, want LowBalance", got.Status.Phase)
	}
	if !kubeutil.IsConditionTrue(got.Status.Conditions, condWalletFunded) {
		t.Fatal("Funded condition should be true")
	}
	if !kubeutil.IsConditionTrue(got.Status.Conditions, condWalletLow) {
		t.Fatal("LowBalance condition should be true")
	}
	if got.Status.LastTransaction != "wtx-1" && got.Status.LastTransaction != "wtx-2" {
		t.Fatalf("lastTransaction = %q", got.Status.LastTransaction)
	}
}

func TestWalletSuspendedTakesPrecedence(t *testing.T) {
	ctx := context.Background()
	w := testWallet("500.00")
	w.Spec.Suspended = true
	c := billingTestClient(t, w)
	r := &WalletReconciler{Client: c}
	if _, err := r.Reconcile(ctx, ctrl.Request{NamespacedName: types.NamespacedName{Name: "team-a"}}); err != nil {
		t.Fatal(err)
	}
	got := getWallet(t, c)
	if got.Status.Phase != workspacev1alpha1.WorkspaceWalletSuspended {
		t.Fatalf("phase = %q", got.Status.Phase)
	}
	if !kubeutil.IsConditionTrue(got.Status.Conditions, condWalletSuspended) {
		t.Fatal("Suspended condition should be true")
	}
}
