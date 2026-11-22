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
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/store"
)

// v1Tenants serves GET /v1/tenants and POST /v1/tenants (Layer 2 Fleet-only).
func (h *Hub) v1Tenants(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if h.isStandalone() {
		writeErr(w, h.errStandaloneUnsupported("tenant federation"))
		return
	}
	if len(p.Workspaces) > 0 || len(p.Clusters) > 0 {
		writeErr(w, api.Forbidden("this credential is scoped and cannot manage fleet tenants", "use an unrestricted administrative key"))
		return
	}

	switch r.Method {
	case http.MethodGet:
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
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	case http.MethodPost:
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
	if h.isStandalone() {
		writeErr(w, h.errStandaloneUnsupported("tenant federation"))
		return
	}
	if len(p.Workspaces) > 0 || len(p.Clusters) > 0 {
		writeErr(w, api.Forbidden("this credential is scoped and cannot manage fleet tenants", "use an unrestricted administrative key"))
		return
	}

	rawParam := chi.URLParam(r, "tenant")
	tenantID, action := rawParam, ""
	if idx := strings.LastIndex(rawParam, ":"); idx >= 0 {
		tenantID, action = rawParam[:idx], rawParam[idx+1:]
	}

	switch {
	case r.Method == http.MethodGet && action == "":
		rec, err := h.store.GetTenant(r.Context(), tenantID)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, api.NotFound("tenant "+tenantID+" not found", ""))
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rec)
	case r.Method == http.MethodDelete && action == "":
		if err := h.store.DeleteTenant(r.Context(), tenantID); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "tenant": tenantID})
	case r.Method == http.MethodPost && (action == "suspend" || action == "resume"):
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
// optionally all its sub-tenants when include_sub_tenants=true) so commercial
// billing engines can rate and settle accounts cleanly outside the Hub.
func (h *Hub) v1TenantMeteringRecords(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if h.isStandalone() {
		writeErr(w, h.errStandaloneUnsupported("tenant metering export"))
		return
	}
	if len(p.Workspaces) > 0 || len(p.Clusters) > 0 {
		writeErr(w, api.Forbidden("this credential is scoped and cannot export tenant-wide metering records", "use an unrestricted administrative key"))
		return
	}
	tenantParam := chi.URLParam(r, "tenant")
	tenant, err := h.store.GetTenant(r.Context(), tenantParam)
	if errors.Is(err, store.ErrNotFound) {
		writeErr(w, api.NotFound("tenant "+tenantParam+" not found", ""))
		return
	}
	if err != nil {
		writeErr(w, err)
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
