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

package mcp

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestMCPToolsCatalog(t *testing.T) {
	tools := MCPTools()
	got := make([]string, 0, len(tools))
	for _, tool := range tools {
		got = append(got, tool.Name)
	}
	want := []string{
		"kp_capabilities",
		"kp_instancetypes_list",
		"kp_volume_manage",
		"kp_volume_transfer",
		"kp_devbox_manage",
		"kp_imagebuild_manage",
		"kp_model_manage",
		"kp_traintask_manage",
		"kp_infer_manage",
		"kp_workload_diagnose",
		"kp_workload_logs_exec",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("MCPTools() = %v, want %v", got, want)
	}
}

func TestCapabilityAdaptiveFilteringAndDomainCalls(t *testing.T) {
	isAdmin := false
	var seen []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.Method+" "+r.URL.RequestURI())
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/capabilities":
			_, _ = io.WriteString(w, `{"cluster":"local","features":{"instanceTypes":true,"volumes":true,"fileSession":false,"devboxes":true,"imageBuilds":false,"models":false,"trainTasks":false,"inferences":true,"diagnose":true}}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/whoami":
			if isAdmin {
				_, _ = io.WriteString(w, `{"user":"admin","isClusterAdmin":true}`)
			} else {
				_, _ = io.WriteString(w, `{"user":"dev","namespaces":["acme"],"isClusterAdmin":false}`)
			}
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/acme/devboxes":
			_, _ = io.WriteString(w, `{"name":"box-1","namespace":"acme","instanceType":"cpu-2c7g"}`)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/namespaces/acme/inferenceservices/qwen:scale":
			_, _ = io.WriteString(w, `{"name":"qwen","desiredReplicas":3}`)
		case r.Method == http.MethodGet && r.URL.Path == "/v1/namespaces/acme/devboxes/box-1:diagnose":
			_, _ = io.WriteString(w, `{"kind":"DevBox","name":"box-1","namespace":"acme","phase":"Running"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	a := &ui.Attributes{ServerURL: srv.URL, APIKey: "kp_test", Namespace: "acme", Agent: true}

	// Tenant key omits disabled features (fileSession/imageBuilds/models/trainTasks).
	tenantTools := ResolveMCPTools(t.Context(), a)
	var names []string
	for _, tl := range tenantTools {
		names = append(names, tl.Name)
	}
	for _, forbidden := range []string{"kp_volume_transfer", "kp_imagebuild_manage", "kp_model_manage", "kp_traintask_manage"} {
		if slices.Contains(names, forbidden) {
			t.Fatalf("tenant tools should omit %s, got %v", forbidden, names)
		}
	}
	if !slices.Contains(names, "kp_devbox_manage") || !slices.Contains(names, "kp_infer_manage") {
		t.Fatalf("expected enabled domain tools, got %v", names)
	}

	// Admin key keeps the same closed domain tool set — there is no raw tool.
	isAdmin = true
	requests := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}`,
		`{"jsonrpc":"2.0","method":"notifications/initialized"}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}`,
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"kp_devbox_manage","arguments":{"action":"create","name":"box-1","image":"ubuntu:24.04","instanceType":"cpu-2c7g"}}}`,
		`{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"kp_infer_manage","arguments":{"action":"scale","name":"qwen","replicas":3}}}`,
		`{"jsonrpc":"2.0","id":5,"method":"tools/call","params":{"name":"kp_workload_diagnose","arguments":{"kind":"DevBox","name":"box-1"}}}`,
	}, "\n") + "\n"

	var out bytes.Buffer
	if err := Serve(&cobra.Command{Use: "serve"}, a, strings.NewReader(requests), &out); err != nil {
		t.Fatalf("Serve: %v", err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 5 {
		t.Fatalf("got %d responses, want 5:\n%s", len(lines), out.String())
	}
	var listResp struct {
		Result struct {
			Tools []Tool `json:"tools"`
		} `json:"result"`
	}
	if err := json.Unmarshal([]byte(lines[1]), &listResp); err != nil {
		t.Fatal(err)
	}
	for _, tl := range listResp.Result.Tools {
		if tl.Name == "kp_raw_admin" {
			t.Fatalf("kp_raw_admin must never be exposed")
		}
	}
	if !slices.Contains(seen, "POST /v1/namespaces/acme/inferenceservices/qwen:scale") {
		t.Fatalf("missing inference scale call in %v", seen)
	}
	if !strings.Contains(lines[2], `\"instanceType\":\"cpu-2c7g\"`) || !strings.Contains(lines[3], `\"desiredReplicas\":3`) {
		t.Fatalf("unexpected tool responses (evalOrder check): %v", lines[2:])
	}
}

// TestDiagnosePluralCoversEveryAdvertisedKind guards the tool schema and its
// routing table from drifting: every kind kp_workload_diagnose advertises must
// resolve to a diagnose route.
func TestDiagnosePluralCoversEveryAdvertisedKind(t *testing.T) {
	for _, kind := range []string{
		"DevBox", "TrainTask", "TrainTaskGroup", "BenchmarkSuite",
		"InferenceService", "ImageBuild", "devbox", "traintaskgroup", "benchmark",
	} {
		if _, ok := diagnosePlural(kind); !ok {
			t.Errorf("diagnosePlural(%q) is not routed; the tool schema advertises it", kind)
		}
	}
	for kind, want := range map[string]string{
		"TrainTaskGroup": "traintaskgroups",
		"BenchmarkSuite": "benchmarks",
		"benchmark":      "benchmarks",
	} {
		if got, ok := diagnosePlural(kind); !ok || got != want {
			t.Errorf("diagnosePlural(%q) = (%q, %v), want %q", kind, got, ok, want)
		}
	}
	if _, ok := diagnosePlural("Usage"); ok {
		t.Error("Usage is handled by the metering branch and must not resolve to a diagnose route")
	}
	if _, ok := diagnosePlural("Widget"); ok {
		t.Error("unknown kinds must not resolve")
	}
}
