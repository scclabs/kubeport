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
	"slices"
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// CompileVolumePVC builds a core/v1 PersistentVolumeClaim with standard
// kubeport metadata and FileServer exposure labels. The storage catalog is
// used to resolve default access modes and to keep ReadWriteOnce block
// devices out of the shared FileServer by default.
func CompileVolumePVC(
	ns string,
	req *domainv1.VolumeCreateRequest,
	defaults *domainv1.PlatformDefaults,
	classes []domainv1.StorageClassView,
	actor string,
) (*unstructured.Unstructured, error) {
	if req == nil {
		return nil, fmt.Errorf("volume request is required")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, fmt.Errorf("volume name is required")
	}
	sizeStr := strings.TrimSpace(req.Size)
	if sizeStr == "" {
		return nil, fmt.Errorf("volume size is required")
	}
	if _, err := resource.ParseQuantity(sizeStr); err != nil {
		return nil, fmt.Errorf("invalid volume size %q: %w", sizeStr, err)
	}
	if err := wellknown.ValidateExternalLabels(req.ExternalLabels); err != nil {
		return nil, err
	}

	sharedSC, defaultSC := "", ""
	if defaults != nil {
		sharedSC = strings.TrimSpace(defaults.SharedStorageClass)
		defaultSC = strings.TrimSpace(defaults.StorageClass)
	}
	accessMode := strings.TrimSpace(req.AccessMode)
	storageClass := strings.TrimSpace(req.StorageClass)

	class, classFound := FindStorageClass(classes, storageClass)
	if accessMode == "" {
		switch {
		case classFound && class.DefaultAccessMode != "":
			accessMode = class.DefaultAccessMode
		case sharedSC != "" && (storageClass == "" || storageClass == sharedSC):
			accessMode = "ReadWriteMany"
		default:
			accessMode = "ReadWriteOnce"
		}
	}
	if storageClass == "" {
		switch {
		case accessMode == "ReadWriteMany" && sharedSC != "":
			storageClass = sharedSC
		case accessMode == "ReadWriteMany":
			if c, ok := FirstStorageClassSupporting(classes, "ReadWriteMany"); ok {
				storageClass = c.Name
			} else if len(classes) > 0 {
				return nil, &StorageValidationError{
					Code:    "STORAGE_CLASS_RWX_UNAVAILABLE",
					Message: "no StorageClass in this cluster supports ReadWriteMany",
					Hint:    "request ReadWriteOnce or ask the platform operator to enable a shared filesystem class",
				}
			} else if defaultSC != "" {
				storageClass = defaultSC
			}
		case defaultSC != "":
			storageClass = defaultSC
		default:
			if c, ok := FirstStorageClassSupporting(classes, "ReadWriteOnce"); ok {
				storageClass = c.Name
			}
		}
	}

	expose := accessMode == "ReadWriteMany"
	if req.ExposeInFileServer != nil {
		expose = *req.ExposeInFileServer
	}
	if expose && accessMode != "ReadWriteMany" {
		return nil, &StorageValidationError{
			Code:     "VOLUME_RWO_NOT_SHAREABLE",
			Message:  "ReadWriteOnce volumes cannot be mounted into FileServer/default",
			Hint:     "use a ReadWriteMany StorageClass or set exposeInFileServer=false",
			Conflict: true,
		}
	}

	labels := map[string]any{
		wellknown.LabelManagedBy:   wellknown.ManagedByValue,
		wellknown.LabelVolumeState: wellknown.VolumeStateActive,
		wellknown.LabelVolumeRole:  wellknown.VolumeRoleData,
	}
	if expose {
		labels[wellknown.LabelDefaultFileServerExpose] = "true"
	} else {
		labels[wellknown.LabelDefaultFileServerExpose] = "false"
		labels[wellknown.LabelFileServerIgnore] = "true"
	}

	annotations := map[string]string{}
	if actor != "" {
		annotations[wellknown.AnnotationCreatedBy] = actor
	}
	if v := strings.TrimSpace(req.DisplayName); v != "" {
		annotations[wellknown.AnnotationDisplayName] = v
	}
	if v := strings.TrimSpace(req.Description); v != "" {
		annotations[wellknown.AnnotationDescription] = v
	}
	annotations = wellknown.ApplyExternalLabels(annotations, req.ExternalLabels)

	spec := map[string]any{
		"accessModes": []any{accessMode},
		"resources": map[string]any{
			"requests": map[string]any{
				"storage": sizeStr,
			},
		},
	}
	if storageClass != "" {
		spec["storageClassName"] = storageClass
	}

	meta := map[string]any{
		"name":      name,
		"namespace": ns,
		"labels":    labels,
	}
	if len(annotations) > 0 {
		annAny := map[string]any{}
		for k, v := range annotations {
			annAny[k] = v
		}
		meta["annotations"] = annAny
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "v1",
			"kind":       "PersistentVolumeClaim",
			"metadata":   meta,
			"spec":       spec,
		},
	}, nil
}

