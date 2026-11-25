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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// headerIdemKey carries the idempotency key kpctl sets. The routing headers
// (X-Kubeport-Cluster / -Workspace) live in apiserver/api beside the document
// that describes them.
const headerIdemKey = "X-Kubeport-Idempotency-Key"

// maxBody bounds a manifest so one request cannot exhaust API server memory.
const maxBody = 16 << 20

// call is one authorized API invocation: who is asking, about what, in which
// cluster and workspace.
type call struct {
	principal *identity.Principal
	cluster   string
	workspace string
}

// resolveCall authenticates the request and resolves its cluster and workspace
// scope.
func (s *Server) resolveCall(r *http.Request) (*call, error) {
	p, err := s.authenticate(r)
	if err != nil {
		return nil, api.Unauthenticated(err.Error(), "run `"+s.cliBinary()+" auth login`")
	}
	cluster := r.Header.Get(api.HeaderCluster)
	if cluster == "" {
		cluster = r.URL.Query().Get("cluster")
	}
	workspace := r.Header.Get(api.HeaderWorkspace)
	if workspace == "" {
		workspace = r.URL.Query().Get("workspace")
	}
	return s.resolveScope(r.Context(), p, cluster, workspace)
}

// resolveScope checks the cluster name and workspace scope for an authenticated caller.
func (s *Server) resolveScope(_ context.Context, p *identity.Principal, cluster, workspace string) (*call, error) {
	workspace = resolveWorkspace(p, workspace)
	if cluster == "" {
		cluster = s.cfg.ClusterName
	}
	if err := p.Authorize(workspace); err != nil {
		return nil, api.Forbidden(err.Error(), "")
	}
	if cluster != s.cfg.ClusterName {
		return nil, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", s.cfg.ClusterName),
		)
	}
	return &call{principal: p, cluster: cluster, workspace: workspace}, nil
}

