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

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apis/wellknown"
	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

const testEd25519PubKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"

func testWorkspace() *workspacev1alpha1.Workspace {
	return &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "acme"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			DisplayName: "ACME",
			Members: []workspacev1alpha1.WorkspaceMember{
				{Name: "zhangsan", Role: "owner", SSHPublicKeys: []string{testEd25519PubKey + " zhangsan@laptop"}},
				{Name: "lisi", Role: "member"},
				{Name: "wangwu", Role: "member"},
			},
			Quota: workspacev1alpha1.WorkspaceQuota{MaxConcurrentJobs: 10, MaxStorageGiB: 2},
		},
	}
}

func TestRolesAreDeduplicatedAndSorted(t *testing.T) {
	got := Roles(testWorkspace())
	want := []string{"member", "owner"}
	if len(got) != len(want) {
		t.Fatalf("Roles() = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Roles() = %v, want %v", got, want)
		}
	}
}

func TestRoleBindingBindsEveryMemberOfTheRole(t *testing.T) {
	ws := testWorkspace()
	rb := RoleBinding(ws, "member", "acme")
	if rb.Namespace != "acme" || rb.Name != RoleBindingName("member") {
		t.Fatalf("unexpected binding identity %s/%s", rb.Namespace, rb.Name)
	}
	if got := len(rb.Subjects); got != 2 {
		t.Fatalf("subjects = %d, want 2", got)
	}
	// The binding must point at the cluster-scoped role, not a namespace-local
	// one: a namespace admin could otherwise edit their own grants.
	if rb.RoleRef.Kind != "ClusterRole" {
		t.Fatalf("roleRef kind = %q, want ClusterRole", rb.RoleRef.Kind)
	}
	if rb.RoleRef.Name != RoleName("acme", "member") {
		t.Fatalf("roleRef name = %q", rb.RoleRef.Name)
	}
}

func TestClusterRoleVerbsNarrow(t *testing.T) {
	ws := testWorkspace()
	viewer := ClusterRole(ws, "viewer")
	if len(viewer.Rules) == 0 {
		t.Fatal("viewer must have at least one rule")
	}
	for _, rule := range viewer.Rules {
		for _, g := range rule.APIGroups {
			if g == "*" {
				t.Fatalf("viewer must not grant wildcard APIGroup: %+v", rule)
			}
		}
		for _, res := range rule.Resources {
			if res == "secrets" {
				t.Fatalf("viewer must not read secrets: %+v", rule)
			}
		}
		for _, v := range rule.Verbs {
			if v == "delete" || v == "create" || v == "update" || v == "patch" {
				t.Fatalf("viewer must not hold write verb %q", v)
			}
		}
	}
}

func TestAuthorizedKeysCollectsOnlyKeys(t *testing.T) {
	keys := AuthorizedKeys(testWorkspace())
	if len(keys) != 1 || keys[0] != testEd25519PubKey {
		t.Fatalf("AuthorizedKeys() = %v", keys)
	}
	sec := AuthorizedKeysSecret(testWorkspace(), "acme", nil)
	if sec.Namespace != "acme" || sec.Name != wellknown.DevBoxAuthorizedKeysSecret {
		t.Fatalf("secret identity %s/%s", sec.Namespace, sec.Name)
	}
	if got := sec.StringData["authorized_keys"]; got != testEd25519PubKey+"\n" {
		t.Fatalf("authorized_keys = %q", got)
	}
}

func TestNormalizeAuthorizedKeyRejectsUnsafeInputs(t *testing.T) {
	if _, err := NormalizeAuthorizedKey(`command="/bin/sh" ` + testEd25519PubKey); err == nil {
		t.Fatal("must reject authorized_keys options")
	}
	if _, err := NormalizeAuthorizedKey("ssh-rsa AAAAone"); err == nil {
		t.Fatal("must reject malformed/truncated RSA key")
	}
	if _, err := NormalizeAuthorizedKey(testEd25519PubKey + "\n" + testEd25519PubKey); err == nil {
		t.Fatal("must reject multi-line keys")
	}
	ws := testWorkspace()
	ws.Spec.Members[0].SSHPublicKeys = append(ws.Spec.Members[0].SSHPublicKeys, `command="/bin/id" `+testEd25519PubKey)
	got := KeyLines(ws, nil)
	if len(got) != 1 || got[0] != testEd25519PubKey {
		t.Fatalf("KeyLines leaked unsafe key: %v", got)
	}
}

