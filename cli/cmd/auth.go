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
	c.AddCommand(newAuthLogin(a), newAuthLogout(a), newAuthWhoami(a), newAuthToken(a))
	return c
}

func newAuthLogin(a *ui.Attributes) *cobra.Command {
	var hub, key string
	c := &cobra.Command{
		Use:   "login",
		Short: "Store the hub endpoint and API key",
		Args:  noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			if hub == "" || key == "" {
				return &ui.Error{
					Code:    "MISSING_CREDENTIALS",
					Message: "both --hub and --api-key are required in non-interactive mode",
					Hint:    "create an API key in the console (starts with kp_sk_)",
				}
			}
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			cfg.HubURL, cfg.APIKey = hub, key
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			return emit(a, map[string]any{"hubURL": hub, "loggedIn": true})
		}),
	}
	c.Flags().StringVar(&hub, "hub", "", "kp-hub base URL")
	c.Flags().StringVar(&key, "api-key", "", "API key (kp_sk_...)")
	return c
}

func newAuthLogout(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "logout",
		Short: "Remove the stored API key",
		Args:  noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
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
			return emit(a, out)
		}),
	}
}

func newAuthToken(a *ui.Attributes) *cobra.Command {
	var scopes []string
	c := &cobra.Command{
		Use:   "token",
		Short: "Mint a short-lived token for kubectl",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out map[string]any
			body := map[string]any{"scopes": scopes}
			if err := cl.Post(cmd.Context(), "/api/v1/auth/token", body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringSliceVar(&scopes, "scope", nil, "restrict the token to these scopes")
	return c
}

func mustConfig() *ui.Config {
	cfg, err := ui.LoadConfig()
	if err != nil {
		return &ui.Config{}
	}
	return cfg
}
