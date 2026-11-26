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
			Quota:       workspacev1alpha1.WorkspaceQuota{MaxConcurrentJobs: 10, MaxStorageGiB: 2},
		},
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
	got := KeyLines(testWorkspace(), []workspacev1alpha1.SSHKey{
		{Spec: workspacev1alpha1.SSHKeySpec{Owner: "zhangsan", PublicKey: testEd25519PubKey + " zhangsan@laptop"}},
		{Spec: workspacev1alpha1.SSHKeySpec{Owner: "zhangsan", PublicKey: `command="/bin/id" ` + testEd25519PubKey}},
	})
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

func TestBaselineIngressNetworkPolicyModes(t *testing.T) {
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

func TestResourceFlavorWithTaintsAndClusterQueueMultiFlavorStopPolicy(t *testing.T) {
	v := VersionsFor("v1beta2")
	rf := ResourceFlavorWithTaints(v.ResourceFlavor, "tidal-h800", "tidal-h800",
		map[string]string{wellknown.LabelNodePool: "tidal-h800"},
		[]workspacev1alpha1.ResourcePoolTaint{{Key: wellknown.TaintTidalPool, Value: "tidal-h800", Effect: "NoSchedule"}},
	)
	nodeTaints, found, _ := unstructured.NestedSlice(rf.Object, "spec", "nodeTaints")
	if !found || len(nodeTaints) != 1 {
		t.Fatalf("expected spec.nodeTaints on ResourceFlavor, got %+v", rf.Object["spec"])
	}
	t0 := nodeTaints[0].(map[string]any)
	if t0["key"] != wellknown.TaintTidalPool || t0["value"] != "tidal-h800" || t0["effect"] != "NoSchedule" {
		t.Fatalf("unexpected nodeTaint entry: %+v", t0)
	}

	q := &workspacev1alpha1.Queue{
		ObjectMeta: metav1.ObjectMeta{Name: "spot-overflow", Namespace: "acme"},
		Spec: workspacev1alpha1.QueueSpec{
			Workspace:     "acme",
			ResourcePool:  "tidal-h800",
			FallbackPools: []string{"elastic-h800"},
			QuotaMode:     workspacev1alpha1.QueueQuotaModeDynamicPool,
		},
	}
	cq := ClusterQueueWithOptions(v.ClusterQueue, q, "spot-overflow", "kp-cohort-org", "org", []FlavorQuota{
		{Name: "tidal-h800", NominalGPU: 0, BorrowLimit: 16},
		{Name: "elastic-h800", NominalGPU: 8, BorrowLimit: 16},
	}, "None")
	stopPolicy, _, _ := unstructured.NestedString(cq.Object, "spec", "stopPolicy")
	if stopPolicy != "None" {
		t.Fatalf("stopPolicy = %q, want None", stopPolicy)
	}
	groups, _, _ := unstructured.NestedSlice(cq.Object, "spec", "resourceGroups")
	flavors, _, _ := unstructured.NestedSlice(groups[0].(map[string]any), "flavors")
	if len(flavors) != 2 {
		t.Fatalf("flavors len = %d, want 2", len(flavors))
	}
	f0 := flavors[0].(map[string]any)
	f1 := flavors[1].(map[string]any)
	if f0["name"] != "tidal-h800" || f1["name"] != "elastic-h800" {
		t.Fatalf("flavor order = [%v, %v], want [tidal-h800, elastic-h800]", f0["name"], f1["name"])
	}
	f0Res := f0["resources"].([]any)[0].(map[string]any)
	if f0Res["nominalQuota"] != int64(0) {
		t.Fatalf("drained tidal nominalQuota = %v, want 0", f0Res["nominalQuota"])
	}
}