func TestResourceQuotaOnlyEmitsConfiguredCaps(t *testing.T) {
	q := ResourceQuota(testWorkspace(), "acme")
	if q == nil {
		t.Fatal("quota is nil")
	}
	if _, ok := q.Spec.Hard["pods"]; !ok {
		t.Fatalf("pods cap missing: %v", q.Spec.Hard)
	}
	if _, ok := q.Spec.Hard["limits.cpu"]; ok {
		t.Fatal("cpu cap must not be invented")
	}
	if got := q.Spec.Hard[corev1.ResourceRequestsStorage]; got.String() != "2Gi" {
		t.Fatalf("storage cap = %s, want 2Gi", got.String())
	}

	empty := testWorkspace()
	empty.Spec.Quota = workspacev1alpha1.WorkspaceQuota{}
	if ResourceQuota(empty, "acme") != nil {
		t.Fatal("an empty quota spec must not produce a quota object")
	}

	// Suspending a workspace acts as a cluster-level freeze primitive: pods are
	// hard-capped at 0 even when MaxConcurrentJobs is unset, while storage caps
	// remain preserved so persistent volumes stay intact.
	frozen := testWorkspace()
	frozen.Spec.Suspend = true
	frozenQuota := ResourceQuota(frozen, "acme")
	if frozenQuota == nil {
		t.Fatal("suspended workspace must emit a ResourceQuota")
	}
	if got := frozenQuota.Spec.Hard["pods"]; got.Value() != 0 {
		t.Fatalf("suspended pods cap = %s, want 0", got.String())
	}
	if got := frozenQuota.Spec.Hard[corev1.ResourceRequestsStorage]; got.String() != "2Gi" {
		t.Fatalf("suspended storage cap = %s, want 2Gi", got.String())
	}
	frozenNoQuota := testWorkspace()
	frozenNoQuota.Spec.Quota = workspacev1alpha1.WorkspaceQuota{}
	frozenNoQuota.Spec.Suspend = true
	fq := ResourceQuota(frozenNoQuota, "acme")
	if fq == nil {
		t.Fatal("suspended workspace without quota must still emit a ResourceQuota")
	}
	if pods := fq.Spec.Hard["pods"]; pods.Value() != 0 {
		t.Fatalf("suspended workspace without quota must cap pods at 0, got %s", pods.String())
	}
}

func TestClusterQueueProjectsNominalAndBorrow(t *testing.T) {
	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "train", Namespace: "acme"},
		Spec: workspacev1alpha1.QueueSpec{
			Workspace:        "acme",
			ResourcePool:     "h800",
			NominalQuota:     8,
			BorrowLimit:      4,
			PreemptionPolicy: "Never",
		},
	}
	cq := ClusterQueue(VersionsFor("v1beta2").ClusterQueue, q, "train", "h800")
	if cq.GetName() != "acme-train" {
		t.Fatalf("name = %q", cq.GetName())
	}
	groups, _, _ := unstructured.NestedSlice(cq.Object, "spec", "resourceGroups")
	covered, _, _ := unstructured.NestedStringSlice(groups[0].(map[string]any), "coveredResources")
	if !slices.Equal(covered, []string{"nvidia.com/gpu", "cpu", "memory", "ephemeral-storage"}) {
		t.Fatalf("coveredResources = %v", covered)
	}
	flavors, _, _ := unstructured.NestedSlice(groups[0].(map[string]any), "flavors")
	res, _, _ := unstructured.NestedSlice(flavors[0].(map[string]any), "resources")
	if len(res) != len(covered) {
		t.Fatalf("flavor has %d quotas for %d covered resources", len(res), len(covered))
	}
	quota := res[0].(map[string]any)
	if quota["name"] != "nvidia.com/gpu" || quota["nominalQuota"] != int64(8) || quota["borrowingLimit"] != int64(4) {
		t.Fatalf("quota = %v", quota)
	}
	for _, r := range res[1:] {
		if rm := r.(map[string]any); rm["borrowingLimit"] != nil {
			t.Fatalf("uncapped resource %v has a borrowing limit", rm)
		}
	}
	preemption, _, _ := unstructured.NestedString(cq.Object, "spec", "preemption", "withinClusterQueue")
	if preemption != "Never" {
		t.Fatalf("preemption = %q", preemption)
	}
	reclaim, _, _ := unstructured.NestedString(cq.Object, "spec", "preemption", "reclaimWithinCohort")
	if reclaim != "Any" {
		t.Fatalf("reclaimWithinCohort = %q, want Any", reclaim)
	}
	borrowPolicy, _, _ := unstructured.NestedString(cq.Object, "spec", "preemption", "borrowWithinCohort", "policy")
	if borrowPolicy != "LowerPriority" {
		t.Fatalf("borrowWithinCohort.policy = %q, want LowerPriority", borrowPolicy)
	}
	nsSel, _, _ := unstructured.NestedStringSlice(cq.Object, "spec", "namespaceSelector", "matchLabels", wellknown.LabelWorkspace)
	_ = nsSel

	cohortCQ := ClusterQueueWithCohort(VersionsFor("v1beta2").ClusterQueue, q, "train", "h800", wellknown.CohortName("org-a"), "org-a")
	if got, _, _ := unstructured.NestedString(cohortCQ.Object, "spec", "cohort"); got != "kp-cohort-org-a" {
		t.Fatalf("cohort = %q, want kp-cohort-org-a", got)
	}
	if got := cohortCQ.GetLabels()[wellknown.LabelCohort]; got != "org-a" {
		t.Fatalf("cohort label = %q, want org-a", got)
	}
}

