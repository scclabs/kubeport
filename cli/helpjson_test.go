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

package cli

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"sort"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

// captureHelpJSON runs the real command tree with args and returns what
// --help-json wrote to stdout.
//
// os.Stdout is swapped rather than passed down because the flag's contract is
// "print to stdout": a test that rendered to a buffer the binary never uses
// would not prove the contract.
func captureHelpJSON(t *testing.T, args ...string) (CommandDoc, error) {
	t.Helper()
	read, write, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe: %v", err)
	}

	// Drain while the command runs: the document outgrows a pipe buffer, so
	// reading only after Execute returns would deadlock.
	type result struct {
		raw []byte
		err error
	}
	done := make(chan result, 1)
	go func() {
		raw, err := io.ReadAll(read)
		done <- result{raw: raw, err: err}
	}()

	saved := os.Stdout
	os.Stdout = write
	root := NewRoot(&ui.Attributes{})
	root.SetArgs(args)
	execErr := root.Execute()
	os.Stdout = saved
	if err := write.Close(); err != nil {
		t.Fatalf("close pipe: %v", err)
	}

	got := <-done
	if got.err != nil {
		t.Fatalf("read pipe: %v", got.err)
	}
	if err := read.Close(); err != nil {
		t.Fatalf("close read: %v", err)
	}

	out := string(got.raw)
	if strings.TrimSpace(out) == "" {
		return CommandDoc{}, execErr
	}
	var doc CommandDoc
	if err := json.Unmarshal([]byte(out), &doc); err != nil {
		t.Fatalf("output is not valid JSON: %v\n%s", err, out)
	}
	return doc, execErr
}

func findFlag(t *testing.T, doc *CommandDoc, name string) FlagDoc {
	t.Helper()
	for _, f := range doc.Flags {
		if f.Name == name {
			return f
		}
	}
	t.Fatalf("flag %q missing from %s; have %d flags", name, doc.Path, len(doc.Flags))
	return FlagDoc{}
}

// docOf describes a throwaway command, for the cases that test one flag in
// isolation rather than the real tree.
func docOf(c *cobra.Command) *CommandDoc {
	doc := DescribeCommand(c)
	return &doc
}

// TestHelpJSONLeafCommand pins the answer to `kpctl sandbox claim --help-json`:
// the nested path, the local flag types and defaults, and the global flags
// every command inherits.
func TestHelpJSONLeafCommand(t *testing.T) {
	doc, err := captureHelpJSON(t, "sandbox", "claim", "--help-json")
	if err != nil && !errors.Is(err, errHelpJSON) {
		t.Fatalf("execute: %v", err)
	}
	if doc.Path != "kpctl sandbox claim" || doc.Name != "claim" {
		t.Errorf("path/name = %q/%q", doc.Path, doc.Name)
	}
	if !doc.Runnable {
		t.Error("claim should report runnable")
	}

	ttl := findFlag(t, &doc, "ttl")
	if ttl.Type != "int32" {
		t.Errorf("ttl type = %q, want int32", ttl.Type)
	}
	if n, ok := ttl.Default.(float64); !ok || n != 1800 {
		t.Errorf("ttl default = %v (%T), want numeric 1800", ttl.Default, ttl.Default)
	}

	// A global flag must appear on the leaf too, marked as inherited, with a
	// duration type and an enum read out of its help text.
	timeout := findFlag(t, &doc, "timeout")
	if timeout.Type != "duration" || !timeout.Inherited {
		t.Errorf("timeout = %+v, want inherited duration", timeout)
	}
	output := findFlag(t, &doc, "output")
	if got := strings.Join(output.Enum, ","); got != "json,yaml,jsonl,table" {
		t.Errorf("output enum = %q", got)
	}

	// Flags are sorted by name so two runs diff cleanly.
	names := make([]string, 0, len(doc.Flags))
	for _, f := range doc.Flags {
		names = append(names, f.Name)
	}
	if !sort.StringsAreSorted(names) {
		t.Errorf("flags are not sorted: %v", names)
	}
}

