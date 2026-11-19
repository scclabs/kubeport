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

// Config is the persisted ~/.kubeport/config.yaml.
type Config struct {
	HubURL    string `json:"hubURL" yaml:"hubURL"`
	APIKey    string `json:"apiKey" yaml:"apiKey"`
	Cluster   string `json:"cluster" yaml:"cluster"`
	Workspace string `json:"workspace" yaml:"workspace"`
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

// Effective merges explicit flags > environment > config file.
func (a *Attributes) Effective(cfg *Config) (hubURL, apiKey, cluster, workspace string) {
	pick := func(values ...string) string {
		for _, v := range values {
			if v != "" {
				return v
			}
		}
		return ""
	}
	hubURL = pick(a.HubURL, os.Getenv(EnvHubURL), cfg.HubURL)
	apiKey = pick(a.APIKey, os.Getenv(EnvAPIKey), cfg.APIKey)
	cluster = pick(a.Cluster, os.Getenv(EnvCluster), cfg.Cluster)
	workspace = pick(a.Workspace, os.Getenv(EnvWorkspace), cfg.Workspace)
	return hubURL, apiKey, cluster, workspace
}
