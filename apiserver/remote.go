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
	"slices"
	"strings"

	"k8s.io/client-go/dynamic"
	"k8s.io/client-go/rest"

	"github.com/scclabs/kubeport/pkg/identity"
)

// scoped is one caller's authorized handle on the cluster.
//
// It is built per request rather than cached: impersonation is part of the
// client, so a shared client would let one caller's identity leak into the
// next caller's request. The underlying transport still pools connections, so
// rebuilding the client per request is cheap.
type scoped struct {
	cluster string
	dyn     dynamic.Interface
	cfg     *rest.Config
}

// scope resolves the caller's identity for a cluster and builds a client that
// presents it.
func (s *Server) scope(ctx context.Context, p *identity.Principal, cluster, workspace string) (*scoped, error) {
	im, err := p.For(workspace)
	if err != nil {
		return nil, err
	}
	rm, err := s.dial(ctx, cluster)
	if err != nil {
		return nil, err
	}
	cfg := rest.CopyConfig(rm.config)
	cfg.Impersonate = rest.ImpersonationConfig{
		UserName: wellKnownUID(p, workspace),
		Groups:   impersonationGroups(p, im),
	}
	cfg.UserAgent = "kp-apiserver"

	dyn, err := dynamic.NewForConfig(cfg)
	if err != nil {
		return nil, fmt.Errorf("apiserver: build client for %s: %w", cluster, err)
	}
	return &scoped{cluster: cluster, dyn: dyn, cfg: cfg}, nil
}

func impersonationGroups(p *identity.Principal, im identity.Impersonation) []string {
	groups := append([]string(nil), im.Groups...)
	if p != nil && p.IsPlatformAdmin() && !slices.Contains(groups, identity.GroupPlatformAdmin) {
		groups = append(groups, identity.GroupPlatformAdmin)
	}
	return groups
}

// wellKnownUID renders the impersonated username.
//
// It must equal the WorkspaceMember.Name the tenant RoleBinding binds
// (wellknown.ImpersonationUser), or the cluster's authorizer finds no subject
// and every scoped request is 403. Members are named "{user}@{tenant}", so a
// key whose principal is already a global login is used verbatim; anything
// else is completed with the key's tenant.
//
// Kubernetes usernames have no escaping, so the value is restricted to a safe
// alphabet: a caller's own string is never trusted to be a valid username.
func wellKnownUID(p *identity.Principal, workspace string) string {
	user := sanitizeIdentity(p.User)
	if strings.Contains(user, "@") {
		return user
	}
	tenant := sanitizeIdentity(p.KeyID)
	if tenant == "" {
		tenant = sanitizeIdentity(workspace)
	}
	if tenant == "" {
		return user
	}
	return user + "@" + tenant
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
