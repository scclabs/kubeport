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
	"context"
	"fmt"
	"slices"
	"strings"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apiserver/inventory"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

func (s *Server) localDynClient() (dynamic.Interface, error) {
	if s.localDyn != nil {
		return s.localDyn, nil
	}
	if s.localCfg == nil {
		return nil, fmt.Errorf("local cluster config is not initialized")
	}
	return dynamic.NewForConfig(s.localCfg)
}

func workspaceGVR() (kinds.Kind, error) {
	return kinds.LookupKind("Workspace")
}

// isWorkspaceAdminRole reports whether a WorkspaceMember role has workspace
// administration authority (member management and workspace profile updates).
func isWorkspaceAdminRole(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "owner", "admin":
		return true
	default:
		return false
	}
}

// workspaceMemberRole returns the caller's role in a Workspace CRD's
// spec.members list ("owner", "admin", "member", "viewer", or "").
func workspaceMemberRole(ws *unstructured.Unstructured, p *identity.Principal) string {
	if ws == nil || p == nil {
		return ""
	}
	members, found, err := unstructured.NestedSlice(ws.Object, "spec", "members")
	if err != nil || !found {
		return ""
	}
	wsName := ws.GetName()
	candidates := make([]string, 0, 3)
	addCand := func(v string) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && !slices.Contains(candidates, v) {
			candidates = append(candidates, v)
		}
	}
	addCand(p.QualifiedUser())
	if p.KeyID == "" && !strings.Contains(p.User, "@") {
		addCand(p.User)
		addCand(wellKnownUID(p, wsName))
	}

	for _, raw := range members {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name, _ := m["name"].(string)
		role, _ := m["role"].(string)
		if slices.Contains(candidates, strings.ToLower(strings.TrimSpace(name))) {
			return strings.ToLower(strings.TrimSpace(role))
		}
	}
	return ""
}

