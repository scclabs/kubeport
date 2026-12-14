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
		"PlatformDefaults",
		"ConditionView",
		"InstanceTypeView",
		"StorageClassView",
		"StorageClassListResponse",
		"FileSessionRequest",
		"FileSessionResponse",
		"UsageQueryResponse",
		"DiagnoseResponse",
		"PublicImageListResponse",
		"ImageQuotaResponse",
		"ImageRepositoryListResponse",
		"ImageArtifactListResponse",
		"ImageRobotListResponse",
		"ImageRobotCreateRequest",
		"ImageRobotCreateResponse",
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

	// Business workload CRUD DTOs are intentionally removed; native CRDs via
	// /v1/k8s/... are the sole contract.
	for _, removed := range []string{
		"WorkspaceCreateRequest",
		"WorkspaceView",
		"VolumeCreateRequest",
		"VolumeView",
		"DevBoxCreateRequest",
		"DevBoxView",
		"ImageBuildCreateRequest",
		"ModelRegisterRequest",
		"TrainTaskCreateRequest",
		"InferenceCreateRequest",
	} {
		if _, ok := schemas[removed]; ok {
			t.Errorf("removed business DTO schema %q must not be exported", removed)
		}
	}
}

func TestFieldDescriptionsResolve(t *testing.T) {
	schemas := DomainComponentSchemas()
	cases := []struct{ schema, field, want string }{
		{"InstanceTypeView", "schedulableCount", "Real-time number of slots that can start now."},
		{"StorageClassView", "allowVolumeExpansion", "Whether online volume expansion is supported by the backing CSI driver."},
		{"FileSessionResponse", "accessToken", "Short-lived Ed25519 STS JWT for WebDAV."},
		{"UsageQueryResponse", "groupBy", "Bucket dimension: workload, kind, or instanceType."},
		{"DiagnoseResponse", "pods", "Owned pods and container state."},
	}
	for _, tc := range cases {
		schema, ok := schemas[tc.schema].(map[string]any)
		if !ok {
			t.Fatalf("missing schema %q", tc.schema)
		}
		props, _ := schema["properties"].(map[string]any)
		prop, ok := props[tc.field].(map[string]any)
		if !ok {
			t.Fatalf("%s.%s missing", tc.schema, tc.field)
		}
		if got, _ := prop["description"].(string); got != tc.want {
			t.Errorf("%s.%s description = %q, want %q", tc.schema, tc.field, got, tc.want)
		}
	}
}
