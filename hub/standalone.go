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

package hub

import (
	"context"
	"fmt"
	"net/http"
	"time"

	"k8s.io/client-go/rest"

	clusterv1alpha1 "github.com/scclabs/kubeport/apis/cluster/v1alpha1"
	"github.com/scclabs/kubeport/hub/api"
)

// Mode controls whether kp-hub operates as a multi-cluster aggregation plane
// or a stateless single-cluster REST API gateway.
type Mode string

const (
	// ModeFleet aggregates multiple compute clusters registered as
	// ManagedCluster CRDs over Direct kubeconfigs or outbound mTLS tunnels.
	ModeFleet Mode = "fleet"

	// ModeStandalone serves the REST API (and optionally the embedded web
	// console) directly against the single local cluster, with no
	// ManagedCluster CRD, no reverse-tunnel listener, and no external database.
	ModeStandalone Mode = "standalone"

	defaultStandaloneClusterName = "local"
)

// isStandalone reports whether the hub is serving a single local cluster.
func (h *Hub) isStandalone() bool {
	return h.cfg.Mode == ModeStandalone
}

// effectiveMode returns the normalized runtime mode.
func (h *Hub) effectiveMode() Mode {
	if h.cfg.Mode == ModeStandalone {
		return ModeStandalone
	}
	return ModeFleet
}

// localRemote returns the route to the single local cluster, or 404 if the
// caller explicitly addressed another cluster name.
func (h *Hub) localRemote(cluster string) (*remote, error) {
	if cluster != "" && cluster != h.cfg.ClusterName {
		return nil, api.NotFound(
			fmt.Sprintf("cluster %q not found", cluster),
			fmt.Sprintf("this gateway is running in standalone mode for cluster %q", h.cfg.ClusterName),
		)
	}
	return &remote{cluster: h.cfg.ClusterName, config: h.localCfg}, nil
}

// localClusterItem synthesizes the single ListItem describing the local
// cluster in standalone mode so the CLI and web console work unchanged.
func (h *Hub) localClusterItem(ctx context.Context) ListItem {
	displayName := h.cfg.ClusterDisplayName
	if displayName == "" {
		displayName = h.cfg.ClusterName
	}
	return ListItem{
		Name:              h.cfg.ClusterName,
		DisplayName:       displayName,
		Region:            h.cfg.ClusterRegion,
		ConnectMode:       "Local",
		Phase:             string(clusterv1alpha1.ClusterReady),
		KubernetesVersion: h.localK8sVersion(ctx),
		Ready:             true,
	}
}

// localK8sVersion returns the cached Kubernetes GitVersion of the local
// cluster, probing discovery once on first read if startup discovery has not
// populated it yet.
func (h *Hub) localK8sVersion(ctx context.Context) string {
	h.localVerMu.RLock()
	ver := h.localVer
	probed := h.localVerProbed
	h.localVerMu.RUnlock()
	if probed {
		return ver
	}
	h.refreshLocalVersion(ctx)
	h.localVerMu.RLock()
	ver = h.localVer
	h.localVerMu.RUnlock()
	return ver
}

func (h *Hub) refreshLocalVersion(ctx context.Context) {
	if h.localCfg == nil {
		return
	}
	probeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()

	// DiscoveryClient.ServerVersion does not accept a context directly, so
	// clone the config with a bounded timeout to avoid stalling requests when
	// the API server is temporarily slow or unreachable.
	cfg := rest.CopyConfig(h.localCfg)
	if deadline, ok := probeCtx.Deadline(); ok {
		if d := time.Until(deadline); d > 0 && (cfg.Timeout == 0 || d < cfg.Timeout) {
			cfg.Timeout = d
		}
	}
	cs, err := discoveryClientFor(cfg)
	var version string
	if err == nil {
		if info, vErr := cs.ServerVersion(); vErr == nil && info != nil {
			version = info.GitVersion
		}
	}

	h.localVerMu.Lock()
	if version != "" {
		h.localVer = version
	}
	h.localVerProbed = true
	h.localVerMu.Unlock()
}

// errStandaloneUnsupported returns a structured 501 for fleet-only endpoints
// (cluster join, agent enrollment) when running in standalone mode.
func (h *Hub) errStandaloneUnsupported(action string) *api.Error {
	return &api.Error{
		Status:  http.StatusNotImplemented,
		Code:    "STANDALONE_MODE",
		Message: action + " is not available in standalone mode",
		Hint:    "this gateway serves a single cluster; deploy kp-hub with --mode=fleet for multi-cluster federation",
	}
}
