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

package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// headerIdemKey carries the idempotency key kpctl sets. The routing headers
// (X-Kubeport-Cluster / -Workspace) live in hub/api beside the document that
// describes them.
const headerIdemKey = "X-Kubeport-Idempotency-Key"

// maxBody bounds a manifest so one request cannot exhaust hub memory.
const maxBody = 16 << 20

// call is one authorized API invocation: who is asking, about what, in which
// cluster and tenant.
type call struct {
	principal *identity.Principal
	cluster   string
	workspace string
}

// resolveCall authenticates the request and picks its target cluster.
//
// The target falls back to the caller's sole Ready cluster, which makes
// `kpctl devbox list` work with no --cluster flag on a one-cluster
// installation and fail with an explicit hint on a multi-cluster one.
func (h *Hub) resolveCall(r *http.Request) (*call, error) {
	p, err := h.authenticate(r)
	if err != nil {
		return nil, api.Unauthenticated(err.Error(), "run `"+h.cliBinary()+" auth login`")
	}
	cluster := r.Header.Get(api.HeaderCluster)
	if cluster == "" {
		cluster = r.URL.Query().Get("cluster")
	}
	workspace := r.Header.Get(api.HeaderWorkspace)
	if workspace == "" {
		workspace = r.URL.Query().Get("workspace")
	}
	return h.resolveScope(r.Context(), p, cluster, workspace)
}

// resolveScope picks the cluster and tenant an authenticated caller targets.
//
// Every REST surface (/v1 and /api/v1) funnels through here so the fallback-
// to-the-sole-Ready-cluster rule and the scope check are literally the same
// code, not two copies that can drift.
func (h *Hub) resolveScope(ctx context.Context, p *identity.Principal, cluster, workspace string) (*call, error) {
	workspace = resolveWorkspace(p, workspace)
	if h.isStandalone() {
		if cluster == "" {
			cluster = h.cfg.ClusterName
		}
		if err := p.Authorize(cluster, workspace); err != nil {
			return nil, api.Forbidden(err.Error(), "")
		}
		if cluster != h.cfg.ClusterName {
			return nil, api.NotFound(
				fmt.Sprintf("cluster %q not found", cluster),
				fmt.Sprintf("this gateway is running in standalone mode for cluster %q", h.cfg.ClusterName),
			)
		}
		return &call{principal: p, cluster: cluster, workspace: workspace}, nil
	}
	if cluster == "" {
		var list clusterv1alpha1.ManagedClusterList
		if err := h.client.List(ctx, &list); err != nil {
			return nil, FromAPI(err)
		}
		ready := make([]string, 0, len(list.Items))
		for i := range list.Items {
			if list.Items[i].Status.Phase == clusterv1alpha1.ClusterReady && p.Authorize(list.Items[i].Name, "") == nil {
				ready = append(ready, list.Items[i].Name)
			}
		}
		switch len(ready) {
		case 1:
			cluster = ready[0]
		case 0:
			return nil, &api.Error{Status: http.StatusServiceUnavailable, Code: "NO_CLUSTER",
				Message: "no cluster is ready",
				Hint:    "check `" + h.cliBinary() + " cluster list`; a Tunnel cluster is Ready only while its agent is connected"}
		default:
			return nil, &api.Error{Status: http.StatusBadRequest, Code: "CLUSTER_REQUIRED",
				Message: "several clusters are available",
				Hint:    "pass --cluster, set KP_CLUSTER, or run `" + h.cliBinary() + " cluster use <name>`"}
		}
	}
	if err := p.Authorize(cluster, workspace); err != nil {
		return nil, api.Forbidden(err.Error(), "")
	}
	return &call{principal: p, cluster: cluster, workspace: workspace}, nil
}