// CompileVolumeTrashPatch produces a JSON merge patch marking a PVC as Trashed
// for both voltrash and FileServer unmounting.
func CompileVolumeTrashPatch(now time.Time, retention string) map[string]any {
	dur, err := time.ParseDuration(strings.TrimSpace(retention))
	if err != nil || dur <= 0 {
		dur = 24 * time.Hour
		retention = "24h"
	}
	utcNow := now.UTC()
	expireAt := utcNow.Add(dur)
	return map[string]any{
		"metadata": map[string]any{
			"labels": map[string]any{
				wellknown.LabelVolumeState:      wellknown.VolumeStateTrashed,
				wellknown.LabelFileServerIgnore: "true",
			},
			"annotations": map[string]any{
				wellknown.AnnotationTrashedAt:      utcNow.Format(time.RFC3339),
				wellknown.AnnotationExpireAt:       expireAt.Format(time.RFC3339),
				wellknown.AnnotationTrashRetention: retention,
			},
		},
	}
}

// CompileVolumeRestorePatch restores a Trashed PVC back to Active state.
func CompileVolumeRestorePatch(pvc *unstructured.Unstructured) map[string]any {
	labels := map[string]any{
		wellknown.LabelVolumeState: wellknown.VolumeStateActive,
	}
	if pvc != nil && pvc.GetLabels()[wellknown.LabelDefaultFileServerExpose] == "false" {
		labels[wellknown.LabelFileServerIgnore] = "true"
	} else {
		labels[wellknown.LabelFileServerIgnore] = nil
	}
	return map[string]any{
		"metadata": map[string]any{
			"labels": labels,
			"annotations": map[string]any{
				wellknown.AnnotationTrashedAt:      nil,
				wellknown.AnnotationExpireAt:       nil,
				wellknown.AnnotationTrashRetention: nil,
			},
		},
	}
}

// CompileVolumeExpandPatch validates newSize > currentSize and returns a PVC merge patch.
func CompileVolumeExpandPatch(pvc *unstructured.Unstructured, newSize string) (map[string]any, error) {
	qNew, err := resource.ParseQuantity(strings.TrimSpace(newSize))
	if err != nil {
		return nil, fmt.Errorf("invalid target size %q: %w", newSize, err)
	}
	if curStr, ok, _ := unstructured.NestedString(pvc.Object, "spec", "resources", "requests", "storage"); ok && curStr != "" {
		if qCur, cErr := resource.ParseQuantity(curStr); cErr == nil {
			if qNew.Cmp(qCur) <= 0 {
				return nil, fmt.Errorf("new size %s must be strictly greater than current size %s", qNew.String(), qCur.String())
			}
		}
	}
	return map[string]any{
		"spec": map[string]any{
			"resources": map[string]any{
				"requests": map[string]any{
					"storage": qNew.String(),
				},
			},
		},
	}, nil
}

// IsInternalOrSystemPVC reports whether a PVC is an internal workload/devbox
// rootdisk or modelcache claim rather than a user data volume.
func IsInternalOrSystemPVC(pvc *unstructured.Unstructured) bool {
	if pvc == nil {
		return true
	}
	labels := pvc.GetLabels()
	role := labels[wellknown.LabelVolumeRole]
	if role == wellknown.VolumeRoleRootDisk || role == wellknown.VolumeRoleModelCache {
		return true
	}
	if labels["app.kubernetes.io/managed-by"] == "devbox" || labels[wellknown.LabelDevBoxName] != "" {
		return true
	}
	return strings.HasSuffix(pvc.GetName(), "-rootdisk")
}

