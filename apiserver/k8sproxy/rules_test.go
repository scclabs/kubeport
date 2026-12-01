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

package k8sproxy

import (
	"net/http"
	"testing"

	"github.com/scclabs/kubeport/pkg/identity"
)

func TestParsePath(t *testing.T) {
	tests := []struct {
		name    string
		path    string
		want    PathInfo
		wantErr bool
	}{
		{
			name: "core namespaced resource",
			path: "/api/v1/namespaces/team-a/persistentvolumeclaims/data",
			want: PathInfo{Version: "v1", Resource: "persistentvolumeclaims", Namespace: "team-a", Name: "data"},
		},
		{
			name: "group namespaced collection",
			path: "/apis/devbox.scclabs.dev/v1alpha1/namespaces/team-a/devboxes",
			want: PathInfo{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes", Namespace: "team-a"},
		},
		{
			name: "status subresource",
			path: "/apis/infer.scclabs.dev/v1alpha1/namespaces/team-a/inferenceservices/svc/status",
			want: PathInfo{Group: "infer.scclabs.dev", Version: "v1alpha1", Resource: "inferenceservices", Namespace: "team-a", Name: "svc", Subresource: "status"},
		},
		{
			name: "cluster scoped resource",
			path: "/apis/workspace.scclabs.dev/v1alpha1/workspaces/team-a",
			want: PathInfo{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces", Name: "team-a"},
		},
		{name: "discovery rejected", path: "/apis/devbox.scclabs.dev", wantErr: true},
		{name: "openapi rejected", path: "/openapi/v3", wantErr: true},
		{name: "traversal rejected", path: "/api/v1/namespaces/team-a/../../secrets", wantErr: true},
		{name: "too many segments", path: "/api/v1/namespaces/team-a/pods/p/exec/x", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParsePath(tt.path)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("ParsePath(%q) = %+v, want error", tt.path, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParsePath(%q): %v", tt.path, err)
			}
			if got != tt.want {
				t.Fatalf("ParsePath(%q) = %+v, want %+v", tt.path, got, tt.want)
			}
		})
	}
}

func TestRulesNeverExposeSensitiveResources(t *testing.T) {
	forbidden := map[string]bool{
		"secrets": true, "pods": true, "nodes": true, "namespaces": true,
		"serviceaccounts": true, "clusterroles": true, "clusterrolebindings": true,
		"roles": true, "rolebindings": true,
	}
	for _, rule := range Rules() {
		if forbidden[rule.Resource] {
			t.Errorf("passthrough table exposes %q from group %q", rule.Resource, rule.Group)
		}
		if rule.Group == "rbac.authorization.k8s.io" || rule.Group == "admissionregistration.k8s.io" {
			t.Errorf("passthrough table exposes group %q", rule.Group)
		}
	}
}

func TestValidateScopesAndVerbs(t *testing.T) {
	admin := &identity.Principal{User: "platform"}
	scoped := &identity.Principal{User: "team-a", Namespaces: []string{"team-a"}}

	devbox := PathInfo{Group: "devbox.scclabs.dev", Version: "v1alpha1", Resource: "devboxes", Namespace: "team-a", Name: "box"}
	collection := devbox
	collection.Name = ""
	if e := Validate(&collection, http.MethodPost, admin); e != nil {
		t.Fatalf("admin POST devbox: %v", e)
	}
	if e := Validate(&devbox, http.MethodPut, admin); e != nil {
		t.Fatalf("admin PUT devbox: %v", e)
	}
	if e := Validate(&devbox, http.MethodDelete, admin); e != nil {
		t.Fatalf("admin DELETE devbox: %v", e)
	}

	// Namespace isolation is enforced before the upstream call.
	other := devbox
	other.Namespace = "team-b"
	if e := Validate(&other, http.MethodGet, scoped); e == nil {
		t.Fatal("scoped caller read team-b: want forbidden")
	}

	// Namespaced resources require an explicit namespace (no cross-namespace list).
	allNS := devbox
	allNS.Namespace = ""
	if e := Validate(&allNS, http.MethodGet, admin); e == nil {
		t.Fatal("all-namespace list: want bad request")
	}

	// Namespaced PVC writes are allowed within the caller's namespace.
	pvc := PathInfo{Version: "v1", Resource: "persistentvolumeclaims", Namespace: "team-a", Name: "data"}
	if e := Validate(&pvc, http.MethodGet, scoped); e != nil {
		t.Fatalf("read PVC: %v", e)
	}
	if e := Validate(&pvc, http.MethodDelete, scoped); e != nil {
		t.Fatalf("delete PVC in allowed namespace: %v", e)
	}

	// Read-only resources (metering) reject writes but allow reads.
	usage := PathInfo{Group: "metering.scclabs.dev", Version: "v1alpha1", Resource: "resourceusages", Namespace: "team-a", Name: "u1"}
	if e := Validate(&usage, http.MethodGet, scoped); e != nil {
		t.Fatalf("read ResourceUsage: %v", e)
	}
	if e := Validate(&usage, http.MethodDelete, scoped); e == nil {
		t.Fatal("delete ResourceUsage: want forbidden")
	}

	// Cluster-scoped resources require cluster-admin and no namespace segment.
	workspace := PathInfo{Group: "workspace.scclabs.dev", Version: "v1alpha1", Resource: "workspaces", Name: "team-a"}
	if e := Validate(&workspace, http.MethodGet, scoped); e == nil {
		t.Fatal("scoped caller read Workspace: want forbidden")
	}
	if e := Validate(&workspace, http.MethodGet, admin); e != nil {
		t.Fatalf("admin read Workspace: %v", e)
	}
	if e := Validate(&workspace, http.MethodPut, admin); e != nil {
		t.Fatalf("admin write Workspace: %v", e)
	}

	// Unknown resources are rejected even for cluster admins.
	secrets := PathInfo{Version: "v1", Resource: "secrets", Namespace: "team-a", Name: "s"}
	if e := Validate(&secrets, http.MethodGet, admin); e == nil {
		t.Fatal("read secrets: want forbidden")
	}

	// status is readable but never writable; other subresources are hidden.
	status := devbox
	status.Subresource = "status"
	if e := Validate(&status, http.MethodGet, admin); e != nil {
		t.Fatalf("read status: %v", e)
	}
	if e := Validate(&status, http.MethodPut, admin); e == nil {
		t.Fatal("write status: want forbidden")
	}
	exec := devbox
	exec.Subresource = "exec"
	if e := Validate(&exec, http.MethodGet, admin); e == nil {
		t.Fatal("exec subresource: want forbidden")
	}
}
