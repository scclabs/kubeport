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

import (
	"reflect"
	"strings"
)

// DomainComponentSchemas emits JSON Schema 2020-12 component definitions for all
// strongly typed KubePort gateway management, catalog, and troubleshooting DTOs.
func DomainComponentSchemas() map[string]any {
	types := []any{
		CapabilitiesResponse{},
		PlatformDefaults{},
		ConditionView{},
		InstanceTypeView{},
		StorageClassView{},
		StorageClassListResponse{},
		FileSessionRequest{},
		FileSessionResponse{},
		UsageQueryResponse{},
		DiagnoseResponse{},
		ImageScanSummary{},
		PublicImageView{},
		PublicImageListResponse{},
		ImageQuotaResponse{},
		ImageRepositoryView{},
		ImageRepositoryListResponse{},
		ImageArtifactView{},
		ImageArtifactListResponse{},
		ImageRobotView{},
		ImageRobotListResponse{},
		ImageRobotCreateRequest{},
		ImageRobotCreateResponse{},
	}
	out := make(map[string]any, len(types))
	seen := make(map[reflect.Type]bool, len(types))
	for _, sample := range types {
		rt := reflect.TypeOf(sample)
		collectSchema(rt, out, seen)
	}
	return out
}

func collectSchema(t reflect.Type, defs map[string]any, seen map[reflect.Type]bool) map[string]any {
	for t.Kind() == reflect.Pointer {
		t = t.Elem()
	}
	switch t.Kind() {
	case reflect.String:
		return map[string]any{"type": "string"}
	case reflect.Bool:
		return map[string]any{"type": "boolean"}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64,
		reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return map[string]any{"type": "integer"}
	case reflect.Float32, reflect.Float64:
		return map[string]any{"type": "number"}
	case reflect.Slice, reflect.Array:
		return map[string]any{
			"type":  "array",
			"items": collectSchema(t.Elem(), defs, seen),
		}
	case reflect.Map:
		if t.Elem().Kind() == reflect.Interface {
			return map[string]any{"type": "object", "additionalProperties": true}
		}
		return map[string]any{
			"type":                 "object",
			"additionalProperties": collectSchema(t.Elem(), defs, seen),
		}
	case reflect.Struct:
		name := t.Name()
		if name == "" {
			return structSchema(t, defs, seen)
		}
		if !seen[t] {
			seen[t] = true
			defs[name] = structSchema(t, defs, seen)
		}
		return map[string]any{"$ref": "#/components/schemas/" + name}
	default:
		return map[string]any{}
	}
}

func structSchema(t reflect.Type, defs map[string]any, seen map[reflect.Type]bool) map[string]any {
	props := map[string]any{}
	var required []string

	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		jsonTag := f.Tag.Get("json")
		if jsonTag == "-" {
			continue
		}
		parts := strings.Split(jsonTag, ",")
		fieldName := parts[0]
		if fieldName == "" {
			fieldName = f.Name
		}
		omitempty := false
		for _, opt := range parts[1:] {
			if opt == "omitempty" || opt == "omitzero" {
				omitempty = true
			}
		}
		if !omitempty && f.Type.Kind() != reflect.Pointer {
			required = append(required, fieldName)
		}
		prop := collectSchema(f.Type, defs, seen)
		if d := describeField(t.Name(), fieldName); d != "" {
			if _, has := prop["description"]; !has {
				prop["description"] = d
			}
		}
		if enumRaw := strings.TrimSpace(f.Tag.Get("enum")); enumRaw != "" {
			if _, isRef := prop["$ref"]; !isRef {
				prop["enum"] = strings.Split(enumRaw, ",")
			}
		}
		props[fieldName] = prop
	}

	out := map[string]any{
		"type":       "object",
		"properties": props,
	}
	if len(required) > 0 {
		out["required"] = required
	}
	return out
}

// commonFieldDescriptions documents fields whose meaning is the same across
// every DTO. Type-scoped entries in fieldDescriptions win over these.
var commonFieldDescriptions = map[string]string{
	"name":        "Resource name (DNS-1123 label, unique within the namespace).",
	"namespace":   "Target Kubernetes namespace.",
	"displayName": "Human-friendly display name.",
	"phase":       "Observed lifecycle phase.",
	"reason":      "Machine-readable status reason.",
	"message":     "Human-readable status detail.",
	"conditions":  "Kubernetes-style status conditions.",
}

