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
// strongly typed KubePort domain request and response DTOs.
func DomainComponentSchemas() map[string]any {
	types := []any{
		CapabilitiesResponse{},
		PlatformDefaults{},
		ResourceSpec{},
		EnvVarSpec{},
		VolumeMountSpec{},
		ModelMountSpec{},
		ConditionView{},
		WorkspaceCreateRequest{},
		WorkspaceView{},
		InstanceTypeView{},
		SSHKeysUpdateRequest{},
		SSHKeysView{},
		VolumeCreateRequest{},
		VolumeExpandRequest{},
		VolumeView{},
		FileSessionRequest{},
		FileSessionResponse{},
		DevBoxCreateRequest{},
		DevBoxResizeRequest{},
		DevBoxCommitRequest{},
		DevBoxCommitView{},
		DevBoxView{},
		ImageBuildCreateRequest{},
		ImageBuildView{},
		ModelView{},
		ModelCacheRequest{},
		ModelRegisterRequest{},
		ModelExportRequest{},
		ModelExportView{},
		TrainTaskCreateRequest{},
		TrainTaskView{},
		TrainTaskGroupCreateRequest{},
		TrainTaskGroupView{},
		TrainTaskTrialView{},
		BenchmarkCreateRequest{},
		BenchmarkView{},
		InferenceCreateRequest{},
		InferenceScaleRequest{},
		InferenceRolloutRequest{},
		InferenceView{},
		UsageQueryResponse{},
		DiagnoseResponse{},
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