// serveKind is the single read/write path every kind shares.
//
// Actions arrive as POST .../{name}:verb and become a merge patch. The hub
// only knows how to patch; the spoke's reconcilers decide what a patch means,
// which is why adding a verb never changes the hub's schema.
func (h *Hub) serveKind(w http.ResponseWriter, r *http.Request, c *call, kind *kinds.Kind, name string) {
	action := ""
	if i := strings.LastIndex(name, ":"); i >= 0 {
		name, action = name[:i], name[i+1:]
	}
	ns := namespaceFor(kind, c, r)
	if kind.Namespaced && ns == "" && (len(c.principal.Workspaces) > 0 || (!c.principal.IsPlatformAdmin() && len(c.principal.AdminTenants()) > 0)) {
		writeErr(w, &api.Error{
			Status:  http.StatusBadRequest,
			Code:    "WORKSPACE_REQUIRED",
			Message: "workspace is required for a scoped credential",
			Hint:    "pass --workspace, set KP_WORKSPACE, or set X-Kubeport-Workspace",
		})
		return
	}

	sc, err := h.scope(r.Context(), c.principal, c.cluster, c.workspace)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if ns != "" {
		target = res.Namespace(ns)
	}

	if kind.Kind == "Tenant" && !c.principal.IsPlatformAdmin() {
		h.serveTenantScopedKind(w, r, c.principal, kind, target, name, action)
		return
	}

	isTenantAdminScoped := kind.Kind == "Workspace" && !c.principal.IsPlatformAdmin() && len(c.principal.AdminTenants()) > 0

	switch {
	case r.Method == http.MethodGet && name == "":
		h.listKind(w, r, c.principal, kind, target)
	case r.Method == http.MethodGet && action == "logs":
		h.streamLogs(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet:
		obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		if isTenantAdminScoped && !c.principal.IsTenantAdmin(workspaceTenant(obj)) {
			writeErr(w, api.Forbidden("workspace "+name+" belongs to another tenant", ""))
			return
		}
		writeJSON(w, http.StatusOK, obj)
	case r.Method == http.MethodPost && action == "exec" && kind.Kind == "SandboxClaim":
		h.execSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && action == "upload" && kind.Kind == "SandboxClaim":
		h.uploadSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodGet && action == "download" && kind.Kind == "SandboxClaim":
		h.downloadSandbox(w, r, sc, kind, name, ns)
	case r.Method == http.MethodPost && (action == "commitImage" || action == "commit") && kind.Kind == "DevBox":
		h.commitDevBoxImage(w, r, sc, target, name, ns)
	case r.Method == http.MethodPost && action != "":
		if isTenantAdminScoped {
			obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
			if err != nil {
				writeErr(w, FromAPI(err))
				return
			}
			if !c.principal.IsTenantAdmin(workspaceTenant(obj)) {
				writeErr(w, api.Forbidden("workspace "+name+" belongs to another tenant", ""))
				return
			}
		}
		h.actKind(w, r, kind, target, name, action)
	case r.Method == http.MethodPost:
		h.createKind(w, r, c.principal, sc, kind, res, ns)
	case r.Method == http.MethodDelete:
		if isTenantAdminScoped {
			obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "name": name, "reason": "NotFound"})
				return
			}
			if err != nil {
				writeErr(w, FromAPI(err))
				return
			}
			if !c.principal.IsTenantAdmin(workspaceTenant(obj)) {
				writeErr(w, api.Forbidden("workspace "+name+" belongs to another tenant", ""))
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

// serveTenantScopedKind restricts non-platform-admin callers on Tenant CRDs:
// Tenant Admins may inspect only their own Tenant(s) read-only; all writes
// (create, suspend/resume, delete) require Platform Admin privileges.
func (h *Hub) serveTenantScopedKind(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, target dynamic.ResourceInterface, name, action string) {
	adminTenants := p.AdminTenants()
	if len(adminTenants) == 0 {
		writeErr(w, api.Forbidden("only platform or tenant administrators can access Tenant resources", ""))
		return
	}
	if r.Method != http.MethodGet || action != "" {
		writeErr(w, api.Forbidden("only platform administrators can create, modify, or delete Tenant resources", ""))
		return
	}
	if name != "" {
		if !p.IsTenantAdmin(name) {
			writeErr(w, api.Forbidden("tenant admin can only inspect their own tenant", ""))
			return
		}
		obj, err := target.Get(r.Context(), name, metav1.GetOptions{})
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		writeJSON(w, http.StatusOK, obj)
		return
	}

	items := make([]unstructured.Unstructured, 0, len(adminTenants))
	for _, tn := range adminTenants {
		obj, err := target.Get(r.Context(), tn, metav1.GetOptions{})
		if apierrors.IsNotFound(err) {
			continue
		}
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		items = append(items, *obj)
	}
	if r.URL.Query().Get("view") == "full" {
		writeJSON(w, http.StatusOK, &unstructured.UnstructuredList{Items: items})
		return
	}
	projected := make([]any, 0, len(items))
	for i := range items {
		projected = append(projected, projectList(kind, &items[i]))
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": kind.Kind, "items": projected, "total": len(projected)})
}

func (h *Hub) listKind(w http.ResponseWriter, r *http.Request, p *identity.Principal, kind *kinds.Kind, res dynamic.ResourceInterface) {
	opts := metav1.ListOptions{LabelSelector: r.URL.Query().Get("labelSelector")}
	list, err := res.List(r.Context(), opts)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	if kind.Kind == "Workspace" && !p.IsPlatformAdmin() && len(p.AdminTenants()) > 0 {
		filtered := make([]unstructured.Unstructured, 0, len(list.Items))
		for i := range list.Items {
			if p.IsTenantAdmin(workspaceTenant(&list.Items[i])) {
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

func (h *Hub) createKind(w http.ResponseWriter, r *http.Request, p *identity.Principal, sc *scoped, kind *kinds.Kind, res dynamic.NamespaceableResourceInterface, ns string) {
	body, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := decodeObject(body, kind, r.Header.Get(headerIdemKey))
	if err != nil {
		writeErr(w, err)
		return
	}
	if kind.Kind == "Workspace" {
		if err := h.prepareAndValidateWorkspaceCreate(r.Context(), p, sc, obj); err != nil {
			writeErr(w, err)
			return
		}
	}
	var target dynamic.ResourceInterface = res
	if kind.Namespaced {
		if ns == "" {
			writeErr(w, api.BadRequest("namespaced kind "+kind.Kind+" needs a workspace",
				"set --workspace, KP_WORKSPACE, or run `"+h.cliBinary()+" workspace use <name>`"))
			return
		}
		obj.SetNamespace(ns)
		target = res.Namespace(ns)
	}
	created, err := target.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) {
			// A retried create must converge on the existing object rather
			// than fail: agents retry after a timeout by design.
			existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
			if getErr == nil {
				writeJSON(w, http.StatusOK, existing)
				return
			}
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusCreated, created)
}

// prepareAndValidateWorkspaceCreate enforces Tenant Admin scoping and Tenant
// boundaries (suspension, pool allowlists, and maxWorkspaces quota) before a
// Workspace CRD is created on the cluster.
func (h *Hub) prepareAndValidateWorkspaceCreate(ctx context.Context, p *identity.Principal, sc *scoped, obj *unstructured.Unstructured) error {
	wsTenant := workspaceTenant(obj)
	if !p.IsPlatformAdmin() {
		adminTenants := p.AdminTenants()
		if len(adminTenants) == 0 {
			return api.Forbidden("only platform or tenant administrators can create workspaces", "")
		}
		if wsTenant == "" {
			if len(adminTenants) == 1 {
				wsTenant = adminTenants[0]
			} else {
				return api.BadRequest("spec.tenant is required when administering multiple tenants",
					"set spec.tenant to one of your administered tenants")
			}
		} else if !p.IsTenantAdmin(wsTenant) {
			return api.Forbidden("cannot create workspace under tenant "+wsTenant,
				"tenant admins can only create workspaces under their own tenant")
		}
	}
	if wsTenant == "" {
		return nil
	}

	if err := unstructured.SetNestedField(obj.Object, wsTenant, "spec", "tenant"); err != nil {
		return err
	}
	labels := obj.GetLabels()
	if labels == nil {
		labels = map[string]string{}
	}
	labels[wellknown.LabelTenant] = wsTenant
	obj.SetLabels(labels)

	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		return err
	}
	tenantObj, err := sc.dyn.Resource(kinds.GVR(&tk)).Get(ctx, wsTenant, metav1.GetOptions{})
	if apierrors.IsNotFound(err) {
		return api.BadRequest("tenant "+wsTenant+" does not exist", "create the Tenant first")
	}
	if err != nil {
		return FromAPI(err)
	}
	if suspended, _, _ := unstructured.NestedBool(tenantObj.Object, "spec", "suspend"); suspended {
		return api.Forbidden("tenant "+wsTenant+" is suspended", "cannot create workspaces while the tenant is suspended")
	}

	if allowed, ok, _ := unstructured.NestedStringSlice(tenantObj.Object, "spec", "allowedResourcePools"); ok && len(allowed) > 0 {
		requested, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "resourcePools")
		if bad := firstDisallowedPool(requested, allowed); bad != "" {
			return api.Forbidden(
				fmt.Sprintf("resourcePool %q is not allowed for tenant %q", bad, wsTenant),
				fmt.Sprintf("allowed resource pools: %s", strings.Join(allowed, ", ")),
			)
		}
	}
	if allowed, ok, _ := unstructured.NestedStringSlice(tenantObj.Object, "spec", "allowedStoragePools"); ok && len(allowed) > 0 {
		requested, _, _ := unstructured.NestedStringSlice(obj.Object, "spec", "storagePools")
		if bad := firstDisallowedPool(requested, allowed); bad != "" {
			return api.Forbidden(
				fmt.Sprintf("storagePool %q is not allowed for tenant %q", bad, wsTenant),
				fmt.Sprintf("allowed storage pools: %s", strings.Join(allowed, ", ")),
			)
		}
	}
	if maxWS := nestedInt64Value(tenantObj.Object, "spec", "quota", "maxWorkspaces"); maxWS > 0 {
		existing := h.listTenantWorkspaces(ctx, sc, wsTenant)
		count := int64(0)
		for _, name := range existing {
			if name != obj.GetName() {
				count++
			}
		}
		if count >= maxWS {
			return api.Forbidden(
				fmt.Sprintf("tenant %q reached maxWorkspaces quota (%d/%d)", wsTenant, count, maxWS),
				"delete an unused workspace or ask a platform administrator to raise the tenant quota",
			)
		}
	}
	return nil
}

func firstDisallowedPool(requested, allowed []string) string {
	set := make(map[string]bool, len(allowed))
	for _, p := range allowed {
		set[p] = true
	}
	for _, r := range requested {
		if !set[r] {
			return r
		}
	}
	return ""
}

func nestedInt64Value(obj map[string]any, fields ...string) int64 {
	v, found, err := unstructured.NestedFieldNoCopy(obj, fields...)
	if err != nil || !found || v == nil {
		return 0
	}
	switch n := v.(type) {
	case int64:
		return n
	case int32:
		return int64(n)
	case int:
		return int64(n)
	case float64:
		return int64(n)
	default:
		return 0
	}
}

// actKind applies a verb to one object.
func (h *Hub) actKind(w http.ResponseWriter, r *http.Request, kind *kinds.Kind, res dynamic.ResourceInterface, name, action string) {
	patch, err := actionPatch(r, action)
	if err != nil {
		writeErr(w, err)
		return
	}
	obj, err := res.Patch(r.Context(), name, types.MergePatchType, patch, metav1.PatchOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("%s %q does not exist", kind.Kind, name), "run `"+h.cliBinary()+" "+kind.Name+" list` to see what exists"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, obj)
}

// actionPatch maps a verb onto a merge patch.
//
// Every action is a spec or status change so the spoke's reconciler remains
// the only party that mutates real resources: `stop`/`freeze`/`suspend` sets
// spec.suspend, not "delete the pod", and a developer reading the CRD sees
// exactly what they asked for.
func actionPatch(r *http.Request, action string) ([]byte, error) {
	body := map[string]any{}
	if raw, _ := io.ReadAll(io.LimitReader(r.Body, maxBody)); len(raw) > 0 {
		if err := json.Unmarshal(raw, &body); err != nil {
			return nil, api.BadRequest("invalid action body: "+err.Error(), "")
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
		// A devbox resize is a spec change like any other: the controller
		// decides whether the running box can be resized in place or must be
		// recreated, and reports that through status. An optional resourcePool
		// lets a box migrate between CPU-only and GPU pools while keeping its
		// persistent system disk.
		instanceType, ok := body["instanceType"].(string)
		if !ok || instanceType == "" {
			return nil, api.BadRequest("resize needs an instanceType", `{"instanceType": "a100-1"}`)
		}
		spec["instanceType"] = instanceType
		if pool, ok := body["resourcePool"].(string); ok && pool != "" {
			spec["resourcePool"] = pool
		}
	case "release":
		// Releasing a sandbox claim returns the box to its pool; the claim
		// object stays for audit, so this is a status-field patch, not a
		// delete.
		spec["released"] = true
	case "exec":
		// SandboxClaim :exec is handled before this switch (hub/exec.go); any
		// other kind has no command surface.
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: "exec is only available on a sandbox claim",
			Hint:    "only sandbox claims can be exec'd; use the SSH gateway for devboxes"}
	case "upload", "download":
		// Handled before this switch for a sandbox claim (hub/sandboxxfer.go).
		// Any other kind reaching here is a misuse of the patch surface.
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on a sandbox claim",
			Hint:    "use the sandbox transfer endpoint on a SandboxClaim"}
	case "commitImage", "commit":
		// Handled before this switch for a DevBox (hub/devbox_commit.go).
		return nil, &api.Error{Status: http.StatusNotImplemented, Code: "NOT_A_PATCH",
			Message: ":" + action + " is only available on a devbox",
			Hint:    "use `kpctl image commit <devbox> --target <image>` or POST /v1/workspaces/{ws}/devboxes/{box}:commitImage"}
	default:
		return nil, api.BadRequest("unknown action :"+action,
			"supported: stop, suspend, freeze, start, resume, unsuspend, unfreeze, pause, unpause, scale, rollout, resize, release, commitImage")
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

func readBody(_ http.ResponseWriter, r *http.Request) ([]byte, error) {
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
	if len(raw) == 0 {
		return nil, api.BadRequest("empty body", "pipe a JSON or YAML manifest on stdin")
	}
	return raw, nil
}

// FromAPI maps a Kubernetes or api error into the hub's error vocabulary.
//
// It is exported because the gateway package (hub/server) hands it to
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