// TestHelpJSONParentCommand covers a command that only groups subcommands:
// it lists its children and is not runnable. It also covers the argument
// form, `kpctl sandbox --help-json claim`.
func TestHelpJSONParentCommand(t *testing.T) {
	for _, args := range [][]string{
		{"sandbox", "--help-json"},
		{"sandbox", "--help-json", "claim"},
	} {
		doc, err := captureHelpJSON(t, args...)
		if err != nil && !errors.Is(err, errHelpJSON) {
			t.Fatalf("%v: execute: %v", args, err)
		}
		if doc.Path != "kpctl sandbox claim" && doc.Path != "kpctl sandbox" {
			t.Errorf("%v: path = %q", args, doc.Path)
		}
		if doc.Path == "kpctl sandbox" {
			if doc.Runnable {
				t.Error("sandbox should not be runnable")
			}
			want := []string{"claim", "claims", "download", "exec", "get", "list", "logs", "release", "upload"}
			if strings.Join(doc.Subcommands, ",") != strings.Join(want, ",") {
				t.Errorf("subcommands = %v, want %v", doc.Subcommands, want)
			}
		}
	}
}

// TestHelpJSONRequiredFlag covers cobra's MarkFlagRequired state and the
// "(required)" marker the kpctl commands use in their help text.
func TestHelpJSONRequiredFlag(t *testing.T) {
	doc, err := captureHelpJSON(t, "sandbox", "claim", "--help-json")
	if err != nil && !errors.Is(err, errHelpJSON) {
		t.Fatalf("execute: %v", err)
	}
	if f := findFlag(t, &doc, "pool"); !f.Required {
		t.Error(`pool should be required: its help says "(required)"`)
	}
	if f := findFlag(t, &doc, "ttl"); f.Required {
		t.Error("ttl should not be required")
	}

	// MarkFlagRequired is the other source.
	c := &cobra.Command{Use: "probe"}
	c.Flags().String("name", "", "the name")
	if err := c.MarkFlagRequired("name"); err != nil {
		t.Fatalf("mark required: %v", err)
	}
	probe := DescribeCommand(c)
	if f := findFlag(t, &probe, "name"); !f.Required {
		t.Error("MarkFlagRequired was not reflected")
	}
}

// TestHelpJSONEnumHeuristic pins the help-text heuristic and, just as
// importantly, that it declines to invent enums from prose.
func TestHelpJSONEnumHeuristic(t *testing.T) {
	cases := []struct {
		usage string
		want  string
	}{
		{"Canary | RollingUpdate", "Canary,RollingUpdate"},
		{"output format: json|yaml|jsonl|table", "json,yaml,jsonl,table"},
		{"filter by workload scope: devbox|train|infer|rl|sandbox", "devbox,train,infer,rl,sandbox"},
		{"strategy (Canary|RollingUpdate)", "Canary,RollingUpdate"},
		{"target as kind/name:path", ""},
		{"manifest path (- for stdin)", ""},
		{"wait timeout, e.g. 15m", ""},
		{"SandboxPool name (required)", ""},
	}
	for _, tc := range cases {
		c := &cobra.Command{Use: "probe"}
		c.Flags().String("x", "", tc.usage)
		got := findFlag(t, docOf(c), "x").Enum
		if strings.Join(got, ",") != tc.want {
			t.Errorf("%q: enum = %v, want %q", tc.usage, got, tc.want)
		}
	}
}

// TestHelpJSONEnumAnnotation covers the explicit override for a flag whose
// help text cannot carry its values.
func TestHelpJSONEnumAnnotation(t *testing.T) {
	c := &cobra.Command{Use: "probe"}
	c.Flags().String("strategy", "", "rollout strategy")
	if err := c.Flags().SetAnnotation("strategy", EnumAnnotation, []string{"Canary", "RollingUpdate"}); err != nil {
		t.Fatalf("annotation: %v", err)
	}
	got := findFlag(t, docOf(c), "strategy").Enum
	if strings.Join(got, ",") != "Canary,RollingUpdate" {
		t.Errorf("enum = %v", got)
	}
}

// TestHelpJSONEveryCommand walks the real tree: --help-json must answer for
// every command, including the ones that require positional arguments, and
// must never fall through to running the command.
func TestHelpJSONEveryCommand(t *testing.T) {
	seen := make(map[string]bool)
	var walk func(c *cobra.Command)
	walk = func(c *cobra.Command) {
		path := c.CommandPath()
		if seen[path] || path == "kpctl help" || path == "kpctl completion" {
			return
		}
		seen[path] = true

		args := make([]string, 0, len(strings.Fields(path)))
		args = append(args, strings.Fields(path)[1:]...) // drop "kpctl"
		args = append(args, "--help-json")
		doc, err := captureHelpJSON(t, args...)
		if err != nil && !errors.Is(err, errHelpJSON) {
			t.Errorf("%s: %v", path, err)
		}
		if doc.Path != path {
			t.Errorf("%s: described as %q", path, doc.Path)
		}
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(NewRoot(&ui.Attributes{}))
}
