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
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

const (
	accessModeRWO = "ReadWriteOnce"
	accessModeRWX = "ReadWriteMany"
	accessModeROX = "ReadOnlyMany"
)

// StorageValidationError is a deterministic request-validation failure that
// handlers map onto 400 (Conflict=false) or 409 (Conflict=true).
type StorageValidationError struct {
	Code     string
	Message  string
	Hint     string
	Conflict bool
}

func (e *StorageValidationError) Error() string { return e.Message }

// ParsedStorageClass is the safe, typed projection of one storage.k8s.io/v1
// StorageClass. CSI parameters are deliberately not carried.
type ParsedStorageClass struct {
	Name                 string
	Provisioner          string
	AllowVolumeExpansion bool
	VolumeBindingMode    string
	ReclaimPolicy        string
	DefaultClass         bool
}

// ParseStorageClass extracts catalog metadata from a StorageClass object.
func ParseStorageClass(u *unstructured.Unstructured) ParsedStorageClass {
	if u == nil {
		return ParsedStorageClass{}
	}
	prov, _, _ := unstructured.NestedString(u.Object, "provisioner")
	expand, _, _ := unstructured.NestedBool(u.Object, "allowVolumeExpansion")
	binding, _, _ := unstructured.NestedString(u.Object, "volumeBindingMode")
	reclaim, _, _ := unstructured.NestedString(u.Object, "reclaimPolicy")
	ann := u.GetAnnotations()
	return ParsedStorageClass{
		Name:                 u.GetName(),
		Provisioner:          prov,
		AllowVolumeExpansion: expand,
		VolumeBindingMode:    firstNonEmptyString(binding, "Immediate"),
		ReclaimPolicy:        firstNonEmptyString(reclaim, "Delete"),
		DefaultClass: ann["storageclass.kubernetes.io/is-default-class"] == "true" ||
			ann["storageclass.beta.kubernetes.io/is-default-class"] == "true",
	}
}

// InferStorageClassAccessModes derives safe PVC access modes from the CSI
// provisioner. The coarse heuristic only distinguishes shared filesystems from
// block devices; operators can override it in Helm values.
func InferStorageClassAccessModes(provisioner string) []string {
	p := strings.ToLower(provisioner)
	for _, marker := range []string{
		"cephfs", "nfs", "juicefs", "lustre", "efs", "azurefile", "vast", "weka", "gpfs", "fuse", "smb", "cifs",
	} {
		if strings.Contains(p, marker) {
			return []string{accessModeRWX, accessModeROX}
		}
	}
	return []string{accessModeRWO}
}

// BuildStorageClassCatalog projects raw StorageClass objects into the public
// catalog. An empty class list exposes every discovered StorageClass; a
// non-empty list is an allowlist that may also override display name and
// access modes. The names in defaultBlock/defaultShared mark the defaults.
func BuildStorageClassCatalog(
	raw []unstructured.Unstructured,
	cfg *domainv1.StorageCatalogConfig,
	defaultBlock, defaultShared string,
) []domainv1.StorageClassView {
	byName := make(map[string]ParsedStorageClass, len(raw))
	for i := range raw {
		p := ParseStorageClass(&raw[i])
		if p.Name != "" {
			byName[p.Name] = p
		}
	}

	defaultName := strings.TrimSpace(defaultBlock)
	if defaultName == "" {
		names := make([]string, 0, len(byName))
		for name := range byName {
			names = append(names, name)
		}
		sort.Strings(names)
		for _, name := range names {
			if byName[name].DefaultClass {
				defaultName = name
				break
			}
		}
	}

	if cfg != nil && len(cfg.Classes) > 0 {
		out := make([]domainv1.StorageClassView, 0, len(cfg.Classes))
		for i := range cfg.Classes {
			opt := &cfg.Classes[i]
			name := strings.TrimSpace(opt.Name)
			p, ok := byName[name]
			if name == "" || !ok {
				continue
			}
			modes := opt.AccessModes
			if len(modes) == 0 {
				modes = InferStorageClassAccessModes(p.Provisioner)
			}
			out = append(out, buildStorageClassView(&p, strings.TrimSpace(opt.DisplayName), modes, defaultName, defaultShared))
		}
		return out
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]domainv1.StorageClassView, 0, len(names))
	for _, name := range names {
		p := byName[name]
		out = append(out, buildStorageClassView(&p, "", InferStorageClassAccessModes(p.Provisioner), defaultName, defaultShared))
	}
	return out
}

