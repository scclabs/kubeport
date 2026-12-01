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
	"time"

	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

// BuildWorkspaceObject compiles a WorkspaceCreateRequest into a
// workspace.scclabs.dev/v1alpha1 Workspace object.
func BuildWorkspaceObject(req *domainv1.WorkspaceCreateRequest, actor string) *unstructured.Unstructured {
	spec := map[string]any{}
	if req.DisplayName != "" {
		spec["displayName"] = req.DisplayName
	}
	if req.Namespace != "" {
		spec["namespace"] = req.Namespace
	}
	if len(req.ResourcePools) > 0 {
		pools := make([]any, 0, len(req.ResourcePools))
		for _, rp := range req.ResourcePools {
			pools = append(pools, rp)
		}
		spec["resourcePools"] = pools
	}
	if len(req.StoragePools) > 0 {
		sp := make([]any, 0, len(req.StoragePools))
		for _, p := range req.StoragePools {
			sp = append(sp, p)
		}
		spec["storagePools"] = sp
	}
	if req.SharedVolume != nil {
		sv := map[string]any{"enabled": req.SharedVolume.Enabled}
		if req.SharedVolume.Size != "" {
			sv["size"] = req.SharedVolume.Size
		}
		if req.SharedVolume.StorageClassName != "" {
			sv["storageClassName"] = req.SharedVolume.StorageClassName
		}
		spec["sharedVolume"] = sv
	}
	if req.TrashRetention != "" {
		spec["trashRetention"] = req.TrashRetention
	}
	if req.DeletionPolicy != "" {
		spec["deletionPolicy"] = req.DeletionPolicy
	}
	if req.MaxPods != nil || req.MaxStorageGiB != nil {
		q := map[string]any{}
		if req.MaxPods != nil {
			q["maxPods"] = int64(*req.MaxPods)
		}
		if req.MaxStorageGiB != nil {
			q["maxStorageGiB"] = int64(*req.MaxStorageGiB)
		}
		spec["quota"] = q
	}

	ann := map[string]string{}
	if actor != "" {
		ann[wellknown.AnnotationCreatedBy] = actor
	}
	ann = wellknown.ApplyExternalLabels(ann, req.ExternalLabels)
	annAny := map[string]any{}
	for k, v := range ann {
		annAny[k] = v
	}

	return &unstructured.Unstructured{
		Object: map[string]any{
			"apiVersion": "workspace.scclabs.dev/v1alpha1",
			"kind":       "Workspace",
			"metadata": map[string]any{
				"name":        req.Name,
				"labels":      map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue},
				"annotations": annAny,
			},
			"spec": spec,
		},
	}
}

// ProjectWorkspaceView formats a Workspace CR into the WorkspaceView DTO.
func ProjectWorkspaceView(u *unstructured.Unstructured) domainv1.WorkspaceView {
	if u == nil {
		return domainv1.WorkspaceView{}
	}
	ns, _, _ := unstructured.NestedString(u.Object, "status", "namespace")
	if ns == "" {
		ns, _, _ = unstructured.NestedString(u.Object, "spec", "namespace")
	}
	disp, _, _ := unstructured.NestedString(u.Object, "spec", "displayName")
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	cq, _, _ := unstructured.NestedString(u.Object, "status", "clusterQueue")
	lq, _, _ := unstructured.NestedString(u.Object, "status", "localQueue")
	sv, _, _ := unstructured.NestedString(u.Object, "status", "sharedVolume")
	rps, _, _ := unstructured.NestedStringSlice(u.Object, "spec", "resourcePools")

	var alloc map[string]int64
	if rawAlloc, ok, _ := unstructured.NestedMap(u.Object, "status", "allocatedGPUs"); ok && len(rawAlloc) > 0 {
		alloc = map[string]int64{}
		for k, v := range rawAlloc {
			if n, ok := toInt64(v); ok {
				alloc[k] = n
			}
		}
	}
	var conds []domainv1.ConditionView
	if rawConds, ok, _ := unstructured.NestedSlice(u.Object, "status", "conditions"); ok {
		for _, rc := range rawConds {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			conds = append(conds, domainv1.ConditionView{
				Type:    fmt.Sprint(cm["type"]),
				Status:  fmt.Sprint(cm["status"]),
				Reason:  fmt.Sprint(cm["reason"]),
				Message: fmt.Sprint(cm["message"]),
			})
		}
	}

	var createdAt string
	if ts := u.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}

	return domainv1.WorkspaceView{
		Name:           u.GetName(),
		Namespace:      ns,
		DisplayName:    disp,
		Phase:          phase,
		ClusterQueue:   cq,
		LocalQueue:     lq,
		SharedVolume:   sv,
		ResourcePools:  rps,
		AllocatedGPUs:  alloc,
		Conditions:     conds,
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(u.GetAnnotations()),
	}
}