// kp-apiserver impersonates a Group as well as a User, and a group nobody binds
// authorizes nothing. This asserts the group half of the contract, which is
// the half that fails as a 403 from kp-apiserver rather than as a failed apply.
func TestGroupRoleBindingBindsTheImpersonationGroup(t *testing.T) {
	ws := testWorkspace()
	rb := GroupRoleBinding(ws, "acme")
	if rb.Namespace != "acme" || rb.Name != RoleBindingName("group") {
		t.Fatalf("unexpected binding identity %s/%s", rb.Namespace, rb.Name)
	}
	if len(rb.Subjects) != 1 {
		t.Fatalf("subjects = %d, want 1", len(rb.Subjects))
	}
	sub := rb.Subjects[0]
	if sub.Kind != "Group" || sub.Name != wellknown.ImpersonationGroup("acme") {
		t.Fatalf("subject = %s %q, want Group %q", sub.Kind, sub.Name, wellknown.ImpersonationGroup("acme"))
	}
	if rb.RoleRef.Kind != "ClusterRole" || rb.RoleRef.Name != GroupRoleName("acme") {
		t.Fatalf("roleRef = %s/%s", rb.RoleRef.Kind, rb.RoleRef.Name)
	}
}

// The group carries no role information, so it must not carry a write verb:
// binding the group to the member set would let a viewer write, because
// identity.Principal derives the group from the workspace alone.
func TestGroupClusterRoleIsReadOnly(t *testing.T) {
	cr := GroupClusterRole(testWorkspace())
	if len(cr.Rules) == 0 {
		t.Fatal("group role must have rules")
	}
	allowed := map[string]bool{}
	for _, v := range roleVerbs["viewer"] {
		allowed[v] = true
	}
	for _, rule := range cr.Rules {
		for _, g := range rule.APIGroups {
			if g == "*" {
				t.Fatalf("group role must not grant wildcard APIGroup: %+v", rule)
			}
		}
		for _, res := range rule.Resources {
			if res == "secrets" {
				t.Fatalf("group role must not grant secrets read access: %+v", rule)
			}
		}
		for _, v := range rule.Verbs {
			if !allowed[v] {
				t.Fatalf("group role grants %q, which the viewer set does not", v)
			}
		}
	}
}

func TestPhaseReflectsSuspendAndReadiness(t *testing.T) {
	ws := testWorkspace()
	if got := Phase(ws, true); got != wellknown.PhaseRunning {
		t.Fatalf("ready phase = %q", got)
	}
	if got := Phase(ws, false); got != wellknown.PhasePending {
		t.Fatalf("unready phase = %q", got)
	}
	ws.Spec.Suspend = true
	if got := Phase(ws, true); got != "Suspended" {
		t.Fatalf("suspended phase = %q", got)
	}
}