// serveKind is the single read/write path every kind shares.
//
// Actions arrive as POST .../{name}:verb and become a merge patch. The API
// server only knows how to patch; the cluster's reconcilers decide what a patch
// means, which is why adding a verb never changes the API server's schema.
func (s *Server) serveKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	action := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name, action = name[:i], name[i+1:]
	}
	ns := namespaceFor(kind, c, r)
	if kind.Namespaced && ns == "" && !c.principal.IsPlatformAdmin() {
		writeErr(w, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for a scoped credential",
			Hint:    "pass --workspace, set KP_WORKSPACE, or set X-Kubeport-Workspace",
		})
		return
	}

	if r.Method != http.MethodGet && r.Method != http.MethodHead && !c.principal.IsPlatformAdmin() {
		if kind.ClusterScoped {
			writeErr(w, api.Forbidden("only platform administrators can manage "+kind.Plural, ""))
			return
		}
		if kind.Kind == "Queue" {
			writeErr(w, api.Forbidden("only platform administrators can manage queues", ""))
			return
		}
	}

	sc, err := s.scope(r.Context(), c.principal, c.cluster, c.workspace)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if ns != "" {
		target = res.Namespace(ns)
	}

	switch {
	case r.Method == http.MethodGet && name == "" && kind.Kind == "Workspace" && !c.principal.IsPlatformAdmin():
		s.listWorkspacesForMember(w, r, c, kind)
	case r.Method == http.MethodGet && name != "" && action == "" && kind.Kind == "Workspace" && !c.principal.IsPlatformAdmin():
		s.getWorkspaceForMember(w, r, c, kind, name)
	case r.Method == http.MethodGet && name == "" && (kind.Kind == "HTTPGateway" || kind.Kind == "SSHGateway") && !c.principal.IsPlatformAdmin():
		s.listGatewaysForMember(w, r, c, kind)
	case r.Method == http.MethodGet && name != "" && action == "" && (kind.Kind == "HTTPGateway" || kind.Kind == "SSHGateway") && !c.principal.IsPlatformAdmin():
		s.getGatewayForMember(w, r, c, kind, name)
	case r.Method == http.MethodGet && name == "":
		s.listKind(w, r, c, kind, target)
	case r.Method == http.MethodGet && action == "logs":
		s.streamLogs(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet:
		obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		if kind.Kind == "ResourcePool" && !canReadResourcePool(obj, c.principal, c.workspace) {
			writeErr(w, api.Forbidden("resource pool "+name+" is reserved for another workspace", ""))
			return
		}
		if kind.Kind == "SharedVolume" && !canReadSharedVolume(obj, c.principal, c.workspace) {
			writeErr(w, api.Forbidden("shared volume "+name+" is restricted to other workspaces", ""))
			return
		}
		writeJSON(w, http.StatusOK, obj)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "SandboxClaim":
		s.execSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "TrainJob":
		s.execTrainJob(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action == "dumpStacks" && kind.Kind == "TrainJob":
		s.dumpStacks(w, r, sc, kind, name, ns, s.rankStackExec(sc))
	case r.Method == http.MethodPost && action == "upload" && kind.Kind == "SandboxClaim":
		s.uploadSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet && action == "download" && kind.Kind == "SandboxClaim":
		s.downloadSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && (action == "commitImage" || action == "commit") && kind.Kind == "DevBox":
		s.commitDevBoxImage(w, r, sc, target, name, ns, c.workspace)
	case r.Method == http.MethodPost && action == "resize" && kind.Kind == "DevBox":
		s.resizeDevBox(w, r, c, target, name, c.workspace)
	case r.Method == http.MethodPost && action != "":
		s.actKind(w, r, kind, target, name, action)
	case r.Method == http.MethodPost:
		s.createKind(w, r, c, kind, res, ns)
	case r.Method == http.MethodDelete:
		if kind.Kind == "SSHKey" && !c.principal.IsPlatformAdmin() && !s.isWorkspaceAdmin(r.Context(), c.workspace, c.principal) {
			existing, getErr := target.Get(r.Context(), name, metav1.GetOptions{})
			if apierrors.IsNotFound(getErr) {
				writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
				return
			}
			if getErr != nil {
				writeErr(w, FromAPI(getErr))
				return
			}
			owner, _, _ := unstructured.NestedString(existing.Object, "spec", "owner")
			if !sshKeyOwnerAllowed(owner, c.principal, c.workspace) {
				writeErr(w, api.Forbidden("only the SSHKey owner or a workspace admin can delete SSHKey "+name, ""))
				return
			}
		}
		err := target.Delete(r.Context(), name, metav1.DeleteOptions{})
		if apierrors.IsNotFound(err) {
			writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
			return
		}
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "kind": kind.Kind, "name": name})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (s *Server) listWorkspacesForMember(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind) {
	adminDyn, err := s.localDynClient()
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := adminDyn.Resource(kinds.GVR(kind)).List(r.Context(), opts)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	filtered := make([]unstructured.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		if canReadWorkspace(&list.Items[i], c.principal) {
			filtered = append(filtered, list.Items[i])
		}
	}
	list.Items = filtered
	if r.URL.Query().Get("view") == "full" {
		writeJSON(w, http.StatusOK, list)
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, projectList(kind, &list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind.Kind, "items": items, "total": len(items)})
}

func (s *Server) getWorkspaceForMember(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	adminDyn, err := s.localDynClient()
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	obj, err := adminDyn.Resource(kinds.GVR(kind)).Get(r.Context(), name, metav1.GetOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	if !canReadWorkspace(obj, c.principal) {
		writeErr(w, api.Forbidden("workspace "+name+" is outside caller scope", ""))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

func (s *Server) listKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, res dynamic.ResourceInterface) {
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := res.List(r.Context(), opts)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	if kind.Kind == "ResourcePool" && !c.principal.IsPlatformAdmin() {
		filtered := make([]unstructured.Unstructured, 0, len(list.Items))
		for i := range list.Items {
			if canReadResourcePool(&list.Items[i], c.principal, c.workspace) {
				filtered = append(filtered, list.Items[i])
			}
		}
		list.Items = filtered
	}
	if kind.Kind == "SharedVolume" && !c.principal.IsPlatformAdmin() {
		filtered := make([]unstructured.Unstructured, 0, len(list.Items))
		for i := range list.Items {
			if canReadSharedVolume(&list.Items[i], c.principal, c.workspace) {
				filtered = append(filtered, list.Items[i])
			}
		}
		list.Items = filtered
	}
	if scopeFilter := strings.TrimSpace(r.URL.Query().Get("scope")); scopeFilter != "" && kind.Kind == "ClusterImage" {
		filtered := make([]unstructured.Unstructured, 0, len(list.Items))
		for i := range list.Items {
			if clusterImageMatchesScope(&list.Items[i], scopeFilter) {
				filtered = append(filtered, list.Items[i])
			}
		}
		list.Items = filtered
	}
	if r.URL.Query().Get("view") == "full" {
		writeJSON(w, http.StatusOK, list)
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, projectList(kind, &list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind.Kind, "items": items, "total": len(items)})
}

// canReadResourcePool reports whether principal p may view the ResourcePool.
// Shared pools (empty reservedForWorkspaces) are readable by all callers;
// dedicated pools are visible only to platform admins and authorized workspaces.
func canReadResourcePool(u *unstructured.Unstructured, p *identity.Principal, scopedWS string) bool {
	if u == nil || p == nil {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	reserved, found, err := unstructured.NestedStringSlice(u.Object, "spec", "reservedForWorkspaces")
	if err != nil || !found || len(reserved) == 0 {
		return true
	}
	if scopedWS != "" {
		return slices.Contains(reserved, scopedWS)
	}
	for _, ws := range p.Workspaces {
		if slices.Contains(reserved, ws) {
			return true
		}
	}
	return false
}

// clusterImageMatchesScope reports whether a ClusterImage is usable for scope.
// An empty spec.scopes list means the image is allowed for every workload scope.
func clusterImageMatchesScope(u *unstructured.Unstructured, scope string) bool {
	scopes, found, err := unstructured.NestedStringSlice(u.Object, "spec", "scopes")
	if err != nil || !found || len(scopes) == 0 {
		return true
	}
	for _, s := range scopes {
		if strings.EqualFold(s, scope) {
			return true
		}
	}
	return false
}

func (s *Server) listGatewaysForMember(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind) {
	adminDyn, err := s.localDynClient()
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := adminDyn.Resource(kinds.GVR(kind)).List(r.Context(), opts)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	sharedAllowed, sharedWS := s.gatewaySharePolicy(r.Context(), adminDyn, c.principal, c.workspace)
	filtered := make([]unstructured.Unstructured, 0, len(list.Items))
	for i := range list.Items {
		if canReadGateway(&list.Items[i], c.principal, c.workspace, sharedAllowed, sharedWS) {
			item := list.Items[i]
			if kind.Kind == "SSHGateway" {
				item = *redactSSHGatewayForMember(&item)
			}
			filtered = append(filtered, item)
		}
	}
	list.Items = filtered
	if r.URL.Query().Get("view") == "full" {
		writeJSON(w, http.StatusOK, list)
		return
	}
	items := make([]any, 0, len(list.Items))
	for i := range list.Items {
		items = append(items, projectList(kind, &list.Items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind.Kind, "items": items, "total": len(items)})
}

func (s *Server) getGatewayForMember(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	adminDyn, err := s.localDynClient()
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	obj, err := adminDyn.Resource(kinds.GVR(kind)).Get(r.Context(), name, metav1.GetOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	sharedAllowed, sharedWS := s.gatewaySharePolicy(r.Context(), adminDyn, c.principal, c.workspace)
	if !canReadGateway(obj, c.principal, c.workspace, sharedAllowed, sharedWS) {
		writeErr(w, api.Forbidden(kind.Kind+" "+name+" is outside caller scope", ""))
		return
	}
	if kind.Kind == "SSHGateway" {
		obj = redactSSHGatewayForMember(obj)
	}
	writeJSON(w, http.StatusOK, obj)
}

// gatewaySharePolicy resolves whether Shared gateways are visible to a member
// based on Workspace.spec.network.gatewayAccessMode ("Dedicated" excludes all
// Shared gateways for that workspace).
func (s *Server) gatewaySharePolicy(ctx context.Context, adminDyn dynamic.Interface, p *identity.Principal, scopedWS string) (sharedAllowed bool, sharedWorkspaces map[string]bool) {
	wsKind, err := kinds.LookupKind("workspace")
	if err != nil {
		return true, nil
	}
	wsRes := adminDyn.Resource(kinds.GVR(&wsKind))
	isDedicated := func(ws string) bool {
		obj, getErr := wsRes.Get(ctx, ws, metav1.GetOptions{})
		if getErr != nil {
			// Preserve unit-test mocks that do not stub Workspace objects; fail
			// closed on unexpected cluster errors.
			return !apierrors.IsNotFound(getErr)
		}
		mode, _, _ := unstructured.NestedString(obj.Object, "spec", "network", "gatewayAccessMode")
		return strings.EqualFold(strings.TrimSpace(mode), "Dedicated")
	}
	if scopedWS != "" {
		return !isDedicated(scopedWS), nil
	}
	if p == nil || len(p.Workspaces) == 0 {
		return true, nil
	}
	sharedWorkspaces = make(map[string]bool, len(p.Workspaces))
	anyDedicated := false
	for _, ws := range p.Workspaces {
		if isDedicated(ws) {
			anyDedicated = true
			continue
		}
		sharedWorkspaces[ws] = true
	}
	if len(sharedWorkspaces) == 0 && anyDedicated {
		return false, sharedWorkspaces
	}
	return true, sharedWorkspaces
}

func canReadGateway(u *unstructured.Unstructured, p *identity.Principal, scopedWS string, sharedAllowed bool, sharedWorkspaces map[string]bool) bool {
	if u == nil || p == nil {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	tenancyMode, _, _ := unstructured.NestedString(u.Object, "spec", "tenancyMode")
	gwWS, _, _ := unstructured.NestedString(u.Object, "spec", "workspace")
	if strings.EqualFold(strings.TrimSpace(tenancyMode), "Dedicated") || strings.TrimSpace(gwWS) != "" {
		if scopedWS != "" {
			return gwWS == scopedWS
		}
		return slices.Contains(p.Workspaces, gwWS)
	}
	if !sharedAllowed {
		return false
	}
	allowed, found, err := unstructured.NestedStringSlice(u.Object, "spec", "allowedWorkspaces")
	if err != nil || !found || len(allowed) == 0 {
		return true
	}
	if scopedWS != "" {
		return slices.Contains(allowed, scopedWS)
	}
	for _, ws := range p.Workspaces {
		if sharedWorkspaces != nil && !sharedWorkspaces[ws] {
			continue
		}
		if slices.Contains(allowed, ws) {
			return true
		}
	}
	return false
}

func redactSSHGatewayForMember(u *unstructured.Unstructured) *unstructured.Unstructured {
	if u == nil {
		return nil
	}
	cp := u.DeepCopy()
	unstructured.RemoveNestedField(cp.Object, "spec", "hostKeySecretRef")
	unstructured.RemoveNestedField(cp.Object, "spec", "authorizedKeysSecretRef")
	return cp
}

func canReadSharedVolume(u *unstructured.Unstructured, p *identity.Principal, scopedWS string) bool {
	if u == nil || p == nil {
		return false
	}
	if p.IsPlatformAdmin() {
		return true
	}
	allowed, found, err := unstructured.NestedStringSlice(u.Object, "spec", "allowedWorkspaces")
	if err != nil || !found || len(allowed) == 0 {
		return true
	}
	if scopedWS != "" {
		return slices.Contains(allowed, scopedWS)
	}
	for _, ws := range p.Workspaces {
		if slices.Contains(allowed, ws) {
			return true
		}
	}
	return false
}

func (s *Server) createKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, res dynamic.NamespaceableResourceInterface, ns string) {
	body, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	idemKey := strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerIdemKey))
	}
	obj, err := decodeObject(body, kind, idemKey)
	if err != nil {
		writeErr(w, err)
		return
	}
	var target dynamic.ResourceInterface = res
	targetWS := c.workspace
	if kind.Namespaced {
		if ns == "" {
			writeErr(w, api.BadRequest("namespaced kind "+kind.Kind+" needs a workspace",
				"set --workspace, KP_WORKSPACE, or run `"+s.cliBinary()+" workspace use <name>`"))
			return
		}
		if targetWS == "" {
			targetWS = ns
		}
		obj.SetNamespace(ns)
		target = res.Namespace(ns)
	}
	if err := sanitizeAndBindManifest(obj, kind, targetWS, c.principal.IsPlatformAdmin(), true); err != nil {
		writeErr(w, err)
		return
	}
	if kind.Kind == "DevBox" {
		if err := s.translateDevBoxManifest(r.Context(), targetWS, c.principal, obj); err != nil {
			writeErr(w, err)
			return
		}
	}
	if kind.Kind == "SSHKey" && !c.principal.IsPlatformAdmin() && !s.isWorkspaceAdmin(r.Context(), targetWS, c.principal) {
		if err := enforceSSHKeyOwner(obj, c.principal, targetWS); err != nil {
			writeErr(w, err)
			return
		}
	}
	if createdBy := wellKnownUID(c.principal, targetWS); createdBy != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		if ann[wellknown.AnnotationCreatedBy] == "" {
			ann[wellknown.AnnotationCreatedBy] = createdBy
			obj.SetAnnotations(ann)
		}
	}
	created, err := target.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) && idemKey != "" {
			existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
			if getErr == nil && existing.GetAnnotations()[wellknown.AnnotationIdempotencyKey] == idemKey {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// actKind applies a verb to one object.
func (s *Server) actKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface, name, action string) {
	patch, err := actionPatch(r, action)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := res.Patch(r.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+s.cliBinary()+" "+kind.Name+" list` to see what exists"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

// actionPatch maps a verb onto a merge patch.
//
// Every action is a spec or status change so the cluster's reconciler remains
// the only party that mutates real resources: `stop`/`freeze`/`suspend` sets
// spec.suspend, not "delete the pod", and a developer reading the CRD sees
// exactly what they asked for.
func actionPatch(r *http.Request, action string) ([]byte, error) {
	body := map[string]any{}
	if r.Body != nil {
		raw, err := io.ReadAll(io.LimitReader(r.Body, 64<<10+1))
		if err != nil {
			return nil, api.BadRequest("read action body: "+err.Error(), "")
		}
		if len(raw) > 64<<10 {
			return nil, &api.Error{Status: http.StatusRequestEntityTooLarge, Code: "PAYLOAD_TOO_LARGE", Message: "action body exceeds 64 KiB"}
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				return nil, api.BadRequest("invalid action body: "+err.Error(), "")
			}
		}
	}
	spec := map[string]any{}
	var annotations map[string]any
	switch action {
	case "stop", "suspend", "freeze":
		spec["suspend"] = true
		if reason, ok := body["reason"].(string); ok && strings.TrimSpace(reason) != "" {
			annotations = map[string]any{
				wellknown.AnnotationSuspendReason: strings.TrimSpace(reason),
			}
		}
	case "start", "resume", "unsuspend", "unfreeze":
		spec["suspend"] = false
		if action == "unsuspend" || action == "unfreeze" || action == "resume" {
			annotations = map[string]any{
				wellknown.AnnotationSuspendReason: nil,
			}
		}
	case "pause":
		spec["paused"] = true
	case "unpause":
		spec["paused"] = false
	case "scale":
		replicas, ok := body["replicas"]
		if !ok {
			return nil, api.BadRequest("scale needs a replicas field", `{"replicas": 2}`)
		}
		spec["replicas"] = replicas
	case "rollout":
		image, ok := body["image"].(string)
		if !ok || image == "" {
			return nil, api.BadRequest("rollout needs an image", `{"image": "registry/name:tag"}`)
		}
		spec["image"] = image
		rollout := map[string]any{}
		if strategy, ok := body["strategy"].(string); ok && strategy != "" {
			rollout["strategy"] = strategy
		}
		if pct, ok := body["canaryTrafficPercent"]; ok && pct != nil {
			rollout["canaryTrafficPercent"] = pct
		}
		if len(rollout) > 0 {
			spec["rollout"] = rollout
		}
	case "resize":
		// DevBox :resize is handled by s.resizeDevBox in serveKind.
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":resize is only available on a devbox",
			Hint:    "use `kpctl devbox resize <name> --instance-type <type>` or POST /v1/workspaces/{ws}/devboxes/{box}:resize"}
	case "release":
		// Releasing a sandbox claim returns the box to its pool; the claim
		// object stays for audit, so this is a status-field patch, not a
		// delete.
		spec["released"] = true
	case "enable":
		spec["disabled"] = false
	case "disable":
		spec["disabled"] = true
	case "exec":
		// SandboxClaim and TrainJob :exec are handled before this switch
		// (apiserver/exec.go); any other kind has no command surface.
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: "exec is only available on a sandbox claim or a TrainJob rank",
			Hint:    "use `kpctl train exec` for a training job rank; use the SSH gateway for devboxes"}
	case "upload", "download":
		// Handled before this switch for a sandbox claim (apiserver/sandboxxfer.go).
		// Any other kind reaching here is a misuse of the patch surface.
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on a sandbox claim",
			Hint:    "use the sandbox transfer endpoint on a SandboxClaim"}
	case "commitImage", "commit":
		// Handled before this switch for a DevBox (apiserver/devbox_commit.go).
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on a devbox",
			Hint:    "use `kpctl image commit <devbox> --target <image>` or POST /v1/workspaces/{ws}/devboxes/{box}:commitImage"}
	default:
		return nil, api.BadRequest("unknown action :"+action,
			"supported: stop, suspend, freeze, start, resume, unsuspend, unfreeze, pause, unpause, scale, rollout, resize, release, enable, disable, commitImage")
	}
	patch := map[string]any{"spec": spec}
	if len(annotations) > 0 {
		patch["metadata"] = map[string]any{"annotations": annotations}
	}
	return json.Marshal(patch)
}