// canReadWorkspace reports whether caller p may read ws (either as a platform
// admin, via principal workspace scope, or via membership in spec.members).
func canReadWorkspace(ws *unstructured.Unstructured, p *identity.Principal) bool {
	if ws == nil || p == nil {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	if slices.Contains(p.Workspaces, ws.GetName()) {
		return true
	}
	return workspaceMemberRole(ws, p) != ""
}

// callerWorkspaceRoles returns a map of workspace name -> member role for all
// Workspaces where caller p is listed in spec.members.
func (s *Server) callerWorkspaceRoles(ctx context.Context, p *identity.Principal) map[string]string {
	out := map[string]string{}
	if p == nil {
		return out
	}
	if s.inv != nil && s.inv.Synced(s.cfg.ClusterName) {
		entries := s.inv.List(s.cfg.ClusterName, inventory.KindWorkspace)
		for _, e := range entries {
			ws := &unstructured.Unstructured{Object: e.Object}
			if role := workspaceMemberRole(ws, p); role != "" {
				out[ws.GetName()] = role
			}
		}
		return out
	}
	if s.localCfg == nil {
		return out
	}
	dyn, err := s.localDynClient()
	if err != nil {
		return out
	}
	k, err := workspaceGVR()
	if err != nil {
		return out
	}
	list, err := dyn.Resource(kinds.GVR(&k)).List(ctx, metav1.ListOptions{})
	if err != nil {
		return out
	}
	for i := range list.Items {
		ws := &list.Items[i]
		if role := workspaceMemberRole(ws, p); role != "" {
			out[ws.GetName()] = role
		}
	}
	return out
}

func (s *Server) isWorkspaceAdmin(ctx context.Context, wsName string, p *identity.Principal) bool {
	if p == nil || wsName == "" {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	return isWorkspaceAdminRole(s.callerWorkspaceRoles(ctx, p)[wsName])
}

// callerIsAnyWorkspaceAdmin reports whether caller p is an owner or admin of
// at least one Workspace.
func (s *Server) callerIsAnyWorkspaceAdmin(ctx context.Context, p *identity.Principal) bool {
	if p == nil {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	for _, role := range s.callerWorkspaceRoles(ctx, p) {
		if isWorkspaceAdminRole(role) {
			return true
		}
	}
	return false
}

func collectWorkspaceMemberRoles(ws *unstructured.Unstructured, out map[string]map[string]string) {
	if ws == nil {
		return
	}
	wsName := ws.GetName()
	if wsName == "" {
		return
	}
	members, found, err := unstructured.NestedSlice(ws.Object, "spec", "members")
	if err != nil || !found {
		return
	}
	for _, raw := range members {
		m, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(asString(m["name"])))
		role := strings.ToLower(strings.TrimSpace(asString(m["role"])))
		if name == "" {
			continue
		}
		if role == "" {
			role = "member"
		}
		if out[name] == nil {
			out[name] = map[string]string{}
		}
		out[name][wsName] = role
	}
}

// allWorkspaceMemberRoles returns a map of lowercased member name -> (workspace -> role)
// derived from live Workspace.spec.members across the cluster.
func (s *Server) allWorkspaceMemberRoles(ctx context.Context) map[string]map[string]string {
	out := map[string]map[string]string{}
	if s.inv != nil && s.inv.Synced(s.cfg.ClusterName) {
		entries := s.inv.List(s.cfg.ClusterName, inventory.KindWorkspace)
		for _, e := range entries {
			collectWorkspaceMemberRoles(&unstructured.Unstructured{Object: e.Object}, out)
		}
		return out
	}
	if s.localCfg == nil {
		return out
	}
	dyn, err := s.localDynClient()
	if err != nil {
		return out
	}
	k, err := workspaceGVR()
	if err != nil {
		return out
	}
	list, err := dyn.Resource(kinds.GVR(&k)).List(ctx, metav1.ListOptions{})
	if err != nil {
		return out
	}
	for i := range list.Items {
		collectWorkspaceMemberRoles(&list.Items[i], out)
	}
	return out
}

// enrichPrincipalWorkspaces returns a copy of p whose Workspaces list includes
// live workspaces granted via Workspace.spec.members, so inviting or removing a
// member in a Workspace takes effect immediately.
func (s *Server) enrichPrincipalWorkspaces(ctx context.Context, p *identity.Principal) *identity.Principal {
	if p == nil || p.IsPlatformAdmin() {
		return p
	}
	var extra []string
	for wsName := range s.callerWorkspaceRoles(ctx, p) {
		extra = append(extra, wsName)
	}
	return mergePrincipalWorkspaces(p, extra)
}

// mergePrincipalWorkspaces merges additional workspace names into a cloned
// Principal without ever clearing an existing non-empty scope (which would
// unintentionally turn a scoped user into a platform admin).
func mergePrincipalWorkspaces(p *identity.Principal, extra []string) *identity.Principal {
	if p == nil || p.IsPlatformAdmin() || len(extra) == 0 {
		return p
	}
	seen := make(map[string]struct{}, len(p.Workspaces)+len(extra))
	merged := make([]string, 0, len(p.Workspaces)+len(extra))
	add := func(ws string) {
		ws = strings.TrimSpace(ws)
		if ws == "" {
			return
		}
		if _, dup := seen[ws]; dup {
			return
		}
		seen[ws] = struct{}{}
		merged = append(merged, ws)
	}
	for _, ws := range p.Workspaces {
		add(ws)
	}
	for _, ws := range extra {
		add(ws)
	}
	if len(merged) == 0 {
		return p
	}
	slices.Sort(merged)
	cp := *p
	cp.Workspaces = merged
	return &cp
}

// sanitizeWorkspaceUpdateForAdmin preserves platform-governed fields on a
// Workspace update submitted by a workspace owner/admin (non-platform-admin)
// so they can manage members, displayName, and imageRegistry without escalating
// quotas, resource pools, storage pools, cohort, or suspend state.
func sanitizeWorkspaceUpdateForAdmin(existing, incoming *unstructured.Unstructured, callerRole string) error {
	if existing == nil || incoming == nil {
		return fmt.Errorf("workspace object is required")
	}
	existSpec, _, _ := unstructured.NestedMap(existing.Object, "spec")
	inSpec, _, _ := unstructured.NestedMap(incoming.Object, "spec")
	if existSpec == nil {
		existSpec = map[string]any{}
	}
	if inSpec == nil {
		inSpec = map[string]any{}
	}

	// Only workspace owners (not admins) may add, demote, or remove owners.
	if callerRole == "admin" {
		if !ownersEqual(existSpec["members"], inSpec["members"]) {
			return fmt.Errorf("only workspace owners or platform administrators can modify owner memberships")
		}
	}

	// Build merged spec: start from existing platform-governed spec and only
	// accept workspace-admin-editable fields.
	merged := map[string]any{}
	for k, v := range existSpec {
		merged[k] = v
	}
	for _, allowed := range []string{"displayName", "members", "imageRegistry"} {
		if v, ok := inSpec[allowed]; ok {
			merged[allowed] = v
		}
	}
	if rawNet, ok := inSpec["network"].(map[string]any); ok {
		netCopy := make(map[string]any, len(rawNet))
		for k, v := range rawNet {
			netCopy[k] = v
		}
		// Keep platform-enforced gatewayAccessMode immutable for non-platform-admins.
		if existNet, ok := existSpec["network"].(map[string]any); ok {
			if mode, has := existNet["gatewayAccessMode"]; has && mode != "" {
				netCopy["gatewayAccessMode"] = mode
			} else {
				delete(netCopy, "gatewayAccessMode")
			}
		} else {
			delete(netCopy, "gatewayAccessMode")
		}
		merged["network"] = netCopy
	}
	incoming.Object["spec"] = merged
	delete(incoming.Object, "status")
	// Preserve cluster metadata fields that must not be forged or stripped by
	// workspace admins (name, labels, annotations, resourceVersion, finalizers, ownerReferences).
	incoming.SetName(existing.GetName())
	incoming.SetLabels(existing.GetLabels())
	incoming.SetAnnotations(existing.GetAnnotations())
	incoming.SetResourceVersion(existing.GetResourceVersion())
	incoming.SetFinalizers(existing.GetFinalizers())
	incoming.SetOwnerReferences(existing.GetOwnerReferences())
	return nil
}

func ownersEqual(aRaw, bRaw any) bool {
	extract := func(raw any) []string {
		list, ok := raw.([]any)
		if !ok {
			return nil
		}
		var out []string
		for _, item := range list {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			role, _ := m["role"].(string)
			name, _ := m["name"].(string)
			if strings.EqualFold(strings.TrimSpace(role), "owner") {
				out = append(out, strings.ToLower(strings.TrimSpace(name)))
			}
		}
		slices.Sort(out)
		return out
	}
	return slices.Equal(extract(aRaw), extract(bRaw))
}
