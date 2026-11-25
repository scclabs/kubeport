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

package apiserver

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/identity"
)

func makeTestWorkspace(members []any) *unstructured.Unstructured {
	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata":   map[string]any{"name": "team-a"},
			"spec": map[string]any{
				"displayName":   "Team A",
				"resourcePools": []any{"gpu-a100"},
				"storagePools":  []any{"fast-nvme"},
				"quota":         map[string]any{"maxGPUHoursPerMonth": int64(100)},
				"members":       members,
			},
		},
	}
}

func TestWorkspaceMemberRoleAndAccess(t *testing.T) {
	ws := makeTestWorkspace([]any{
		map[string]any{"name": "alice", "role": "owner"},
		map[string]any{"name": "bob", "role": "admin"},
		map[string]any{"name": "carol", "role": "member"},
	})

	alice := &identity.Principal{User: "alice", Workspaces: []string{"team-a"}}
	bob := &identity.Principal{User: "bob", Workspaces: []string{"team-a"}}
	carol := &identity.Principal{User: "carol", Workspaces: []string{"team-a"}}
	dave := &identity.Principal{User: "dave", Workspaces: []string{"team-b"}}

	if got := workspaceMemberRole(ws, alice); got != "owner" || !isWorkspaceAdminRole(got) {
		t.Fatalf("alice role = %q, want owner", got)
	}
	if got := workspaceMemberRole(ws, bob); got != "admin" || !isWorkspaceAdminRole(got) {
		t.Fatalf("bob role = %q, want admin", got)
	}
	if got := workspaceMemberRole(ws, carol); got != "member" || isWorkspaceAdminRole(got) {
		t.Fatalf("carol role = %q, want non-admin member", got)
	}
	if canReadWorkspace(ws, dave) {
		t.Fatal("dave must not be able to read team-a")
	}
	if !canReadWorkspace(ws, carol) {
		t.Fatal("carol should be able to read team-a")
	}
}

func TestSanitizeWorkspaceUpdateForAdmin(t *testing.T) {
	existing := makeTestWorkspace([]any{
		map[string]any{"name": "alice", "role": "owner"},
		map[string]any{"name": "bob", "role": "admin"},
	})
	existing.SetAnnotations(map[string]string{
		"external.kubeport.scclabs.dev/orderId": "ord-123",
	})
	existing.SetResourceVersion("42")
	_ = unstructured.SetNestedField(existing.Object, "Dedicated", "spec", "network", "gatewayAccessMode")

	// Admin invites carol and attempts to inflate resourcePools, quota, annotations, and gatewayAccessMode.
	incoming := makeTestWorkspace([]any{
		map[string]any{"name": "alice", "role": "owner"},
		map[string]any{"name": "bob", "role": "admin"},
		map[string]any{"name": "carol", "role": "member"},
	})
	incoming.SetAnnotations(map[string]string{
		"external.kubeport.scclabs.dev/orderId": "forged",
	})
	incoming.SetResourceVersion("1")
	_ = unstructured.SetNestedField(incoming.Object, "Running", "status", "phase")
	_ = unstructured.SetNestedField(incoming.Object, "Team A Renamed", "spec", "displayName")
	_ = unstructured.SetNestedSlice(incoming.Object, []any{"gpu-h100-secret"}, "spec", "resourcePools")
	_ = unstructured.SetNestedField(incoming.Object, int64(999999), "spec", "quota", "maxGPUHoursPerMonth")
	_ = unstructured.SetNestedField(incoming.Object, "Shared", "spec", "network", "gatewayAccessMode")
	_ = unstructured.SetNestedField(incoming.Object, "Allowlist", "spec", "network", "egressMode")

	if err := sanitizeWorkspaceUpdateForAdmin(existing, incoming, "admin"); err != nil {
		t.Fatalf("expected admin member invite to succeed, got %v", err)
	}
	if incoming.GetAnnotations()["external.kubeport.scclabs.dev/orderId"] != "ord-123" {
		t.Fatalf("annotations were forged: %+v", incoming.GetAnnotations())
	}
	if incoming.GetResourceVersion() != "42" {
		t.Fatalf("resourceVersion = %q, want 42", incoming.GetResourceVersion())
	}
	if _, hasStatus := incoming.Object["status"]; hasStatus {
		t.Fatal("status should be stripped from workspace admin update")
	}
	gwMode, _, _ := unstructured.NestedString(incoming.Object, "spec", "network", "gatewayAccessMode")
	if gwMode != "Dedicated" {
		t.Fatalf("gatewayAccessMode = %q, want Dedicated", gwMode)
	}
	egressMode, _, _ := unstructured.NestedString(incoming.Object, "spec", "network", "egressMode")
	if egressMode != "Allowlist" {
		t.Fatalf("egressMode = %q, want Allowlist", egressMode)
	}
	disp, _, _ := unstructured.NestedString(incoming.Object, "spec", "displayName")
	if disp != "Team A Renamed" {
		t.Fatalf("displayName = %q, want Team A Renamed", disp)
	}
	pools, _, _ := unstructured.NestedStringSlice(incoming.Object, "spec", "resourcePools")
	if len(pools) != 1 || pools[0] != "gpu-a100" {
		t.Fatalf("resourcePools were escalated: %v", pools)
	}
	gpuH, _, _ := unstructured.NestedInt64(incoming.Object, "spec", "quota", "maxGPUHoursPerMonth")
	if gpuH != 100 {
		t.Fatalf("quota was escalated: %d", gpuH)
	}

	// Admin tries to remove owner alice -> must be rejected.
	demote := makeTestWorkspace([]any{
		map[string]any{"name": "bob", "role": "admin"},
	})
	if err := sanitizeWorkspaceUpdateForAdmin(existing, demote, "admin"); err == nil {
		t.Fatal("expected admin removing owner to fail")
	}

	// Owner promoting bob to owner -> must be allowed.
	promote := makeTestWorkspace([]any{
		map[string]any{"name": "alice", "role": "owner"},
		map[string]any{"name": "bob", "role": "owner"},
	})
	if err := sanitizeWorkspaceUpdateForAdmin(existing, promote, "owner"); err != nil {
		t.Fatalf("expected owner promoting bob to succeed, got %v", err)
	}
}

func TestMergePrincipalWorkspaces(t *testing.T) {
	p := &identity.Principal{
		User:       "wutz",
		Workspaces: []string{"ws-a"},
	}
	merged := mergePrincipalWorkspaces(p, []string{"ws-b", "ws-a", ""})
	if merged.IsPlatformAdmin() {
		t.Fatal("merged regular user must not become platform admin")
	}
	if len(merged.Workspaces) != 2 || merged.Workspaces[0] != "ws-a" || merged.Workspaces[1] != "ws-b" {
		t.Fatalf("merged.Workspaces = %v, want [ws-a ws-b]", merged.Workspaces)
	}
	if err := merged.Authorize("ws-b"); err != nil {
		t.Fatalf("expected authorization for newly joined ws-b, got %v", err)
	}
	if err := merged.Authorize("ws-c"); err == nil {
		t.Fatal("expected ws-c outside membership to remain forbidden")
	}
	// Original principal slice must remain untouched.
	if len(p.Workspaces) != 1 || p.Workspaces[0] != "ws-a" {
		t.Fatalf("original principal mutated: %v", p.Workspaces)
	}
}