// IsTrashedPVC reports whether pvc is currently marked Trashed.
func IsTrashedPVC(pvc *unstructured.Unstructured) bool {
	if pvc == nil {
		return false
	}
	labels := pvc.GetLabels()
	ann := pvc.GetAnnotations()
	if labels[wellknown.LabelVolumeState] == wellknown.VolumeStateTrashed {
		return true
	}
	return labels[wellknown.LabelFileServerIgnore] == "true" && (ann[wellknown.AnnotationTrashedAt] != "" || ann[wellknown.AnnotationExpireAt] != "")
}

// DeriveManagedFileServer derives the declarative singleton FileServer/default
// object for namespace ns from all active, exposed data PVCs.
func DeriveManagedFileServer(ns string, pvcs []unstructured.Unstructured, authMode, idleTimeout string) *unstructured.Unstructured {
	if strings.TrimSpace(authMode) == "" {
		authMode = "External"
	}
	mounts := make([]any, 0)
	var mountedNames []string
	for i := range pvcs {
		pvc := &pvcs[i]
		if pvc.GetDeletionTimestamp() != nil {
			continue
		}
		if IsInternalOrSystemPVC(pvc) || IsTrashedPVC(pvc) {
			continue
		}
		labels := pvc.GetLabels()
		if labels[wellknown.LabelFileServerIgnore] == "true" || labels[wellknown.LabelDefaultFileServerExpose] == "false" {
			continue
		}
		// ReadWriteOnce block devices cannot be shared by the namespace
		// FileServer without pinning the volume to one node and deadlocking
		// every other consumer with Multi-Attach errors. Skip them even when
		// legacy labels still say expose=true.
		if modes, ok, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes"); ok && len(modes) > 0 && !slices.Contains(modes, "ReadWriteMany") {
			continue
		}
		mountedNames = append(mountedNames, pvc.GetName())
	}
	sort.Strings(mountedNames)
	for _, claim := range mountedNames {
		mounts = append(mounts, map[string]any{
			"name":      claim,
			"claimName": claim,
			"readOnly":  false,
		})
	}

	spec := map[string]any{
		"authMode":     authMode,
		"volumeMounts": mounts,
	}
	if strings.TrimSpace(idleTimeout) != "" {
		spec["idleTimeout"] = strings.TrimSpace(idleTimeout)
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "fileserver.scclabs.dev/v1alpha1",
			"kind":       "FileServer",
			"metadata": map[string]any{
				"name":      wellknown.ManagedFileServerName,
				"namespace": ns,
				"labels": map[string]any{
					wellknown.LabelManagedBy: wellknown.ManagedByValue,
				},
			},
			"spec": spec,
		},
	}
}

// FindVolumeConsumers scans active DevBoxes, TrainTasks, InferenceServices, and
// non-FileServer Pods for references to claimName.
func FindVolumeConsumers(claimName string, devboxes, traintasks, infersvcs, pods []unstructured.Unstructured) []string {
	return findVolumeRefs(claimName, &volumeRefLists{
		devboxes:   devboxes,
		traintasks: traintasks,
		infersvcs:  infersvcs,
		pods:       pods,
	}, false)
}

// FindVolumeReferences scans every workload and data artifact that still
// references claimName, including stopped DevBoxes, finished TrainTasks, and
// ModelCache/ModelExport definitions. Deletion is only safe once both active
// consumers and static references are cleared.
func FindVolumeReferences(
	claimName string,
	devboxes, traintasks, infersvcs, pods, modelCaches, modelExports []unstructured.Unstructured,
) []string {
	return findVolumeRefs(claimName, &volumeRefLists{
		devboxes:     devboxes,
		traintasks:   traintasks,
		infersvcs:    infersvcs,
		pods:         pods,
		modelCaches:  modelCaches,
		modelExports: modelExports,
	}, true)
}

type volumeRefLists struct {
	devboxes     []unstructured.Unstructured
	traintasks   []unstructured.Unstructured
	infersvcs    []unstructured.Unstructured
	pods         []unstructured.Unstructured
	modelCaches  []unstructured.Unstructured
	modelExports []unstructured.Unstructured
}

