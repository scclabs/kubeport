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

	"github.com/scclabs/kubeport/apiserver/auth"
)

// authMethods answers which sign-in routes this API server has.
//
// Unauthenticated on purpose: the console calls it to decide whether to show a
// password form or an SSO button, and that decision necessarily precedes
// having a credential. It exposes no account names, no provider and no policy
// — only two booleans a visitor could infer from the login page anyway.
func (s *Server) authMethods(w http.ResponseWriter, _ *http.Request) {
	m := auth.Methods{}
	if s.keys != nil {
		m = s.keys.Methods()
	}
	writeJSON(w, http.StatusOK, m)
}
