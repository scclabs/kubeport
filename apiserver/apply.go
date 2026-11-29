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
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/types"
	utilyaml "k8s.io/apimachinery/pkg/util/yaml"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

type applyRequest struct {
	Manifest string `json:"manifest"`
	Cluster  string `json:"cluster,omitempty"`
}

type applyResult struct {
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Namespace string `json:"namespace,omitempty"`
	Action    string `json:"action"` // created | configured
	Cluster   string `json:"cluster"`
	DryRun    bool   `json:"dryRun,omitempty"`
}

// apply implements Server-Side Apply for single- or multi-document YAML/JSON manifests.
func (s *Server) apply(w http.ResponseWriter, r *http.Request) {
	p, ok := s.caller(w, r)
	if !ok {
		return
	}
	pathNS := strings.TrimSpace(chi.URLParam(r, "namespace"))
	if pathNS == "" {
		pathNS = strings.TrimSpace(chi.URLParam(r, "workspace"))
	}
	if pathNS != "" {
		if hdrNS := strings.TrimSpace(r.Header.Get(api.HeaderNamespace)); hdrNS != "" && hdrNS != pathNS {
			writeErr(w, api.BadRequest(
				fmt.Sprintf("header %s %q disagrees with path namespace %q", api.HeaderNamespace, hdrNS, pathNS),
				"omit "+api.HeaderNamespace+" or match the URL namespace",
			))
			return
		}
		if !p.AllowsNamespace(pathNS) {
			writeErr(w, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+pathNS, ""))
			return
		}
	}
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req applyRequest
	if err := json.Unmarshal(raw, &req); err != nil || strings.TrimSpace(req.Manifest) == "" {
		req.Manifest = string(raw)
	}
	cluster := req.Cluster
	if cluster == "" {
		cluster = r.Header.Get(api.HeaderCluster)
	}
	ns := resolveRequestedNamespace(r)
	c, err := s.resolveScope(r.Context(), p, cluster, ns)
	if err != nil {
		writeErr(w, err)
		return
	}
	dryRun := isDryRun(r)

	docs, err := decodeMultiDocuments(req.Manifest)
	if err != nil {
		writeErr(w, err)
		return
	}
	sc, err := s.scope(r.Context(), c.cluster)
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get(headerIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	}

	results := make([]applyResult, 0, len(docs))
	for i := range docs {
		res, appErr := s.applyOneObject(r, c, sc, &docs[i], idemKey, dryRun)
		if appErr != nil {
			writeErr(w, appErr)
			return
		}
		results = append(results, res)
	}

	if len(results) == 1 {
		writeJSON(w, http.StatusOK, results[0])
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": results, "total": len(results)})
}

func decodeMultiDocuments(manifest string) ([]unstructured.Unstructured, error) {
	dec := utilyaml.NewYAMLOrJSONDecoder(bytes.NewReader([]byte(manifest)), 4096)
	var docs []unstructured.Unstructured
	for {
		var rawObj map[string]any
		err := dec.Decode(&rawObj)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, api.BadRequest("manifest is not valid YAML/JSON: "+err.Error(), "")
		}
		if len(rawObj) == 0 {
			continue
		}
		docs = append(docs, unstructured.Unstructured{Object: rawObj})
	}
	if len(docs) == 0 {
		return nil, api.BadRequest("manifest is empty", "provide a YAML or JSON object")
	}
	return docs, nil
}

func (s *Server) applyOneObject(r *http.Request, c *call, sc *scoped, obj *unstructured.Unstructured, idemKey string, dryRun bool) (applyResult, error) {
	kindLookup := obj.GetKind()
	if grp := obj.GroupVersionKind().Group; grp != "" && kindLookup != "" {
		kindLookup = grp + "/" + kindLookup
	}
	found, err := s.lookupKind(r.Context(), kindLookup)
	if err != nil {
		return applyResult{}, err
	}
	kind := &found
	if err := s.checkMutationAllowed(kind); err != nil {
		return applyResult{}, err
	}
	if obj.GetName() == "" {
		return applyResult{}, api.BadRequest("manifest has no metadata.name", "")
	}

	if extLabels := extractExternalLabelsField(obj.Object["externalLabels"]); len(extLabels) > 0 {
		if err := validateExternalLabels(extLabels); err != nil {
			return applyResult{}, err
		}
		obj.SetAnnotations(wellknown.ApplyExternalLabels(obj.GetAnnotations(), extLabels))
	}
	delete(obj.Object, "externalLabels")

	objNS := obj.GetNamespace()
	if kind.Namespaced {
		if objNS == "" {
			if c.namespace == "" {
				return applyResult{}, api.BadRequest("manifest for "+kind.Kind+" has no namespace and no namespace was selected",
					"set metadata.namespace, -n/--namespace, or X-Kubeport-Namespace")
			}
			objNS = c.namespace
			obj.SetNamespace(objNS)
		} else if c.namespace != "" && objNS != c.namespace {
			return applyResult{}, api.BadRequest(
				fmt.Sprintf("manifest metadata.namespace %q disagrees with target namespace %q", objNS, c.namespace),
				"omit X-Kubeport-Namespace or match metadata.namespace",
			)
		}
		if !c.principal.AllowsNamespace(objNS) {
			return applyResult{}, api.Forbidden("caller "+c.principal.QualifiedUser()+" is not allowed in namespace "+objNS, "")
		}
	}

	if err := sanitizeAndBindManifest(obj, false); err != nil {
		return applyResult{}, err
	}

	res := sc.dyn.Resource(kinds.GVR(kind))
	var target dynamic.ResourceInterface = res
	if kind.Namespaced {
		target = res.Namespace(objNS)
	}

	action := "configured"
	if _, getErr := target.Get(r.Context(), obj.GetName(), metav1.GetOptions{}); apierrors.IsNotFound(getErr) {
		action = "created"
	}

	if idemKey != "" {
		ann := obj.GetAnnotations()
		if ann == nil {
			ann = map[string]string{}
		}
		ann[wellknown.AnnotationIdempotencyKey] = idemKey
		obj.SetAnnotations(ann)
	}

	payload, err := json.Marshal(obj.Object)
	if err != nil {
		return applyResult{}, api.BadRequest("encode manifest: "+err.Error(), "")
	}
	force := true
	patchOpts := metav1.PatchOptions{FieldManager: "kp-apiserver", Force: &force}
	if dryRun {
		patchOpts.DryRun = []string{metav1.DryRunAll}
	}
	applied, err := target.Patch(r.Context(), obj.GetName(), types.ApplyPatchType, payload, patchOpts)
	if err != nil {
		return applyResult{}, FromAPI(err)
	}
	return applyResult{
		Kind:      applied.GetKind(),
		Name:      applied.GetName(),
		Namespace: applied.GetNamespace(),
		Action:    action,
		Cluster:   c.cluster,
		DryRun:    dryRun,
	}, nil
}
