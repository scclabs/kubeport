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
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestDeriveManagedFileServerExcludesTrashedAndRootDisk(t *testing.T) {
	now := metav1.Now()
	pvcs := []unstructured.Unstructured{
		{
			Object: map[string]any{
				"metadata": map[string]any{
					"name": "data-b", "namespace": "team-a",
					"labels": map[string]any{wellknown.LabelVolumeState: wellknown.VolumeStateActive, wellknown.LabelVolumeRole: wellknown.VolumeRoleData},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{
					"name": "data-a", "namespace": "team-a",
					"labels": map[string]any{wellknown.LabelVolumeState: wellknown.VolumeStateActive, wellknown.LabelVolumeRole: wellknown.VolumeRoleData},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{
					"name": "trashed-vol", "namespace": "team-a",
					"labels": map[string]any{wellknown.LabelVolumeState: wellknown.VolumeStateTrashed, wellknown.LabelFileServerIgnore: "true"},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{
					"name": "box-1-rootdisk", "namespace": "team-a",
					"labels": map[string]any{"app.kubernetes.io/managed-by": "devbox"},
				},
			},
		},
		{
			Object: map[string]any{
				"metadata": map[string]any{
					"name": "deleting-vol", "namespace": "team-a",
					"deletionTimestamp": now.Format(time.RFC3339),
				},
			},
		},
	}

	fs := DeriveManagedFileServer("team-a", pvcs, "External", "30m")
	mounts, ok, _ := unstructured.NestedSlice(fs.Object, "spec", "volumeMounts")
	if !ok || len(mounts) != 2 {
		t.Fatalf("expected 2 deterministic mounts, got %v", mounts)
	}
	if mounts[0].(map[string]any)["claimName"] != "data-a" || mounts[1].(map[string]any)["claimName"] != "data-b" {
		t.Fatalf("unexpected mount order: %v", mounts)
	}

	// When all volumes are trashed, volumeMounts becomes empty slice (scaling to 0).
	fsEmpty := DeriveManagedFileServer("team-a", pvcs[2:], "", "")
	emptyMounts, _, _ := unstructured.NestedSlice(fsEmpty.Object, "spec", "volumeMounts")
	if len(emptyMounts) != 0 {
		t.Fatalf("expected 0 mounts when all active volumes removed, got %v", emptyMounts)
	}
}

func TestVolumeCompileTrashRestoreAndConsumers(t *testing.T) {
	pvc, err := CompileVolumePVC("team-a", &domainv1.VolumeCreateRequest{
		Name: "datasets",
		Size: "100Gi",
	}, &domainv1.PlatformDefaults{SharedStorageClass: "shared-vast-cs"}, "alice")
	if err != nil {
		t.Fatal(err)
	}
	sc, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName")
	if sc != "shared-vast-cs" {
		t.Fatalf("storageClassName = %q, want shared-vast-cs", sc)
	}

	trashPatch := CompileVolumeTrashPatch(time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC), "24h")
	lbls := trashPatch["metadata"].(map[string]any)["labels"].(map[string]any)
	if lbls[wellknown.LabelFileServerIgnore] != "true" || lbls[wellknown.LabelVolumeState] != wellknown.VolumeStateTrashed {
		t.Fatalf("unexpected trash labels: %v", lbls)
	}
	ann := trashPatch["metadata"].(map[string]any)["annotations"].(map[string]any)
	if ann[wellknown.AnnotationExpireAt] != "2026-12-01T12:00:00Z" {
		t.Fatalf("unexpected expire-at: %v", ann[wellknown.AnnotationExpireAt])
	}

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
}
