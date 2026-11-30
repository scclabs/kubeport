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

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

func storageClassObj(name, provisioner string, annotations map[string]any) unstructured.Unstructured {
	meta := map[string]any{"name": name}
	if annotations != nil {
		meta["annotations"] = annotations
	}
	return unstructured.Unstructured{Object: map[string]any{
		"apiVersion":  "storage.k8s.io/v1",
		"kind":        "StorageClass",
		"metadata":    meta,
		"provisioner": provisioner,
	}}
}

func TestBuildStorageClassCatalogAutoDiscoversAll(t *testing.T) {
	raw := []unstructured.Unstructured{
		storageClassObj("ceph-fs", "cephfs.csi.ceph.com", nil),
		storageClassObj("block-nvme", "rbd.csi.ceph.com", map[string]any{
			"storageclass.kubernetes.io/is-default-class": "true",
		}),
	}
	catalog := BuildStorageClassCatalog(raw, nil, "", "")
	if len(catalog) != 2 || catalog[0].Name != "block-nvme" || catalog[1].Name != "ceph-fs" {
		t.Fatalf("catalog = %+v, want sorted [block-nvme ceph-fs]", catalog)
	}
	block, _ := FindStorageClass(catalog, "block-nvme")
	if block.DisplayName != "block-nvme" || block.DefaultAccessMode != "ReadWriteOnce" || !block.IsDefault {
		t.Fatalf("block class = %+v", block)
	}
	shared, _ := FindStorageClass(catalog, "ceph-fs")
	if shared.DefaultAccessMode != "ReadWriteMany" || !StorageClassSupportsMode(&shared, "ReadOnlyMany") {
		t.Fatalf("ceph-fs modes = %v", shared.SupportedAccessModes)
	}
	if shared.IsDefault || shared.IsDefaultShared {
		t.Fatalf("ceph-fs should not be a default without configuration: %+v", shared)
	}
}

func TestBuildStorageClassCatalogAllowlistOverrides(t *testing.T) {
	raw := []unstructured.Unstructured{
		storageClassObj("ceph-fs", "cephfs.csi.ceph.com", nil),
		storageClassObj("block-nvme", "rbd.csi.ceph.com", nil),
		storageClassObj("other", "csi.other", nil),
	}
	cfg := &domainv1.StorageCatalogConfig{
		Classes: []domainv1.StorageClassOption{
			{Name: "ceph-fs", DisplayName: "Shared Filesystem"},
			{Name: "missing-class"},
			{Name: "block-nvme", AccessModes: []string{"ReadWriteOnce"}},
		},
	}
	catalog := BuildStorageClassCatalog(raw, cfg, "block-nvme", "ceph-fs")
	if len(catalog) != 2 || catalog[0].Name != "ceph-fs" || catalog[1].Name != "block-nvme" {
		t.Fatalf("allowlist catalog = %+v, want [ceph-fs block-nvme]", catalog)
	}
	if catalog[0].DisplayName != "Shared Filesystem" || !catalog[0].IsDefaultShared {
		t.Fatalf("shared override = %+v", catalog[0])
	}
	if !catalog[1].IsDefault || catalog[1].DefaultAccessMode != "ReadWriteOnce" {
		t.Fatalf("block default = %+v", catalog[1])
	}
}

