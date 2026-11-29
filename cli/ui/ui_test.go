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
	"bytes"
	"strings"
	"testing"
)

// TestFailPassesASuccessThrough pins the nil check: every kpctl command ends
// its RunE in Fail, so a nil dereference there crashes the CLI on success —
// which is every invocation.
func TestFailPassesASuccessThrough(t *testing.T) {
	if err := Fail(&Attributes{Output: "table"}, nil); err != nil {
		t.Fatalf("Fail(nil) = %v, want nil", err)
	}
	if err := Fail(nil, nil); err != nil {
		t.Fatalf("Fail(nil) with no attributes = %v, want nil", err)
	}
}

func TestFailNormalizesAnError(t *testing.T) {
	err := Fail(&Attributes{Output: "table"}, &Error{Code: "BAD_ARGS", Message: "nope"})
	var apiErr *Error
	if !AsError(err, &apiErr) || apiErr.Code != "BAD_ARGS" {
		t.Fatalf("Fail returned %v, want the normalized *Error", err)
	}
}

func TestRenderTableFormatsListEnvelopes(t *testing.T) {
	var buf bytes.Buffer
	payload := map[string]any{
		"items": []map[string]any{
			{"name": "box-a", "workspace": "acme", "phase": "Running", "gpu": 1},
			{"name": "box-b", "workspace": "acme", "phase": "Paused", "gpu": 2},
		},
	}
	if err := Render(&buf, "table", payload); err != nil {
		t.Fatalf("Render table: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "NAME") || !strings.Contains(out, "WORKSPACE") || !strings.Contains(out, "PHASE") || !strings.Contains(out, "box-a") {
		t.Fatalf("expected tabular output, got:\n%s", out)
	}

	buf.Reset()
	if err := Render(&buf, "table", map[string]any{"items": []any{}}); err != nil {
		t.Fatalf("Render empty table: %v", err)
	}
	if !strings.Contains(buf.String(), "No resources found.") {
		t.Fatalf("expected empty table message, got %q", buf.String())
	}

	buf.Reset()
	nsPayload := map[string]any{
		"items": []map[string]any{
			{"metadata": map[string]any{"name": "pod-a", "namespace": "team-a"}, "status": map[string]any{"phase": "Running"}},
		},
	}
	if err := Render(&buf, "table", nsPayload); err != nil {
		t.Fatalf("Render namespaced table: %v", err)
	}
	if !strings.Contains(buf.String(), "NAMESPACE") || !strings.Contains(buf.String(), "pod-a") {
		t.Fatalf("expected NAMESPACE column for k8s object, got:\n%s", buf.String())
	}
}
