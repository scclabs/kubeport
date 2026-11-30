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
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

const (
	// StorageClassModeAuto advertises every cluster StorageClass that is not
	// excluded and not annotated enabled=false.
	StorageClassModeAuto = "auto"
	// StorageClassModeAllowlist advertises only the classes declared in the
	// catalog config, provided they still exist in the cluster.
	StorageClassModeAllowlist = "allowlist"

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
	Annotations          map[string]string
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
		DefaultClass:         ann["storageclass.kubernetes.io/is-default-class"] == "true" || ann["storageclass.beta.kubernetes.io/is-default-class"] == "true",
		Annotations:          ann,
	}
}

// InferStorageClassAccessModes derives safe PVC access modes from the CSI
// provisioner when neither an annotation nor Helm policy declares them. The
// coarse heuristic only distinguishes shared filesystems from block devices;
// operators can always override it per class.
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
// catalog, applying (in increasing priority) provisioner inference, Helm
// policy, StorageClass annotations, and configured default names.
func BuildStorageClassCatalog(
	raw []unstructured.Unstructured,
	cfg *domainv1.StorageCatalogConfig,
	defaultBlock, defaultShared string,
) []domainv1.StorageClassView {
	mode := StorageClassModeAuto
	policies := map[string]domainv1.StorageClassPolicy{}
	var order []string
	if cfg != nil {
		if strings.EqualFold(strings.TrimSpace(cfg.Mode), StorageClassModeAllowlist) {
			mode = StorageClassModeAllowlist
		}
		for i := range cfg.Classes {
			p := &cfg.Classes[i]
			name := strings.TrimSpace(p.Name)
			if name == "" {
				continue
			}
			if _, exists := policies[name]; !exists {
				order = append(order, name)
			}
			policies[name] = *p
		}
	}

	parsedByName := make(map[string]ParsedStorageClass, len(raw))
	for i := range raw {
		p := ParseStorageClass(&raw[i])
		if p.Name != "" {
			parsedByName[p.Name] = p
		}
	}

	var out []domainv1.StorageClassView
	if mode == StorageClassModeAllowlist {
		for _, name := range order {
			p, ok := parsedByName[name]
			if !ok {
				continue
			}
			if storageClassDisabled(&p) {
				continue
			}
			policy := policies[name]
			out = append(out, buildStorageClassView(&p, &policy, defaultBlock, defaultShared))
		}
		return out
	}

	for i := range raw {
		p := ParseStorageClass(&raw[i])
		if p.Name == "" || storageClassDisabled(&p) || storageClassExcluded(p.Name, cfg) {
			continue
		}
		var policy *domainv1.StorageClassPolicy
		if v, ok := policies[p.Name]; ok {
			policy = &v
		}
		out = append(out, buildStorageClassView(&p, policy, defaultBlock, defaultShared))
	}
	return out
}

func storageClassDisabled(p *ParsedStorageClass) bool {
	raw := strings.TrimSpace(p.Annotations[wellknown.AnnotationStorageClassEnabled])
	if raw == "" {
		return false
	}
	enabled, err := strconv.ParseBool(raw)
	return err == nil && !enabled
}

func storageClassExcluded(name string, cfg *domainv1.StorageCatalogConfig) bool {
	if cfg == nil {
		return false
	}
	for _, pattern := range cfg.Exclude {
		pattern = strings.TrimSpace(pattern)
		if pattern == "" {
			continue
		}
		if pattern == name {
			return true
		}
		if matched, err := path.Match(pattern, name); err == nil && matched {
			return true
		}
	}
	return false
}

