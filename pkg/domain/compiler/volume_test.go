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

package compiler

import (
	"testing"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestFindVolumeConsumersAndPVCClassification(t *testing.T) {
	devboxes := []unstructured.Unstructured{
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "box-1"},
				"spec": map[string]any{
					"desiredState": "Running",
					"volumes": []any{
						map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "datasets"}},
					},
				},
			},
		},
	}
	pods := []unstructured.Unstructured{
		{
			Object: map[string]any{
				"metadata": map[string]any{"name": "fileserver-default", "labels": map[string]any{"app.kubernetes.io/name": "fileserver"}},
				"spec": map[string]any{
					"volumes": []any{
						map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "datasets"}},
					},
				},
				"status": map[string]any{"phase": "Running"},
			},
		},
	}
	consumers := FindVolumeConsumers("datasets", devboxes, nil, nil, pods)
	if len(consumers) != 1 || consumers[0] != "devbox/box-1" {
		t.Fatalf("consumers = %v, want [devbox/box-1] (excluding fileserver pod)", consumers)
	}

	trashed := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":   "old-data",
			"labels": map[string]any{wellknown.LabelVolumeState: wellknown.VolumeStateTrashed},
		},
	}}
	if !IsTrashedPVC(trashed) {
		t.Fatal("expected Trashed PVC")
	}

	sys := &unstructured.Unstructured{Object: map[string]any{
		"metadata": map[string]any{
			"name":   "box-1-rootdisk",
			"labels": map[string]any{wellknown.LabelVolumeRole: wellknown.VolumeRoleRootDisk},
		},
	}}
	if !IsInternalOrSystemPVC(sys) {
		t.Fatal("expected internal rootdisk PVC")
	}
}
