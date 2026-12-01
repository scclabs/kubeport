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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// D2=B: the gateway only materializes the FileServer singleton. Claim
// discovery is the fileserver operator's job, so the spec must not carry an
// explicit mount list — an empty one is what enables auto-discovery.
func TestNewManagedFileServerHasNoExplicitMounts(t *testing.T) {
	fs := NewManagedFileServer("team-a", "", "30m")
	if fs.GetName() != wellknown.ManagedFileServerName || fs.GetNamespace() != "team-a" {
		t.Fatalf("singleton = %s/%s", fs.GetNamespace(), fs.GetName())
	}
	if fs.GetLabels()[wellknown.LabelManagedBy] != wellknown.ManagedByValue {
		t.Fatalf("managed-by label = %q", fs.GetLabels()[wellknown.LabelManagedBy])
	}
	if _, found, _ := unstructured.NestedSlice(fs.Object, "spec", "volumeMounts"); found {
		t.Fatal("spec.volumeMounts must be absent so operator auto-discovery activates")
	}
	if mode, _, _ := unstructured.NestedString(fs.Object, "spec", "authMode"); mode != "External" {
		t.Fatalf("authMode = %q, want the External default", mode)
	}
	if idle, _, _ := unstructured.NestedString(fs.Object, "spec", "idleTimeout"); idle != "30m" {
		t.Fatalf("idleTimeout = %q, want 30m", idle)
	}

	blank := NewManagedFileServer("team-a", "Token", "")
	if _, found, _ := unstructured.NestedString(blank.Object, "spec", "idleTimeout"); found {
		t.Fatal("idleTimeout must be omitted when the platform config leaves it blank")
	}
	if mode, _, _ := unstructured.NestedString(blank.Object, "spec", "authMode"); mode != "Token" {
		t.Fatalf("authMode = %q, want Token", mode)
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

func testPVC(name string, modes []string, labels map[string]any) unstructured.Unstructured {
	meta := map[string]any{"name": name, "namespace": "team-a"}
	if labels != nil {
		meta["labels"] = labels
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
	if modes, _, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes"); len(modes) != 1 || modes[0] != "ReadWriteOnce" {
		t.Fatalf("accessModes = %v, want ReadWriteOnce", modes)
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

func TestProjectVolumeView(t *testing.T) {
	pvc := testPVC("datasets", []string{"ReadWriteMany"}, map[string]any{
		wellknown.LabelDefaultFileServerExpose: "true",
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
	view := ProjectVolumeView(&pvc, []string{"devbox/box-1"})
	if view.Size != "100Gi" || view.Capacity != "50Gi" || view.Phase != "Pending" {
		t.Fatalf("unexpected size view: %+v", view)
	}
	if len(view.Conditions) != 1 || view.Conditions[0].Type != "FileSystemResizePending" {
		t.Fatalf("conditions = %+v", view.Conditions)
	}
	if len(view.MountedBy) != 1 || view.MountedBy[0] != "devbox/box-1" {
		t.Fatalf("mountedBy = %v", view.MountedBy)
	}
	if !view.ExposeInFileServer {
		t.Fatalf("exposure not projected: %+v", view)
	}
}
