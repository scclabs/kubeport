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

package tenancy

import (
	"slices"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

func TestTenantAdminClusterRoleIsReadOnlyOnOwnTenant(t *testing.T) {
	tn := &workspacev1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.TenantSpec{
			DisplayName: "Acme AI",
			Admins:      []string{"alice@acme", "bob@acme"},
		},
	}
	cr := TenantAdminClusterRole(tn)
	if cr.Name != "kp-tenant-acme-admin" {
		t.Fatalf("ClusterRole name = %q, want kp-tenant-acme-admin", cr.Name)
	}
	if cr.Labels[wellknown.LabelTenant] != "acme" {
		t.Fatalf("missing tenant label: %+v", cr.Labels)
	}
	foundTenantRule := false
	for _, rule := range cr.Rules {
		if slices.Contains(rule.Resources, "tenants") {
			foundTenantRule = true
			if !slices.Equal(rule.ResourceNames, []string{"acme"}) {
				t.Fatalf("tenant rule resourceNames = %v, want [acme]", rule.ResourceNames)
			}
			for _, v := range []string{"create", "update", "patch", "delete"} {
				if slices.Contains(rule.Verbs, v) {
					t.Fatalf("tenant admin must NOT have write verb %q on tenants", v)
				}
			}
		}
	}
	if !foundTenantRule {
		t.Fatal("expected read-only tenants rule in TenantAdminClusterRole")
	}

	crb := TenantAdminClusterRoleBinding(tn)
	if len(crb.Subjects) != 3 {
		t.Fatalf("expected group + 2 user subjects, got %+v", crb.Subjects)
	}
	if crb.Subjects[0].Kind != "Group" || crb.Subjects[0].Name != "kp:tenant-admin:acme" {
		t.Fatalf("first subject = %+v, want Group kp:tenant-admin:acme", crb.Subjects[0])
	}
}

func TestValidateWorkspaceAgainstTenantPools(t *testing.T) {
	tn := &workspacev1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.TenantSpec{
			AllowedResourcePools: []string{"h800-pool", "a100-pool"},
			AllowedStoragePools:  []string{"lustre-fast"},
		},
	}
	okWS := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-nlp"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Tenant:        "acme",
			ResourcePools: []string{"h800-pool"},
			StoragePools:  []string{"lustre-fast"},
		},
	}
	if err := ValidateWorkspaceAgainstTenant(okWS, tn); err != nil {
		t.Fatalf("expected valid workspace, got %v", err)
	}

	badWS := okWS.DeepCopy()
	badWS.Spec.ResourcePools = []string{"forbidden-pool"}
	if err := ValidateWorkspaceAgainstTenant(badWS, tn); err == nil {
		t.Fatal("expected error for disallowed resourcePool")
	}

	badStorage := okWS.DeepCopy()
	badStorage.Spec.StoragePools = []string{"other-storage"}
	if err := ValidateWorkspaceAgainstTenant(badStorage, tn); err == nil {
		t.Fatal("expected error for disallowed storagePool")
	}
}

func TestEffectiveSuspendAndQuotaFreeze(t *testing.T) {
	tn := &workspacev1alpha1.Tenant{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec:       workspacev1alpha1.TenantSpec{Suspend: true},
	}
	ws := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme-nlp"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Tenant: "acme",
			Quota:  workspacev1alpha1.WorkspaceQuota{MaxConcurrentJobs: 10, MaxStorageGiB: 500},
		},
	}
	if !EffectiveSuspend(ws, tn) {
		t.Fatal("expected tenant suspend to cascade to workspace")
	}
	rq := ResourceQuotaFor(ws, "acme-nlp", true)
	if rq == nil {
		t.Fatal("expected non-nil ResourceQuota when suspended")
	}
	if got := rq.Spec.Hard["pods"]; got.Value() != 0 {
		t.Fatalf("suspended pods quota = %d, want 0", got.Value())
	}
	if got := rq.Spec.Hard["requests.storage"]; got.Value() != int64(500)<<30 {
		t.Fatalf("storage quota should be preserved on suspend, got %d", got.Value())
	}
	if rq.Labels[wellknown.LabelTenant] != "acme" {
		t.Fatalf("expected tenant label on ResourceQuota, got %+v", rq.Labels)
	}
	if got := PhaseFor(ws, true, true); got != "Suspended" {
		t.Fatalf("PhaseFor suspended = %q, want Suspended", got)
	}
}

func TestClusterQueueWithCohortSetsTenantCohort(t *testing.T) {
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "default", Namespace: "acme-nlp"},
		Spec: workspacev1alpha1.QueueSpec{
			Workspace:    "acme-nlp",
			ResourcePool: "h800",
			NominalQuota: 8,
			BorrowLimit:  16,
		},
	}
	cq := ClusterQueueWithCohort(q, q.Name, "h800", wellknown.TenantCohortName("acme"), "acme")
	cohort, _, err := unstructured.NestedString(cq.Object, "spec", "cohort")
	if err != nil || cohort != "kp-tenant-acme" {
		t.Fatalf("ClusterQueue spec.cohort = %q (err=%v), want kp-tenant-acme", cohort, err)
	}
	if cq.GetLabels()[wellknown.LabelTenant] != "acme" {
		t.Fatalf("ClusterQueue missing tenant label: %+v", cq.GetLabels())
	}
}
