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
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/store"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// v1Tenants serves GET /v1/tenants and POST /v1/tenants.
//
// In standalone mode, tenants are backed directly by cluster-scoped Layer 1
// `Tenant` CRDs on the local cluster. In fleet mode, tenants are backed by the
// Hub federated store (supporting DIRECT, WHOLESALE, and 1-level SUB_TENANT).
func (h *Hub) v1Tenants(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}

	switch r.Method {
	case http.MethodGet:
		if !p.IsPlatformAdmin() && len(p.AdminTenants()) == 0 {
			writeErr(w, api.Forbidden("this credential is scoped and cannot list tenants", "use a platform-admin or tenant-admin credential"))
			return
		}
		if h.isStandalone() {
			h.listStandaloneTenants(w, r, p)
			return
		}
		q := r.URL.Query()
		items, err := h.store.ListTenants(r.Context(), &store.TenantFilter{
			ParentTenantID: q.Get("parent_tenant_id"),
			TenantType:     q.Get("tenant_type"),
			Status:         q.Get("status"),
		})
		if err != nil {
			writeErr(w, err)
			return
		}
		if !p.IsPlatformAdmin() {
			filtered := make([]store.TenantRecord, 0, len(items))
			for i := range items {
				if p.IsTenantAdmin(items[i].ID) || p.IsTenantAdmin(items[i].Slug) {
					filtered = append(filtered, items[i])
				}
			}
			items = filtered
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	case http.MethodPost:
		if !p.IsPlatformAdmin() {
			writeErr(w, api.Forbidden("only platform administrators can create or update tenants", "use a platform-admin credential"))
			return
		}
		if h.isStandalone() {
			h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
				h.createStandaloneTenant(rw, req, p)
			})
			return
		}
		h.withIdempotency(w, r, h.createTenant)
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Hub) createTenant(w http.ResponseWriter, r *http.Request) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		ID              string            `json:"id"`
		Slug            string            `json:"slug"`
		DisplayName     string            `json:"displayName"`
		TenantType      string            `json:"tenantType"`
		ParentTenantID  string            `json:"parentTenantId"`
		CustomDomain    string            `json:"customDomain"`
		WholesaleQuotas json.RawMessage   `json:"wholesaleQuotas"`
		ExternalLabels  map[string]string `json:"externalLabels"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("invalid tenant payload: "+err.Error(), ""))
		return
	}
	req.ID = strings.TrimSpace(req.ID)
	req.Slug = strings.TrimSpace(req.Slug)
	if req.ID == "" && req.Slug == "" {
		writeErr(w, api.BadRequest("tenant requires id or slug", `{"slug": "acme-ai", "tenantType": "DIRECT"}`))
		return
	}
	if req.ID == "" {
		req.ID = req.Slug
	}
	if req.Slug == "" {
		req.Slug = req.ID
	}
	if req.TenantType != "" &&
		req.TenantType != store.TenantTypeDirect &&
		req.TenantType != store.TenantTypeWholesale &&
		req.TenantType != store.TenantTypeSubTenant {
		writeErr(w, api.BadRequest("unsupported tenantType "+req.TenantType, "supported: DIRECT, WHOLESALE, SUB_TENANT"))
		return
	}
	rec := &store.TenantRecord{
		ID:              req.ID,
		Slug:            req.Slug,
		DisplayName:     req.DisplayName,
		TenantType:      req.TenantType,
		ParentTenantID:  strings.TrimSpace(req.ParentTenantID),
		CustomDomain:    strings.TrimSpace(req.CustomDomain),
		WholesaleQuotas: req.WholesaleQuotas,
		Status:          store.TenantStatusActive,
		ExternalLabels:  req.ExternalLabels,
	}
	if err := h.store.UpsertTenant(r.Context(), rec); err != nil {
		switch {
		case errors.Is(err, store.ErrInvalidHierarchy):
			writeErr(w, &api.Error{
				Status:  http.StatusBadRequest,
				Code:    "INVALID_HIERARCHY",
				Message: err.Error(),
				Hint:    "sub-tenants can only attach to a top-level WHOLESALE or DIRECT tenant (max depth 1)",
			})
		case errors.Is(err, store.ErrNotFound):
			writeErr(w, api.NotFound("parent tenant "+rec.ParentTenantID+" not found", "create the parent tenant first"))
		default:
			writeErr(w, err)
		}
		return
	}
	stored, err := h.store.GetTenant(r.Context(), rec.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusCreated, stored)
}

// v1Tenant serves GET/DELETE /v1/tenants/{tenant} and POST /v1/tenants/{tenant}:suspend|:resume.
func (h *Hub) v1Tenant(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}

	rawParam := chi.URLParam(r, "tenant")
	tenantID, action := rawParam, ""
	if idx := strings.LastIndex(rawParam, ":"); idx >= 0 {
		tenantID, action = rawParam[:idx], rawParam[idx+1:]
	}

	switch {
	case r.Method == http.MethodGet && action == "":
		if !p.IsPlatformAdmin() && !p.IsTenantAdmin(tenantID) && len(p.AdminTenants()) == 0 {
			writeErr(w, api.Forbidden("this credential cannot inspect tenant "+tenantID, "use a platform-admin or tenant-admin credential for this tenant"))
			return
		}
		if h.isStandalone() {
			if !p.IsPlatformAdmin() && !p.IsTenantAdmin(tenantID) {
				writeErr(w, api.Forbidden("tenant admin can only inspect their own tenant", ""))
				return
			}
			h.getStandaloneTenant(w, r, p, tenantID)
			return
		}
		rec, err := h.store.GetTenant(r.Context(), tenantID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, api.NotFound("tenant "+tenantID+" not found", ""))
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		if !p.IsPlatformAdmin() && !p.IsTenantAdmin(rec.ID) && !p.IsTenantAdmin(rec.Slug) {
			writeErr(w, api.Forbidden("tenant admin can only inspect their own tenant", ""))
			return
		}
		writeJSON(w, http.StatusOK, rec)
	case r.Method == http.MethodDelete && action == "":
		if !p.IsPlatformAdmin() {
			writeErr(w, api.Forbidden("only platform administrators can delete tenants", "use a platform-admin credential"))
			return
		}
		if h.isStandalone() {
			h.deleteStandaloneTenant(w, r, p, tenantID)
			return
		}
		if err := h.store.DeleteTenant(r.Context(), tenantID); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "tenant": tenantID})
	case r.Method == http.MethodPost && (action == "suspend" || action == "resume"):
		if !p.IsPlatformAdmin() {
			writeErr(w, api.Forbidden("only platform administrators can suspend or resume tenants", "use a platform-admin credential"))
			return
		}
		if h.isStandalone() {
			h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
				h.setStandaloneTenantStatus(rw, req, p, tenantID, action)
			})
			return
		}
		h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			h.setTenantStatus(rw, req, tenantID, action)
		})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Hub) setTenantStatus(w http.ResponseWriter, r *http.Request, tenantID, action string) {
	rec, err := h.store.GetTenant(r.Context(), tenantID)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, api.NotFound("tenant "+tenantID+" not found", ""))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}

	var body struct {
		Reason string `json:"reason"`
	}
	if r.Body != nil {
		if raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10)); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeErr(w, api.BadRequest("invalid action body: "+err.Error(), ""))
				return
			}
		}
	}

	if action == "suspend" {
		rec.Status = store.TenantStatusSuspended
		rec.SuspendReason = strings.TrimSpace(body.Reason)
	} else {
		rec.Status = store.TenantStatusActive
		rec.SuspendReason = ""
	}
	if err := h.store.UpsertTenant(r.Context(), rec); err != nil {
		writeErr(w, err)
		return
	}

	// Collect associated workspaces so callers (Layer 3 billing/risk-control)
	// can audit the exact blast radius of a tenant suspension or resumption.
	affected := []string{}
	if workspaces, err := h.store.ListWorkspaces(r.Context()); err == nil {
		for i := range workspaces {
			if workspaces[i].TenantID == rec.ID {
				affected = append(affected, workspaces[i].Name)
			}
		}
	}
	updated, err := h.store.GetTenant(r.Context(), rec.ID)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant":             updated,
		"affectedWorkspaces": affected,
	})
}

// v1TenantMeteringRecords serves GET /v1/tenants/{tenant}/meteringRecords.
//
// Emits cursor-paginated pure physical usage records for the tenant (and
// optionally all its sub-tenants in fleet mode when include_sub_tenants=true)
// so commercial billing engines or Tenant Admins can export raw usage cleanly.
func (h *Hub) v1TenantMeteringRecords(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	tenantParam := chi.URLParam(r, "tenant")
	if h.isStandalone() {
		if !p.IsPlatformAdmin() && !p.IsTenantAdmin(tenantParam) {
			writeErr(w, api.Forbidden("this credential cannot export metering records for tenant "+tenantParam, "use a platform-admin or tenant-admin credential for this tenant"))
			return
		}
		h.standaloneTenantMeteringRecords(w, r, p, tenantParam)
		return
	}
	if !p.IsPlatformAdmin() && len(p.AdminTenants()) == 0 {
		writeErr(w, api.Forbidden("this credential is scoped and cannot export tenant-wide metering records", "use a platform-admin or tenant-admin credential"))
		return
	}
	tenant, err := h.store.GetTenant(r.Context(), tenantParam)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, api.NotFound("tenant "+tenantParam+" not found", ""))
		return
	}
	if err != nil {
		writeErr(w, err)
		return
	}
	if !p.IsPlatformAdmin() && !p.IsTenantAdmin(tenant.ID) && !p.IsTenantAdmin(tenant.Slug) {
		writeErr(w, api.Forbidden("tenant admin can only export metering records for their own tenant", ""))
		return
	}
	q := r.URL.Query()
	from, to, err := parseWindow(q.Get("from"), q.Get("to"))
	if err != nil {
		writeErr(w, api.BadRequest("invalid time window: "+err.Error(), "pass RFC3339 timestamps for from and to"))
		return
	}
	page, err := h.store.ListMeteringRecords(r.Context(), &store.MeteringFilter{
		TenantID:          tenant.ID,
		IncludeSubTenants: q.Get("include_sub_tenants") == "true",
		Workspace:         q.Get("workspace"),
		Cluster:           q.Get("cluster"),
		Metric:            strings.TrimSpace(q.Get("metric")),
		From:              from,
		To:                to,
		PageSize:          parsePageSize(q.Get("page_size"), 100, 1000),
		PageToken:         q.Get("page_token"),
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// ---- Standalone Layer 1 Tenant CRD handlers --------------------------------

func (h *Hub) listStandaloneTenants(w http.ResponseWriter, r *http.Request, p *identity.Principal) {
	sc, err := h.scope(r.Context(), p, h.cfg.ClusterName, "")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		writeErr(w, err)
		return
	}
	res := sc.dyn.Resource(kinds.GVR(&tk))

	var objs []unstructured.Unstructured
	if p.IsPlatformAdmin() {
		list, err := res.List(r.Context(), metav1.ListOptions{})
		if err != nil {
			writeErr(w, FromAPI(err))
			return
		}
		objs = list.Items
	} else {
		for _, tn := range p.AdminTenants() {
			u, err := res.Get(r.Context(), tn, metav1.GetOptions{})
			if apierrors.IsNotFound(err) {
				continue
			}
			if err != nil {
				writeErr(w, FromAPI(err))
				return
			}
			objs = append(objs, *u)
		}
	}

	statusFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("status")))
	typeFilter := strings.ToUpper(strings.TrimSpace(r.URL.Query().Get("tenant_type")))
	items := make([]map[string]any, 0, len(objs))
	for i := range objs {
		v := standaloneTenantView(&objs[i])
		if statusFilter != "" && asString(v["status"]) != statusFilter {
			continue
		}
		if typeFilter != "" && asString(v["tenantType"]) != typeFilter {
			continue
		}
		items = append(items, v)
	}
	sort.Slice(items, func(i, j int) bool {
		return asString(items[i]["id"]) < asString(items[j]["id"])
	})
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
}

func (h *Hub) createStandaloneTenant(w http.ResponseWriter, r *http.Request, p *identity.Principal) {
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req struct {
		ID                   string            `json:"id"`
		Slug                 string            `json:"slug"`
		Name                 string            `json:"name"`
		DisplayName          string            `json:"displayName"`
		TenantType           string            `json:"tenantType"`
		ParentTenantID       string            `json:"parentTenantId"`
		Admins               []string          `json:"admins"`
		AllowedResourcePools []string          `json:"allowedResourcePools"`
		AllowedStoragePools  []string          `json:"allowedStoragePools"`
		Quota                map[string]any    `json:"quota"`
		ExternalLabels       map[string]string `json:"externalLabels"`
	}
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("invalid tenant payload: "+err.Error(), ""))
		return
	}
	req.TenantType = strings.TrimSpace(req.TenantType)
	req.ParentTenantID = strings.TrimSpace(req.ParentTenantID)
	if req.TenantType == store.TenantTypeWholesale || req.TenantType == store.TenantTypeSubTenant || req.ParentTenantID != "" {
		writeErr(w, h.errStandaloneUnsupported("multi-tier wholesale/sub-tenant hierarchy"))
		return
	}
	if req.TenantType != "" && req.TenantType != store.TenantTypeDirect {
		writeErr(w, api.BadRequest("unsupported tenantType "+req.TenantType, "supported in standalone mode: DIRECT"))
		return
	}

	name := strings.TrimSpace(req.Slug)
	if name == "" {
		name = strings.TrimSpace(req.ID)
	}
	if name == "" {
		name = strings.TrimSpace(req.Name)
	}
	if name == "" {
		writeErr(w, api.BadRequest("tenant requires slug or id", `{"slug": "acme-ai", "displayName": "Acme AI"}`))
		return
	}

	spec := map[string]any{}
	if req.DisplayName != "" {
		spec["displayName"] = req.DisplayName
	}
	if len(req.Admins) > 0 {
		spec["admins"] = stringSliceToAny(req.Admins)
	}
	if len(req.AllowedResourcePools) > 0 {
		spec["allowedResourcePools"] = stringSliceToAny(req.AllowedResourcePools)
	}
	if len(req.AllowedStoragePools) > 0 {
		spec["allowedStoragePools"] = stringSliceToAny(req.AllowedStoragePools)
	}
	if len(req.Quota) > 0 {
		spec["quota"] = req.Quota
	}
	if len(req.ExternalLabels) > 0 {
		spec["externalLabels"] = stringMapToAny(req.ExternalLabels)
	}

	sc, err := h.scope(r.Context(), p, h.cfg.ClusterName, "")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		writeErr(w, err)
		return
	}
	res := sc.dyn.Resource(kinds.GVR(&tk))
	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": tk.Group + "/" + tk.Version,
			"kind":       tk.Kind,
			"metadata": map[string]any{
				"name": name,
			},
			"spec": spec,
		},
	}
	created, err := res.Create(r.Context(), obj, metav1.CreateOptions{})
	if apierrors.IsAlreadyExists(err) {
		patchBytes, pErr := json.Marshal(map[string]any{"spec": spec})
		if pErr != nil {
			writeErr(w, pErr)
			return
		}
		updated, uErr := res.Patch(r.Context(), name, types.MergePatchType, patchBytes, metav1.PatchOptions{})
		if uErr != nil {
			writeErr(w, FromAPI(uErr))
			return
		}
		writeJSON(w, http.StatusCreated, standaloneTenantView(updated))
		return
	}
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusCreated, standaloneTenantView(created))
}

func (h *Hub) getStandaloneTenant(w http.ResponseWriter, r *http.Request, p *identity.Principal, tenantID string) {
	sc, err := h.scope(r.Context(), p, h.cfg.ClusterName, "")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		writeErr(w, err)
		return
	}
	u, err := sc.dyn.Resource(kinds.GVR(&tk)).Get(r.Context(), tenantID, metav1.GetOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, standaloneTenantView(u))
}

func (h *Hub) deleteStandaloneTenant(w http.ResponseWriter, r *http.Request, p *identity.Principal, tenantID string) {
	sc, err := h.scope(r.Context(), p, h.cfg.ClusterName, "")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		writeErr(w, err)
		return
	}
	err = sc.dyn.Resource(kinds.GVR(&tk)).Delete(r.Context(), tenantID, metav1.DeleteOptions{})
	if apierrors.IsNotFound(err) {
		writeJSON(w, http.StatusOK, map[string]any{"deleted": false, "tenant": tenantID, "reason": "NotFound"})
		return
	}
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "tenant": tenantID})
}

func (h *Hub) setStandaloneTenantStatus(w http.ResponseWriter, r *http.Request, p *identity.Principal, tenantID, action string) {
	var body struct {
		Reason string `json:"reason"`
	}
	if r.Body != nil {
		if raw, _ := io.ReadAll(io.LimitReader(r.Body, 64<<10)); len(raw) > 0 {
			if err := json.Unmarshal(raw, &body); err != nil {
				writeErr(w, api.BadRequest("invalid action body: "+err.Error(), ""))
				return
			}
		}
	}

	sc, err := h.scope(r.Context(), p, h.cfg.ClusterName, "")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		writeErr(w, err)
		return
	}
	patch := map[string]any{
		"spec": map[string]any{"suspend": action == "suspend"},
	}
	if action == "suspend" {
		if reason := strings.TrimSpace(body.Reason); reason != "" {
			patch["metadata"] = map[string]any{
				"annotations": map[string]any{
					wellknown.AnnotationSuspendReason: reason,
				},
			}
		}
	} else {
		patch["metadata"] = map[string]any{
			"annotations": map[string]any{
				wellknown.AnnotationSuspendReason: nil,
			},
		}
	}
	patchBytes, err := json.Marshal(patch)
	if err != nil {
		writeErr(w, err)
		return
	}
	updated, err := sc.dyn.Resource(kinds.GVR(&tk)).Patch(r.Context(), tenantID, types.MergePatchType, patchBytes, metav1.PatchOptions{})
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	affected := h.listTenantWorkspaces(r.Context(), sc, tenantID)
	writeJSON(w, http.StatusOK, map[string]any{
		"tenant":             standaloneTenantView(updated),
		"affectedWorkspaces": affected,
	})
}

func (h *Hub) standaloneTenantMeteringRecords(w http.ResponseWriter, r *http.Request, p *identity.Principal, tenantID string) {
	q := r.URL.Query()
	if cluster := q.Get("cluster"); cluster != "" && cluster != h.cfg.ClusterName {
		writeErr(w, api.NotFound("cluster "+cluster+" not found", "this gateway is running in standalone mode for cluster "+h.cfg.ClusterName))
		return
	}
	from, to, err := parseWindow(q.Get("from"), q.Get("to"))
	if err != nil {
		writeErr(w, api.BadRequest("invalid time window: "+err.Error(), "pass RFC3339 timestamps for from and to"))
		return
	}
	pageSize := parsePageSize(q.Get("page_size"), 100, 1000)
	pageToken := q.Get("page_token")
	metric := strings.TrimSpace(q.Get("metric"))
	wsFilter := strings.TrimSpace(q.Get("workspace"))

	sc, err := h.scope(r.Context(), p, h.cfg.ClusterName, "")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	tk, err := kinds.LookupKind("tenant")
	if err != nil {
		writeErr(w, err)
		return
	}
	if _, err := sc.dyn.Resource(kinds.GVR(&tk)).Get(r.Context(), tenantID, metav1.GetOptions{}); err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	ownedWS := h.listTenantWorkspaces(r.Context(), sc, tenantID)
	targetWS := make([]string, 0, len(ownedWS))
	for _, ws := range ownedWS {
		if wsFilter == "" || ws == wsFilter {
			targetWS = append(targetWS, ws)
		}
	}

	uk, err := kinds.LookupKind("usagerecord")
	if err != nil {
		writeErr(w, err)
		return
	}
	matched := make([]store.MeteringRecord, 0)
	for _, ws := range targetWS {
		ns := wellknown.WorkspaceNamespace(ws)
		res := sc.dyn.Resource(kinds.GVR(&uk)).Namespace(ns)
		cont := ""
		for {
			list, err := res.List(r.Context(), metav1.ListOptions{Limit: 500, Continue: cont})
			if err != nil {
				writeErr(w, FromAPI(err))
				return
			}
			for i := range list.Items {
				u := &list.Items[i]
				spec, _ := u.Object["spec"].(map[string]any)
				if spec == nil {
					continue
				}
				recMetric := asString(spec["metric"])
				if metric != "" && recMetric != metric {
					continue
				}
				start, _ := asTime(spec["windowStart"])
				end, _ := asTime(spec["windowEnd"])
				if !overlaps(start, end, from, to) {
					continue
				}
				recWS := asString(spec["workspace"])
				if recWS == "" {
					recWS = ws
				}
				rec := store.MeteringRecord{
					ID:             u.GetNamespace() + "/" + u.GetName(),
					TenantID:       tenantID,
					Workspace:      recWS,
					Cluster:        h.cfg.ClusterName,
					WorkloadKind:   asString(spec["workloadType"]),
					ResourceType:   asString(spec["resourcePool"]),
					Metric:         recMetric,
					Quantity:       asString(spec["quantity"]),
					ExternalLabels: extractSpecExternalLabels(spec, u.GetAnnotations()),
					CreatedAt:      u.GetCreationTimestamp().UTC(),
				}
				if start != nil {
					rec.WindowStart = start.UTC()
				}
				if end != nil {
					rec.WindowEnd = end.UTC()
					if start != nil && end.After(*start) {
						rec.UsageSeconds = int64(end.Sub(*start).Seconds())
					}
				}
				matched = append(matched, rec)
			}
			cont = list.GetContinue()
			if cont == "" {
				break
			}
		}
	}

	sort.Slice(matched, func(i, j int) bool {
		if !matched[i].CreatedAt.Equal(matched[j].CreatedAt) {
			return matched[i].CreatedAt.Before(matched[j].CreatedAt)
		}
		return matched[i].ID < matched[j].ID
	})

	total := len(matched)
	offset := decodeCursorOffset(pageToken)
	if offset > total {
		offset = total
	}
	endIdx := offset + pageSize
	if endIdx > total {
		endIdx = total
	}
	pageItems := make([]store.MeteringRecord, endIdx-offset)
	copy(pageItems, matched[offset:endIdx])
	page := store.MeteringPage{
		Items:     pageItems,
		TotalSize: total,
	}
	if endIdx < total {
		page.NextPageToken = encodeCursorOffset(endIdx)
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Hub) listTenantWorkspaces(ctx context.Context, sc *scoped, tenantID string) []string {
	affected := []string{}
	wk, err := kinds.LookupKind("workspace")
	if err != nil {
		return affected
	}
	list, err := sc.dyn.Resource(kinds.GVR(&wk)).List(ctx, metav1.ListOptions{})
	if err != nil {
		return affected
	}
	for i := range list.Items {
		if workspaceTenant(&list.Items[i]) == tenantID {
			affected = append(affected, list.Items[i].GetName())
		}
	}
	sort.Strings(affected)
	return affected
}

func workspaceTenant(u *unstructured.Unstructured) string {
	if u == nil {
		return ""
	}
	if t, ok, _ := unstructured.NestedString(u.Object, "spec", "tenant"); ok && strings.TrimSpace(t) != "" {
		return strings.TrimSpace(t)
	}
	if labels := u.GetLabels(); labels != nil {
		return strings.TrimSpace(labels[wellknown.LabelTenant])
	}
	return ""
}

func standaloneTenantView(u *unstructured.Unstructured) map[string]any {
	spec, _ := u.Object["spec"].(map[string]any)
	statusMap, _ := u.Object["status"].(map[string]any)
	suspended, _, _ := unstructured.NestedBool(u.Object, "spec", "suspend")
	status := store.TenantStatusActive
	if suspended {
		status = store.TenantStatusSuspended
	}
	ann := u.GetAnnotations()
	suspendReason := ""
	if ann != nil {
		suspendReason = ann[wellknown.AnnotationSuspendReason]
	}
	view := map[string]any{
		"id":          u.GetName(),
		"slug":        u.GetName(),
		"displayName": asString(spec["displayName"]),
		"tenantType":  store.TenantTypeDirect,
		"status":      status,
		"createdAt":   u.GetCreationTimestamp().UTC(),
	}
	if suspendReason != "" {
		view["suspendReason"] = suspendReason
	}
	if admins, ok, _ := unstructured.NestedStringSlice(u.Object, "spec", "admins"); ok && len(admins) > 0 {
		view["admins"] = admins
	}
	if pools, ok, _ := unstructured.NestedStringSlice(u.Object, "spec", "allowedResourcePools"); ok && len(pools) > 0 {
		view["allowedResourcePools"] = pools
	}
	if pools, ok, _ := unstructured.NestedStringSlice(u.Object, "spec", "allowedStoragePools"); ok && len(pools) > 0 {
		view["allowedStoragePools"] = pools
	}
	if quota, ok, _ := unstructured.NestedMap(u.Object, "spec", "quota"); ok && len(quota) > 0 {
		view["quota"] = quota
	}
	if ext := extractSpecExternalLabels(spec, ann); len(ext) > 0 {
		view["externalLabels"] = ext
	}
	if statusMap != nil {
		if cohort := asString(statusMap["cohort"]); cohort != "" {
			view["cohort"] = cohort
		}
		if ws, ok, _ := unstructured.NestedStringSlice(u.Object, "status", "workspaces"); ok {
			view["workspaces"] = ws
		}
		if cnt, ok, _ := unstructured.NestedInt64(u.Object, "status", "workspaceCount"); ok {
			view["workspaceCount"] = cnt
		}
		if gpus, ok, _ := unstructured.NestedInt64(u.Object, "status", "allocatedGPU"); ok {
			view["allocatedGPU"] = gpus
		}
	}
	return view
}

func stringSliceToAny(in []string) []any {
	out := make([]any, 0, len(in))
	for _, s := range in {
		if trimmed := strings.TrimSpace(s); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func stringMapToAny(in map[string]string) map[string]any {
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}