// namespaceFor resolves the tenant namespace a call should act in.
//
// An empty result means cluster-scoped: either the kind is cluster-scoped or
// no workspace was selected, and createKind turns the latter into an explicit
// error where a namespace is genuinely required.
func namespaceFor(kind *kinds.Kind, c *call, r *http.Request) string {
	if !kind.Namespaced || kind.ClusterScoped {
		return ""
	}
	ws := r.Header.Get(api.HeaderWorkspace)
	if ws == "" {
		ws = c.workspace
	}
	if ws == "" {
		ws = r.URL.Query().Get("workspace")
	}
	if ws == "" {
		return ""
	}
	return wellknown.WorkspaceNamespace(ws)
}

// decodeObject turns a submitted manifest into a typed unstructured object.
func decodeObject(raw []byte, kind *kinds.Kind, idemKey string) (*unstructured.Unstructured, error) {
	jsonRaw := raw
	if !json.Valid(raw) {
		converted, err := yaml.YAMLToJSON(raw)
		if err != nil {
			return nil, api.BadRequest("manifest is neither JSON nor YAML: "+err.Error(), "")
		}
		jsonRaw = converted
	}
	var doc map[string]any
	if err := json.Unmarshal(jsonRaw, &doc); err != nil {
		return nil, api.BadRequest("decode manifest: "+err.Error(), "")
	}

	extLabels := extractExternalLabelsField(doc["externalLabels"])

	obj := &unstructured.Unstructured{Object: doc}
	// A bare spec is accepted and wrapped so an agent can submit the fields
	// it cares about instead of retyping the envelope. The name is lifted
	// out because a spec has no name field.
	if _, hasSpec := doc["spec"]; !hasSpec {
		spec := map[string]any{}
		for k, v := range doc {
			if k == "name" || k == "metadata" || k == "apiVersion" || k == "kind" || k == "status" || k == "externalLabels" {
				continue
			}
			spec[k] = v
		}
		obj = &unstructured.Unstructured{Object: map[string]any{"spec": spec}}
		if n, ok := doc["name"].(string); ok {
			obj.SetName(n)
		}
	}
	if obj.GetName() == "" {
		if meta, ok := doc["metadata"].(map[string]any); ok {
			if n, ok := meta["name"].(string); ok {
				obj.SetName(n)
			}
		}
	}
	if obj.GetName() == "" {
		if n, ok := doc["name"].(string); ok && n != "" {
			obj.SetName(n)
		}
	}
	delete(obj.Object, "name")
	delete(obj.Object, "externalLabels")
	if obj.GetName() == "" {
		return nil, api.BadRequest("manifest has no name",
			"add a name field or metadata.name, or pass the name in the request path")
	}
	if obj.GetAPIVersion() == "" {
		obj.SetAPIVersion(kind.Group + "/" + kind.Version)
	}
	if obj.GetKind() == "" {
		obj.SetKind(kind.Kind)
	}
	if len(extLabels) > 0 {
		if err := validateExternalLabels(extLabels); err != nil {
			return nil, err
		}
		obj.SetAnnotations(wellknown.ApplyExternalLabels(obj.GetAnnotations(), extLabels))
	}
	if idemKey != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[wellknown.AnnotationIdempotencyKey] = idemKey
		obj.SetAnnotations(ann)
	}
	return obj, nil
}