// fieldDescriptions maps "Type.Field" to a precise field description.
var fieldDescriptions = map[string]string{
	"CapabilitiesResponse.cluster":  "Logical cluster name served by this gateway.",
	"CapabilitiesResponse.modules":  "Installed operator subcharts discovered via CRDs or ConfigMaps.",
	"CapabilitiesResponse.features": "Gateway management and troubleshooting capabilities active on this cluster.",
	"CapabilitiesResponse.defaults": "Discovered platform defaults from kubeport-system ConfigMaps.",

	"InstanceTypeView.cpu":              "CPU request per replica.",
	"InstanceTypeView.memory":           "Memory request per replica.",
	"InstanceTypeView.gpus":             "GPUs per replica.",
	"InstanceTypeView.gpuModel":         "GPU model name.",
	"InstanceTypeView.rdma":             "Whether the flavor provides RDMA networking.",
	"InstanceTypeView.schedulableCount": "Real-time number of slots that can start now.",

	"StorageClassView.supportedAccessModes": "Access modes this class can provision; ReadWriteMany marks shared filesystems.",
	"StorageClassView.defaultAccessMode":    "Access mode applied when a volume omits accessMode.",
	"StorageClassView.isDefault":            "Default class for block volumes.",
	"StorageClassView.isDefaultShared":      "Default class for shared FileServer volumes.",
	"StorageClassView.allowVolumeExpansion": "Whether online volume expansion is supported by the backing CSI driver.",

	"FileSessionRequest.scope":        "Granted FileServer scope.",
	"FileSessionRequest.ttlSeconds":   "Requested session lifetime in seconds.",
	"FileSessionResponse.url":         "FileServer WebDAV endpoint.",
	"FileSessionResponse.accessToken": "Short-lived Ed25519 STS JWT for WebDAV.",
	"FileSessionResponse.mounts":      "Volumes exposed at this endpoint.",

	"UsageQueryResponse.groupBy":          "Bucket dimension: workload, kind, or instanceType.",
	"UsageQueryResponse.totals":           "Aggregated metrics over the window.",
	"UsageBucket.metrics":                 "Metrics for this bucket.",
	"DiagnoseResponse.queue":              "Kueue admission diagnosis.",
	"DiagnoseResponse.pods":               "Owned pods and container state.",
	"DiagnoseResponse.events":             "Recent Warning events on the workload tree.",
	"DiagnoseResponse.hints":              "Suggested remediation steps.",
	"PodDiagnosis.containers":             "Container-level state and crash logs.",
	"ContainerDiagnosis.previousCrashLog": "Tail of the previous container instance's logs.",

	"ImageQuotaResponse.project":                  "Target Harbor project name backing this namespace.",
	"ImageQuotaResponse.storageHard":              "Storage quota limit in bytes (-1 means unlimited).",
	"ImageQuotaResponse.storageUsed":              "Current storage consumption in bytes.",
	"ImageRobotCreateRequest.name":                "Token name suffix (lowercase [a-z0-9._-], automatically prefixed with kp-).",
	"ImageRobotCreateRequest.access":              "Repository access level on this single project: read (pull) or write (pull+push).",
	"ImageRobotCreateRequest.durationDays":        "Token lifetime in days (bounded by gateway max duration).",
	"ImageRobotCreateResponse.secret":             "One-time Harbor robot secret; never returned again after creation.",
	"ImageRobotCreateResponse.ociPrefix":          "Full OCI repository prefix for docker tag/push (e.g. harbor.example.com/team-a).",
	"ImageRobotCreateResponse.dockerLoginCommand": "Ready-to-run docker login command using the minted robot account.",
}

// describeField returns the description for a struct field, preferring the
// type-scoped entry and falling back to the shared one.
func describeField(typeName, fieldName string) string {
	if d, ok := fieldDescriptions[typeName+"."+fieldName]; ok {
		return d
	}
	return commonFieldDescriptions[fieldName]
}
