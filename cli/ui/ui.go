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

// Package ui holds the value types kpctl shares between the root command and
// its subcommands: global attributes, the structured error, output rendering
// and the persisted client config.
//
// It deliberately imports no other kubeport package and no cobra, so both
// cli and cli/cmd can depend on it without a cycle.
package ui

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"sigs.k8s.io/yaml"
)

// DefaultWaitTimeout bounds --wait when the user sets no --timeout.
const DefaultWaitTimeout = 15 * time.Minute

// Environment variables that override the config file. They exist so several
// agent subprocesses can target different clusters and tenants concurrently
// without racing on ~/.kubeport/config.yaml.
const (
	EnvAPIKey    = "KP_API_KEY"
	EnvServer    = "KP_SERVER"
	EnvNamespace = "KP_NAMESPACE"
	EnvWorkspace = "KP_WORKSPACE"
	EnvContext   = "KP_CONTEXT"
	EnvAgent     = "KP_AGENT"
	EnvConfig    = "KP_CONFIG"
)

// Attributes is the resolved global state of a kpctl invocation.
type Attributes struct {
	// Output is json | yaml | jsonl | table.
	Output string
	// Context overrides currentContext in ~/.kubeport/config.yaml.
	Context string
	// Namespace overrides the active target Kubernetes namespace.
	Namespace string
	// Workspace is a legacy alias for Namespace.
	Workspace string
	// ServerURL overrides KP_SERVER and the config file.
	ServerURL string
	// APIKey overrides KP_API_KEY and the config file.
	APIKey string
	// Wait blocks until the requested terminal state is reached.
	Wait bool
	// Timeout bounds --wait.
	Timeout Duration
	// IdempotencyKey makes create calls safe to retry.
	IdempotencyKey string
	// Agent forces non-interactive machine mode.
	Agent bool
	// NoColor disables ANSI output.
	NoColor bool
}

// TargetNamespace returns the explicit CLI namespace flag (or legacy workspace alias).
func (a *Attributes) TargetNamespace() string {
	if a == nil {
		return ""
	}
	if a.Namespace != "" {
		return a.Namespace
	}
	return a.Workspace
}

// Resolve freezes the effective mode before any command runs.
func (a *Attributes) Resolve() error {
	if a.Timeout.Duration == 0 {
		a.Timeout.Duration = DefaultWaitTimeout
	}
	if a.Agent || os.Getenv(EnvAgent) == "1" {
		a.Agent = true
		if a.Output == "" {
			a.Output = "json"
		}
	}
	if a.Output == "" {
		a.Output = "table"
	}
	switch a.Output {
	case "json", "yaml", "jsonl", "table":
		return nil
	default:
		return &Error{Code: "INVALID_OUTPUT", Message: fmt.Sprintf("unsupported output %q", a.Output)}
	}
}

// AgentMode reports whether machine mode is active.
func (a *Attributes) AgentMode() bool { return a != nil && a.Agent }

// Error is the structured, self-healing failure kpctl returns in machine mode.
//
// The fields are the contract AI agents depend on: what failed, why, and what
// to change before retrying.
type Error struct {
	Code      string `json:"code" yaml:"code"`
	Message   string `json:"message" yaml:"message"`
	Hint      string `json:"hint,omitempty" yaml:"hint,omitempty"`
	Retryable bool   `json:"retryable" yaml:"retryable"`

	printed bool
}

// Printed reports whether Fail has already emitted this error to stderr.
func (e *Error) Printed() bool { return e != nil && e.printed }

func (e *Error) Error() string {
	if e.Hint != "" {
		return e.Code + ": " + e.Message + " (hint: " + e.Hint + ")"
	}
	return e.Code + ": " + e.Message
}

// Duration accepts Go duration strings and bare seconds.
type Duration struct {
	time.Duration
}

// Set implements flag.Value.
func (d *Duration) Set(s string) error {
	if s == "" {
		d.Duration = 0
		return nil
	}
	parsed, err := time.ParseDuration(s)
	if err != nil {
		secs, convErr := time.ParseDuration(s + "s")
		if convErr != nil {
			return fmt.Errorf("invalid duration %q", s)
		}
		parsed = secs
	}
	d.Duration = parsed
	return nil
}

// String implements flag.Value.
func (d *Duration) String() string { return d.Duration.String() }

// Type implements pflag.Value.
func (d *Duration) Type() string { return "duration" }

