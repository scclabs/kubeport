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
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/apiserver/raw"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/identity"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// SSHKeys handles GET and PUT /v1/namespaces/{namespace}/ssh-keys.
func (h *Handler) SSHKeys(w http.ResponseWriter, r *http.Request) {
	p, ok := h.caller(w, r)
	if !ok {
		return
	}
	ns, ok := h.requireNamespace(w, r, p)
	if !ok {
		return
	}

	userKey := sshKeysConfigMapKey(p)

	switch r.Method {
	case http.MethodGet:
		keys, err := h.loadUserSSHKeys(r.Context(), ns, userKey)
		if err != nil {
			h.writeErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, domainv1.SSHKeysView{
			Namespace: ns,
			User:      p.QualifiedUser(),
			Keys:      keys,
		})

	case http.MethodPut:
		var req domainv1.SSHKeysUpdateRequest
		if _, _, err := h.readJSONBody(r, &req); err != nil {
			h.writeErr(w, err)
			return
		}
		cleanKeys, err := compiler.ValidateAndNormalizeSSHKeys(req.Keys)
		if err != nil {
			h.writeErr(w, api.BadRequest(err.Error(), "supply valid ssh-ed25519, ecdsa-*, or >=2048-bit ssh-rsa keys without leading options"))
			return
		}

		// ConfigMap/kubeport-ssh-keys is an internal platform ConfigMap managed by
		// kp-apiserver (never exposed in /v1/kinds).
		cm, getErr := h.deps.Cache.GetFresh(r.Context(), cache.GVRConfigMaps, ns, wellknown.UserSSHKeysConfigMap)
		if getErr != nil && !apierrors.IsNotFound(getErr) {
			h.writeErr(w, getErr)
			return
		}
		data := map[string]any{}
		if cm != nil {
			if existing, ok, _ := unstructured.NestedMap(cm.Object, "data"); ok {
				for k, v := range existing {
					if k != userKey {
						data[k] = v
					}
				}
			}
		}
		data[userKey] = strings.Join(cleanKeys, "\n")

		desired := &unstructured.Unstructured{
			Object: map[string]any{
				"apiVersion": "v1",
				"kind":       "ConfigMap",
				"metadata": map[string]any{
					"name":      wellknown.UserSSHKeysConfigMap,
					"namespace": ns,
					"labels": map[string]any{
						wellknown.LabelManagedBy: wellknown.ManagedByValue,
					},
				},
				"data": data,
			},
		}
		if _, err := h.systemSSA().ApplyProjection(r.Context(), cache.GVRConfigMaps, ns, desired); err != nil {
			h.writeErr(w, err)
			return
		}
		h.writeJSON(w, http.StatusOK, domainv1.SSHKeysView{
			Namespace: ns,
			User:      p.QualifiedUser(),
			Keys:      cleanKeys,
		})

	default:
		h.writeErr(w, api.MethodNotAllowed(r.Method))
	}
}

func (h *Handler) loadUserSSHKeys(ctx context.Context, ns, userKey string) ([]string, error) {
	cm, err := h.deps.Cache.GetFresh(ctx, cache.GVRConfigMaps, ns, wellknown.UserSSHKeysConfigMap)
	if apierrors.IsNotFound(err) || cm == nil {
		return []string{}, nil
	}
	if err != nil {
		return nil, err
	}
	rawVal, ok, _ := unstructured.NestedString(cm.Object, "data", userKey)
	if !ok || strings.TrimSpace(rawVal) == "" {
		return []string{}, nil
	}
	var keys []string
	for _, line := range strings.Split(rawVal, "\n") {
		if s := strings.TrimSpace(line); s != "" {
			keys = append(keys, s)
		}
	}
	return keys, nil
}

func sshKeysConfigMapKey(p *identity.Principal) string {
	id := raw.SanitizeIdentity(p.QualifiedUser())
	// ConfigMap keys permit [-._a-zA-Z0-9]. Replace '@' and ':' safely.
	id = strings.ReplaceAll(id, "@", "_at_")
	id = strings.ReplaceAll(id, ":", "_")
	if id == "" {
		return "anonymous"
	}
	return id
}
