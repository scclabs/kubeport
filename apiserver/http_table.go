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
	"net/http"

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
		Health:     s.health,
		Ready:      s.ready,
		JWKS:       s.jwks,
		STSToken:   s.stsToken,
		Version:    s.version,
		ListKinds:  s.listKinds,
		OpenAPI:    api.Handler(),
		Whoami:     s.whoami,
		AuthVerify: s.authVerify,
		Apply: func(w http.ResponseWriter, r *http.Request) {
			s.withIdempotency(w, r, s.apply)
		},
		Overview:  s.overview,
		Inventory: s.inventoryList,

		WorkspaceOverview:   s.workspaceOverview,
		V1WorkspaceCapacity: s.workspaceCapacity,
		ProxyVolumeFile:     s.proxyVolumeFile,
		Metering:            s.metering,

		V1MeteringRecords:     s.meteringRecords,
		V1WorkspaceMetering:   s.v1WorkspaceMetering,
		V1WorkspaceVolumeFile: s.v1WorkspaceVolumeFile,
		V1WorkspaceCollection: s.v1WorkspaceCollection,
		V1Collection:          s.v1Collection,

		ConsoleDir:     s.cfg.ConsoleDir,
		InspectorFile:  s.cfg.InspectorFile,
		DisableConsole: s.cfg.DisableConsole,
		MapError:       FromAPI,
	}
}
