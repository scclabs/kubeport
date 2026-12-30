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

package domain

import (
	"slices"
	"sort"
	"strings"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	accessModeRWO  = "ReadWriteOnce"
	accessModeRWX  = "ReadWriteMany"
	accessModeROX  = "ReadOnlyMany"
	accessModeRWOP = "ReadWriteOncePod"
)

// ParsedStorageClass is the safe, typed projection of one storage.k8s.io/v1
// StorageClass. CSI parameters are deliberately excluded.
type ParsedStorageClass struct {
	Name                 string
	Provisioner          string
	AllowVolumeExpansion bool
	VolumeBindingMode    string
	ReclaimPolicy        string
	DefaultClass         bool
	AnnotatedAccessModes []string
}

func parseAccessModesAnnotation(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(raw, ",") {
		switch strings.TrimSpace(part) {
		case accessModeRWO:
			out = append(out, accessModeRWO)
		case accessModeRWX:
			out = append(out, accessModeRWX)
		case accessModeROX:
			out = append(out, accessModeROX)
		case accessModeRWOP:
			out = append(out, accessModeRWOP)
		}
	}
	return dedupe(out)
}

// ParseStorageClass extracts catalog metadata from a StorageClass object without
// cloning its annotations map.
func ParseStorageClass(u *unstructured.Unstructured) ParsedStorageClass {
	if u == nil {
		return ParsedStorageClass{}
	}
	prov, _ := u.Object["provisioner"].(string)
	expand, _ := u.Object["allowVolumeExpansion"].(bool)
	binding, _ := u.Object["volumeBindingMode"].(string)
	reclaim, _ := u.Object["reclaimPolicy"].(string)
	isDef := metaMapValue(u, "annotations", "storageclass.kubernetes.io/is-default-class") == "true" ||
		metaMapValue(u, "annotations", "storageclass.beta.kubernetes.io/is-default-class") == "true"
	annotatedModes := parseAccessModesAnnotation(metaMapValue(u, "annotations", wellknown.AnnotationAccessModes))
	return ParsedStorageClass{
		Name:                 u.GetName(),
		Provisioner:          prov,
		AllowVolumeExpansion: expand,
		VolumeBindingMode:    firstNonEmptyString(binding, "Immediate"),
		ReclaimPolicy:        firstNonEmptyString(reclaim, "Delete"),
		DefaultClass:         isDef,
		AnnotatedAccessModes: annotatedModes,
	}
}

// InferStorageClassAccessModes derives safe PVC access modes from the CSI
// provisioner; cluster operators can override per StorageClass via the
// `kubeport.scclabs.dev/access-modes` annotation or Helm storage catalog config.
func InferStorageClassAccessModes(provisioner string) []string {
	p := strings.ToLower(strings.TrimSpace(provisioner))
	for _, blockMarker := range []string{
		"block.csi.", "rbd.csi.", "loop.csi.", "ebs.csi.", "disk.csi.",
		"pd.csi.", "cinder.csi.", "local-path", "longhorn",
	} {
		if strings.Contains(p, blockMarker) {
			return []string{accessModeRWO}
		}
	}
	for _, sharedMarker := range []string{
		"spectrumscale", "gpfs", "cephfs", "nfs", "juicefs", "lustre",
		"efs", "azurefile", "vast", "weka", "fuse", "smb", "cifs",
		"gluster", "beegfs", "fsx", "filestore",
	} {
		if strings.Contains(p, sharedMarker) {
			return []string{accessModeRWX, accessModeRWO, accessModeROX}
		}
	}
	return []string{accessModeRWO}
}

func resolveStorageClassAccessModes(p *ParsedStorageClass, configured []string) []string {
	if len(configured) > 0 {
		return configured
	}
	if len(p.AnnotatedAccessModes) > 0 {
		return p.AnnotatedAccessModes
	}
	return InferStorageClassAccessModes(p.Provisioner)
}

// BuildStorageClassCatalog projects raw StorageClass objects into the public catalog.
func BuildStorageClassCatalog(
	raw []unstructured.Unstructured,
	cfg *StorageCatalogConfig,
	defaultBlock, defaultShared string,
) []StorageClassView {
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
		out := make([]StorageClassView, 0, len(cfg.Classes))
		for i := range cfg.Classes {
			opt := &cfg.Classes[i]
			name := strings.TrimSpace(opt.Name)
			p, ok := byName[name]
			if name == "" || !ok {
				continue
			}
			modes := resolveStorageClassAccessModes(&p, opt.AccessModes)
			out = append(out, buildStorageClassView(&p, strings.TrimSpace(opt.DisplayName), modes, defaultName, defaultShared))
		}
		return out
	}

	names := make([]string, 0, len(byName))
	for name := range byName {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]StorageClassView, 0, len(names))
	for _, name := range names {
		p := byName[name]
		out = append(out, buildStorageClassView(&p, "", resolveStorageClassAccessModes(&p, nil), defaultName, defaultShared))
	}
	return out
}

func buildStorageClassView(
	p *ParsedStorageClass,
	displayName string,
	modes []string,
	defaultBlock, defaultShared string,
) StorageClassView {
	modes = dedupe(modes)
	displayName = strings.TrimSpace(displayName)
	if displayName == "" {
		displayName = p.Name
	}
	defaultMode := ""
	if len(modes) > 0 {
		defaultMode = modes[0]
	}
	return StorageClassView{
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

// FilterStorageClassesByAllowedPools filters classes against an explicit
// Workspace storagePools allowlist without scanning Workspace CRs.
func FilterStorageClassesByAllowedPools(allowed []string, classes []StorageClassView) []StorageClassView {
	if len(allowed) == 0 {
		return classes
	}
	allowedSet := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		allowedSet[strings.TrimSpace(name)] = true
	}
	out := make([]StorageClassView, 0, len(classes))
	for i := range classes {
		if allowedSet[classes[i].Name] {
			out = append(out, classes[i])
		}
	}
	return out
}

// FilterStorageClassesForNamespace intersects the catalog with a Workspace's
// spec.storagePools allowlist when one is configured.
func FilterStorageClassesForNamespace(
	ns string,
	workspaces []unstructured.Unstructured,
	classes []StorageClassView,
) []StorageClassView {
	var allowed []string
	if ws := WorkspaceForNamespace(ns, workspaces); ws != nil {
		allowed, _, _ = unstructured.NestedStringSlice(ws.Object, "spec", "storagePools")
	}
	return FilterStorageClassesByAllowedPools(allowed, classes)
}

// FindStorageClass returns the catalog entry named name.
func FindStorageClass(classes []StorageClassView, name string) (StorageClassView, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		return StorageClassView{}, false
	}
	for i := range classes {
		if classes[i].Name == name {
			return classes[i], true
		}
	}
	return StorageClassView{}, false
}

// StorageClassSupportsMode reports whether class can provision mode.
func StorageClassSupportsMode(class *StorageClassView, mode string) bool {
	mode = strings.TrimSpace(mode)
	if mode == "" {
		return true
	}
	return slices.Contains(class.SupportedAccessModes, mode)
}

func firstNonEmptyString(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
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
