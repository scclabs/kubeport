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

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/inventory"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// requireWorkspaceExists rejects a request that names a workspace this cluster
// does not have.
//
// A workspace is the tenancy boundary and its namespace mirrors its name, so a
// misspelled workspace addresses a namespace that does not exist. Kubernetes
// answers LIST against a missing namespace with 200 and no items, which is how
// `KP_WORKSPACE=no-such-ws kpctl train list` came to report success with an
// empty result: the caller concluded "no jobs" instead of "no such workspace".
// One Get of the cluster-scoped Workspace object turns that silent empty answer
// into an explicit 404 that names the mistake.
//
// The read runs under kp-apiserver's own ServiceAccount, never the caller's
// identity (see scope), which is what keeps "forbidden" from ever being reported
// as "absent". Only a confirmed NotFound is reported as one. A permission error,
// an unreachable API server, or any other failure lets the request continue and
// answer for itself, because a guard that turned an unrelated failure into 404
// would be a worse bug than the one it fixes.
//
// An empty ws means the call is cluster-scoped and there is nothing to verify.
func (s *Server) requireWorkspaceExists(ctx context.Context, cluster, ws string) error {
	if ws == "" {
		return nil
	}
	if s.inv != nil && s.inv.Synced(cluster) {
		for _, e := range s.inv.List(cluster, inventory.KindWorkspace) {
			if e.Name == ws {
				return nil
			}
		}
	}
	getErr := s.workspaceGet(ctx, cluster, ws)
	switch {
	case getErr == nil:
		return nil
	case apierrors.IsNotFound(getErr):
		return api.NotFound(
			fmt.Sprintf("workspace %q not found", ws),
			fmt.Sprintf("list the workspaces this cluster has with `%s workspace list`, or create it with `%s workspace create %s`",
				s.cliBinary(), s.cliBinary(), ws),
		)
	case apierrors.IsForbidden(getErr):
		// kp-apiserver's ServiceAccount cannot read Workspace objects in this
		// deployment. That is a permissions problem, not evidence of absence.
		s.log.Warn("apiserver: workspace existence check forbidden; continuing without the check",
			"workspace", ws, "err", getErr.Error())
	default:
		s.log.Debug("apiserver: workspace existence check inconclusive; continuing without the check",
			"workspace", ws, "err", getErr.Error())
	}
	return nil
}

// workspaceGet reads the named Workspace object, so that the caller can tell a
// workspace that does not exist from one it may not see. Every failure, including
// one in setting the read up, is returned as an error for the caller to classify:
// nothing about absence is decided here.
func (s *Server) workspaceGet(ctx context.Context, cluster, ws string) error {
	kind, err := kinds.LookupKind("workspace")
	if err != nil {
		return fmt.Errorf("workspace existence check unavailable: %w", err)
	}
	sc, err := s.scope(ctx, cluster)
	if err != nil {
		return fmt.Errorf("workspace existence check unavailable: %w", err)
	}
	_, err = sc.dyn.Resource(kinds.GVR(&kind)).Get(ctx, ws, metav1.GetOptions{})
	return err
}
