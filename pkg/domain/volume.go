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

func metaMapValue(u *unstructured.Unstructured, mapField, key string) string {
	if u == nil || u.Object == nil {
		return ""
	}
	meta, _ := u.Object["metadata"].(map[string]any)
	if meta == nil {
		return ""
	}
	m, _ := meta[mapField].(map[string]any)
	if m == nil {
		return ""
	}
	v, _ := m[key].(string)
	return v
}

// IsInternalOrSystemPVC reports whether a PVC is an internal workload/devbox
// rootdisk or modelcache claim rather than a user data volume, with zero heap
// allocations (no map cloning).
func IsInternalOrSystemPVC(pvc *unstructured.Unstructured) bool {
	if pvc == nil {
		return true
	}
	role := metaMapValue(pvc, "labels", wellknown.LabelVolumeRole)
	if role == wellknown.VolumeRoleRootDisk || role == wellknown.VolumeRoleModelCache {
		return true
	}
	if metaMapValue(pvc, "labels", "app.kubernetes.io/managed-by") == "devbox" ||
		metaMapValue(pvc, "labels", wellknown.LabelDevBoxName) != "" {
		return true
	}
	return strings.HasSuffix(pvc.GetName(), "-rootdisk")
}

// IsTrashedPVC reports whether pvc is currently marked Trashed, with zero heap
// allocations.
func IsTrashedPVC(pvc *unstructured.Unstructured) bool {
	if pvc == nil {
		return false
	}
	if metaMapValue(pvc, "labels", wellknown.LabelVolumeState) == wellknown.VolumeStateTrashed {
		return true
	}
	return metaMapValue(pvc, "labels", wellknown.LabelFileServerIgnore) == "true" &&
		(metaMapValue(pvc, "annotations", wellknown.AnnotationTrashedAt) != "" ||
			metaMapValue(pvc, "annotations", wellknown.AnnotationExpireAt) != "")
}

// FindVolumeConsumers identifies active non-FileServer workloads mounting
// claimName solely from standard Kubernetes Pod volume mounts + ownerReferences
// attribution, with zero hardcoded coupling to operator CRD spec fields.
func FindVolumeConsumers(
	claimName string,
	pods []*unstructured.Unstructured,
	resolveTopOwner func(*unstructured.Unstructured) string,
) []string {
	if claimName == "" || len(pods) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, pod := range pods {
		if pod == nil || pod.GetDeletionTimestamp() != nil {
			continue
		}
		if status, ok := pod.Object["status"].(map[string]any); ok {
			if phase, _ := status["phase"].(string); phase == "Succeeded" || phase == "Failed" {
				continue
			}
		}
		if isFileServerPod(pod) {
			continue
		}
		spec, _ := pod.Object["spec"].(map[string]any)
		vols, _ := spec["volumes"].([]any)
		mounted := false
		for _, rv := range vols {
			vm, ok := rv.(map[string]any)
			if !ok {
				continue
			}
			pvcMap, _ := vm["persistentVolumeClaim"].(map[string]any)
			if cn, _ := pvcMap["claimName"].(string); cn == claimName {
				mounted = true
				break
			}
		}
		if !mounted {
			continue
		}
		ref := ""
		if resolveTopOwner != nil {
			ref = resolveTopOwner(pod)
		}
		if ref == "" {
			ref = "pod/" + pod.GetName()
		}
		if !seen[ref] {
			seen[ref] = true
			out = append(out, ref)
		}
	}
	sort.Strings(out)
	return out
}

func isFileServerPod(pod *unstructured.Unstructured) bool {
	if metaMapValue(pod, "labels", "app.kubernetes.io/name") == "fileserver" ||
		metaMapValue(pod, "labels", wellknown.LabelFileServerName) != "" {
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
func ProjectConditions(obj *unstructured.Unstructured) []ConditionView {
	if obj == nil {
		return nil
	}
	raw, ok, _ := unstructured.NestedSlice(obj.Object, "status", "conditions")
	if !ok || len(raw) == 0 {
		return nil
	}
	out := make([]ConditionView, 0, len(raw))
	for _, rc := range raw {
		m, ok := rc.(map[string]any)
		if !ok {
			continue
		}
		typ, _ := m["type"].(string)
		status, _ := m["status"].(string)
		reason, _ := m["reason"].(string)
		message, _ := m["message"].(string)
		out = append(out, ConditionView{Type: typ, Status: status, Reason: reason, Message: message})
	}
	return out
}
