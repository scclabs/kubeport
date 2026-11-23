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

package cmd

import (
	"os"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewAuthCommand builds `kpctl auth`.
func NewAuthCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "auth",
		Short: "Manage login state and API keys",
	}
	c.AddCommand(newAuthLogin(a), newAuthLogout(a), newAuthWhoami(a), newAuthToken(a), newAuthSTS(a))
	return c
}

func newAuthLogin(a *ui.Attributes) *cobra.Command {
	var server, legacyHub, key, user, password string
	c := &cobra.Command{
		Use:   "login",
		Short: "Store the API server endpoint and a credential",
		Long: `Store the API server endpoint and a credential.

Two credentials work:

  --api-key kp_sk_...        a long-lived machine key, written to the config file
  --user NAME --password ... a person's login ("name@tenant"); kp-apiserver returns
                             a short-lived session token, still stored in the config

The second is what a human uses; the first is what CI uses.`,
		Args: noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			if server == "" {
				server = legacyHub
			}
			if server == "" {
				server = a.ServerURL
			}
			if server == "" {
				server = a.LegacyHubURL
			}
			if server == "" {
				server = os.Getenv(ui.EnvServer)
			}
			if server == "" {
				server = os.Getenv("KP_API_URL")
			}
			if server == "" {
				server = os.Getenv(ui.EnvHubURL)
			}
			if password == "" {
				password = os.Getenv("KP_PASSWORD")
			}
			if key == "" && user == "" && password == "" {
				key = a.APIKey
				if key == "" {
					key = os.Getenv(ui.EnvAPIKey)
				}
			}
			if server == "" {
				return &ui.Error{
					Code:    "MISSING_SERVER",
					Message: "--server is required",
					Hint:    "run `kpctl auth login --server https://api.example --api-key kp_sk_...`",
				}
			}
			token := key
			var expires any
			switch {
			case key != "" && (user != "" || password != ""):
				return &ui.Error{
					Code:    "CONFLICTING_CREDENTIALS",
					Message: "--api-key and --user are mutually exclusive",
					Hint:    "pass one: an API key for automation, or user+password for a person",
				}
			case key == "" && (user == "" || password == ""):
				return &ui.Error{
					Code:    "MISSING_CREDENTIALS",
					Message: "either --api-key, or both --user and --password, are required",
					Hint:    "the login form is name@tenant; an API key starts with kp_sk_",
				}
			case key == "":
				sess, err := apiclient.Login(c.Context(), server, user, password)
				if err != nil {
					return err
				}
				token, expires = sess.Token, sess.ExpiresAt
			}

			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			targetCtx := a.RequestedContext()
			if targetCtx == "" {
				targetCtx = cfg.CurrentContext
			}
			if targetCtx != "" {
				if cfg.Contexts == nil {
					cfg.Contexts = map[string]*ui.Context{}
				}
				entry := cfg.Contexts[targetCtx]
				if entry == nil {
					entry = &ui.Context{}
					cfg.Contexts[targetCtx] = entry
				}
				entry.ServerURL, entry.APIKey = server, token
				entry.HubURL = ""
				if cfg.CurrentContext == "" || a.RequestedContext() != "" {
					cfg.CurrentContext = targetCtx
				}
			} else {
				cfg.ServerURL, cfg.APIKey = server, token
				cfg.HubURL = ""
			}
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			out := map[string]any{"serverURL": server, "loggedIn": true}
			if targetCtx != "" {
				out["context"] = targetCtx
			}
			if expires != nil {
				out["expiresAt"] = expires
			}
			if user != "" {
				out["principal"] = user
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&server, "server", "", "kp-apiserver base URL")
	c.Flags().StringVar(&legacyHub, "hub", "", "deprecated alias for --server")
	_ = c.Flags().MarkHidden("hub")
	c.Flags().StringVar(&key, "api-key", "", "API key (kp_sk_...)")
	c.Flags().StringVar(&user, "user", "", "account login, name@tenant")
	c.Flags().StringVar(&password, "password", "", "account password (prefer KP_PASSWORD in a shell history)")
	return c
}

func newAuthLogout(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored API key",
		Args:  noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			ctxName, entry, err := a.ResolveContext(cfg)
			if err != nil {
				return err
			}
			// End the server-side session too, so a copied config is dead even
			// before it is cleared locally. A key cannot be revoked this way;
			// an operator rotates it in the key file.
			if entry != nil {
				if ep := entry.Endpoint(); ep != "" && entry.APIKey != "" {
					_ = apiclient.Logout(c.Context(), ep, entry.APIKey)
				}
				entry.APIKey = ""
			} else {
				ep := cfg.ServerURL
				if ep == "" {
					ep = cfg.HubURL
				}
				if ep != "" && cfg.APIKey != "" {
					_ = apiclient.Logout(c.Context(), ep, cfg.APIKey)
				}
				cfg.APIKey = ""
			}
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			out := map[string]any{"loggedIn": false}
			if ctxName != "" {
				out["context"] = ctxName
			}
			return emit(a, out)
		}),
	}
}