func TestCompileVolumePVCValidatesStorageClass(t *testing.T) {
	classes := []domainv1.StorageClassView{
		{Name: "ceph-fs", SupportedAccessModes: []string{"ReadWriteMany"}, DefaultAccessMode: "ReadWriteMany"},
		{Name: "block-nvme", SupportedAccessModes: []string{"ReadWriteOnce"}, DefaultAccessMode: "ReadWriteOnce"},
	}
	defaults := &domainv1.PlatformDefaults{StorageClass: "block-nvme", SharedStorageClass: "ceph-fs"}
	base := domainv1.VolumeCreateRequest{Name: "v", Size: "100Gi"}

	unknown := base
	unknown.StorageClass = "nope"
	_, err := CompileVolumePVC("team-a", &unknown, defaults, classes, "")
	assertStorageCode(t, err, "STORAGE_CLASS_NOT_FOUND", false)

	badMode := base
	badMode.StorageClass = "block-nvme"
	badMode.AccessMode = "ReadWriteMany"
	_, err = CompileVolumePVC("team-a", &badMode, defaults, classes, "")
	assertStorageCode(t, err, "STORAGE_ACCESS_MODE_UNSUPPORTED", false)

	exposed := base
	exposed.StorageClass = "block-nvme"
	exposed.AccessMode = "ReadWriteOnce"
	yes := true
	exposed.ExposeInFileServer = &yes
	_, err = CompileVolumePVC("team-a", &exposed, defaults, classes, "")
	assertStorageCode(t, err, "VOLUME_RWO_NOT_SHAREABLE", true)

	noRWX := []domainv1.StorageClassView{classes[1]}
	rwx := base
	rwx.AccessMode = "ReadWriteMany"
	_, err = CompileVolumePVC("team-a", &rwx, defaults, noRWX, "")
	assertStorageCode(t, err, "STORAGE_CLASS_RWX_UNAVAILABLE", false)

	pvc, err := CompileVolumePVC("team-a", &base, defaults, classes, "alice")
	if err != nil {
		t.Fatalf("default volume rejected: %v", err)
	}
	sc, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName")
	if sc != "ceph-fs" {
		t.Fatalf("storageClassName = %q, want shared default ceph-fs", sc)
	}
	modes, _, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
	if len(modes) != 1 || modes[0] != "ReadWriteMany" {
		t.Fatalf("accessModes = %v, want ReadWriteMany", modes)
	}
}

func TestValidateDevBoxRootDisk(t *testing.T) {
	classes := []domainv1.StorageClassView{
		{Name: "ceph-fs", SupportedAccessModes: []string{"ReadWriteMany"}, DefaultAccessMode: "ReadWriteMany"},
		{Name: "block-nvme", SupportedAccessModes: []string{"ReadWriteOnce"}, DefaultAccessMode: "ReadWriteOnce"},
	}
	req := domainv1.DevBoxCreateRequest{Name: "box", Image: "img", RootDisk: &domainv1.DevBoxRootDiskSpec{StorageClassName: "block-nvme", Size: "50Gi"}}
	if err := ValidateDevBoxRootDisk(&req, &domainv1.PlatformDefaults{DevBoxRootDiskStorageClass: "block-nvme"}, classes); err != nil {
		t.Fatalf("valid root disk rejected: %v", err)
	}
	req.RootDisk.StorageClassName = "ceph-fs"
	assertStorageCode(t, ValidateDevBoxRootDisk(&req, nil, classes), "STORAGE_CLASS_UNUSABLE", false)
	req.RootDisk.StorageClassName = "missing"
	assertStorageCode(t, ValidateDevBoxRootDisk(&req, nil, classes), "STORAGE_CLASS_NOT_FOUND", false)
	req.RootDisk.StorageClassName = ""
	if err := ValidateDevBoxRootDisk(&req, &domainv1.PlatformDefaults{DevBoxRootDiskStorageClass: "block-nvme"}, classes); err != nil {
		t.Fatalf("default root disk rejected: %v", err)
	}
}

func TestFilterStorageClassesForNamespace(t *testing.T) {
	classes := []domainv1.StorageClassView{{Name: "ceph-fs"}, {Name: "block-nvme"}}
	workspaces := []unstructured.Unstructured{{Object: map[string]any{
		"metadata": map[string]any{"name": "team-a"},
		"spec":     map[string]any{"namespace": "team-a", "storagePools": []any{"ceph-fs"}},
	}}}
	filtered := FilterStorageClassesForNamespace("team-a", workspaces, classes)
	if len(filtered) != 1 || filtered[0].Name != "ceph-fs" {
		t.Fatalf("filtered = %+v, want only ceph-fs", filtered)
	}
	all := FilterStorageClassesForNamespace("team-b", workspaces, classes)
	if len(all) != 2 {
		t.Fatalf("unrelated namespace should see all classes, got %+v", all)
	}
}

func assertStorageCode(t *testing.T, err error, code string, conflict bool) {
	t.Helper()
	var sve *StorageValidationError
	if !errors.As(err, &sve) {
		t.Fatalf("expected StorageValidationError %s, got %v", code, err)
	}
	if sve.Code != code {
		t.Fatalf("error code = %q, want %q (%v)", sve.Code, code, err)
	}
	if sve.Conflict != conflict {
		t.Fatalf("conflict = %v, want %v", sve.Conflict, conflict)
	}
}
