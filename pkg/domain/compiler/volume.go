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
	"sort"
	"strings"
	"time"

	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// CompileVolumePVC builds a core/v1 PersistentVolumeClaim with standard
// kubeport metadata and FileServer exposure labels.
func CompileVolumePVC(ns string, req *domainv1.VolumeCreateRequest, defaults *domainv1.PlatformDefaults, actor string) (*unstructured.Unstructured, error) {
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
		sharedSC = defaults.SharedStorageClass
		defaultSC = defaults.StorageClass
	}
	accessMode := strings.TrimSpace(req.AccessMode)
	storageClass := strings.TrimSpace(req.StorageClass)
	if accessMode == "" {
		if sharedSC != "" && (storageClass == "" || storageClass == sharedSC) {
			accessMode = "ReadWriteMany"
		} else {
			accessMode = "ReadWriteOnce"
		}
	}
	if storageClass == "" {
		if accessMode == "ReadWriteMany" && sharedSC != "" {
			storageClass = sharedSC
		} else if defaultSC != "" {
			storageClass = defaultSC
		}
	}

	expose := true
	if req.ExposeInFileServer != nil {
		expose = *req.ExposeInFileServer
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
	seen := map[string]bool{}
	var out []string
	add := func(ref string) {
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}

	for i := range devboxes {
		db := &devboxes[i]
		if db.GetDeletionTimestamp() != nil {
			continue
		}
		desired, _, _ := unstructured.NestedString(db.Object, "spec", "desiredState")
		phase, _, _ := unstructured.NestedString(db.Object, "status", "phase")
		if desired == "Stopped" || phase == "Stopped" {
			continue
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

	for i := range traintasks {
		tt := &traintasks[i]
		if tt.GetDeletionTimestamp() != nil {
			continue
		}
		phase, _, _ := unstructured.NestedString(tt.Object, "status", "phase")
		if phase == "Succeeded" || phase == "Failed" {
			continue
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

	for i := range infersvcs {
		inf := &infersvcs[i]
		if inf.GetDeletionTimestamp() != nil {
			continue
		}
		desired, _, _ := unstructured.NestedString(inf.Object, "spec", "desiredState")
		if desired == "Stopped" {
			continue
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

	for i := range pods {
		pod := &pods[i]
		if pod.GetDeletionTimestamp() != nil {
			continue
		}
		phase, _, _ := unstructured.NestedString(pod.Object, "status", "phase")
		if phase == "Succeeded" || phase == "Failed" {
			continue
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

// ProjectVolumeView formats a PersistentVolumeClaim into a VolumeView DTO.
func ProjectVolumeView(pvc *unstructured.Unstructured, consumers []string) domainv1.VolumeView {
	state := wellknown.VolumeStateActive
	if IsTrashedPVC(pvc) {
		state = wellknown.VolumeStateTrashed
	}
	size, _, _ := unstructured.NestedString(pvc.Object, "spec", "resources", "requests", "storage")
	if capSize, ok, _ := unstructured.NestedString(pvc.Object, "status", "capacity", "storage"); ok && capSize != "" {
		if size == "" {
			size = capSize
		} else if qReq, rErr := resource.ParseQuantity(size); rErr == nil {
			if qCap, cErr := resource.ParseQuantity(capSize); cErr == nil && qCap.Cmp(qReq) > 0 {
				size = capSize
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
		State:              state,
		Phase:              phase,
		Size:               size,
		StorageClass:       sc,
		AccessModes:        modes,
		ExposeInFileServer: expose,
		MountedBy:          consumers,
		TrashedAt:          ann[wellknown.AnnotationTrashedAt],
		PurgeAfter:         ann[wellknown.AnnotationExpireAt],
		CreatedAt:          createdAt,
		ExternalLabels:     wellknown.ExtractExternalLabels(ann),
	}
}
