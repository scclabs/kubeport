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

package handlers

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// DevBoxesCollection handles /v1/namespaces/{namespace}/devboxes[/{name}[:action]].
func (h *Handler) DevBoxesCollection(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if !h.requireFeature(w, r, "devboxes") {
		return
	}

	// /devboxes/{name}/commits[/{commit}] is a read-only sub-collection.
	if tail := strings.Trim(chi.URLParam(r, "*"), "/"); strings.Contains(tail, "/") {
		parts := strings.Split(tail, "/")
		if parts[1] == "commits" {
			commitName := ""
			if len(parts) >= 3 {
				commitName = parts[2]
			}
			h.handleDevBoxCommits(w, r, ns, parts[0], commitName)
			return
		}
	}

	name, action := nameAndAction(r)
	switch {
	case r.Method == http.MethodGet && name == "":
		h.listDevBoxes(w, r, ns)
	case r.Method == http.MethodPost && name == "":
		h.createDevBox(w, r, p, ns)
	case r.Method == http.MethodGet && name != "" && action == "":
		h.getDevBox(w, r, ns, name)
	case r.Method == http.MethodGet && name != "" && action == "logs":
		h.deps.StreamLogs(w, r, p, h.kindFor(r.Context(), "DevBox", cache.GVRDevBoxes, "DevBox"), name, ns)
	case r.Method == http.MethodPost && name != "" && action == "exec":
		h.deps.ExecWorkload(w, r, p, h.kindFor(r.Context(), "DevBox", cache.GVRDevBoxes, "DevBox"), name, ns)
	case r.Method == http.MethodGet && name != "" && action == "diagnose":
		h.handleDiagnose(w, r, p, ns, "DevBox", cache.GVRDevBoxes, name)
	case r.Method == http.MethodDelete && name != "" && action == "":
		h.deleteDevBox(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "resize":
		h.resizeDevBox(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && action == "commit":
		h.commitDevBox(w, r, p, ns, name)
	case r.Method == http.MethodPost && name != "" && (action == "stop" || action == "start" || action == "restart" || action == "reset-rootdisk"):
		h.actDevBox(w, r, p, ns, name, action)
	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) handleDevBoxCommits(w http.ResponseWriter, r *http.Request, ns, boxName, commitName string) {
	if r.Method != http.MethodGet {
		h.writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	if _, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRDevBoxes, ns, boxName); err != nil {
		h.writeErr(w, err)
		return
	}
	if commitName != "" {
		obj, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRDevBoxCommits, ns, commitName)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		if !commitBelongsToBox(obj, boxName) {
			h.writeErr(w, api.NotFound("DevBoxCommit "+commitName+" not found for DevBox "+boxName, ""))
			return
		}
		h.writeJSON(w, http.StatusOK, compiler.ProjectDevBoxCommitView(obj))
		return
	}
	items, err := h.deps.Cache.ListFresh(r.Context(), cache.GVRDevBoxCommits, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	views := make([]domainv1.DevBoxCommitView, 0, len(items))
	for i := range items {
		if !commitBelongsToBox(&items[i], boxName) {
			continue
		}
		views = append(views, compiler.ProjectDevBoxCommitView(&items[i]))
	}
	sort.Slice(views, func(i, j int) bool { return views[i].CommitName > views[j].CommitName })
	h.writeJSON(w, http.StatusOK, map[string]any{"kind": "DevBoxCommit", "items": views, "total": len(views)})
}

func commitBelongsToBox(obj *unstructured.Unstructured, boxName string) bool {
	if obj == nil {
		return false
	}
	if specBox, _, _ := unstructured.NestedString(obj.Object, "spec", "devBoxName"); specBox == boxName {
		return true
	}
	if obj.GetLabels()[wellknown.LabelDevBoxName] == boxName {
		return true
	}
	return strings.HasPrefix(obj.GetName(), boxName+"-")
}

func (h *Handler) listDevBoxes(w http.ResponseWriter, r *http.Request, ns string) {
	boxes, err := h.deps.Cache.List(r.Context(), cache.GVRDevBoxes, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	routesByName, gw, pc := h.loadSSHGatewayAndRoutes(r.Context(), ns)
	access := h.devBoxViewAccess(r.Context(), &pc)
	items := make([]domainv1.DevBoxView, 0, len(boxes))
	for i := range boxes {
		b := &boxes[i]
		items = append(items, h.projectDevBoxView(b, routesByName, gw, access))
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"kind": "DevBox", "items": items, "total": len(items)})
}

func (h *Handler) getDevBox(w http.ResponseWriter, r *http.Request, ns, name string) {
	box, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRDevBoxes, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	routesByName, gw, pc := h.loadSSHGatewayAndRoutes(r.Context(), ns)
	h.writeJSON(w, http.StatusOK, h.projectDevBoxView(box, routesByName, gw, h.devBoxViewAccess(r.Context(), &pc)))
}

func (h *Handler) createDevBox(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns string) {
	// Trap the fields removed from the DevBox domain API so old clients fail
	// loudly instead of silently losing storage, model mounts or preemption.
	var body struct {
		domainv1.DevBoxCreateRequest
		RemovedRootDiskSize     *string         `json:"rootDiskSize"`
		RemovedRootDiskSC       *string         `json:"rootDiskStorageClass"`
		RemovedPersistWorkspace *bool           `json:"persistWorkspace"`
		RemovedPreemptible      *bool           `json:"preemptible"`
		RemovedModelMounts      json.RawMessage `json:"modelMounts"`
	}
	idemKey, reqHash, err := h.readJSONBody(r, &body)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if body.RemovedRootDiskSize != nil || body.RemovedRootDiskSC != nil ||
		body.RemovedPersistWorkspace != nil || body.RemovedPreemptible != nil ||
		jsonFieldPresent(body.RemovedModelMounts) {
		h.writeErr(w, api.BadRequest(
			"rootDiskSize, rootDiskStorageClass, persistWorkspace, preemptible and modelMounts are no longer supported for DevBox",
			"send rootDisk {size, storageClassName, retentionDaysAfterStop}; mount model weights and datasets through volumes; scheduling follows the selected resourcePool",
		))
		return
	}
	req := body.DevBoxCreateRequest

	it, pool, err := h.resolveInstanceTypeAndPool(r.Context(), req.InstanceType, req.ResourcePool)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if it == nil && req.Resources == nil {
		h.writeErr(w, api.BadRequest("either instanceType or resources is required", "list flavors via GET /v1/namespaces/"+ns+"/instancetypes"))
		return
	}

	volNames := make([]string, 0, len(req.Volumes))
	for _, v := range req.Volumes {
		volNames = append(volNames, v.Name)
	}
	if err := h.validateActiveVolumes(r.Context(), ns, volNames, true, req.Name, 1); err != nil {
		h.writeErr(w, err)
		return
	}

	var authorizedKeys []string
	var sourceCIDRs []string
	if req.SSH != nil && req.SSH.Enabled {
		keys, err := compiler.ValidateAndNormalizeSSHKeys(req.SSH.AuthorizedKeys)
		if err != nil {
			h.writeErr(w, api.BadRequest(err.Error(), ""))
			return
		}
		authorizedKeys = keys
		sourceCIDRs = req.SSH.SourceCIDRs
	}

	caps := h.deps.Cache.Capabilities(r.Context())
	if err := compiler.ValidateDevBoxRootDisk(&req, &caps.Defaults, h.deps.Cache.StorageClasses(r.Context())); err != nil {
		h.writeStorageErr(w, err)
		return
	}
	bundle, err := compiler.CompileDevBox(ns, &req, it, pool, authorizedKeys, &caps.Defaults, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeStorageErr(w, err)
		return
	}
	if len(sourceCIDRs) > 0 {
		ann := bundle.Core.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann["kubeport.scclabs.dev/ssh-cidrs"] = strings.Join(sourceCIDRs, ",")
		bundle.Core.SetAnnotations(ann)
	}

	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	createdCore, replayed, err := exec.CreateOrReplay(r.Context(), cache.GVRDevBoxes, ns, bundle.Core, wellknown.FieldManagerCore, idemKey, reqHash)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if replayed {
		routesByName, gw, pc := h.loadSSHGatewayAndRoutes(r.Context(), ns)
		h.writeCreatedOrReplay(w, true, h.projectDevBoxView(createdCore, routesByName, gw, h.devBoxViewAccess(r.Context(), &pc)))
		return
	}

	applied, err := exec.ApplyInstanceType(r.Context(), cache.GVRDevBoxes, ns, bundle.InstanceType)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if h.deps.Reconciler != nil && caps.Features["devboxes"] {
		if rErr := h.deps.Reconciler.ProjectDevBoxAccess(r.Context(), applied); rErr != nil && h.deps.Log != nil {
			h.deps.Log.Warn("devboxes: access projection deferred to reconciler", "namespace", ns, "devbox", req.Name, "err", rErr)
		}
	}

	routesByName, gw, pc := h.loadSSHGatewayAndRoutes(r.Context(), ns)
	view := h.projectDevBoxView(applied, routesByName, gw, h.devBoxViewAccess(r.Context(), &pc))
	h.writeCreatedOrReplay(w, false, view)
}

// jsonFieldPresent reports whether an optional JSON field was sent with a
// non-null value.
func jsonFieldPresent(raw json.RawMessage) bool {
	s := strings.TrimSpace(string(raw))
	return s != "" && s != "null"
}

func (h *Handler) resizeDevBox(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.DevBoxResizeRequest
	if _, _, err := h.readJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	if _, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRDevBoxes, ns, name); err != nil {
		h.writeErr(w, err)
		return
	}
	it, pool, err := h.resolveInstanceTypeAndPool(r.Context(), req.InstanceType, req.ResourcePool)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if it == nil && req.Resources == nil {
		h.writeErr(w, api.BadRequest("either instanceType or resources is required for resize", ""))
		return
	}
	patchObj := compiler.CompileDevBoxResourcePatchObj(ns, name, it, pool, req.Resources)
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	updated, err := exec.ApplyInstanceType(r.Context(), cache.GVRDevBoxes, ns, patchObj)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	routesByName, gw, pc := h.loadSSHGatewayAndRoutes(r.Context(), ns)
	h.writeJSON(w, http.StatusOK, h.projectDevBoxView(updated, routesByName, gw, h.devBoxViewAccess(r.Context(), &pc)))
}

func (h *Handler) actDevBox(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name, action string) {
	if _, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRDevBoxes, ns, name); err != nil {
		h.writeErr(w, err)
		return
	}
	patch, err := compiler.CompileDevBoxActionPatch(action, time.Now())
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	updated, err := exec.MergePatch(r.Context(), cache.GVRDevBoxes, ns, name, patch)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	routesByName, gw, pc := h.loadSSHGatewayAndRoutes(r.Context(), ns)
	h.writeJSON(w, http.StatusOK, h.projectDevBoxView(updated, routesByName, gw, h.devBoxViewAccess(r.Context(), &pc)))
}

func (h *Handler) commitDevBox(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	var req domainv1.DevBoxCommitRequest
	if _, _, err := h.readJSONBody(r, &req); err != nil {
		h.writeErr(w, err)
		return
	}
	if _, err := h.deps.Cache.GetFresh(r.Context(), cache.GVRDevBoxes, ns, name); err != nil {
		h.writeErr(w, err)
		return
	}
	caps := h.deps.Cache.Capabilities(r.Context())
	commitObj, prewarmObj, err := compiler.CompileDevBoxCommit(ns, name, &req, &caps.Defaults, api.SanitizeIdentity(p.QualifiedUser()))
	if err != nil {
		h.writeErr(w, api.BadRequest(err.Error(), ""))
		return
	}
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	createdCommit, err := exec.ApplyCore(r.Context(), cache.GVRDevBoxCommits, ns, commitObj)
	if err != nil {
		h.writeErr(w, err)
		return
	}

	prewarmName := ""
	if prewarmObj != nil && h.deps.Cache.HasKind("devbox.scclabs.dev", "imageprewarms") {
		if pw, pwErr := h.systemSSA().ApplyProjection(r.Context(), cache.GVRImagePrewarms, "", prewarmObj); pwErr == nil && pw != nil {
			prewarmName = pw.GetName()
		}
	}

	repo, _, _ := unstructured.NestedString(createdCommit.Object, "spec", "destination", "repository")
	tags, _, _ := unstructured.NestedStringSlice(createdCommit.Object, "spec", "destination", "tags")
	phase, _, _ := unstructured.NestedString(createdCommit.Object, "status", "phase")
	digest, _, _ := unstructured.NestedString(createdCommit.Object, "status", "digest")

	h.writeJSON(w, http.StatusCreated, domainv1.DevBoxCommitView{
		CommitName:  createdCommit.GetName(),
		DevBoxName:  name,
		Namespace:   ns,
		Repository:  repo,
		Tags:        tags,
		Phase:       phase,
		Digest:      digest,
		PrewarmName: prewarmName,
	})
}

func (h *Handler) deleteDevBox(w http.ResponseWriter, r *http.Request, p *identity.Principal, ns, name string) {
	exec, err := h.ssaFor(r.Context(), p, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	deleted, err := exec.DeleteIfExists(r.Context(), cache.GVRDevBoxes, ns, name)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	if h.deps.Reconciler != nil {
		h.deps.Reconciler.WithdrawDevBoxAccess(r.Context(), ns, name)
	}
	h.writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "kind": "DevBox", "name": name, "namespace": ns})
}

