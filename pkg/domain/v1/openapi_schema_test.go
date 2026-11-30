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

package v1

import "testing"

func TestDomainComponentSchemasPopulated(t *testing.T) {
	schemas := DomainComponentSchemas()
	for _, want := range []string{
		"CapabilitiesResponse",
		"WorkspaceCreateRequest",
		"WorkspaceView",
		"InstanceTypeView",
		"VolumeCreateRequest",
		"VolumeView",
		"FileSessionResponse",
		"DevBoxCreateRequest",
		"DevBoxView",
		"ImageBuildCreateRequest",
		"ModelView",
		"TrainTaskCreateRequest",
		"InferenceCreateRequest",
		"UsageQueryResponse",
		"DiagnoseResponse",
	} {
		raw, ok := schemas[want].(map[string]any)
		if !ok {
			t.Fatalf("missing schema %q", want)
		}
		props, _ := raw["properties"].(map[string]any)
		if len(props) == 0 {
			t.Fatalf("schema %q has no properties", want)
		}
	}

	devboxReq := schemas["DevBoxCreateRequest"].(map[string]any)
	reqFields, _ := devboxReq["required"].([]string)
	if len(reqFields) < 2 || reqFields[0] != "name" || reqFields[1] != "image" {
		t.Fatalf("unexpected required fields on DevBoxCreateRequest: %v", reqFields)
	}
	devboxProps, _ := devboxReq["properties"].(map[string]any)
	for _, removed := range []string{"rootDiskSize", "rootDiskStorageClass", "persistWorkspace", "preemptible", "modelMounts"} {
		if _, ok := devboxProps[removed]; ok {
			t.Fatalf("DevBoxCreateRequest must not expose removed field %q", removed)
		}
	}
	if _, ok := devboxProps["rootDisk"]; !ok {
		t.Fatal("DevBoxCreateRequest must expose the nested rootDisk spec")
	}
	viewProps, _ := schemas["DevBoxView"].(map[string]any)["properties"].(map[string]any)
	if _, ok := viewProps["rootDiskPVC"]; ok {
		t.Fatal("DevBoxView must not flatten rootDiskPVC")
	}
	if _, ok := viewProps["rootDisk"]; !ok {
		t.Fatal("DevBoxView must expose the nested rootDisk view")
	}
}
