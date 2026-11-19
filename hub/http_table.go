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
	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/hub/server"
)

// Routes is the hub's endpoint table as data.
//
// The gateway package (hub/server) owns the mechanics — the router, the
// middleware chain, the console host — and knows nothing about what any
// endpoint does. This is where the two meet: one function per endpoint, named
// after the URL it serves, so the table can be read as a contract.
//
// Why data and not a method on *Hub with the router in it: package hub must
// stay importable by cmd/kp-hub without pulling chi into every consumer, and
// the table has to be inspectable and testable without a running hub (see
// hub/rpc_test.go, which mounts the real table to prove an RPC call is
// authenticated at the path it is actually served on).
func (h *Hub) Routes() server.Routes {
	return server.Routes{
		Health:       h.HealthHandler,
		Ready:        h.ReadyHandler,
		Version:      h.VersionHandler,
		ListKinds:    h.ListKindsHandler,
		OpenAPI:      api.Handler(),
		Whoami:       h.WhoamiHandler,
		AuthMethods:  h.AuthMethodsHandler,
		Login:        h.LoginHandler,
		Logout:       h.LogoutHandler,
		OIDCStart:    h.OIDCStartHandler,
		OIDCCallback: h.OIDCCallbackHandler,
		Apply:        h.ApplyHandler,

		ListClusters:     h.ListClustersHandler,
		JoinCluster:      h.JoinClusterHandler,
		EnrollAgent:      h.EnrollAgentHandler,
		GetCluster:       h.GetClusterHandler,
		ClusterOverview:  h.ClusterOverviewHandler,
		ClusterInventory: h.ClusterInventoryHandler,
		FleetInventory:   h.FleetInventoryHandler,

		WorkspaceOverview: h.WorkspaceOverviewHandler,
		ProxyVolumeFile:   h.ProxyVolumeFileHandler,
		Metering:          h.MeteringHandler,

		RPC:              h.RPCHandler(),
		ClusterKind:      h.HandleClusterKindHandler,
		ActiveClusterAPI: h.ActiveClusterHandler,
		ProxyKubernetes:  h.ProxyKubernetesHandler,

		ConsoleDir: h.cfg.ConsoleDir,
	}
}
