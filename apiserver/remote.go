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

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/transport"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/auth"
	"github.com/scclabs/kubeport/pkg/identity"
)

const maxImpersonatedClients = 512

// scoped is a direct handle onto the single cluster served by kp-apiserver.
type scoped struct {
	cluster string
	dyn     dynamic.Interface
	cs      kubernetes.Interface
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
// principal. Pooled clients share the server's underlying HTTP transport.
func (s *Server) scopeFor(_ context.Context, cluster string, p *identity.Principal, ns string) (*scoped, error) {
	if err := s.checkCluster(cluster); err != nil {
		return nil, err
	}
	if s.cfg.EnableImpersonation && p != nil && !p.IsClusterAdmin() && strings.TrimSpace(ns) != "" && !p.AllowsNamespace(strings.TrimSpace(ns)) {
		return nil, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+strings.TrimSpace(ns), "")
	}
	cfg := auth.ForPrincipal(s.localCfg, p, ns, s.cfg.EnableImpersonation)
	cfg.UserAgent = "kp-apiserver"

	impersonating := cfg.Impersonate.UserName != ""
	if !impersonating && s.localDyn != nil {
		return &scoped{cluster: s.cfg.ClusterName, dyn: s.localDyn, cs: s.localCS, cfg: cfg}, nil
	}
	if impersonating {
		poolKey := cfg.Impersonate.UserName + "\x00" + strings.Join(cfg.Impersonate.Groups, "\x00")
		s.impMu.Lock()
		if cached := s.impPool[poolKey]; cached != nil {
			s.impMu.Unlock()
			return cached, nil
		}
		s.impMu.Unlock()

		var (
			dyn dynamic.Interface
			cs  kubernetes.Interface
			err error
		)
		if s.localTransport != nil {
			baseNoImp := rest.CopyConfig(cfg)
			baseNoImp.Impersonate = rest.ImpersonationConfig{}
			baseNoImp.Timeout = 0
			impRT := transport.NewImpersonatingRoundTripper(transport.ImpersonationConfig{
				UserName: cfg.Impersonate.UserName,
				UID:      cfg.Impersonate.UID,
				Groups:   cfg.Impersonate.Groups,
				Extra:    cfg.Impersonate.Extra,
			}, s.localTransport)
			httpClient := &http.Client{Transport: impRT}
			dyn, err = dynamic.NewForConfigAndClient(baseNoImp, httpClient)
			if err == nil {
				cs, err = kubernetes.NewForConfigAndClient(baseNoImp, httpClient)
			}
		} else {
			noTimeoutCfg := rest.CopyConfig(cfg)
			noTimeoutCfg.Timeout = 0
			dyn, err = dynamic.NewForConfig(noTimeoutCfg)
			if err == nil {
				cs, err = kubernetes.NewForConfig(noTimeoutCfg)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("apiserver: build client for %s: %w", s.cfg.ClusterName, err)
		}
		sc := &scoped{cluster: s.cfg.ClusterName, dyn: dyn, cs: cs, cfg: cfg}
		s.impMu.Lock()
		if s.impPool == nil {
			s.impPool = make(map[string]*scoped)
		}
		if len(s.impPool) >= maxImpersonatedClients {
			clear(s.impPool)
		}
		s.impPool[poolKey] = sc
		s.impMu.Unlock()
		return sc, nil
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build client for %s: %w", s.cfg.ClusterName, err)
	}
	cs, _ := kubernetes.NewForConfig(cfg)
	return &scoped{cluster: s.cfg.ClusterName, dyn: dyn, cs: cs, cfg: cfg}, nil
}