// BuildNativeNamespaceObject compiles the degraded Workspace representation
// used when the workspace operator is not installed: a native Namespace.
func BuildNativeNamespaceObject(req *domainv1.WorkspaceCreateRequest, nsName, actor string) *unstructured.Unstructured {
	labels := map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue}
	if req.DisplayName != "" {
		labels[wellknown.LabelDisplayName] = wellknown.SanitizeName(req.DisplayName)
	}
	annAny := map[string]any{}
	for k, v := range wellknown.ApplyExternalLabels(nil, req.ExternalLabels) {
		annAny[k] = v
	}
	if actor != "" {
		annAny[wellknown.AnnotationCreatedBy] = actor
	}
	meta := map[string]any{
		"name":   nsName,
		"labels": labels,
	}
	if len(annAny) > 0 {
		meta["annotations"] = annAny
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "Namespace",
		"metadata":   meta,
	}}
}

// BuildNativeResourceQuota compiles the optional ResourceQuota that caps a
// workspace's pods and storage when running without the workspace operator.
// It returns nil when no quota was requested.
func BuildNativeResourceQuota(req *domainv1.WorkspaceCreateRequest, nsName string) *unstructured.Unstructured {
	hard := map[string]any{}
	if req.MaxPods != nil {
		hard["pods"] = fmt.Sprintf("%d", *req.MaxPods)
	}
	if req.MaxStorageGiB != nil {
		hard["requests.storage"] = fmt.Sprintf("%dGi", *req.MaxStorageGiB)
	}
	if len(hard) == 0 {
		return nil
	}
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": "v1",
		"kind":       "ResourceQuota",
		"metadata": map[string]any{
			"name":      "kubeport-quota",
			"namespace": nsName,
			"labels":    map[string]any{wellknown.LabelManagedBy: wellknown.ManagedByValue},
		},
		"spec": map[string]any{"hard": hard},
	}}
}

// ProjectNativeWorkspaceView formats a degraded (Namespace-backed) Workspace.
func ProjectNativeWorkspaceView(u *unstructured.Unstructured) domainv1.WorkspaceView {
	if u == nil {
		return domainv1.WorkspaceView{}
	}
	labels := u.GetLabels()
	display := labels[wellknown.LabelDisplayName]
	phase, _, _ := unstructured.NestedString(u.Object, "status", "phase")
	if phase == "" {
		phase = "Active"
	}
	var createdAt string
	if ts := u.GetCreationTimestamp(); !ts.IsZero() {
		createdAt = ts.UTC().Format(time.RFC3339)
	}
	return domainv1.WorkspaceView{
		Name:           u.GetName(),
		Namespace:      u.GetName(),
		DisplayName:    display,
		Phase:          phase,
		CreatedAt:      createdAt,
		ExternalLabels: wellknown.ExtractExternalLabels(u.GetAnnotations()),
	}
}

func toInt64(v any) (int64, bool) {
	switch n := v.(type) {
	case int64:
		return n, true
	case int:
		return int64(n), true
	case float64:
		return int64(n), true
	default:
		return 0, false
	}
}
