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
	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/apiserver/server"
)

// Routes is the API server's endpoint table as data.
//
// The gateway package (apiserver/server) owns the mechanics — the router, the
// middleware chain, the console host — and knows nothing about what any
// endpoint does. This is where the two meet: one function per endpoint, named
// after the URL it serves, so the table can be read as a contract.
//
// Why data and not a method on *Server with the router in it: package
// apiserver must stay importable by cmd/kp-apiserver without pulling chi into
// every consumer, and the table has to be inspectable and testable without a
// running server.
func (s *Server) Routes() server.Routes {
	return server.Routes{
		Health:       s.HealthHandler,
		Ready:        s.ReadyHandler,
		JWKS:         s.JWKSHandler,
		STSToken:     s.STSTokenHandler,
		Version:      s.VersionHandler,
		ListKinds:    s.ListKindsHandler,
		OpenAPI:      api.Handler(),
		Whoami:       s.WhoamiHandler,
		AuthMethods:  s.AuthMethodsHandler,
		Login:        s.LoginHandler,
		Logout:       s.LogoutHandler,
		OIDCStart:    s.OIDCStartHandler,
		OIDCCallback: s.OIDCCallbackHandler,
		Apply:        s.ApplyHandler,

		ListClusters:     s.ListClustersHandler,
		GetCluster:       s.GetClusterHandler,
		ClusterOverview:  s.ClusterOverviewHandler,
		ClusterInventory: s.ClusterInventoryHandler,
		Inventory:        s.InventoryHandler,

		WorkspaceOverview: s.WorkspaceOverviewHandler,
		ProxyVolumeFile:   s.ProxyVolumeFileHandler,
		Metering:          s.MeteringHandler,

		V1MeteringRecords:     s.V1MeteringRecordsHandler,
		V1Users:               s.V1UsersHandler,
		V1User:                s.V1UserHandler,
		V1Pricing:             s.V1PricingHandler,
		V1PricingItem:         s.V1PricingItemHandler,
		V1WorkspaceMetering:   s.V1WorkspaceMeteringHandler,
		V1WorkspaceCollection: s.V1WorkspaceCollectionHandler,
		V1Collection:          s.V1CollectionHandler,

		ClusterKind:      s.HandleClusterKindHandler,
		ActiveClusterAPI: s.ActiveClusterHandler,

		ConsoleDir:     s.cfg.ConsoleDir,
		DisableConsole: s.cfg.DisableConsole,
		MapError:       FromAPI,
	}
}
