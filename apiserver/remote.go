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

	"github.com/scclabs/kubeport/pkg/identity"
)

// scoped is a direct handle onto the cluster served by kp-apiserver.
type scoped struct {
	cluster string
	dyn     dynamic.Interface
	cfg     *rest.Config
}

// scope resolves the target cluster and builds a dynamic client using
// kp-apiserver's own service-account configuration (without impersonation).
func (s *Server) scope(ctx context.Context, cluster string) (*scoped, error) {
	rm, err := s.dial(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cfg := rest.CopyConfig(rm.config)
	cfg.UserAgent = "kp-apiserver"

	if s.localDyn != nil {
		return &scoped{cluster: cluster, dyn: s.localDyn, cfg: cfg}, nil
	}
	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build client for %s: %w", cluster, err)
	}
	return &scoped{cluster: cluster, dyn: dyn, cfg: cfg}, nil
}

// callerActor formats the authenticated caller identifier for audit
// annotations (such as metadata.annotations["kubeport.scclabs.dev/created-by"]).
func callerActor(p *identity.Principal) string {
	return sanitizeIdentity(p.QualifiedUser())
}

func sanitizeIdentity(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			out = append(out, r)
		case r == '-', r == '_', r == '.', r == '@', r == ':':
			out = append(out, r)
		default:
			out = append(out, '-')
		}
	}
	if len(out) == 0 {
		return "anonymous"
	}
	return string(out)
}
