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

	"github.com/scclabs/kubeport/cli/hubapi"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewAuthCommand builds `kpctl auth`.
func NewAuthCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "auth",
		Short: "Manage login state and API keys",
	}
	c.AddCommand(newAuthLogin(a), newAuthLogout(a), newAuthWhoami(a), newAuthToken(a), newAuthKubeconfig(a))
	return c
}

func newAuthLogin(a *ui.Attributes) *cobra.Command {
	var hub, key, user, password string
	c := &cobra.Command{
		Use:   "login",
		Short: "Store the hub endpoint and a credential",
		Long: `Store the hub endpoint and a credential.

Two credentials work:

  --api-key kp_sk_...        a long-lived machine key, written to the config file
  --user NAME --password ... a person's login ("name@tenant"); the hub returns a
                             short-lived session token, still stored in the config

The second is what a human uses; the first is what CI uses.`,
		Args: noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			if hub == "" {
				return &ui.Error{
					Code:    "MISSING_HUB",
					Message: "--hub is required",
					Hint:    "run `kpctl auth login --hub https://hub.example --api-key kp_sk_...`",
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
				sess, err := hubapi.Login(c.Context(), hub, user, password)
				if err != nil {
					return err
				}
				token, expires = sess.Token, sess.ExpiresAt
			}

			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			cfg.HubURL, cfg.APIKey = hub, token
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			out := map[string]any{"hubURL": hub, "loggedIn": true}
			if expires != nil {
				out["expiresAt"] = expires
			}
			if user != "" {
				out["principal"] = user
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&hub, "hub", "", "kp-hub base URL")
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
			// End the hub-side session too, so a copied config is dead even
			// before it is cleared locally. A key cannot be revoked this way;
			// an operator rotates it in the key file.
			if cfg.HubURL != "" && cfg.APIKey != "" {
				_ = hubapi.Logout(c.Context(), cfg.HubURL, cfg.APIKey)
			}
			cfg.APIKey = ""
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			return emit(a, map[string]any{"loggedIn": false})
		}),
	}
}

func newAuthWhoami(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "whoami",
		Short: "Show the effective principal, cluster and workspace",
		Args:  noArgs,
		RunE: newRunE(a, func(c *cobra.Command) error {
			hubURL, apiKey, cluster, workspace := a.Effective(mustConfig())
			masked := ""
			if len(apiKey) > 8 {
				masked = apiKey[:8] + "..." + apiKey[len(apiKey)-4:]
			}
			out := map[string]any{
				"hubURL":    hubURL,
				"cluster":   cluster,
				"workspace": workspace,
				"apiKey":    masked,
				"linked":    hubURL != "" && apiKey != "",
			}
			// The server-side view is the one that matters: it is what every
			// authorization decision uses, and it is what attributes a key or
			// an audit record to a person.
			if out["linked"] == true {
				cl, err := hubapi.NewClient(a)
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
			_, apiKey, _, _ := a.Effective(mustConfig())
			if apiKey == "" {
				return &ui.Error{
					Code:    "NO_CREDENTIALS",
					Message: "no API key configured",
					Hint:    "run `kpctl auth login --hub URL --api-key kp_sk_...` or set KP_API_KEY",
				}
			}
			if a.Output != "table" {
				return emit(a, map[string]any{"token": apiKey})
			}
			_, _ = os.Stdout.WriteString(apiKey + "\n")
			return nil
		}),
	}
}

// newAuthKubeconfig builds `kpctl auth kubeconfig`.
//
// The hub is not a token issuer: as the aggregation plane, it accepts the same
// API key over the Kubernetes proxy that kpctl itself sends. So "logging
// kubectl in" is emitting a kubeconfig whose server is /k8s/clusters/{cluster}
// and whose token is the API key — no second credential to rotate, and the
// spoke still applies the caller's impersonated RBAC.
func newAuthKubeconfig(a *ui.Attributes) *cobra.Command {
	var cluster string
	c := &cobra.Command{
		Use:   "kubeconfig",
		Short: "Print a kubeconfig that points kubectl at any cluster through kp-hub",
		Args:  noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			if cluster == "" {
				return &ui.Error{
					Code:    "CLUSTER_REQUIRED",
					Message: "--cluster is required",
					Hint:    "run `kpctl cluster list` to see the registered clusters",
				}
			}
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			if cl.APIKey == "" {
				return &ui.Error{
					Code:    "NO_API_KEY",
					Message: "no API key configured",
					Hint:    "run `kpctl auth login --hub <url> --api-key kp_sk_...`",
				}
			}
			name := "kubeport-" + cluster
			out := map[string]any{
				"apiVersion": "v1",
				"kind":       "Config",
				"clusters": []any{map[string]any{
					"name": name,
					"cluster": map[string]any{
						"server": cl.HubURL + "/k8s/clusters/" + cluster,
					},
				}},
				"users": []any{map[string]any{
					"name": name,
					"user": map[string]any{"token": cl.APIKey},
				}},
				"contexts": []any{map[string]any{
					"name":    name,
					"context": map[string]any{"cluster": name, "user": name, "namespace": ""},
				}},
				"current-context": name,
			}
			return ui.Render(os.Stdout, "yaml", out)
		}),
	}
	c.Flags().StringVar(&cluster, "cluster", "", "cluster the kubeconfig targets (required)")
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