func buildStorageClassView(
	p *ParsedStorageClass,
	displayName string,
	modes []string,
	defaultBlock, defaultShared string,
) domainv1.StorageClassView {
	modes = dedupe(modes)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = p.Name
	}
	defaultMode := ""
	if len(modes) > 0 {
		defaultMode = modes[0]
	}
	return domainv1.StorageClassView{
		Name:                 p.Name,
		DisplayName:          displayName,
		SupportedAccessModes: modes,
		DefaultAccessMode:    defaultMode,
		AllowVolumeExpansion: p.AllowVolumeExpansion,
		VolumeBindingMode:    p.VolumeBindingMode,
		ReclaimPolicy:        p.ReclaimPolicy,
		IsDefault:            p.Name == defaultBlock,
		IsDefaultShared:      p.Name == defaultShared,
	}
}

// FilterStorageClassesForNamespace intersects the catalog with a Workspace's
// spec.storagePools allowlist when one is configured.
func FilterStorageClassesForNamespace(
	ns string,
	workspaces []unstructured.Unstructured,
	classes []domainv1.StorageClassView,
) []domainv1.StorageClassView {
	var allowed []string
	for i := range workspaces {
		ws := &workspaces[i]
		statusNS, _, _ := unstructured.NestedString(ws.Object, "status", "namespace")
		specNS, _, _ := unstructured.NestedString(ws.Object, "spec", "namespace")
		if statusNS == ns || specNS == ns || ws.GetName() == ns {
			allowed, _, _ = unstructured.NestedStringSlice(ws.Object, "spec", "storagePools")
			break
		}
	}
	if len(allowed) == 0 {
		return classes
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		allowedSet[strings.TrimSpace(name)] = true
	}
	out := make([]domainv1.StorageClassView, 0, len(classes))
	for i := range classes {
		if allowedSet[classes[i].Name] {
			out = append(out, classes[i])
		}
	}
	return out
}

// FindStorageClass returns the catalog entry named name.
func FindStorageClass(classes []domainv1.StorageClassView, name string) (domainv1.StorageClassView, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return domainv1.StorageClassView{}, false
	}
	for i := range classes {
		if classes[i].Name == name {
			return classes[i], true
		}
	}
	return domainv1.StorageClassView{}, false
}

// StorageClassSupportsMode reports whether the catalog entry can provision
// the given access mode.
func StorageClassSupportsMode(class *domainv1.StorageClassView, mode string) bool {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return true
	}
	return slices.Contains(class.SupportedAccessModes, mode)
}

// FirstStorageClassSupporting returns the first catalog entry that can
// provision mode.
func FirstStorageClassSupporting(classes []domainv1.StorageClassView, mode string) (domainv1.StorageClassView, bool) {
	for i := range classes {
		if StorageClassSupportsMode(&classes[i], mode) {
			return classes[i], true
		}
	}
	return domainv1.StorageClassView{}, false
}

// ValidateDevBoxRootDisk verifies that the selected root disk class exists and
// can provision a ReadWriteOnce block device.
func ValidateDevBoxRootDisk(req *domainv1.DevBoxCreateRequest, defaults *domainv1.PlatformDefaults, classes []domainv1.StorageClassView) error {
	if req == nil || len(classes) == 0 {
		return nil
	}
	sc := ""
	if req.RootDisk != nil {
		sc = strings.TrimSpace(req.RootDisk.StorageClassName)
	}
	if sc == "" && defaults != nil {
		sc = firstNonEmptyString(defaults.DevBoxRootDiskStorageClass, defaults.StorageClass)
	}
	if sc == "" {
		return nil
	}
	class, ok := FindStorageClass(classes, sc)
	if !ok {
		return &StorageValidationError{
			Code:    "STORAGE_CLASS_NOT_FOUND",
			Message: "root disk storageClass " + sc + " is not available in this cluster",
			Hint:    "list available classes with GET /v1/storageclasses or kpctl storageclass",
		}
	}
	if !StorageClassSupportsMode(&class, accessModeRWO) {
		return &StorageValidationError{
			Code:    "STORAGE_CLASS_UNUSABLE",
			Message: "StorageClass " + class.Name + " does not support ReadWriteOnce root disks",
			Hint:    "choose a block StorageClass that supports ReadWriteOnce",
		}
	}
	return nil
}

func dedupe(in []string) []string {
	out := make([]string, 0, len(in))
	seen := make(map[string]bool, len(in))
	for _, v := range in {
		v = strings.TrimSpace(v)
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
	}
	return out
}
