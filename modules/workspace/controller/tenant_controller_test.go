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
	"testing"

	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
	"github.com/scclabs/kubeport/modules/workspace/pkg/tenancy"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

func newWorkspaceTestScheme(t *testing.T) *runtime.Scheme {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := rbacv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := workspacev1alpha1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return scheme
}

func TestTenantReconcilerAggregatesWorkspacesQueuesAndRBAC(t *testing.T) {
	scheme := newWorkspaceTestScheme(t)
	tn := &workspacev1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.TenantSpec{
			DisplayName:          "Acme AI",
			Admins:               []string{"alice@acme"},
			AllowedResourcePools: []string{"h800"},
			Quota:                workspacev1alpha1.TenantQuota{MaxWorkspaces: 5, MaxGPU: 32},
		},
	}
	ws1 := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-nlp"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "NLP", Tenant: "acme"},
	}
	ws2 := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-cv"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "CV", Tenant: "acme"},
	}
	otherWS := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "beta-ws"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "Beta", Tenant: "beta"},
	}
	q1 := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "train", Namespace: "acme-nlp"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme-nlp", ResourcePool: "h800", NominalQuota: 8},
	}
	q2 := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "train", Namespace: "acme-cv"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme-cv", ResourcePool: "h800", NominalQuota: 16},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Tenant{}, &workspacev1alpha1.Workspace{}, &workspacev1alpha1.Queue{}).
		WithObjects(tn, ws1, ws2, otherWS, q1, q2).
		Build()

	rec := &TenantReconciler{Client: c}
	if _, err := rec.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "acme"}}); err != nil {
		t.Fatalf("Reconcile tenant: %v", err)
	}

	var got workspacev1alpha1.Tenant
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme"}, &got); err != nil {
		t.Fatal(err)
	}
	if got.Status.Phase != "Active" {
		t.Fatalf("Phase = %q, want Active", got.Status.Phase)
	}
	if got.Status.Cohort != "kp-tenant-acme" {
		t.Fatalf("Cohort = %q, want kp-tenant-acme", got.Status.Cohort)
	}
	if got.Status.WorkspaceCount != 2 || len(got.Status.Workspaces) != 2 || got.Status.Workspaces[0] != "acme-cv" || got.Status.Workspaces[1] != "acme-nlp" {
		t.Fatalf("Workspaces = %v (count=%d), want [acme-cv acme-nlp]", got.Status.Workspaces, got.Status.WorkspaceCount)
	}
	if got.Status.AllocatedGPU != 24 {
		t.Fatalf("AllocatedGPU = %d, want 24", got.Status.AllocatedGPU)
	}

	var cr rbacv1.ClusterRole
	if err := c.Get(t.Context(), client.ObjectKey{Name: tenancy.TenantAdminRoleName("acme")}, &cr); err != nil {
		t.Fatalf("expected TenantAdmin ClusterRole: %v", err)
	}
	var crb rbacv1.ClusterRoleBinding
	if err := c.Get(t.Context(), client.ObjectKey{Name: tenancy.TenantAdminRoleName("acme")}, &crb); err != nil {
		t.Fatalf("expected TenantAdmin ClusterRoleBinding: %v", err)
	}
	if len(crb.Subjects) != 2 {
		t.Fatalf("ClusterRoleBinding subjects = %+v, want group + alice@acme", crb.Subjects)
	}
}