func buildStorageClassView(p *ParsedStorageClass, policy *domainv1.StorageClassPolicy, defaultBlock, defaultShared string) domainv1.StorageClassView {
	modes := []string{}
	usableFor := []string{}
	displayName := ""
	description := ""
	tier := ""
	minSize := ""
	maxSize := ""
	defaultBlockFlag := false
	defaultSharedFlag := false

	if policy != nil {
		modes = append(modes, policy.AccessModes...)
		usableFor = append(usableFor, policy.UsableFor...)
		displayName = policy.DisplayName
		description = policy.Description
		tier = policy.Tier
		minSize = policy.MinSize
		maxSize = policy.MaxSize
		defaultBlockFlag = policy.DefaultBlock
		defaultSharedFlag = policy.DefaultShared
	}

	if len(modes) == 0 {
		modes = splitCSV(p.Annotations[wellknown.AnnotationStorageClassAccessModes])
	}
	if len(modes) == 0 {
		modes = InferStorageClassAccessModes(p.Provisioner)
	}
	modes = dedupe(modes)

	if len(usableFor) == 0 {
		usableFor = splitCSV(p.Annotations[wellknown.AnnotationStorageClassUsableFor])
	}
	if len(usableFor) == 0 {
		if slices.Contains(modes, accessModeRWX) {
			usableFor = []string{"data", "modelcache"}
		} else {
			usableFor = []string{"data", "rootdisk"}
		}
	}
	usableFor = dedupe(usableFor)

	if v := strings.TrimSpace(p.Annotations[wellknown.AnnotationStorageClassDisplayName]); v != "" {
		displayName = v
	}
	if v := strings.TrimSpace(p.Annotations[wellknown.AnnotationStorageClassDescription]); v != "" {
		description = v
	}
	if v := strings.TrimSpace(p.Annotations[wellknown.AnnotationStorageClassTier]); v != "" {
		tier = v
	}
	if v := strings.TrimSpace(p.Annotations[wellknown.AnnotationStorageClassMinSize]); v != "" {
		minSize = v
	}
	if v := strings.TrimSpace(p.Annotations[wellknown.AnnotationStorageClassMaxSize]); v != "" {
		maxSize = v
	}
	if v, ok := annotationBool(p.Annotations, wellknown.AnnotationStorageClassDefaultBlock); ok {
		defaultBlockFlag = v
	}
	if v, ok := annotationBool(p.Annotations, wellknown.AnnotationStorageClassDefaultShared); ok {
		defaultSharedFlag = v
	}
	if displayName == "" {
		displayName = p.Name
	}
	if tier == "" {
		if slices.Contains(modes, accessModeRWX) {
			tier = "shared-fs"
		} else {
			tier = "block"
		}
	}

	isDefaultBlock := defaultBlockFlag || p.DefaultClass || (defaultBlock != "" && p.Name == defaultBlock)
	isDefaultShared := defaultSharedFlag || (defaultShared != "" && p.Name == defaultShared)

	defaultMode := ""
	if len(modes) > 0 {
		defaultMode = modes[0]
	}
	return domainv1.StorageClassView{
		Name:                 p.Name,
		DisplayName:          displayName,
		Description:          description,
		Tier:                 tier,
		Provisioner:          p.Provisioner,
		SupportedAccessModes: modes,
		DefaultAccessMode:    defaultMode,
		UsableFor:            usableFor,
		AllowVolumeExpansion: p.AllowVolumeExpansion,
		VolumeBindingMode:    p.VolumeBindingMode,
		ReclaimPolicy:        p.ReclaimPolicy,
		IsDefaultBlock:       isDefaultBlock,
		IsDefaultShared:      isDefaultShared,
		MinSize:              minSize,
		MaxSize:              maxSize,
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

// ValidateVolumeRequest rejects unknown StorageClasses, unsupported access
// modes, unusable classes, out-of-range sizes, and attempts to expose
// ReadWriteOnce block devices through FileServer/default.
func ValidateVolumeRequest(req *domainv1.VolumeCreateRequest, classes []domainv1.StorageClassView) error {
	if req == nil || len(classes) == 0 {
		return nil
	}
	requested := strings.TrimSpace(req.StorageClass)
	class, found := FindStorageClass(classes, requested)
	if requested != "" && !found {
		return &StorageValidationError{
			Code:    "STORAGE_CLASS_NOT_FOUND",
			Message: "storageClass " + requested + " is not available in this cluster",
			Hint:    "list available classes with GET /v1/storageclasses or kpctl storageclass",
		}
	}

	mode := strings.TrimSpace(req.AccessMode)
	if mode == "" && found {
		mode = class.DefaultAccessMode
	}
	if mode == accessModeRWX && !found {
		if _, ok := FirstStorageClassSupporting(classes, accessModeRWX); !ok {
			return &StorageValidationError{
				Code:    "STORAGE_CLASS_RWX_UNAVAILABLE",
				Message: "no StorageClass in this cluster supports ReadWriteMany",
				Hint:    "request ReadWriteOnce or ask the platform operator to enable a shared filesystem class",
			}
		}
	}
	if found {
		if !StorageClassSupportsMode(&class, mode) {
			return &StorageValidationError{
				Code:    "STORAGE_ACCESS_MODE_UNSUPPORTED",
				Message: "StorageClass " + class.Name + " does not support access mode " + mode,
				Hint:    "supported access modes: " + strings.Join(class.SupportedAccessModes, ", "),
			}
		}
		if len(class.UsableFor) > 0 && !containsFold(class.UsableFor, "data") {
			return &StorageValidationError{
				Code:    "STORAGE_CLASS_UNUSABLE",
				Message: "StorageClass " + class.Name + " is not usable for data volumes",
				Hint:    "choose a class whose usableFor includes data",
			}
		}
		if err := ValidateVolumeSizeRange(req.Size, &class); err != nil {
			return err
		}
	}
	if req.ExposeInFileServer != nil && *req.ExposeInFileServer && mode != "" && mode != accessModeRWX {
		return &StorageValidationError{
			Code:     "VOLUME_RWO_NOT_SHAREABLE",
			Message:  "ReadWriteOnce volumes cannot be mounted into FileServer/default",
			Hint:     "use a ReadWriteMany StorageClass or set exposeInFileServer=false",
			Conflict: true,
		}
	}
	return nil
}

// ValidateDevBoxRootDisk verifies that the selected root disk class exists and
// is usable for root disks.
func ValidateDevBoxRootDisk(req *domainv1.DevBoxCreateRequest, defaults *domainv1.PlatformDefaults, classes []domainv1.StorageClassView) error {
	if req == nil || len(classes) == 0 {
		return nil
	}
	sc := ""
	size := ""
	if req.RootDisk != nil {
		sc = strings.TrimSpace(req.RootDisk.StorageClassName)
		size = strings.TrimSpace(req.RootDisk.Size)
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
	if len(class.UsableFor) > 0 && !containsFold(class.UsableFor, "rootdisk") {
		return &StorageValidationError{
			Code:    "STORAGE_CLASS_UNUSABLE",
			Message: "StorageClass " + class.Name + " is not usable for DevBox root disks",
			Hint:    "choose a block StorageClass whose usableFor includes rootdisk",
		}
	}
	if size != "" {
		return ValidateVolumeSizeRange(size, &class)
	}
	return nil
}

func ValidateVolumeSizeRange(size string, class *domainv1.StorageClassView) error {
	q, parseErr := resource.ParseQuantity(strings.TrimSpace(size))
	if parseErr == nil {
		if minRaw := strings.TrimSpace(class.MinSize); minRaw != "" {
			if minQ, mErr := resource.ParseQuantity(minRaw); mErr == nil && q.Cmp(minQ) < 0 {
				return &StorageValidationError{
					Code:    "VOLUME_SIZE_OUT_OF_RANGE",
					Message: fmt.Sprintf("volume size %s is below the minimum %s for StorageClass %s", q.String(), minQ.String(), class.Name),
					Hint:    "expand the request to at least " + minQ.String(),
				}
			}
		}
		if maxRaw := strings.TrimSpace(class.MaxSize); maxRaw != "" {
			if maxQ, mErr := resource.ParseQuantity(maxRaw); mErr == nil && q.Cmp(maxQ) > 0 {
				return &StorageValidationError{
					Code:    "VOLUME_SIZE_OUT_OF_RANGE",
					Message: fmt.Sprintf("volume size %s exceeds the maximum %s for StorageClass %s", q.String(), maxQ.String(), class.Name),
					Hint:    "reduce the request to at most " + maxQ.String(),
				}
			}
		}
	}
	return nil
}

// EnrichVolumeViewWithStorageClass copies storage-class policy fields onto a
// projected volume view.
func EnrichVolumeViewWithStorageClass(view *domainv1.VolumeView, classes []domainv1.StorageClassView) {
	if view == nil {
		return
	}
	class, ok := FindStorageClass(classes, view.StorageClass)
	if !ok {
		return
	}
	view.VolumeBindingMode = class.VolumeBindingMode
	view.ReclaimPolicy = class.ReclaimPolicy
}

func annotationBool(ann map[string]string, key string) (value, found bool) {
	raw := strings.TrimSpace(ann[key])
	if raw == "" {
		return false, false
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, false
	}
	return v, true
}

func splitCSV(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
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

func containsFold(list []string, want string) bool {
	for _, v := range list {
		if strings.EqualFold(strings.TrimSpace(v), want) {
			return true
		}
	}
	return false
}