// Every role the API documents must exist in the verb map. ClusterRole falls
// back to the viewer set for an unknown role, so a missing entry is not a
// failure — it is a silent downgrade, and the workspace owner who cannot create
// anything is told their key lacks RBAC rather than that their role is unknown.
func TestEveryDocumentedRoleHasVerbs(t *testing.T) {
	for _, role := range []string{"viewer", "member", "admin", "owner"} {
		if _, ok := roleVerbs[role]; !ok {
			t.Fatalf("role %q has no verbs; ClusterRole would bind it as a viewer", role)
		}
	}
	// An owner is an admin that can also delegate, so it must never hold less.
	admin := map[string]bool{}
	for _, v := range roleVerbs["admin"] {
		admin[v] = true
	}
	for v := range admin {
		found := false
		for _, ov := range roleVerbs["owner"] {
			if ov == v {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("owner lacks %q, which admin has", v)
		}
	}
}

// An owner's binding must actually let it create kubeport workloads in its own
// namespace, while still refusing to mutate platform isolation controls
// (ResourceQuota, RoleBinding, NetworkPolicy) or create raw pods.
func TestOwnerMayCreateInTheTenantNamespace(t *testing.T) {
	cr := ClusterRole(testWorkspace(), "owner")
	if len(cr.Rules) == 0 {
		t.Fatal("owner must have rules")
	}
	canCreateWorkloads := false
	for _, rule := range cr.Rules {
		for _, g := range rule.APIGroups {
			if g == "*" {
				t.Fatalf("owner must not hold wildcard APIGroup: %+v", rule)
			}
			if g == "rbac.authorization.k8s.io" || g == "networking.k8s.io" {
				t.Fatalf("owner must not hold grants on platform isolation group %q: %+v", g, rule)
			}
			if g == "devbox.scclabs.dev" {
				for _, v := range rule.Verbs {
					if v == "create" {
						canCreateWorkloads = true
					}
				}
			}
		}
		for _, res := range rule.Resources {
			if res == "resourcequotas" {
				for _, v := range rule.Verbs {
					if v == "delete" || v == "update" || v == "patch" || v == "create" {
						t.Fatalf("owner must not mutate resourcequotas: %+v", rule)
					}
				}
			}
			if res == "pods" {
				for _, v := range rule.Verbs {
					if v == "create" || v == "update" || v == "patch" {
						t.Fatalf("owner must not create or mutate raw pods: %+v", rule)
					}
				}
			}
		}
	}
	if !canCreateWorkloads {
		t.Fatalf("owner rules do not grant create on devbox.scclabs.dev: %+v", cr.Rules)
	}
}

func TestRolesGrantScopedFileAgentServiceProxy(t *testing.T) {
	ws := testWorkspace()
	hasProxy := func(role string, wantVerbs ...string) {
		t.Helper()
		cr := ClusterRole(ws, role)
		granted := map[string]bool{}
		for _, rule := range cr.Rules {
			hasProxyRes := false
			for _, res := range rule.Resources {
				if res == "services/proxy" {
					hasProxyRes = true
				}
			}
			if !hasProxyRes {
				continue
			}
			hasAgentName := false
			for _, rn := range rule.ResourceNames {
				if rn == "http:"+wellknown.FileAgentServiceName+":8080" || rn == wellknown.FileAgentServiceName {
					hasAgentName = true
				}
			}
			if !hasAgentName {
				t.Fatalf("role %s granted services/proxy without scoping resourceNames to %s: %+v", role, wellknown.FileAgentServiceName, rule)
			}
			for _, v := range rule.Verbs {
				granted[v] = true
			}
		}
		for _, v := range wantVerbs {
			if !granted[v] {
				t.Fatalf("role %s lacks %q verb on services/proxy (granted=%v)", role, v, granted)
			}
		}
	}

	hasProxy("viewer", "get")
	hasProxy("member", "get", "create", "update")
	hasProxy("owner", "get", "create", "update")
}

func TestGatewayAndNetworkAccessPolicyRBAC(t *testing.T) {
	ws := testWorkspace()

	hasWrite := func(role, group, resource string) bool {
		cr := ClusterRole(ws, role)
		for _, rule := range cr.Rules {
			groupMatch := false
			for _, g := range rule.APIGroups {
				if g == group {
					groupMatch = true
					break
				}
			}
			if !groupMatch {
				continue
			}
			resMatch := false
			for _, res := range rule.Resources {
				if res == "*" || res == resource {
					resMatch = true
					break
				}
			}
			if !resMatch {
				continue
			}
			for _, v := range rule.Verbs {
				if v == "create" || v == "update" || v == "patch" || v == "delete" {
					return true
				}
			}
		}
		return false
	}

	if hasWrite("viewer", "gateway.scclabs.dev", "sshroutes") ||
		hasWrite("viewer", "gateway.scclabs.dev", "gatewayroutes") ||
		hasWrite("viewer", "gateway.scclabs.dev", "networkaccesspolicies") {
		t.Fatal("viewer must be read-only on gateway.scclabs.dev")
	}
	if !hasWrite("member", "gateway.scclabs.dev", "sshroutes") || !hasWrite("member", "gateway.scclabs.dev", "gatewayroutes") {
		t.Fatal("member must retain write access on sshroutes and gatewayroutes")
	}
	if hasWrite("member", "gateway.scclabs.dev", "networkaccesspolicies") {
		t.Fatal("member must not mutate networkaccesspolicies")
	}
	for _, role := range []string{"admin", "owner"} {
		if !hasWrite(role, "gateway.scclabs.dev", "sshroutes") ||
			!hasWrite(role, "gateway.scclabs.dev", "gatewayroutes") ||
			!hasWrite(role, "gateway.scclabs.dev", "networkaccesspolicies") {
			t.Fatalf("%s must have write access on sshroutes, gatewayroutes, and networkaccesspolicies", role)
		}
	}
	for _, role := range []string{"viewer", "member", "admin", "owner"} {
		if hasWrite(role, "networking.k8s.io", "networkpolicies") {
			t.Fatalf("role %s must never directly mutate raw networking.k8s.io resources", role)
		}
		if hasWrite(role, "cilium.io", "ciliumnetworkpolicies") {
			t.Fatalf("role %s must never directly mutate raw cilium.io resources", role)
		}
		if hasWrite(role, "gateway.networking.k8s.io", "httproutes") || hasWrite(role, "gateway.networking.k8s.io", "gateways") {
			t.Fatalf("role %s must never directly mutate raw gateway.networking.k8s.io resources", role)
		}
	}

	baseWS := &workspacev1alpha1.Workspace{ObjectMeta: metav1.ObjectMeta{Name: "team-a"}}
	np := BaselineIngressNetworkPolicy(baseWS, "team-a")
	if np == nil || np.Name != BaselineIngressNetworkPolicyName || np.Namespace != "team-a" {
		t.Fatalf("unexpected baseline networkpolicy identity: %+v", np)
	}
	if len(np.Spec.Ingress) != 4 {
		t.Fatalf("baseline ingress rules (Shared mode) = %d, want 4 (intra-ws, kubeport-system, dedicated self, shared data-plane)", len(np.Spec.Ingress))
	}

	dedWS := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-b"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{GatewayAccessMode: "Dedicated"},
		},
	}
	dedNP := BaselineIngressNetworkPolicy(dedWS, "team-b")
	if dedNP == nil || len(dedNP.Spec.Ingress) != 3 {
		t.Fatalf("baseline ingress rules (Dedicated mode) = %d, want 3 (no shared data-plane)", len(dedNP.Spec.Ingress))
	}

	disabled := false
	openWS := &workspacev1alpha1.Workspace{
		ObjectMeta: metav1.ObjectMeta{Name: "team-c"},
		Spec: workspacev1alpha1.WorkspaceSpec{
			Network: &workspacev1alpha1.WorkspaceNetworkSpec{IsolateCrossWorkspace: &disabled},
		},
	}
	if got := BaselineIngressNetworkPolicy(openWS, "team-c"); got != nil {
		t.Fatalf("expected nil baseline networkpolicy when isolateCrossWorkspace=false, got %+v", got)
	}
}
