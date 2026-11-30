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
	"github.com/scclabs/kubeport/pkg/wellknown"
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

func TestBuildStorageClassCatalogAutoWithPolicyAndAnnotations(t *testing.T) {
	raw := []unstructured.Unstructured{
		storageClassObj("ceph-fs", "cephfs.csi.ceph.com", nil),
		storageClassObj("block-nvme", "rbd.csi.ceph.com", map[string]any{
			"storageclass.kubernetes.io/is-default-class": "true",
			wellknown.AnnotationStorageClassDisplayName:   "NVMe Block",
			wellknown.AnnotationStorageClassAccessModes:   "ReadWriteOnce",
			wellknown.AnnotationStorageClassUsableFor:     "data,rootdisk",
			wellknown.AnnotationStorageClassTier:          "block-nvme",
		}),
		storageClassObj("csi-internal", "csi.internal", nil),
		storageClassObj("disabled-class", "csi.internal", map[string]any{
			wellknown.AnnotationStorageClassEnabled: "false",
		}),
	}
	cfg := &domainv1.StorageCatalogConfig{
		Mode:    "auto",
		Exclude: []string{"*-internal"},
		Classes: []domainv1.StorageClassPolicy{{
			Name:          "ceph-fs",
			DisplayName:   "Shared Filesystem",
			Description:   "RWX shared data",
			MinSize:       "1Gi",
			MaxSize:       "10Ti",
			DefaultShared: true,
		}},
	}
	catalog := BuildStorageClassCatalog(raw, cfg, "block-nvme", "")
	if len(catalog) != 2 {
		t.Fatalf("catalog size = %d, want 2: %+v", len(catalog), catalog)
	}
	shared, ok := FindStorageClass(catalog, "ceph-fs")
	if !ok {
		t.Fatal("ceph-fs missing from catalog")
	}
	if shared.DefaultAccessMode != "ReadWriteMany" || !StorageClassSupportsMode(&shared, "ReadWriteMany") {
		t.Fatalf("ceph-fs access modes = %v, want ReadWriteMany", shared.SupportedAccessModes)
	}
	if shared.DisplayName != "Shared Filesystem" || shared.MinSize != "1Gi" || shared.MaxSize != "10Ti" {
		t.Fatalf("policy overlay not applied: %+v", shared)
	}
	if !shared.IsDefaultShared || shared.IsDefaultBlock {
		t.Fatalf("ceph-fs defaults = shared:%v block:%v", shared.IsDefaultShared, shared.IsDefaultBlock)
	}
	if shared.Tier != "shared-fs" {
		t.Fatalf("ceph-fs tier = %q, want shared-fs", shared.Tier)
	}

	block, ok := FindStorageClass(catalog, "block-nvme")
	if !ok {
		t.Fatal("block-nvme missing from catalog")
	}
	if block.DefaultAccessMode != "ReadWriteOnce" || !StorageClassSupportsMode(&block, "ReadWriteOnce") {
		t.Fatalf("block-nvme access modes = %v", block.SupportedAccessModes)
	}
	if block.DisplayName != "NVMe Block" || block.Tier != "block-nvme" {
		t.Fatalf("annotation overlay not applied: %+v", block)
	}
	if !block.IsDefaultBlock {
		t.Fatal("block-nvme should be the default block class")
	}
	if !containsFold(block.UsableFor, "rootdisk") {
		t.Fatalf("block-nvme usableFor = %v, want rootdisk", block.UsableFor)
	}
}

