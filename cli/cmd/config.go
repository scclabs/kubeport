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
	"fmt"
	"sort"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

// NewConfigCommand builds `kpctl config` for managing named cluster/server contexts.
func NewConfigCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "config",
		Short: "Manage named cluster endpoint contexts",
	}
	c.AddCommand(
		newConfigGetContexts(a),
		newConfigCurrentContext(a),
		newConfigUseContext(a),
		newConfigSetContext(a),
		newConfigDeleteContext(a),
	)
	return c
}

type contextItem struct {
	Name      string `json:"name"`
	Current   bool   `json:"current"`
	ServerURL string `json:"serverURL,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	HasAPIKey bool   `json:"hasAPIKey"`
}

func newConfigGetContexts(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "get-contexts",
		Short: "List all named contexts in ~/.kubeport/config.yaml",
		Args:  noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			names := make([]string, 0, len(cfg.Contexts))
			for name := range cfg.Contexts {
				names = append(names, name)
			}
			sort.Strings(names)
			items := make([]contextItem, 0, len(names))
			for _, name := range names {
				entry := cfg.Contexts[name]
				if entry == nil {
					entry = &ui.Context{}
				}
				items = append(items, contextItem{
					Name:      name,
					Current:   name == cfg.CurrentContext,
					ServerURL: entry.Endpoint(),
					Cluster:   entry.Cluster,
					Workspace: entry.Workspace,
					HasAPIKey: entry.APIKey != "",
				})
			}
			return emit(a, map[string]any{
				"currentContext": cfg.CurrentContext,
				"items":          items,
				"total":          len(items),
			})
		}),
	}
}

func newConfigCurrentContext(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "current-context",
		Short: "Show the active context name",
		Args:  noArgs,
		RunE: newRunE(a, func(_ *cobra.Command) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			name, _, err := a.ResolveContext(cfg)
			if err != nil {
				return err
			}
			return emit(a, map[string]any{"currentContext": name})
		}),
	}
}

func newConfigUseContext(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "use-context NAME",
		Short: "Switch the active context",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(_ *cobra.Command, args []string) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			name := args[0]
			if cfg.Contexts == nil || cfg.Contexts[name] == nil {
				return &ui.Error{
					Code:    "UNKNOWN_CONTEXT",
					Message: fmt.Sprintf("context %q does not exist", name),
					Hint:    "run `kpctl config get-contexts` or create it with `kpctl config set-context " + name + " --server URL`",
				}
			}
			cfg.CurrentContext = name
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			return emit(a, map[string]any{
				"currentContext": name,
				"serverURL":      cfg.Contexts[name].Endpoint(),
			})
		}),
	}
}

func newConfigSetContext(a *ui.Attributes) *cobra.Command {
	var (
		serverURL string
		legacyHub string
		apiKey    string
		cluster   string
		workspace string
		useNow    bool
	)
	c := &cobra.Command{
		Use:   "set-context NAME",
		Short: "Create or update a named context",
		Long: `Create or update a named context in ~/.kubeport/config.yaml.

This is useful when switching between multiple cluster API gateways
(for example, bj-gpu and sh-gpu).`,
		Args: cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			name := args[0]
			if cfg.Contexts == nil {
				cfg.Contexts = map[string]*ui.Context{}
			}
			entry := cfg.Contexts[name]
			if entry == nil {
				entry = &ui.Context{}
				cfg.Contexts[name] = entry
			}
			if cmd.Flags().Changed("server") {
				entry.ServerURL = serverURL
				entry.HubURL = ""
			} else if cmd.Flags().Changed("hub") {
				entry.ServerURL = legacyHub
				entry.HubURL = ""
			}
			if cmd.Flags().Changed("api-key") {
				entry.APIKey = apiKey
			}
			if cmd.Flags().Changed("cluster") {
				entry.Cluster = cluster
			}
			if cmd.Flags().Changed("workspace") {
				entry.Workspace = workspace
			}
			if useNow || cfg.CurrentContext == "" {
				cfg.CurrentContext = name
			}
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			return emit(a, contextItem{
				Name:      name,
				Current:   cfg.CurrentContext == name,
				ServerURL: entry.Endpoint(),
				Cluster:   entry.Cluster,
				Workspace: entry.Workspace,
				HasAPIKey: entry.APIKey != "",
			})
		}),
	}
	c.Flags().StringVar(&serverURL, "server", "", "kp-apiserver base URL")
	c.Flags().StringVar(&legacyHub, "hub", "", "deprecated alias for --server")
	_ = c.Flags().MarkHidden("hub")
	c.Flags().StringVar(&apiKey, "api-key", "", "API key (kp_sk_...)")
	c.Flags().StringVar(&cluster, "cluster", "", "default cluster name for this context")
	c.Flags().StringVar(&workspace, "workspace", "", "default workspace name for this context")
	c.Flags().BoolVar(&useNow, "use", false, "also switch currentContext to this context")
	return c
}

func newConfigDeleteContext(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "delete-context NAME",
		Short: "Delete a named context",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(_ *cobra.Command, args []string) error {
			cfg, err := ui.LoadConfig()
			if err != nil {
				return err
			}
			name := args[0]
			if cfg.Contexts == nil || cfg.Contexts[name] == nil {
				return &ui.Error{
					Code:    "UNKNOWN_CONTEXT",
					Message: fmt.Sprintf("context %q does not exist", name),
					Hint:    "run `kpctl config get-contexts` to see configured contexts",
				}
			}
			delete(cfg.Contexts, name)
			if cfg.CurrentContext == name {
				cfg.CurrentContext = ""
			}
			if err := ui.SaveConfig(cfg); err != nil {
				return &ui.Error{Code: "CONFIG_WRITE_FAILED", Message: err.Error()}
			}
			return emit(a, map[string]any{"deleted": true, "name": name, "currentContext": cfg.CurrentContext})
		}),
	}
}
