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

	"github.com/go-chi/chi/v5"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// StorageClasses handles /v1/storageclasses[/{name}] and
// /v1/namespaces/{ns}/storageclasses[/{name}].
func (h *Handler) StorageClasses(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	if r.Method != http.MethodGet {
		h.writeErr(w, api.MethodNotAllowed(r.Method))
		return
	}

	var ns string
	namespaced := strings.Contains(r.URL.Path, "/namespaces/") || strings.Contains(r.URL.Path, "/workspaces/")
	if namespaced {
		ns, ok = h.requireNamespace(w, r, p)
		if !ok {
			return
		}
	} else if !p.IsClusterAdmin() {
		h.writeErr(w, api.Forbidden(
			"caller "+p.QualifiedUser()+" must query storage classes within a permitted namespace",
			"use /v1/namespaces/{namespace}/storageclasses",
		))
		return
	}

	classes := h.deps.Cache.StorageClasses(r.Context())
	if ns != "" && h.deps.Cache.HasKind("workspace.scclabs.dev", "workspaces") {
		if workspaces, err := h.deps.Cache.List(r.Context(), cache.GVRWorkspaces, ""); err == nil {
			classes = compiler.FilterStorageClassesForNamespace(ns, workspaces, classes)
		}
	}

	name := strings.Trim(chi.URLParam(r, "name"), "/")
	if name != "" {
		class, found := compiler.FindStorageClass(classes, name)
		if !found {
			h.writeErr(w, api.NotFound("StorageClass "+name+" not found",
				"list available classes with GET /v1/namespaces/"+ns+"/storageclasses"))
			return
		}
		h.writeJSON(w, http.StatusOK, class)
		return
	}

	if classes == nil {
		classes = []domainv1.StorageClassView{}
	}
	h.writeJSON(w, http.StatusOK, domainv1.StorageClassListResponse{Items: classes, Total: len(classes)})
}
