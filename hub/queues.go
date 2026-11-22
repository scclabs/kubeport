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
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/store"
)

// v1WorkspaceRoutingQueues serves GET and POST /v1/workspaces/{workspace}/routingQueues.
//
// A routing queue anchors a logical queue name under a global Workspace to a
// physical spoke cluster and resource pool in fleet mode, so callers submitting
// workloads can target a queue rather than hardcoding cluster placement.
func (h *Hub) v1WorkspaceRoutingQueues(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if h.isStandalone() {
		writeErr(w, h.errStandaloneUnsupported("fleet routing queues"))
		return
	}
	ws := chi.URLParam(r, "workspace")
	if err := p.Authorize("", ws); err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}

	switch r.Method {
	case http.MethodGet:
		items, err := h.store.ListQueues(r.Context(), ws)
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items)})
	case http.MethodPost:
		h.withIdempotency(w, r, func(rw http.ResponseWriter, req *http.Request) {
			raw, err := readBody(rw, req)
			if err != nil {
				writeErr(rw, err)
				return
			}
			var body struct {
				Name           string `json:"name"`
				Cluster        string `json:"cluster"`
				ResourcePool   string `json:"resourcePool"`
				GuaranteedGPUs int    `json:"guaranteedGpus"`
				BurstGPUs      int    `json:"burstGpus"`
				PriorityClass  string `json:"priorityClass"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				writeErr(rw, api.BadRequest("invalid routing queue payload: "+err.Error(), ""))
				return
			}
			body.Name = strings.TrimSpace(body.Name)
			body.Cluster = strings.TrimSpace(body.Cluster)
			if body.Name == "" || body.Cluster == "" {
				writeErr(rw, api.BadRequest("routing queue requires name and cluster", `{"name": "bj-h800", "cluster": "beijing", "resourcePool": "h800"}`))
				return
			}
			if err := p.Authorize(body.Cluster, ws); err != nil {
				writeErr(rw, api.Forbidden(err.Error(), "this credential cannot bind queues to cluster "+body.Cluster))
				return
			}
			rec := &store.QueueRecord{
				Workspace:      ws,
				Name:           body.Name,
				Cluster:        body.Cluster,
				ResourcePool:   strings.TrimSpace(body.ResourcePool),
				GuaranteedGPUs: body.GuaranteedGPUs,
				BurstGPUs:      body.BurstGPUs,
				PriorityClass:  strings.TrimSpace(body.PriorityClass),
			}
			if err := h.store.UpsertQueue(req.Context(), rec); err != nil {
				writeErr(rw, err)
				return
			}
			stored, err := h.store.GetQueue(req.Context(), ws, body.Name)
			if err != nil {
				writeErr(rw, err)
				return
			}
			writeJSON(rw, http.StatusCreated, stored)
		})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

// v1WorkspaceRoutingQueue serves GET and DELETE /v1/workspaces/{workspace}/routingQueues/{queue}.
func (h *Hub) v1WorkspaceRoutingQueue(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if h.isStandalone() {
		writeErr(w, h.errStandaloneUnsupported("fleet routing queues"))
		return
	}
	ws := chi.URLParam(r, "workspace")
	name := chi.URLParam(r, "queue")
	if err := p.Authorize("", ws); err != nil {
		writeErr(w, api.Forbidden(err.Error(), ""))
		return
	}
	switch r.Method {
	case http.MethodGet:
		rec, err := h.store.GetQueue(r.Context(), ws, name)
		if errors.Is(err, store.ErrNotFound) {
			writeErr(w, api.NotFound("routing queue "+name+" not found", ""))
			return
		}
		if err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, rec)
	case http.MethodDelete:
		if err := h.store.DeleteQueue(r.Context(), ws, name); err != nil {
			writeErr(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"deleted": true, "workspace": ws, "queue": name})
	default:
		writeErr(w, api.MethodNotAllowed(r.Method))
	}
}
