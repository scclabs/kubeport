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
	"path/filepath"
	"testing"
)

func TestConfigMultiContextPrecedenceAndPersistence(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.yaml")
	t.Setenv(EnvConfig, cfgPath)
	t.Setenv(EnvServer, "")
	t.Setenv("KP_API_URL", "")
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvWorkspace, "")
	t.Setenv(EnvContext, "")

	orig := &Config{
		ServerURL:      "https://legacy.example",
		APIKey:         "kp_sk_legacy",
		Workspace:      "legacy-ws",
		CurrentContext: "bj",
		Contexts: map[string]*Context{
			"bj": {ServerURL: "https://bj.example", APIKey: "kp_sk_bj", Workspace: "team-bj"},
			"sh": {ServerURL: "https://sh.example", APIKey: "kp_sk_sh", Workspace: "team-sh"},
		},
	}
	if err := SaveConfig(orig); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}
	loaded, err := LoadConfig()
	if err != nil {
		t.Fatalf("LoadConfig: %v", err)
	}

	// Default uses CurrentContext ("bj").
	a := &Attributes{}
	srv, key, ws := a.Effective(loaded)
	if srv != "https://bj.example" || key != "kp_sk_bj" || ws != "team-bj" {
		t.Fatalf("current context effective = (%q, %q, %q)", srv, key, ws)
	}

	// Explicit --context selects "sh".
	a.Context = "sh"
	srv, key, ws = a.Effective(loaded)
	if srv != "https://sh.example" || key != "kp_sk_sh" || ws != "team-sh" {
		t.Fatalf("--context sh effective = (%q, %q, %q)", srv, key, ws)
	}

	// Env var overrides context; explicit flag overrides env var.
	t.Setenv(EnvWorkspace, "env-ws")
	t.Setenv(EnvServer, "https://env-server.example")
	srv, _, ws = a.Effective(loaded)
	if srv != "https://env-server.example" || ws != "env-ws" {
		t.Fatalf("env override effective = (%q, %q)", srv, ws)
	}
	a.ServerURL = "https://flag.example"
	srv, _, ws = a.Effective(loaded)
	if srv != "https://flag.example" || ws != "env-ws" {
		t.Fatalf("override effective = (%q, %q)", srv, ws)
	}

	// Unknown explicit context returns UNKNOWN_CONTEXT error.
	aUnknown := &Attributes{Context: "does-not-exist"}
	_, _, err = aUnknown.ResolveContext(loaded)
	if err == nil {
		t.Fatal("expected error for unknown explicit context")
	}
	var uiErr *Error
	if !AsError(err, &uiErr) || uiErr.Code != "UNKNOWN_CONTEXT" {
		t.Fatalf("err = %v, want UNKNOWN_CONTEXT", err)
	}
}

func TestConfigFlatBackwardCompatibility(t *testing.T) {
	t.Setenv(EnvServer, "")
	t.Setenv("KP_API_URL", "")
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvWorkspace, "")
	t.Setenv(EnvContext, "")

	cfg := &Config{
		ServerURL: "https://api.example",
		APIKey:    "kp_sk_flat",
		Workspace: "team-a",
	}
	a := &Attributes{}
	name, entry, err := a.ResolveContext(cfg)
	if err != nil || name != "" || entry != nil {
		t.Fatalf("ResolveContext flat = (%q, %+v, %v)", name, entry, err)
	}
	srv, key, ws := a.Effective(cfg)
	if srv != "https://api.example" || key != "kp_sk_flat" || ws != "team-a" {
		t.Fatalf("flat effective = (%q, %q, %q)", srv, key, ws)
	}

	// Namespace flag and KP_NAMESPACE override legacy workspace settings cleanly.
	t.Setenv(EnvNamespace, "ns-from-env")
	_, _, ns := a.Effective(cfg)
	if ns != "ns-from-env" {
		t.Fatalf("KP_NAMESPACE effective = %q, want ns-from-env", ns)
	}
	aNS := &Attributes{Namespace: "ns-from-flag"}
	_, _, ns = aNS.Effective(cfg)
	if ns != "ns-from-flag" {
		t.Fatalf("Namespace flag effective = %q, want ns-from-flag", ns)
	}
}
