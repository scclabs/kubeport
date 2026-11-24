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
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/dynamic"

	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// commitImageRequest is the body of POST .../devboxes/{box}:commitImage.
type commitImageRequest struct {
	Name        string   `json:"name,omitempty"`
	TargetImage string   `json:"targetImage,omitempty"`
	Repository  string   `json:"repository,omitempty"`
	Tag         string   `json:"tag,omitempty"`
	Tags        []string `json:"tags,omitempty"`
	Registry    string   `json:"registry,omitempty"`
	BaseImage   string   `json:"baseImage,omitempty"`
}

// resolveCommitTarget turns the request fields into a single OCI image reference.
func resolveCommitTarget(req *commitImageRequest) string {
	if t := strings.TrimSpace(req.TargetImage); t != "" {
		return t
	}
	repo := strings.TrimSpace(req.Repository)
	if repo == "" {
		return ""
	}
	// If repository already carries an explicit tag (colon after the last slash)
	// or digest (@), keep it verbatim.
	lastSlash := strings.LastIndex(repo, "/")
	if strings.Contains(repo, "@") || strings.Contains(repo[lastSlash+1:], ":") {
		return repo
	}
	tag := strings.TrimSpace(req.Tag)
	if tag == "" && len(req.Tags) > 0 {
		tag = strings.TrimSpace(req.Tags[0])
	}
	if tag == "" {
		tag = "latest"
	}
	return repo + ":" + tag
}

// commitDevBoxImage handles POST .../devboxes/{name}:commitImage (and :commit),
// creating a Snapshot-mode ImageBuild for the DevBox's persistent system disk.
//
// Unlike spec.enableContainerBuild (which runs rootless BuildKit/nerdctl inside
// the devbox pod), commit exports the overlay upper directory from a separate
// unprivileged image-helper pod and works even when enableContainerBuild is
// false or the devbox is Paused.
func (s *Server) commitDevBoxImage(w http.ResponseWriter, r *http.Request, sc *scoped, devboxRes dynamic.ResourceInterface, devboxName, ns, workspace string) {
	if ns == "" {
		writeErr(w, api.BadRequest("commitImage needs a workspace",
			"set --workspace, KP_WORKSPACE, or use /v1/workspaces/{workspace}/devboxes/{name}:commitImage"))
		return
	}
	raw, err := readBody(w, r)
	if err != nil {
		writeErr(w, err)
		return
	}
	var req commitImageRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		writeErr(w, api.BadRequest("commitImage body: "+err.Error(), `{"targetImage": "harbor.example.com/team/app:v1"}`))
		return
	}
	targetImage := resolveCommitTarget(&req)
	if targetImage == "" {
		writeErr(w, api.BadRequest("commitImage needs targetImage or repository",
			`{"targetImage": "harbor.example.com/team/app:v1"}`))
		return
	}

	// Verify the source DevBox exists and inherit baseImage when omitted.
	box, err := devboxRes.Get(r.Context(), devboxName, metav1.GetOptions{})
	if err != nil {
		if apierrors.IsNotFound(err) {
			writeErr(w, api.NotFound(fmt.Sprintf("DevBox %q does not exist", devboxName),
				"run `kpctl devbox list` to see available devboxes"))
			return
		}
		writeErr(w, FromAPI(err))
		return
	}

	ws := strings.TrimSpace(workspace)
	if ws == "" {
		ws = ns
	}
	baseImage := strings.TrimSpace(req.BaseImage)
	if baseImage == "" {
		baseImage, _, _ = unstructured.NestedString(box.Object, "spec", "image")
	}

	ibKind, err := kinds.LookupKind("imagebuild")
	if err != nil {
		writeErr(w, FromAPI(err))
		return
	}

	idemKey := strings.TrimSpace(r.Header.Get(headerStandardIdemKey))
	if idemKey == "" {
		idemKey = strings.TrimSpace(r.Header.Get(headerIdemKey))
	}
	buildName := strings.TrimSpace(req.Name)
	if buildName == "" {
		seed := devboxName + "|" + targetImage + "|"
		if idemKey != "" {
			seed += idemKey
		} else {
			seed += fmt.Sprintf("%d", time.Now().UTC().UnixNano())
		}
		sum := sha256.Sum256([]byte(seed))
		buildName = wellknown.SanitizeName("commit-" + devboxName + "-" + hex.EncodeToString(sum[:4]))
	}

	spec := map[string]any{
		"workspace":   ws,
		"mode":        "Snapshot",
		"sourceRef":   devboxName,
		"targetImage": targetImage,
	}
	if baseImage != "" {
		spec["baseImage"] = baseImage
	}
	if reg := strings.TrimSpace(req.Registry); reg != "" {
		spec["registry"] = reg
	}

	obj := &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": ibKind.Group + "/" + ibKind.Version,
			"kind":       ibKind.Kind,
			"metadata": map[string]any{
				"name":      buildName,
				"namespace": ns,
			},
			"spec": spec,
		},
	}
	if idemKey != "" {
		obj.SetAnnotations(map[string]string{wellknown.AnnotationIdempotencyKey: idemKey})
	}

	ibRes := sc.dyn.Resource(kinds.GVR(&ibKind)).Namespace(ns)
	created, err := ibRes.Create(r.Context(), obj, metav1.CreateOptions{})
	if err != nil {
		if apierrors.IsAlreadyExists(err) && idemKey != "" {
			if existing, getErr := ibRes.Get(r.Context(), buildName, metav1.GetOptions{}); getErr == nil {
				if existing.GetAnnotations()[wellknown.AnnotationIdempotencyKey] == idemKey {
					writeJSON(w, http.StatusOK, existing)
					return
				}
			}
		}
		writeErr(w, FromAPI(err))
		return
	}
	writeJSON(w, http.StatusCreated, created)
}
