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

	"github.com/scclabs/kubeport/apiserver/server"
)

// Routes returns the API server's endpoint table as data.
func (s *Server) Routes() server.Routes {
	return server.Routes{
		Health:     s.health,
		Ready:      s.ready,
		JWKS:       s.jwks,
		STSToken:   s.stsToken,
		Version:    s.version,
		ListKinds:  s.listKinds,
		OpenAPI:    http.HandlerFunc(s.serveOpenAPI),
		Whoami:     s.whoami,
		AuthVerify: s.authVerify,
		Apply: func(w http.ResponseWriter, r *http.Request) {
			s.withIdempotency(w, r, s.apply)
		},
		Overview:              s.overview,
		NamespaceOverview:     s.namespaceOverview,
		V1NamespaceCollection: s.v1NamespaceCollection,
		V1Collection:          s.v1Collection,

		ConsoleDir:     s.cfg.ConsoleDir,
		InspectorFile:  s.cfg.InspectorFile,
		DisableConsole: s.cfg.DisableConsole,
		MapError:       FromAPI,
	}
}
