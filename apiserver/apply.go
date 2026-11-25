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
	"encoding/json"
	"net/http"
	"strings"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/dynamic"
	"sigs.k8s.io/yaml"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// applyRequest is the body `kpctl apply` sends.
type applyRequest struct {
	Manifest string `json:"manifest"`
	Cluster  string `json:"cluster,omitempty"`
}

// applyResult reports what one manifest changed.
type applyResult struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Action  string `json:"action"` // created | configured
	Cluster string `json:"cluster"`
}

// apply implements server-side apply.
//
// The manifest is decoded to its GVK, resolved against the API server's kind table and
// written with a Server-Side Apply patch as the caller's impersonated identity.
func (s *Server) apply(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req applyRequest
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.Manifest) == "" {
		// Accept a bare YAML or JSON manifest too, so `curl --data-binary @x.yaml` works.
		req.Manifest = string(raw)
	}
	cluster := req.Cluster
	if cluster == "" {
		cluster = r.Header.Get(api.HeaderCluster)
	}
	c, err := s.resolveScope(r.Context(), p, cluster, r.Header.Get(api.HeaderWorkspace))
	if err != nil {
		writeErr(w, err)
		return
	}

	jsonRaw, err := yaml.YAMLToJSON([]byte(req.Manifest))
	if err != nil {
		writeErr(w, api.BadRequest("manifest is not valid YAML: "+err.Error(), ""))
		return
	}
	var obj unstructured.Unstructured
	if err := json.Unmarshal(jsonRaw, &obj.Object); err != nil {
		writeErr(w, api.BadRequest("decode manifest: "+err.Error(), ""))
		return
	}
	found, err := kinds.LookupKind(obj.GetKind())
	if err != nil {
		writeErr(w, api.BadRequest(err.Error(), "GET /api/v1/kinds lists every addressable kind"))
		return
	}
	kind := &found
	if obj.GetName() == "" {
		writeErr(w, api.BadRequest("manifest has no metadata.name", ""))
		return
	}

	if extLabels := extractExternalLabelsField(obj.Object["externalLabels"]); len(extLabels) > 0 {
		if err := validateExternalLabels(extLabels); err != nil {
			writeErr(w, err)
			return
		}
		obj.SetAnnotations(wellknown.ApplyExternalLabels(obj.GetAnnotations(), extLabels))
	}
	delete(obj.Object, "externalLabels")

	ns := obj.GetNamespace()
	targetWS := c.workspace
	if kind.Namespaced {
		if ns == "" {
			if c.workspace == "" {
				writeErr(w, api.BadRequest("manifest for "+kind.Kind+" has no namespace and no workspace was selected",
					"set metadata.namespace, --workspace, or KP_WORKSPACE"))
				return
			}
			ns = wellknown.WorkspaceNamespace(c.workspace)
			obj.SetNamespace(ns)
		} else {
			if err := c.principal.Authorize(ns); err != nil {
				writeErr(w, api.Forbidden(err.Error(), "manifest metadata.namespace exceeds caller workspace scope"))
				return
			}
			targetWS = ns
		}
	}

	if err := sanitizeAndBindManifest(&obj, kind, targetWS, c.principal.IsPlatformAdmin(), false); err != nil {
		writeErr(w, err)
		return
	}
	if kind.Kind == "DevBox" {
		if err := s.translateDevBoxManifest(r.Context(), targetWS, c.principal, &obj); err != nil {
			writeErr(w, err)
			return
		}
	}

	sc, err := s.scope(r.Context(), c.principal, c.cluster, targetWS)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if kind.Namespaced {
		target = res.Namespace(ns)
	}

	if !c.principal.IsPlatformAdmin() {
		switch {
		case kind.Kind == "Workspace":
			// Allow workspace owners and admins to update members / profile of an
			// existing Workspace they administer, while keeping creation and
			// platform-governed quota/pool fields restricted to platform admins.
			adminDyn, dErr := s.localDynClient()
			if dErr != nil {
				writeErr(w, FromAPI(dErr))
				return
			}
			adminTarget := adminDyn.Resource(kinds.GVR(kind))
			existing, gErr := adminTarget.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
			if gErr != nil {
				writeErr(w, api.Forbidden("only platform administrators or workspace owners/admins can apply Workspace resources", ""))
				return
			}
			wsRole := workspaceMemberRole(existing, c.principal)
			if !isWorkspaceAdminRole(wsRole) {
				writeErr(w, api.Forbidden("only platform administrators or workspace owners/admins can update this Workspace", ""))
				return
			}
			if sErr := sanitizeWorkspaceUpdateForAdmin(existing, &obj, wsRole); sErr != nil {
				writeErr(w, api.Forbidden(sErr.Error(), ""))
				return
			}
			target = adminTarget
		case kind.ClusterScoped:
			writeErr(w, api.Forbidden("only platform administrators can manage "+kind.Plural, ""))
			return
		case kind.Kind == "Queue":
			writeErr(w, api.Forbidden("only platform administrators can manage queues", ""))
			return
		}
	}

	restrictSSHKey := kind.Kind == "SSHKey" && !c.principal.IsPlatformAdmin() && !s.isWorkspaceAdmin(r.Context(), targetWS, c.principal)
	if restrictSSHKey {
		if err := enforceSSHKeyOwner(&obj, c.principal, targetWS); err != nil {
			writeErr(w, err)
			return
		}
	}

	action := "configured"
	existing, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{})
	if apierrors.IsNotFound(getErr) {
		action = "created"
	} else if getErr == nil && restrictSSHKey {
		existingOwner, _, _ := unstructured.NestedString(existing.Object, "spec", "owner")
		if !sshKeyOwnerAllowed(existingOwner, c.principal, targetWS) {
			writeErr(w, api.Forbidden("non-admin users cannot overwrite another user's SSHKey", ""))
			return
		}
	}

	idemKey := strings.TrimSpace(r.Header.Get(headerIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	}
	if idemKey != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[wellknown.AnnotationIdempotencyKey] = idemKey
		obj.SetAnnotations(ann)
	}
	// Strip status and server-managed metadata fields before Server-Side Apply so
	// callers (kpctl apply, web console, external API clients) can re-apply
	// fetched manifests cleanly without Kubernetes rejecting managedFields/status.
	delete(obj.Object, "status")
	if meta, ok := obj.Object["metadata"].(map[string]any); ok {
		delete(meta, "managedFields")
		delete(meta, "resourceVersion")
		delete(meta, "uid")
		delete(meta, "generation")
		delete(meta, "creationTimestamp")
		delete(meta, "selfLink")
	}
	payload, err := json.Marshal(obj.Object)
	if err != nil {
		writeErr(w, api.BadRequest("encode manifest: "+err.Error(), ""))
		return
	}
	opts := metav1.PatchOptions{FieldManager: "kpctl", Force: ptr(true)}
	if _, err := target.Patch(r.Context(), obj.GetName(), types.ApplyPatchType, payload, opts); err != nil {
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusOK, applyResult{
		Kind: kind.Kind, Name: obj.GetName(), Action: action, Cluster: c.cluster,
	})
}

func ptr[T any](v T) *T { return &v }
