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

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/pkg/identity"
)

// scoped is a direct handle onto the single cluster served by kp-apiserver.
type scoped struct {
	cluster string
	dyn     dynamic.Interface
	cfg     *rest.Config
}

// scope resolves the target cluster using kp-apiserver's own ServiceAccount.
func (s *Server) scope(ctx context.Context, cluster string) (*scoped, error) {
	return s.scopeFor(ctx, cluster, nil, "")
}

func (s *Server) checkCluster(cluster string) *api.Error {
	if cluster != "" && cluster != s.cfg.ClusterName {
		return api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway serves cluster %q", s.cfg.ClusterName),
		)
	}
	return nil
}

// scopeFor validates the requested cluster name and applies Kubernetes User
// Impersonation when EnableImpersonation is active for a namespace-restricted
// principal.
func (s *Server) scopeFor(_ context.Context, cluster string, p *identity.Principal, ns string) (*scoped, error) {
	if err := s.checkCluster(cluster); err != nil {
		return nil, err
	}
	cfg := auth.ForPrincipal(s.localCfg, p, ns, s.cfg.EnableImpersonation)
	cfg.UserAgent = "kp-apiserver"

	impersonating := cfg.Impersonate.UserName != ""
	if !impersonating && s.localDyn != nil {
		return &scoped{cluster: s.cfg.ClusterName, dyn: s.localDyn, cfg: cfg}, nil
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build client for %s: %w", s.cfg.ClusterName, err)
	}
	return &scoped{cluster: s.cfg.ClusterName, dyn: dyn, cfg: cfg}, nil
}
