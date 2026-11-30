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
	"net/http"
	"strings"
	"time"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
)

// Usage handles GET /v1/namespaces/{namespace}/usage.
func (h *Handler) Usage(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		h.writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}
	if !h.requireFeature(w, r, "usage") {
		return
	}

	var fromPtr, toPtr *time.Time
	if rawFrom := strings.TrimSpace(r.URL.Query().Get("from")); rawFrom != "" {
		t, err := time.Parse(time.RFC3339, rawFrom)
		if err != nil {
			h.writeErr(w, api.BadRequest("invalid from timestamp (expected RFC3339): "+err.Error(), "example: 2026-11-30T00:00:00Z"))
			return
		}
		fromPtr = &t
	}
	if rawTo := strings.TrimSpace(r.URL.Query().Get("to")); rawTo != "" {
		t, err := time.Parse(time.RFC3339, rawTo)
		if err != nil {
			h.writeErr(w, api.BadRequest("invalid to timestamp (expected RFC3339): "+err.Error(), "example: 2026-11-30T23:59:59Z"))
			return
		}
		toPtr = &t
	}

	groupBy := strings.TrimSpace(r.URL.Query().Get("groupBy"))
	usages, err := h.deps.Cache.List(r.Context(), cache.GVRResourceUsages, ns)
	if err != nil {
		h.writeErr(w, err)
		return
	}
	h.writeJSON(w, http.StatusOK, compiler.AggregateUsage(ns, usages, fromPtr, toPtr, groupBy))
}