func findVolumeRefs(claimName string, lists *volumeRefLists, includeStopped bool) []string {
	seen := map[string]bool{}
	var out []string
	add := func(ref string) {
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}

	for i := range lists.devboxes {
		db := &lists.devboxes[i]
		if db.GetDeletionTimestamp() != nil {
			continue
		}
		if !includeStopped {
			desired, _, _ := unstructured.NestedString(db.Object, "spec", "desiredState")
			phase, _, _ := unstructured.NestedString(db.Object, "status", "phase")
			if desired == "Stopped" || phase == "Stopped" {
				continue
			}
		}
		if rootPVC, _, _ := unstructured.NestedString(db.Object, "status", "rootDiskPVC"); rootPVC == claimName {
			add("devbox/" + db.GetName())
		}
		vols, _, _ := unstructured.NestedSlice(db.Object, "spec", "volumes")
		for _, rv := range vols {
			vm, ok := rv.(map[string]any)
			if !ok {
				continue
			}
			cn, _, _ := unstructured.NestedString(vm, "persistentVolumeClaim", "claimName")
			if cn == claimName {
				add("devbox/" + db.GetName())
			}
		}
	}

	for i := range lists.traintasks {
		tt := &lists.traintasks[i]
		if tt.GetDeletionTimestamp() != nil {
			continue
		}
		if !includeStopped {
			phase, _, _ := unstructured.NestedString(tt.Object, "status", "phase")
			if phase == "Succeeded" || phase == "Failed" {
				continue
			}
		}
		if pd, _, _ := unstructured.NestedString(tt.Object, "spec", "publicData", "claimName"); pd == claimName {
			add("traintask/" + tt.GetName())
		}
		shared, _, _ := unstructured.NestedSlice(tt.Object, "spec", "sharedStorage")
		for _, rs := range shared {
			sm, ok := rs.(map[string]any)
			if !ok {
				continue
			}
			if cn, _ := sm["claimName"].(string); cn == claimName {
				add("traintask/" + tt.GetName())
			}
		}
	}

	for i := range lists.infersvcs {
		inf := &lists.infersvcs[i]
		if inf.GetDeletionTimestamp() != nil {
			continue
		}
		if !includeStopped {
			desired, _, _ := unstructured.NestedString(inf.Object, "spec", "desiredState")
			if desired == "Stopped" {
				continue
			}
		}
		if mpvc, _, _ := unstructured.NestedString(inf.Object, "spec", "modelRef", "pvcName"); mpvc == claimName {
			add("inferenceservice/" + inf.GetName())
		}
		vols, _, _ := unstructured.NestedSlice(inf.Object, "spec", "volumes")
		for _, rv := range vols {
			vm, ok := rv.(map[string]any)
			if !ok {
				continue
			}
			if cn, _ := vm["claimName"].(string); cn == claimName {
				add("inferenceservice/" + inf.GetName())
			}
		}
	}

	for i := range lists.pods {
		pod := &lists.pods[i]
		if pod.GetDeletionTimestamp() != nil {
			continue
		}
		if !includeStopped {
			phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase")
			if phase == "Succeeded" || phase == "Failed" {
				continue
			}
		}
		if isFileServerPod(pod) {
			continue
		}
		vols, _, _ := unstructured.NestedSlice(pod.Object, "spec", "volumes")
		for _, rv := range vols {
			vm, ok := rv.(map[string]any)
			if !ok {
				continue
			}
			if cn, _, _ := unstructured.NestedString(vm, "persistentVolumeClaim", "claimName"); cn == claimName {
				add("pod/" + pod.GetName())
			}
		}
	}

	for i := range lists.modelCaches {
		mc := &lists.modelCaches[i]
		if mc.GetDeletionTimestamp() != nil {
			continue
		}
		if pvcName, _, _ := unstructured.NestedString(mc.Object, "spec", "sharedFilesystem", "pvcName"); pvcName == claimName {
			add("modelcache/" + mc.GetName())
		}
	}

	for i := range lists.modelExports {
		me := &lists.modelExports[i]
		if me.GetDeletionTimestamp() != nil {
			continue
		}
		if pvcName, _, _ := unstructured.NestedString(me.Object, "spec", "source", "pvcSource", "claimName"); pvcName == claimName {
			add("modelexport/" + me.GetName())
		}
	}

	sort.Strings(out)
	return out
}