func (h *Handler) loadSSHGatewayAndRoutes(ctx context.Context, ns string) (routes map[string]*unstructured.Unstructured, gw *unstructured.Unstructured, pc cache.PlatformConfig) {
	routes = map[string]*unstructured.Unstructured{}
	// HTTP projection is independent of sshgw, so platform defaults are always
	// resolved; only the SSHRoute lookup is capability gated.
	pc = h.deps.Cache.PlatformConfig(ctx)
	if !h.deps.Cache.HasKind("sshgw.scclabs.dev", "sshroutes") {
		return routes, nil, pc
	}
	if list, err := h.deps.Cache.List(ctx, cache.GVRSSHRoutes, ns); err == nil {
		for i := range list {
			item := list[i]
			routes[item.GetName()] = &item
		}
	}
	gatewayName := firstNonEmpty(pc.DevBoxSSHGatewayName, pc.SSHGatewayName)
	gatewayNS := firstNonEmpty(pc.DevBoxSSHGatewayNamespace, pc.SSHGatewayNamespace)
	if gatewayName != "" {
		if g, err := h.deps.Cache.Get(ctx, cache.GVRSSHGateways, gatewayNS, gatewayName); err == nil && !apierrors.IsNotFound(err) {
			gw = g
		}
	}
	return routes, gw, pc
}