func TestBuildStorageClassCatalogAllowlist(t *testing.T) {
	raw := []unstructured.Unstructured{
		storageClassObj("ceph-fs", "cephfs.csi.ceph.com", nil),
		storageClassObj("block-nvme", "rbd.csi.ceph.com", nil),
		storageClassObj("other", "csi.other", nil),
	}
	cfg := &domainv1.StorageCatalogConfig{
		Mode: "allowlist",
		Classes: []domainv1.StorageClassPolicy{
			{Name: "other"},         // declared but actually exists -> include
			{Name: "missing-class"}, // declared but absent -> skip
			{Name: "ceph-fs"},       // included
			{Name: "block-nvme", DefaultBlock: true},
		},
	}
	catalog := BuildStorageClassCatalog(raw, cfg, "", "")
	names := make([]string, 0, len(catalog))
	for _, c := range catalog {
		names = append(names, c.Name)
	}
	if len(catalog) != 3 || names[0] != "other" || names[1] != "ceph-fs" || names[2] != "block-nvme" {
		t.Fatalf("allowlist catalog = %v, want [other ceph-fs block-nvme]", names)
	}
	if !catalog[2].IsDefaultBlock {
		t.Fatalf("block-nvme should be default block: %+v", catalog[2])
	}
}

func TestValidateVolumeRequest(t *testing.T) {
	classes := []domainv1.StorageClassView{
		{
			Name:                 "ceph-fs",
			SupportedAccessModes: []string{"ReadWriteMany", "ReadOnlyMany"},
			DefaultAccessMode:    "ReadWriteMany",
			UsableFor:            []string{"data", "modelcache"},
			MinSize:              "1Gi",
			MaxSize:              "10Ti",
			AllowVolumeExpansion: true,
		},
		{
			Name:                 "block-nvme",
			SupportedAccessModes: []string{"ReadWriteOnce"},
			DefaultAccessMode:    "ReadWriteOnce",
			UsableFor:            []string{"data", "rootdisk"},
		},
	}
	base := domainv1.VolumeCreateRequest{Name: "v", Size: "100Gi"}

	unknown := base
	unknown.StorageClass = "nope"
	assertStorageCode(t, ValidateVolumeRequest(&unknown, classes), "STORAGE_CLASS_NOT_FOUND", false)

	badMode := base
	badMode.StorageClass = "block-nvme"
	badMode.AccessMode = "ReadWriteMany"
	assertStorageCode(t, ValidateVolumeRequest(&badMode, classes), "STORAGE_ACCESS_MODE_UNSUPPORTED", false)

	exposed := base
	exposed.StorageClass = "block-nvme"
	yes := true
	exposed.ExposeInFileServer = &yes
	assertStorageCode(t, ValidateVolumeRequest(&exposed, classes), "VOLUME_RWO_NOT_SHAREABLE", true)

	tooSmall := base
	tooSmall.StorageClass = "ceph-fs"
	tooSmall.Size = "512Mi"
	assertStorageCode(t, ValidateVolumeRequest(&tooSmall, classes), "VOLUME_SIZE_OUT_OF_RANGE", false)

	tooLarge := base
	tooLarge.StorageClass = "ceph-fs"
	tooLarge.Size = "20Ti"
	assertStorageCode(t, ValidateVolumeRequest(&tooLarge, classes), "VOLUME_SIZE_OUT_OF_RANGE", false)

	valid := base
	valid.StorageClass = "ceph-fs"
	if err := ValidateVolumeRequest(&valid, classes); err != nil {
		t.Fatalf("valid request rejected: %v", err)
	}

	noRWX := []domainv1.StorageClassView{classes[1]}
	rwx := base
	rwx.AccessMode = "ReadWriteMany"
	assertStorageCode(t, ValidateVolumeRequest(&rwx, noRWX), "STORAGE_CLASS_RWX_UNAVAILABLE", false)
}

func TestValidateDevBoxRootDisk(t *testing.T) {
	classes := []domainv1.StorageClassView{
		{Name: "ceph-fs", SupportedAccessModes: []string{"ReadWriteMany"}, DefaultAccessMode: "ReadWriteMany", UsableFor: []string{"data", "modelcache"}},
		{Name: "block-nvme", SupportedAccessModes: []string{"ReadWriteOnce"}, DefaultAccessMode: "ReadWriteOnce", UsableFor: []string{"data", "rootdisk"}},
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
	assertStorageCode(t, ValidateDevBoxRootDisk(&req, &domainv1.PlatformDefaults{StorageClass: "ceph-fs"}, classes), "STORAGE_CLASS_UNUSABLE", false)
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
