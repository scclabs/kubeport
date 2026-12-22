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
	"github.com/scclabs/kubeport/pkg/wellknown"
)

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

// FindVolumeConsumers scans active DevBoxes, TrainTasks, InferenceDeployments, and
// non-FileServer Pods for references to claimName.
func FindVolumeConsumers(claimName string, devboxes, traintasks, inferDeploys, pods []unstructured.Unstructured) []string {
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

	for i := range inferDeploys {
		inf := &inferDeploys[i]
		if inf.GetDeletionTimestamp() != nil {
			continue
		}
		desired, _, _ := unstructured.NestedString(inf.Object, "spec", "desiredState")
		if desired == "Stopped" {
			continue
		}
		if mpvc, _, _ := unstructured.NestedString(inf.Object, "spec", "modelSource", "pvc", "claimName"); mpvc == claimName {
			add("inferencedeployment/" + inf.GetName())
		}
		vols, _, _ := unstructured.NestedSlice(inf.Object, "spec", "volumes")
		for _, rv := range vols {
			vm, ok := rv.(map[string]any)
			if !ok {
				continue
			}
			if cn, _ := vm["claimName"].(string); cn == claimName {
				add("inferencedeployment/" + inf.GetName())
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

// IsReadWriteManyPVC reports whether the claim requests ReadWriteMany access.
func IsReadWriteManyPVC(pvc *unstructured.Unstructured) bool {
	if pvc == nil {
		return false
	}
	modes, ok, _ := unstructured.NestedStringSlice(pvc.Object, "spec", "accessModes")
	return ok && slices.Contains(modes, "ReadWriteMany")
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
