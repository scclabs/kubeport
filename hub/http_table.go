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
// the table has to be inspectable and testable without a running hub.
func (h *Hub) Routes() server.Routes {
	return server.Routes{
		Health:       h.HealthHandler,
		Ready:        h.ReadyHandler,
		JWKS:         h.JWKSHandler,
		STSToken:     h.STSTokenHandler,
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

		V1MeteringRecords:        h.V1MeteringRecordsHandler,
		V1Tenants:                h.V1TenantsHandler,
		V1Tenant:                 h.V1TenantHandler,
		V1TenantMeteringRecords:  h.V1TenantMeteringRecordsHandler,
		V1Users:                  h.V1UsersHandler,
		V1User:                   h.V1UserHandler,
		V1Pricing:                h.V1PricingHandler,
		V1PricingItem:            h.V1PricingItemHandler,
		V1WorkspaceMetering:      h.V1WorkspaceMeteringHandler,
		V1WorkspaceRoutingQueues: h.V1WorkspaceRoutingQueuesHandler,
		V1WorkspaceRoutingQueue:  h.V1WorkspaceRoutingQueueHandler,
		V1WorkspaceWorkloads:     h.V1WorkspaceWorkloadsHandler,
		V1WorkspaceCollection:    h.V1WorkspaceCollectionHandler,
		V1Collection:             h.V1CollectionHandler,

		ClusterKind:      h.HandleClusterKindHandler,
		ActiveClusterAPI: h.ActiveClusterHandler,

		ConsoleDir:     h.cfg.ConsoleDir,
		DisableConsole: h.cfg.DisableConsole,
		MapError:       FromAPI,
	}
}
