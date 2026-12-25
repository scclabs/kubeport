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

// scoped is a direct handle onto the single cluster served by kp-apiserver,
// exposing separate unary (timeout-bounded) and streaming (Timeout=0) clients.
type scoped struct {
	cluster   string
	dyn       dynamic.Interface
	cs        kubernetes.Interface
	streamCS  kubernetes.Interface
	cfg       *rest.Config
	streamCfg *rest.Config
}

// scope resolves the target cluster using kp-apiserver's own ServiceAccount.
func (s *Server) scope(ctx context.Context, cluster string) (*scoped, error) {
	return s.scopeFor(ctx, cluster, nil, "")
}

// scopeFor applies Kubernetes User Impersonation when EnableImpersonation is
// active for a namespace-restricted principal. Pooled clients share the
// server's underlying HTTP transport.
func (s *Server) scopeFor(_ context.Context, _ string, p *identity.Principal, ns string) (*scoped, error) {
	if s.cfg.EnableImpersonation && p != nil && !p.IsClusterAdmin() && strings.TrimSpace(ns) != "" && !p.AllowsNamespace(strings.TrimSpace(ns)) {
		return nil, api.Forbidden("caller "+p.QualifiedUser()+" is not allowed in namespace "+strings.TrimSpace(ns), "")
	}
	cfg := auth.ForPrincipal(s.localCfg, p, ns, s.cfg.EnableImpersonation)
	cfg.UserAgent = "kp-apiserver"

	impersonating := cfg.Impersonate.UserName != ""
	if !impersonating && s.localDyn != nil {
		stCfg := rest.CopyConfig(cfg)
		stCfg.Timeout = 0
		stCS := s.streamCS
		if stCS == nil {
			stCS = s.localCS
		}
		return &scoped{
			cluster:   s.cfg.ClusterName,
			dyn:       s.localDyn,
			cs:        s.localCS,
			streamCS:  stCS,
			cfg:       cfg,
			streamCfg: stCfg,
		}, nil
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
			dyn      dynamic.Interface
			cs       kubernetes.Interface
			streamCS kubernetes.Interface
			err      error
		)
		stCfg := rest.CopyConfig(cfg)
		stCfg.Timeout = 0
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
			unaryClient := &http.Client{Transport: impRT, Timeout: s.localCfg.Timeout}
			streamClient := &http.Client{Transport: impRT}
			dyn, err = dynamic.NewForConfigAndClient(baseNoImp, unaryClient)
			if err == nil {
				cs, err = kubernetes.NewForConfigAndClient(baseNoImp, unaryClient)
			}
			if err == nil {
				streamCS, err = kubernetes.NewForConfigAndClient(baseNoImp, streamClient)
			}
		} else {
			dyn, err = dynamic.NewForConfig(cfg)
			if err == nil {
				cs, err = kubernetes.NewForConfig(cfg)
			}
			if err == nil {
				streamCS, err = kubernetes.NewForConfig(stCfg)
			}
		}
		if err != nil {
			return nil, fmt.Errorf("apiserver: build impersonated client: %w", err)
		}
		sc := &scoped{
			cluster:   s.cfg.ClusterName,
			dyn:       dyn,
			cs:        cs,
			streamCS:  streamCS,
			cfg:       cfg,
			streamCfg: stCfg,
		}
		s.impMu.Lock()
		if s.impPool == nil {
			s.impPool = make(map[string]*scoped)
		}
		if len(s.impPool) >= maxImpersonatedClients {
			evicted := 0
			for k := range s.impPool {
				delete(s.impPool, k)
				evicted++
				if evicted >= maxImpersonatedClients/4 {
					break
				}
			}
		}
		s.impPool[poolKey] = sc
		s.impMu.Unlock()
		return sc, nil
	}

	stCfg := rest.CopyConfig(cfg)
	stCfg.Timeout = 0
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build dynamic client: %w", err)
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build typed client: %w", err)
	}
	stCS, err := kubernetes.NewForConfig(stCfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build stream client: %w", err)
	}
	return &scoped{cluster: s.cfg.ClusterName, dyn: dyn, cs: cs, streamCS: stCS, cfg: cfg, streamCfg: stCfg}, nil
}
