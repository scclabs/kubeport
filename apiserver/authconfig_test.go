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
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAuthConfigPublicModes(t *testing.T) {
	cases := []struct {
		name string
		cfg  Config
		want string
		oidc bool
	}{
		{name: "keys only", cfg: Config{}, want: "keys"},
		{name: "anonymous", cfg: Config{AllowAnonymous: true}, want: "anonymous"},
		{
			name: "oidc",
			cfg: Config{
				OIDCIssuer:      "https://idp.example.com",
				OIDCClientID:    "kubeport-console",
				OIDCRedirectURI: "https://kp.example.com/auth/callback",
			},
			want: "oidc",
			oidc: true,
		},
		{
			// An issuer without a client id cannot start PKCE login, so the
			// console keeps offering API keys only.
			name: "half-configured oidc",
			cfg:  Config{OIDCIssuer: "https://idp.example.com"},
			want: "keys",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s := &Server{cfg: tc.cfg}
			rec := httptest.NewRecorder()
			s.authConfig(rec, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/v1/auth/config", http.NoBody))
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}
			var body struct {
				Mode      string `json:"mode"`
				Anonymous bool   `json:"anonymous"`
				Password  *bool  `json:"password"`
				Workspace *struct {
					Enabled           bool   `json:"enabled"`
					AccountsNamespace string `json:"accountsNamespace"`
					ManagersNamespace string `json:"managersNamespace"`
				} `json:"workspace"`
				OIDC *struct {
					Enabled  bool     `json:"enabled"`
					Issuer   string   `json:"issuer"`
					ClientID string   `json:"clientId"`
					Scopes   []string `json:"scopes"`
				} `json:"oidc"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode: %v (%s)", err, rec.Body.String())
			}
			if body.Password != nil {
				t.Fatalf("password field must be absent; got %v", *body.Password)
			}
			if body.Workspace == nil || !body.Workspace.Enabled ||
				body.Workspace.AccountsNamespace != "workspace-accounts" ||
				body.Workspace.ManagersNamespace != "workspace-managers" {
				t.Fatalf("workspace block = %+v, want enabled default namespaces", body.Workspace)
			}
			if body.Mode != tc.want {
				t.Fatalf("mode = %q, want %q", body.Mode, tc.want)
			}
			if tc.oidc {
				if body.OIDC == nil || !body.OIDC.Enabled || body.OIDC.ClientID != "kubeport-console" {
					t.Fatalf("oidc block = %+v, want enabled client", body.OIDC)
				}
				if len(body.OIDC.Scopes) == 0 {
					t.Fatal("oidc scopes must default to openid/profile/email")
				}
			} else if body.OIDC != nil {
				t.Fatalf("oidc block must be absent when disabled, got %+v", body.OIDC)
			}
		})
	}
}