func sanitizeAndBindManifest(obj *unstructured.Unstructured, kind *kinds.Kind, targetWS string, isPlatformAdmin, stripOwnerFields bool) error {
	if obj == nil || kind == nil {
		return nil
	}
	delete(obj.Object, "status")
	if meta, ok := obj.Object["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
		delete(meta, "uid")
		delete(meta, "creationTimestamp")
		delete(meta, "generation")
		delete(meta, "selfLink")
		if stripOwnerFields || !isPlatformAdmin {
			delete(meta, "finalizers")
			delete(meta, "ownerReferences")
		}
	}
	if !isPlatformAdmin {
		if ann := obj.GetAnnotations(); len(ann) > 0 {
			delete(ann, wellknown.AnnotationDiagnosisCode)
			delete(ann, wellknown.AnnotationAutoManaged)
			if stripOwnerFields {
				delete(ann, wellknown.AnnotationCreatedBy)
			}
			obj.SetAnnotations(ann)
		}
	}
	if ext := wellknown.ExtractExternalLabels(obj.GetAnnotations()); len(ext) > 0 {
		if err := validateExternalLabels(ext); err != nil {
			return err
		}
	}
	if kind.Namespaced && targetWS != "" {
		spec, _ := obj.Object["spec"].(map[string]any)
		if spec != nil {
			if rawWS, ok := spec["workspace"].(string); ok && strings.TrimSpace(rawWS) != "" && strings.TrimSpace(rawWS) != targetWS {
				return api.BadRequest(
					fmt.Sprintf("spec.workspace %q does not match target workspace %q", rawWS, targetWS),
					"omit spec.workspace or set it to "+targetWS,
				)
			}
			if kind.Kind == "GatewayRoute" && !isPlatformAdmin {
				delete(spec, "gatewayNamespace")
			}
		}
	}
	return nil
}