// devBoxViewAccess captures the cluster-level URL settings once per request so
// listing many DevBoxes does not re-probe platform ConfigMaps and StorageClasses.
func (h *Handler) devBoxViewAccess(ctx context.Context, pc *cache.PlatformConfig) compiler.DevBoxViewAccess {
	if !pc.DevBoxHTTPEnabled || strings.TrimSpace(pc.DevBoxDomain) == "" {
		return compiler.DevBoxViewAccess{}
	}
	if pc.SystemNamespace == "" {
		fresh := h.deps.Cache.PlatformConfig(ctx)
		pc = &fresh
	}
	return compiler.DevBoxViewAccess{Domain: pc.DevBoxDomain, Scheme: pc.DevBoxScheme, PublicHTTPSPort: pc.DevBoxPublicHTTPSPort}
}

// projectDevBoxView resolves the companion route for box and synthesizes the
// response from the current gateway configuration.
func (h *Handler) projectDevBoxView(
	box *unstructured.Unstructured,
	routes map[string]*unstructured.Unstructured,
	gw *unstructured.Unstructured,
	access compiler.DevBoxViewAccess,
) domainv1.DevBoxView {
	access.SSHRoute = routes[compiler.DevBoxSSHRouteName(box.GetName())]
	access.SSHGateway = gw
	return compiler.ProjectDevBoxViewWithAccess(box, access)
}
