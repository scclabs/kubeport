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
	"errors"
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
	}, &domainv1.PlatformDefaults{SharedStorageClass: "shared-vast-cs"}, nil, "alice")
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

func testPVC(name string, modes []string, labels, annotations map[string]any) unstructured.Unstructured {
	meta := map[string]any{"name": name, "namespace": "team-a"}
	if labels != nil {
		meta["labels"] = labels
	}
	if annotations != nil {
		meta["annotations"] = annotations
	}
	spec := map[string]any{}
	if modes != nil {
		modesAny := make([]any, 0, len(modes))
		for _, m := range modes {
			modesAny = append(modesAny, m)
		}
		spec["accessModes"] = modesAny
	}
	return unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "PersistentVolumeClaim",
		"metadata":   meta,
		"spec":       spec,
	}}
}

func TestCompileVolumeRWODefaultNotExposed(t *testing.T) {
	pvc, err := CompileVolumePVC("team-a", &domainv1.VolumeCreateRequest{
		Name: "datasets",
		Size: "20Gi",
	}, &domainv1.PlatformDefaults{StorageClass: "block-nvme"}, nil, "alice")
	if err != nil {
		t.Fatal(err)
	}
	lbls := pvc.GetLabels()
	if lbls[wellknown.LabelDefaultFileServerExpose] != "false" || lbls[wellknown.LabelFileServerIgnore] != "true" {
		t.Fatalf("RWO volume should not be exposed: %v", lbls)
	}
	modes, _, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
	if len(modes) != 1 || modes[0] != "ReadWriteOnce" {
		t.Fatalf("accessModes = %v, want ReadWriteOnce", modes)
	}
	if pvc.GetAnnotations()[wellknown.AnnotationDisplayName] != "" {
		t.Fatalf("unexpected display name annotation: %v", pvc.GetAnnotations())
	}

	expose := true
	_, err = CompileVolumePVC("team-a", &domainv1.VolumeCreateRequest{
		Name: "datasets", Size: "20Gi", ExposeInFileServer: &expose,
	}, &domainv1.PlatformDefaults{StorageClass: "block-nvme"}, nil, "alice")
	var sve *StorageValidationError
	if !errors.As(err, &sve) || sve.Code != "VOLUME_RWO_NOT_SHAREABLE" || !sve.Conflict {
		t.Fatalf("expected RWO exposure conflict, got %v", err)
	}
}

func TestDeriveManagedFileServerSkipsRWOPVCs(t *testing.T) {
	pvcs := []unstructured.Unstructured{
		testPVC("shared-a", []string{"ReadWriteMany"}, nil, nil),
		testPVC("block-b", []string{"ReadWriteOnce"}, nil, nil),
		testPVC("legacy-no-modes", nil, nil, nil),
	}
	fs := DeriveManagedFileServer("team-a", pvcs, "External", "")
	mounts, _, _ := unstructured.NestedSlice(fs.Object, "spec", "volumeMounts")
	names := make([]string, 0, len(mounts))
	for _, m := range mounts {
		names = append(names, m.(map[string]any)["claimName"].(string))
	}
	if len(names) != 2 || names[0] != "legacy-no-modes" || names[1] != "shared-a" {
		t.Fatalf("mounts = %v, want [legacy-no-modes shared-a]", names)
	}
}

func TestProjectVolumeViewResizingAndMetadata(t *testing.T) {
	pvc := testPVC("datasets", []string{"ReadWriteMany"}, map[string]any{
		wellknown.LabelDefaultFileServerExpose: "true",
	}, map[string]any{
		wellknown.AnnotationDisplayName: "Training data",
		wellknown.AnnotationDescription: "Shared dataset",
	})
	if err := unstructured.SetNestedField(pvc.Object, "100Gi", "spec", "resources", "requests", "storage"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(pvc.Object, "50Gi", "status", "capacity", "storage"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedField(pvc.Object, "Pending", "status", "phase"); err != nil {
		t.Fatal(err)
	}
	if err := unstructured.SetNestedSlice(pvc.Object, []any{
		map[string]any{"type": "FileSystemResizePending", "status": "True", "reason": "Waiting", "message": "restart pods"},
	}, "status", "conditions"); err != nil {
		t.Fatal(err)
	}
	view := ProjectVolumeView(&pvc, []string{"devbox/box-1"}, []string{"modelcache/mc"})
	if !view.Resizing || view.RequestedSize != "100Gi" || view.Capacity != "50Gi" || view.Size != "100Gi" {
		t.Fatalf("unexpected size view: %+v", view)
	}
	if view.DisplayName != "Training data" || view.Description != "Shared dataset" {
		t.Fatalf("metadata not projected: %+v", view)
	}
	if len(view.Conditions) != 1 || view.Conditions[0].Type != "FileSystemResizePending" {
		t.Fatalf("conditions = %+v", view.Conditions)
	}
	if len(view.MountedBy) != 1 || len(view.ReferencedBy) != 1 {
		t.Fatalf("mount/reference lists = %v / %v", view.MountedBy, view.ReferencedBy)
	}
}

func TestFindVolumeReferencesIncludesStoppedAndArtifacts(t *testing.T) {
	stopped := []unstructured.Unstructured{{Object: map[string]any{
		"metadata": map[string]any{"name": "box-stopped"},
		"spec": map[string]any{
			"desiredState": "Stopped",
			"volumes":      []any{map[string]any{"persistentVolumeClaim": map[string]any{"claimName": "datasets"}}},
		},
	}}}
	caches := []unstructured.Unstructured{{Object: map[string]any{
		"metadata": map[string]any{"name": "qwen-cache"},
		"spec":     map[string]any{"sharedFilesystem": map[string]any{"pvcName": "datasets"}},
	}}}
	exports := []unstructured.Unstructured{{Object: map[string]any{
		"metadata": map[string]any{"name": "ckpt-export"},
		"spec":     map[string]any{"source": map[string]any{"pvcSource": map[string]any{"claimName": "datasets"}}},
	}}}

	if consumers := FindVolumeConsumers("datasets", stopped, nil, nil, nil); len(consumers) != 0 {
		t.Fatalf("stopped devbox must not be an active consumer: %v", consumers)
	}
	refs := FindVolumeReferences("datasets", stopped, nil, nil, nil, caches, exports)
	want := []string{"devbox/box-stopped", "modelcache/qwen-cache", "modelexport/ckpt-export"}
	if len(refs) != len(want) {
		t.Fatalf("references = %v, want %v", refs, want)
	}
	for i := range want {
		if refs[i] != want[i] {
			t.Fatalf("references = %v, want %v", refs, want)
		}
	}
}
