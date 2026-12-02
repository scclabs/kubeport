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

package k8sproxy

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSanitizeJSONBodySingleAndList(t *testing.T) {
	raw := `{
		"apiVersion": "devbox.scclabs.dev/v1alpha1",
		"kind": "DevBoxList",
		"metadata": {"resourceVersion": "42", "selfLink": "/apis/devbox"},
		"items": [
			{
				"apiVersion": "devbox.scclabs.dev/v1alpha1",
				"kind": "DevBox",
				"metadata": {
					"name": "box1",
					"namespace": "team-a",
					"uid": "uid-1",
					"resourceVersion": "42",
					"generation": 3,
					"creationTimestamp": "2026-12-01T00:00:00Z",
					"managedFields": [{"manager": "kubectl", "operation": "Update"}],
					"selfLink": "/apis/devbox/box1",
					"clusterName": "old",
					"finalizers": ["devbox.scclabs.dev/cleanup"],
					"ownerReferences": [{"kind": "Workspace", "name": "team-a"}],
					"deletionGracePeriodSeconds": 30,
					"annotations": {
						"kubectl.kubernetes.io/last-applied-configuration": "{\"big\":true}",
						"kubeport.scclabs.dev/created-by": "alice@tenant"
					}
				},
				"spec": {"image": "ubuntu:24.04", "bigInt": 9007199254740993},
				"status": {"phase": "Running"}
			}
		]
	}`

	cleaned := sanitizeJSONBody([]byte(raw))
	s := string(cleaned)
	for _, stripped := range []string{
		"managedFields", "selfLink", "clusterName", "finalizers",
		"ownerReferences", "deletionGracePeriodSeconds", "last-applied-configuration",
	} {
		if strings.Contains(s, stripped) {
			t.Errorf("sanitized output still contains %q: %s", stripped, s)
		}
	}
	// Preserve large int64 precision, spec/status, and essential metadata.
	for _, kept := range []string{
		`"name":"box1"`, `"namespace":"team-a"`, `"uid":"uid-1"`,
		`"resourceVersion":"42"`, `"generation":3`,
		`"kubeport.scclabs.dev/created-by":"alice@tenant"`,
		`"bigInt":9007199254740993`, `"phase":"Running"`,
	} {
		if !strings.Contains(s, kept) {
			t.Errorf("sanitized output dropped expected field %s: %s", kept, s)
		}
	}
}

func TestSanitizeDropsEmptyAnnotationsMap(t *testing.T) {
	raw := `{"kind":"DevBox","metadata":{"name":"box1","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{}"}}}`
	cleaned := sanitizeJSONBody([]byte(raw))
	var obj map[string]any
	if err := json.Unmarshal(cleaned, &obj); err != nil {
		t.Fatal(err)
	}
	meta := obj["metadata"].(map[string]any)
	if _, exists := meta["annotations"]; exists {
		t.Fatalf("empty annotations map should be omitted after stripping last-applied-configuration: %+v", meta)
	}
}

func TestFlushSanitizedWatch(t *testing.T) {
	stream := `{"type":"ADDED","object":{"kind":"DevBox","metadata":{"name":"b1","managedFields":[{"manager":"m"}],"finalizers":["f"]},"spec":{"image":"img"}}}` + "\n" +
		`{"type":"MODIFIED","object":{"kind":"DevBox","metadata":{"name":"b1","ownerReferences":[{"kind":"X"}]},"status":{"phase":"Running"}}}` + "\n"
	rec := httptest.NewRecorder()
	flushSanitizedWatch(rec, strings.NewReader(stream), true, nil)
	out := rec.Body.String()
	for _, stripped := range []string{"managedFields", "finalizers", "ownerReferences"} {
		if strings.Contains(out, stripped) {
			t.Errorf("watch output still contains %q: %s", stripped, out)
		}
	}
	if !strings.Contains(out, `"type":"ADDED"`) || !strings.Contains(out, `"phase":"Running"`) {
		t.Fatalf("watch output lost event payload: %s", out)
	}
}