func isFileServerPod(pod *unstructured.Unstructured) bool {
	labels := pod.GetLabels()
	if labels["app.kubernetes.io/name"] == "fileserver" || labels["fileserver.scclabs.dev/fileserver"] != "" {
		return true
	}
	return strings.HasPrefix(pod.GetName(), "fileserver-")
}

// IsReadWriteManyPVC reports whether the claim requests ReadWriteMany access.
func IsReadWriteManyPVC(pvc *unstructured.Unstructured) bool {
	if pvc == nil {
		return false
	}
	modes, ok, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
	return ok && slices.Contains(modes, "ReadWriteMany")
}

// ProjectVolumeView formats a PersistentVolumeClaim into a VolumeView DTO.
func ProjectVolumeView(pvc *unstructured.Unstructured, mountedBy, referencedBy []string) domainv1.VolumeView {
	state := wellknown.VolumeStateActive
	if IsTrashedPVC(pvc) {
		state = wellknown.VolumeStateTrashed
	}
	requested, _, _ := unstructured.NestedString(pvc.Object, "spec", "resources", "requests", "storage")
	capacity, _, _ := unstructured.NestedString(pvc.Object, "status", "capacity", "storage")
	size := requested
	if capacity != "" {
		if size == "" {
			size = capacity
		} else if qReq, rErr := resource.ParseQuantity(requested); rErr == nil {
			if qCap, cErr := resource.ParseQuantity(capacity); cErr == nil && qCap.Cmp(qReq) > 0 {
				size = capacity
			}
		}
	}
	resizing := false
	if requested != "" && capacity != "" {
		if qReq, rErr := resource.ParseQuantity(requested); rErr == nil {
			if qCap, cErr := resource.ParseQuantity(capacity); cErr == nil && qReq.Cmp(qCap) > 0 {
				resizing = true
			}
		}
	}
	sc, _, _ := unstructured.NestedString(pvc.Object, "spec", "storageClassName")
	modes, _, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
	phase, _, _ := unstructured.NestedString(pvc.Object, "status", "phase")

	labels := pvc.GetLabels()
	ann := pvc.GetAnnotations()
	expose := state == wellknown.VolumeStateActive && labels[wellknown.LabelFileServerIgnore] != "true" && labels[wellknown.LabelDefaultFileServerExpose] != "false"

	var createdAt string
	if ts := pvc.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}

	return domainv1.VolumeView{
		Name:               pvc.GetName(),
		Namespace:          pvc.GetNamespace(),
		DisplayName:        ann[wellknown.AnnotationDisplayName],
		Description:        ann[wellknown.AnnotationDescription],
		State:              state,
		Phase:              phase,
		Size:               size,
		RequestedSize:      requested,
		Capacity:           capacity,
		Resizing:           resizing,
		StorageClass:       sc,
		AccessModes:        modes,
		ExposeInFileServer: expose,
		MountedBy:          mountedBy,
		ReferencedBy:       referencedBy,
		Conditions:         ProjectConditions(pvc),
		TrashedAt:          ann[wellknown.AnnotationTrashedAt],
		PurgeAfter:         ann[wellknown.AnnotationExpireAt],
		CreatedAt:          createdAt,
		ExternalLabels:     wellknown.ExtractExternalLabels(ann),
	}
}

// ProjectConditions converts status.conditions into typed ConditionView rows.
func ProjectConditions(obj *unstructured.Unstructured) []domainv1.ConditionView {
	if obj == nil {
		return nil
	}
	raw, ok, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]domainv1.ConditionView, 0, len(raw))
	for _, rc := range raw {
		m, ok := rc.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["type"].(string)
		status, _ := m["status"].(string)
		reason, _ := m["reason"].(string)
		message, _ := m["message"].(string)
		out = append(out, domainv1.ConditionView{Type: typ, Status: status, Reason: reason, Message: message})
	}
	return out
}