func newAuthWhoami(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show the effective principal, cluster and workspace",
		Args:  noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			cfg := mustConfig()
			ctxName, _, err := a.ResolveContext(cfg)
			if err != nil {
				return err
			}
			serverURL, apiKey, cluster, workspace := a.Effective(cfg)
			masked := ""
			if len(apiKey) > 8 {
				masked = apiKey[:8] + "..." + apiKey[len(apiKey)-4:]
			}
			out := map[string]any{
				"serverURL": serverURL,
				"cluster":   cluster,
				"workspace": workspace,
				"apiKey":    masked,
				"linked":    serverURL != "" && apiKey != "",
			}
			if ctxName != "" {
				out["context"] = ctxName
			}
			// The server-side view is the one that matters: it is what every
			// authorization decision uses, and it is what attributes a key or
			// an audit record to a person.
			if out["linked"] == true {
				cl, err := apiclient.NewClient(a)
				if err == nil {
					var me struct {
						User       string   `json:"user"`
						Principal  string   `json:"principal"`
						Workspaces []string `json:"workspaces"`
					}
					if err := cl.Get(c.Context(), "/api/v1/whoami", &me); err == nil {
						out["principal"] = me.Principal
						out["user"] = me.User
					} else {
						out["serverError"] = err.Error()
					}
				}
			}
			return emit(a, out)
		}),
	}
}

// newAuthToken prints the bearer token kpctl would send.
//
// Scripts and CI already have the key; the point is that they should not
// re-implement the flag/env/file precedence to find it. It prints the key
// itself, so it is the one command an agent must not echo into a transcript.
func newAuthToken(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "token",
		Short: "Print the effective API key, for use in Authorization headers",
		Args:  noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			cfg := mustConfig()
			if _, _, err := a.ResolveContext(cfg); err != nil {
				return err
			}
			_, apiKey, _, _ := a.Effective(cfg)
			if apiKey == "" {
				return &ui.Error{
					Code:    "NO_CREDENTIALS",
					Message: "no API key configured",
					Hint:    "run `kpctl auth login --server URL --api-key kp_sk_...` or set KP_API_KEY",
				}
			}
			if a.Agent || (a.Output != "" && a.Output != "table") {
				return emit(a, map[string]any{"token": apiKey})
			}
			_, _ = os.Stdout.WriteString(apiKey + "\n")
			return nil
		}),
	}
}

// newAuthSTS builds `kpctl auth sts`.
//
// For data-plane access (SSH gateway, inference proxy, S3/object storage, file
// agent), kp-apiserver mints a short-lived Ed25519 JWT bounded to the caller's
// authorized cluster and workspace, verified offline by data-plane gateways via
// /.well-known/jwks.json.
func newAuthSTS(a *ui.Attributes) *cobra.Command {
	var audience, scope, resource string
	var ttlSeconds int64
	c := &cobra.Command{
		Use:   "sts",
		Short: "Mint a short-lived Ed25519 STS JWT for data-plane gateway access",
		Args:  noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			body := map[string]any{
				"cluster":   cl.Cluster,
				"workspace": cl.Workspace,
			}
			if audience != "" {
				body["audience"] = audience
			}
			if scope != "" {
				body["scope"] = scope
			}
			if resource != "" {
				body["resource"] = resource
			}
			if ttlSeconds > 0 {
				body["ttl_seconds"] = ttlSeconds
			}
			var out map[string]any
			if err := cl.Post(c.Context(), "/v1/sts/token", body, &out); err != nil {
				return err
			}
			if a.Output != "table" {
				return emit(a, out)
			}
			if tok, ok := out["access_token"].(string); ok && tok != "" {
				_, _ = os.Stdout.WriteString(tok + "\n")
				return nil
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&audience, "audience", "", "target data-plane audience (e.g. ssh-gateway, inference, fileagent)")
	c.Flags().StringVar(&scope, "scope", "", "data-plane capability scope (e.g. ssh:connect, files:rw)")
	c.Flags().StringVar(&resource, "resource", "", "optional target resource name")
	c.Flags().Int64Var(&ttlSeconds, "ttl", 0, "token lifetime in seconds (bounded by server maximum)")
	return c
}

// mustConfig is the tolerant config read used by commands that only report
// state: a corrupt or missing file degrades to defaults instead of failing.
func mustConfig() *ui.Config {
	cfg, err := ui.LoadConfig()
	if err != nil {
		return &ui.Config{}
	}
	return cfg
}