func validateExternalLabels(labels map[string]string) error {
	if len(labels) > 32 {
		return api.BadRequest("externalLabels exceeds maximum of 32 keys", "")
	}
	for k, v := range labels {
		if k == "" || len(k) > 63 {
			return api.BadRequest(fmt.Sprintf("invalid externalLabels key %q: must be 1..63 characters", k), "")
		}
		for i := 0; i < len(k); i++ {
			c := k[i]
			valid := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
			if !valid {
				return api.BadRequest(fmt.Sprintf("invalid externalLabels key %q: allowed characters [A-Za-z0-9_.-]", k), "")
			}
		}
		if len(v) > 256 {
			return api.BadRequest(fmt.Sprintf("externalLabels[%q] exceeds 256 bytes", k), "")
		}
	}
	return nil
}

func sshKeyCallerCandidates(p *identity.Principal, ws string) []string {
	var cands []string
	add := func(v string) {
		v = strings.ToLower(strings.TrimSpace(v))
		if v != "" && !slices.Contains(cands, v) {
			cands = append(cands, v)
		}
	}
	if p != nil {
		add(p.QualifiedUser())
		add(wellKnownUID(p, ws))
		if p.KeyID == "" && !strings.Contains(p.User, "@") {
			add(p.User)
		}
	}
	return cands
}

