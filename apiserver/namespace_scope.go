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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/cache"
	"github.com/scclabs/kubeport/pkg/identity"
)

func resolveRequestedNamespace(r *http.Request) string {
	return api.ResolveRequestedNamespace(r)
}

// requireNamespaceExists verifies that ns is a valid RFC-1123 DNS label and
// exists in the cluster, failing closed on upstream connectivity or permission
// errors instead of silently admitting writes/reads against unverified state (S-16).
func (s *Server) requireNamespaceExists(ctx context.Context, cluster, ns string) error {
	if ns == "" {
		return nil
	}
	if !identity.IsValidNamespaceName(ns) {
		return api.BadRequest(fmt.Sprintf("invalid namespace name %q", ns), "namespace must be a valid RFC-1123 DNS label")
	}
	var getErr error
	if s.cache != nil {
		_, getErr = s.cache.Get(ctx, cache.GVRNamespaces, "", ns)
	} else {
		sc, err := s.scope(ctx, cluster)
		if err != nil {
			return err
		}
		_, getErr = sc.dyn.Resource(cache.GVRNamespaces).Get(ctx, ns, metav1.GetOptions{})
	}
	switch {
	case getErr == nil:
		return nil
	case apierrors.IsNotFound(getErr):
		return api.NotFound(
			fmt.Sprintf("namespace %q not found", ns),
			"check existing namespaces or cluster Workspace definitions",
		)
	default:
		return FromAPI(getErr)
	}
}
