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
	"context"
	"fmt"
	"net/http"
	"strings"

	"github.com/go-chi/chi/v5"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime/schema"

	"github.com/scclabs/kubeport/apiserver/api"
)

var namespaceGVR = schema.GroupVersionResource{Group: "", Version: "v1", Resource: "namespaces"}

// resolveRequestedNamespace resolves the target namespace from path parameters,
// headers, or query parameters, giving URL path params precedence and
// X-Kubeport-Namespace / ?namespace= precedence over the compatible
// X-Kubeport-Workspace / ?workspace= aliases.
func resolveRequestedNamespace(r *http.Request) string {
	for _, v := range []string{
		chi.URLParam(r, "namespace"),
		chi.URLParam(r, "workspace"),
		r.Header.Get(api.HeaderNamespace),
		r.URL.Query().Get("namespace"),
		r.Header.Get(api.HeaderWorkspace),
		r.URL.Query().Get("workspace"),
	} {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

// requireNamespaceExists verifies that ns exists in the cluster so LIST calls
// against a misspelled namespace fail explicitly with 404 rather than returning
// an empty 200 page. Permission errors or transient cluster unavailability
// fall through cleanly so real auth/connectivity errors surface naturally.
func (s *Server) requireNamespaceExists(ctx context.Context, cluster, ns string) error {
	if ns == "" {
		return nil
	}
	sc, err := s.scope(ctx, cluster)
	if err != nil {
		return nil //nolint:nilerr // Propagate client/connectivity errors naturally; callers distinguish real errors.
	}
	_, getErr := sc.dyn.Resource(namespaceGVR).Get(ctx, ns, metav1.GetOptions{})
	switch {
	case getErr == nil:
		return nil
	case apierrors.IsNotFound(getErr):
		return api.NotFound(
			fmt.Sprintf("namespace %q not found", ns),
			fmt.Sprintf("list cluster namespaces with `%s get namespaces`", s.cliBinary()),
		)
	case apierrors.IsForbidden(getErr):
		s.log.Warn("apiserver: namespace existence check forbidden; continuing without check",
			"namespace", ns, "err", getErr.Error())
	default:
		s.log.Debug("apiserver: namespace existence check inconclusive; continuing without check",
			"namespace", ns, "err", getErr.Error())
	}
	return nil
}