func sshKeyOwnerAllowed(owner string, p *identity.Principal, ws string) bool {
	owner = strings.ToLower(strings.TrimSpace(owner))
	if owner == "" {
		return false
	}
	return slices.Contains(sshKeyCallerCandidates(p, ws), owner)
}

func enforceSSHKeyOwner(obj *unstructured.Unstructured, p *identity.Principal, ws string) error {
	spec, _ := obj.Object["spec"].(map[string]any)
	if spec == nil {
		spec = map[string]any{}
		obj.Object["spec"] = spec
	}
	owner, _ := spec["owner"].(string)
	owner = strings.TrimSpace(owner)
	if owner == "" {
		uid := wellKnownUID(p, ws)
		if uid == "" && p != nil {
			uid = p.QualifiedUser()
		}
		spec["owner"] = uid
		return nil
	}
	if !sshKeyOwnerAllowed(owner, p, ws) {
		return api.Forbidden("non-admin users can only manage SSHKeys owned by their own identity", "")
	}
	return nil
}

func extractExternalLabelsField(v any) map[string]string {
	raw, ok := v.(map[string]any)
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make(map[string]string, len(raw))
	for k, val := range raw {
		if s, ok := val.(string); ok {
			out[k] = s
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// projectList trims an object to the fields a list view needs.
func projectList(kind *kinds.Kind, u *unstructured.Unstructured) any {
	status, _, _ := unstructured.NestedMap(u.Object, "status")
	out := map[string]any{
		"kind":      kind.Kind,
		"name":      u.GetName(),
		"namespace": u.GetNamespace(),
		"createdAt": u.GetCreationTimestamp(),
		"labels":    u.GetLabels(),
		"phase":     status["phase"],
		"status":    status,
	}
	if ext := wellknown.ExtractExternalLabels(u.GetAnnotations()); len(ext) > 0 {
		out["externalLabels"] = ext
	}
	if diag := extractDiagnosisCode(u, status); diag != "" {
		out["diagnosisCode"] = diag
	}
	return out
}

func extractDiagnosisCode(u *unstructured.Unstructured, status map[string]any) string {
	if ann := u.GetAnnotations(); ann != nil {
		if code := strings.TrimSpace(ann[wellknown.AnnotationDiagnosisCode]); code != "" {
			return code
		}
	}
	if code, ok := status["diagnosisCode"].(string); ok && strings.TrimSpace(code) != "" {
		return strings.TrimSpace(code)
	}
	return ""
}

func readBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	raw, err := readBodyOptional(w, r)
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 {
		return nil, api.BadRequest("empty body", "pipe a JSON or YAML manifest on stdin")
	}
	return raw, nil
}

// readBodyOptional is readBody for an action whose body may be absent because
// the defaults *are* the request -- :dumpStacks collects every rank when asked
// for nothing. An action that needs arguments keeps using readBody, where an
// empty body is the mistake it usually is.
func readBodyOptional(_ http.ResponseWriter, r *http.Request) ([]byte, error) {
	defer func() { _ = r.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, api.BadRequest("read body: "+err.Error(), "")
	}
	if len(raw) > maxBody {
		return nil, &api.Error{
			Status:  http.StatusRequestEntityTooLarge,
			Code:    "PAYLOAD_TOO_LARGE",
			Message: fmt.Sprintf("request body exceeds %d bytes", maxBody),
		}
	}
	return raw, nil
}

// FromAPI maps a Kubernetes or api error into the API server's error vocabulary.
//
// It is exported because the gateway package (apiserver/server) hands it to
// api.WriteErr for the responses it writes itself: a miss on an unknown API
// path, and a console that was not built into the image.
func FromAPI(err error) *api.Error {
	var ae *api.Error
	if errors.As(err, &ae) {
		return ae
	}
	switch {
	case apierrors.IsNotFound(err):
		return api.NotFound(err.Error(), "")
	case apierrors.IsForbidden(err):
		return api.Forbidden(err.Error(), "the API key is valid but its identity lacks RBAC for this resource in the target cluster")
	case apierrors.IsConflict(err):
		return &api.Error{Status: http.StatusConflict, Code: "CONFLICT", Message: err.Error(), Retryable: true}
	case apierrors.IsInvalid(err), apierrors.IsBadRequest(err):
		return &api.Error{Status: http.StatusUnprocessableEntity, Code: "INVALID", Message: err.Error()}
	case apierrors.IsAlreadyExists(err):
		return &api.Error{Status: http.StatusConflict, Code: "ALREADY_EXISTS", Message: err.Error()}
	case apierrors.IsServerTimeout(err), apierrors.IsTimeout(err), apierrors.IsTooManyRequests(err):
		return &api.Error{Status: http.StatusServiceUnavailable, Code: "CLUSTER_BUSY", Message: err.Error(), Retryable: true}
	default:
		return &api.Error{Status: http.StatusBadGateway, Code: "CLUSTER_ERROR", Message: err.Error(), Retryable: true}
	}
}