func TestWorkspaceReconcilerInheritsTenantSuspendAndAdminRBAC(t *testing.T) {
	scheme := newWorkspaceTestScheme(t)
	tn := &workspacev1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.TenantSpec{
			DisplayName:          "Acme AI",
			Admins:               []string{"alice@acme"},
			AllowedResourcePools: []string{"h800"},
			Suspend:              true,
		},
	}
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-nlp"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName:   "NLP",
			Tenant:        "acme",
			ResourcePools: []string{"h800"},
			Quota:         workspacev1alpha1.WorkspaceQuota{MaxConcurrentJobs: 10, MaxStorageGiB: 200},
		},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Tenant{}, &workspacev1alpha1.Workspace{}).
		WithObjects(tn, ws).
		Build()

	rec := &WorkspaceReconciler{Client: c}
	if _, err := rec.Reconcile(t.Context(), ctrl.Request{NamespacedName: types.NamespacedName{Name: "acme-nlp"}}); err != nil {
		t.Fatalf("Reconcile workspace: %v", err)
	}

	var gotWS workspacev1alpha1.Workspace
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme-nlp"}, &gotWS); err != nil {
		t.Fatal(err)
	}
	if gotWS.Status.Phase != "Suspended" {
		t.Fatalf("Workspace Phase = %q, want Suspended via tenant cascade", gotWS.Status.Phase)
	}
	if !kubeutil.IsConditionTrue(gotWS.Status.Conditions, condTenant) {
		t.Fatalf("expected TenantReady=True, got %+v", gotWS.Status.Conditions)
	}

	// Namespace carries LabelTenant.
	var ns corev1.Namespace
	if err := c.Get(t.Context(), client.ObjectKey{Name: "acme-nlp"}, &ns); err != nil {
		t.Fatal(err)
	}
	if ns.Labels[wellknown.LabelTenant] != "acme" {
		t.Fatalf("namespace tenant label = %q, want acme", ns.Labels[wellknown.LabelTenant])
	}

	// ResourceQuota enforces pods=0 while preserving storage.
	var rq corev1.ResourceQuota
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "acme-nlp", Name: tenancy.QuotaName}, &rq); err != nil {
		t.Fatal(err)
	}
	if got := rq.Spec.Hard["pods"]; got.Value() != 0 {
		t.Fatalf("cascade suspended pods quota = %d, want 0", got.Value())
	}

	// Tenant Admin RoleBinding exists in workspace namespace.
	var rb rbacv1.RoleBinding
	if err := c.Get(t.Context(), client.ObjectKey{Namespace: "acme-nlp", Name: tenancy.RoleBindingName("tenant-admin")}, &rb); err != nil {
		t.Fatalf("expected kp-tenant-admin RoleBinding in workspace namespace: %v", err)
	}
	if rb.RoleRef.Name != tenancy.RoleName("acme-nlp", "admin") {
		t.Fatalf("RoleRef = %+v, want admin ClusterRole", rb.RoleRef)
	}
}

func TestQueueReconcilerProjectsTenantCohort(t *testing.T) {
	scheme := newWorkspaceTestScheme(t)
	mapper := meta.NewDefaultRESTMapper([]schema.GroupVersion{tenancy.ClusterQueueGVK.GroupVersion()})
	mapper.Add(tenancy.ClusterQueueGVK, meta.RESTScopeRoot)
	mapper.Add(tenancy.LocalQueueGVK, meta.RESTScopeNamespace)

	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-nlp"},
		Spec:       workspacev1alpha1.WorkspaceSpec{DisplayName: "NLP", Tenant: "acme"},
	}
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "acme-nlp"},
		Spec:       workspacev1alpha1.QueueSpec{Workspace: "acme-nlp", ResourcePool: "h800", NominalQuota: 8, BorrowLimit: 8},
	}

	c := fake.NewClientBuilder().
		WithScheme(scheme).
		WithStatusSubresource(&workspacev1alpha1.Queue{}).
		WithObjects(ws, q).
		Build()

	rec := &QueueReconciler{Client: c, RESTMapper: mapper}
	if _, err := rec.Reconcile(t.Context(), ctrl.Request{NamespacedName: client.ObjectKeyFromObject(q)}); err != nil {
		t.Fatalf("Reconcile queue: %v", err)
	}

	cq := &unstructured.Unstructured{}
	cq.SetGroupVersionKind(tenancy.ClusterQueueGVK)
	if err := c.Get(t.Context(), client.ObjectKey{Name: tenancy.ClusterQueueName("acme-nlp", "default")}, cq); err != nil {
		t.Fatalf("get projected ClusterQueue: %v", err)
	}
	cohort, _, _ := unstructured.NestedString(cq.Object, "spec", "cohort")
	if cohort != "kp-tenant-acme" {
		t.Fatalf("ClusterQueue cohort = %q, want kp-tenant-acme", cohort)
	}
}
