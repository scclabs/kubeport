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

package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"sigs.k8s.io/yaml"
)

// Context stores the endpoint, credential, and default scope for one
// kp-apiserver deployment.
type Context struct {
	ServerURL string `json:"serverURL,omitempty" yaml:"serverURL,omitempty"`
	HubURL    string `json:"hubURL,omitempty" yaml:"hubURL,omitempty"`
	APIKey    string `json:"apiKey,omitempty" yaml:"apiKey,omitempty"`
	Cluster   string `json:"cluster,omitempty" yaml:"cluster,omitempty"`
	Workspace string `json:"workspace,omitempty" yaml:"workspace,omitempty"`
}

// Endpoint returns the context's server URL, falling back to legacy hubURL.
func (c *Context) Endpoint() string {
	if c == nil {
		return ""
	}
	if c.ServerURL != "" {
		return c.ServerURL
	}
	return c.HubURL
}

// Config is the persisted ~/.kubeport/config.yaml.
//
// Legacy flat fields (ServerURL, HubURL, APIKey, Cluster, Workspace) are kept
// for backward compatibility. When named contexts are configured, the selected
// context supplies defaults ahead of the flat fields.
type Config struct {
	ServerURL      string              `json:"serverURL,omitempty" yaml:"serverURL,omitempty"`
	HubURL         string              `json:"hubURL,omitempty" yaml:"hubURL,omitempty"`
	APIKey         string              `json:"apiKey,omitempty" yaml:"apiKey,omitempty"`
	Cluster        string              `json:"cluster,omitempty" yaml:"cluster,omitempty"`
	Workspace      string              `json:"workspace,omitempty" yaml:"workspace,omitempty"`
	CurrentContext string              `json:"currentContext,omitempty" yaml:"currentContext,omitempty"`
	Contexts       map[string]*Context `json:"contexts,omitempty" yaml:"contexts,omitempty"`
}

// ConfigPath resolves the client config file.
func ConfigPath() (string, error) {
	if p := os.Getenv(EnvConfig); p != "" {
		return p, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".kubeport", "config.yaml"), nil
}

// LoadConfig reads the config file; a missing file yields an empty config.
func LoadConfig() (*Config, error) {
	path, err := ConfigPath()
	if err != nil {
		return nil, err
	}
	raw, err := os.ReadFile(path) // #nosec G304 -- fixed user config path
	if errors.Is(err, os.ErrNotExist) {
		return &Config{}, nil
	}
	if err != nil {
		return nil, err
	}
	var cfg Config
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	return &cfg, nil
}

// SaveConfig writes the config file with 0600 permissions (it holds a key).
func SaveConfig(cfg *Config) error {
	path, err := ConfigPath()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	raw, err := yaml.Marshal(cfg)
	if err != nil {
		return err
	}
	return os.WriteFile(path, raw, 0o600)
}

// RequestedContext returns the explicitly requested context name from --context
// or KP_CONTEXT, or "" if the caller did not override the current context.
func (a *Attributes) RequestedContext() string {
	if a != nil && a.Context != "" {
		return a.Context
	}
	return os.Getenv(EnvContext)
}

// ResolveContext resolves the active context entry from --context / KP_CONTEXT
// / cfg.CurrentContext. It returns an error when an explicitly requested
// context does not exist so a typo cannot silently hit another cluster.
func (a *Attributes) ResolveContext(cfg *Config) (string, *Context, error) {
	if cfg == nil {
		cfg = &Config{}
	}
	explicit := a.RequestedContext()
	if explicit != "" {
		entry := cfg.Contexts[explicit]
		if entry == nil {
			return "", nil, &Error{
				Code:    "UNKNOWN_CONTEXT",
				Message: fmt.Sprintf("context %q does not exist", explicit),
				Hint:    "run `kpctl config get-contexts` or create it with `kpctl config set-context " + explicit + " --server URL`",
			}
		}
		return explicit, entry, nil
	}
	if cfg.CurrentContext != "" {
		return cfg.CurrentContext, cfg.Contexts[cfg.CurrentContext], nil
	}
	return "", nil, nil
}

// Effective merges explicit flags > environment > active context (or legacy flat config when no context is active).
//
// When a named context is active, legacy flat fields (cfg.ServerURL/HubURL/APIKey/Cluster/Workspace)
// are NOT used as fallbacks so credentials or cluster names from another deployment
// cannot leak into a different named context.
func (a *Attributes) Effective(cfg *Config) (serverURL, apiKey, cluster, workspace string) {
	if cfg == nil {
		cfg = &Config{}
	}
	pick := func(values ...string) string {
		for _, v := range values {
			if v != "" {
				return v
			}
		}
		return ""
	}
	_, ctxEntry, err := a.ResolveContext(cfg)
	if err != nil {
		ctxEntry = nil
	}
	if ctxEntry != nil {
		serverURL = pick(a.ServerURL, a.LegacyHubURL, os.Getenv(EnvServer), os.Getenv("KP_API_URL"), os.Getenv(EnvHubURL), ctxEntry.ServerURL, ctxEntry.HubURL)
		apiKey = pick(a.APIKey, os.Getenv(EnvAPIKey), ctxEntry.APIKey)
		cluster = pick(a.Cluster, os.Getenv(EnvCluster), ctxEntry.Cluster)
		workspace = pick(a.Workspace, os.Getenv(EnvWorkspace), ctxEntry.Workspace)
		return serverURL, apiKey, cluster, workspace
	}
	serverURL = pick(a.ServerURL, a.LegacyHubURL, os.Getenv(EnvServer), os.Getenv("KP_API_URL"), os.Getenv(EnvHubURL), cfg.ServerURL, cfg.HubURL)
	apiKey = pick(a.APIKey, os.Getenv(EnvAPIKey), cfg.APIKey)
	cluster = pick(a.Cluster, os.Getenv(EnvCluster), cfg.Cluster)
	workspace = pick(a.Workspace, os.Getenv(EnvWorkspace), cfg.Workspace)
	return serverURL, apiKey, cluster, workspace
}