// Render writes v to w in the requested format.
//
// jsonl emits one compact object per line so large lists stay streamable;
// table falls back to indented JSON for payloads that are not list-shaped.
func Render(w io.Writer, format string, v any) error {
	switch format {
	case "json":
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	case "yaml":
		raw, err := json.Marshal(v)
		if err != nil {
			return err
		}
		out, err := yaml.JSONToYAML(raw)
		if err != nil {
			return err
		}
		_, err = w.Write(out)
		return err
	case "jsonl":
		return renderJSONL(w, v)
	case "table":
		return renderTable(w, v)
	default:
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
}

func renderTable(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var items []any
	var envelope map[string]any
	isList := false
	if json.Unmarshal(raw, &envelope) == nil && envelope != nil {
		if list, ok := envelope["items"].([]any); ok {
			items = list
			isList = true
		}
	} else {
		var slice []any
		if json.Unmarshal(raw, &slice) == nil {
			items = slice
			isList = true
		}
	}
	if !isList {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}
	if len(items) == 0 {
		_, err := fmt.Fprintln(w, "No resources found.")
		return err
	}

	rows := make([]map[string]any, 0, len(items))
	extraKeysSet := map[string]struct{}{}
	hasName, hasScope, hasLegacyWS, hasPhase := false, false, false, false
	skipExtra := map[string]bool{
		"kind": true, "apiVersion": true, "metadata": true, "spec": true, "status": true,
		"externalLabels": true, "conditions": true, "createdAt": true, "updatedAt": true,
		"name": true, "username": true, "id": true, "workspace": true, "namespace": true, "phase": true, "state": true,
	}
	for _, item := range items {
		m, ok := item.(map[string]any)
		if !ok {
			enc := json.NewEncoder(w)
			enc.SetIndent("", "  ")
			return enc.Encode(v)
		}
		rows = append(rows, m)
		if tableFieldName(m) != "" {
			hasName = true
		}
		if ws, _ := m["workspace"].(string); ws != "" {
			hasLegacyWS = true
		}
		if tableFieldWorkspace(m) != "" {
			hasScope = true
		}
		if tableFieldPhase(m) != "" {
			hasPhase = true
		}
		for k, val := range m {
			if skipExtra[k] {
				continue
			}
			switch val.(type) {
			case string, float64, bool:
				extraKeysSet[k] = struct{}{}
			}
		}
	}
	extraKeys := make([]string, 0, len(extraKeysSet))
	for k := range extraKeysSet {
		extraKeys = append(extraKeys, k)
	}
	sort.Strings(extraKeys)
	if len(extraKeys) > 4 {
		extraKeys = extraKeys[:4]
	}

	var headers []string
	if hasName {
		headers = append(headers, "NAME")
	}
	if hasScope {
		if hasLegacyWS {
			headers = append(headers, "WORKSPACE")
		} else {
			headers = append(headers, "NAMESPACE")
		}
	}
	if hasPhase {
		headers = append(headers, "PHASE")
	}
	for _, k := range extraKeys {
		headers = append(headers, strings.ToUpper(k))
	}
	if len(headers) == 0 {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(v)
	}

	tw := tabwriter.NewWriter(w, 0, 2, 2, ' ', 0)
	if _, err := fmt.Fprintln(tw, strings.Join(headers, "\t")); err != nil {
		return err
	}
	for _, row := range rows {
		var cols []string
		if hasName {
			cols = append(cols, tableCellOrDash(tableFieldName(row)))
		}
		if hasScope {
			cols = append(cols, tableCellOrDash(tableFieldWorkspace(row)))
		}
		if hasPhase {
			cols = append(cols, tableCellOrDash(tableFieldPhase(row)))
		}
		for _, k := range extraKeys {
			if val, ok := row[k]; ok && val != nil {
				cols = append(cols, tableCellOrDash(fmt.Sprint(val)))
			} else {
				cols = append(cols, "-")
			}
		}
		if _, err := fmt.Fprintln(tw, strings.Join(cols, "\t")); err != nil {
			return err
		}
	}
	return tw.Flush()
}

func tableFieldName(m map[string]any) string {
	for _, k := range []string{"name", "username", "id"} {
		if s, _ := m[k].(string); s != "" {
			return s
		}
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		if s, _ := meta["name"].(string); s != "" {
			return s
		}
	}
	return ""
}

func tableFieldWorkspace(m map[string]any) string {
	for _, k := range []string{"workspace", "namespace"} {
		if s, _ := m[k].(string); s != "" {
			return s
		}
	}
	if meta, ok := m["metadata"].(map[string]any); ok {
		if s, _ := meta["namespace"].(string); s != "" {
			return s
		}
	}
	return ""
}

func tableFieldPhase(m map[string]any) string {
	for _, k := range []string{"phase", "state"} {
		if s, _ := m[k].(string); s != "" {
			return s
		}
	}
	if st, ok := m["status"].(map[string]any); ok {
		for _, k := range []string{"phase", "state"} {
			if s, _ := st[k].(string); s != "" {
				return s
			}
		}
	}
	return ""
}

func tableCellOrDash(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "-"
	}
	if r := []rune(s); len(r) > 64 {
		return string(r[:61]) + "..."
	}
	return s
}

func renderJSONL(w io.Writer, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	var envelope map[string]any
	items := []any{v}
	if json.Unmarshal(raw, &envelope) == nil {
		if list, ok := envelope["items"].([]any); ok {
			items = list
		}
	}
	enc := json.NewEncoder(w)
	for _, item := range items {
		if err := enc.Encode(item); err != nil {
			return err
		}
	}
	return nil
}

// Fail prints err in the active mode and returns the normalized *Error.
//
// A nil error means the command succeeded: it has to be handled first, because
// a success that reached the error printer would be reported as a failure —
// and dereferencing nil to build that report is a panic, not an error message.
func Fail(a *Attributes, err error) error {
	if err == nil {
		return nil
	}
	var apiErr *Error
	if !errors.As(err, &apiErr) {
		apiErr = &Error{Code: "ERROR", Message: err.Error()}
	}
	if apiErr.printed {
		return apiErr
	}
	outFmt := ""
	if a != nil {
		outFmt = a.Output
	}
	if outFmt == "" {
		if (a != nil && a.Agent) || os.Getenv(EnvAgent) == "1" {
			outFmt = "json"
		} else {
			outFmt = "table"
		}
	}
	if outFmt != "table" {
		_ = Render(os.Stderr, outFmt, apiErr)
	} else {
		_, _ = fmt.Fprintln(os.Stderr, "error:", apiErr.Error())
	}
	apiErr.printed = true
	return apiErr
}

// AsError is errors.As narrowed to *Error.
func AsError(err error, target **Error) bool { return errors.As(err, target) }
