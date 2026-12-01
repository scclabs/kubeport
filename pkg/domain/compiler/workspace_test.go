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
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"

	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
	"github.com/scclabs/kubeport/pkg/wellknown"
)

func TestBuildAndProjectWorkspace(t *testing.T) {
	maxPods, maxStorage := 20, 500
	req := &domainv1.WorkspaceCreateRequest{
		Name:           "team-a",
		DisplayName:    "Team A",
		Namespace:      "team-a-ns",
		ResourcePools:  []string{"gpu-pool"},
		StoragePools:   []string{"shared-vast"},
		SharedVolume:   &domainv1.WorkspaceSharedVolumeSpec{Enabled: true, Size: "100Gi", StorageClassName: "shared-vast-cs"},
		TrashRetention: "48h",
		DeletionPolicy: "Retain",
		MaxPods:        &maxPods,
		MaxStorageGiB:  &maxStorage,
		ExternalLabels: map[string]string{"tenant": "team-a"},
	}
	obj := BuildWorkspaceObject(req, "alice")
	if obj.GetAPIVersion() != "workspace.scclabs.dev/v1alpha1" || obj.GetKind() != "Workspace" || obj.GetName() != "team-a" {
		t.Fatalf("unexpected identity: %s/%s %s", obj.GetAPIVersion(), obj.GetKind(), obj.GetName())
	}
	if obj.GetLabels()[wellknown.LabelManagedBy] != wellknown.ManagedByValue {
		t.Fatalf("missing managed-by label: %v", obj.GetLabels())
	}
	ann := obj.GetAnnotations()
	if ann[wellknown.AnnotationCreatedBy] != "alice" {
		t.Errorf("created-by annotation = %q", ann[wellknown.AnnotationCreatedBy])
	}
	if ann[wellknown.ExternalLabelAnnotationPrefix+"tenant"] != "team-a" {
		t.Errorf("external label annotation missing: %v", ann)
	}
	spec, _, _ := unstructured.NestedMap(obj.Object, "spec")
	if spec["trashRetention"] != "48h" || spec["deletionPolicy"] != "Retain" {
		t.Errorf("spec lifecycle fields wrong: %v", spec)
	}
	quota, _, _ := unstructured.NestedMap(obj.Object, "spec", "quota")
	if quota["maxPods"] != int64(20) || quota["maxStorageGiB"] != int64(500) {
		t.Errorf("quota wrong: %v", quota)
	}
	shared, _, _ := unstructured.NestedMap(obj.Object, "spec", "sharedVolume")
	if shared["storageClassName"] != "shared-vast-cs" || shared["enabled"] != true {
		t.Errorf("sharedVolume wrong: %v", shared)
	}

	// Projection reads status over spec for the resolved namespace.
	obj.SetCreationTimestamp(metav1.NewTime(time.Unix(1700000000, 0)))
	_ = unstructured.SetNestedField(obj.Object, "team-a-ns", "status", "namespace")
	_ = unstructured.SetNestedField(obj.Object, "Ready", "status", "phase")
	_ = unstructured.SetNestedField(obj.Object, "team-a-cq", "status", "clusterQueue")
	_ = unstructured.SetNestedField(obj.Object, "team-a-lq", "status", "localQueue")
	_ = unstructured.SetNestedField(obj.Object, int64(4), "status", "allocatedGPUs", "gpu-pool")
	_ = unstructured.SetNestedSlice(obj.Object, []any{map[string]any{
		"type": "Ready", "status": "True", "reason": "Provisioned", "message": "ok",
	}}, "status", "conditions")

	view := ProjectWorkspaceView(obj)
	if view.Namespace != "team-a-ns" || view.Phase != "Ready" || view.ClusterQueue != "team-a-cq" ||
		view.LocalQueue != "team-a-lq" || view.AllocatedGPUs["gpu-pool"] != 4 {
		t.Errorf("unexpected view: %+v", view)
	}
	if len(view.Conditions) != 1 || view.Conditions[0].Type != "Ready" {
		t.Errorf("conditions not projected: %+v", view.Conditions)
	}
	if view.CreatedAt == "" {
		t.Error("createdAt must be projected")
	}
	if view.ExternalLabels["tenant"] != "team-a" {
		t.Errorf("external labels not projected: %+v", view.ExternalLabels)
	}
}

func TestBuildAndProjectNativeWorkspace(t *testing.T) {
	maxPods := 5
	req := &domainv1.WorkspaceCreateRequest{
		Name:           "team-b",
		DisplayName:    "Team B!",
		MaxPods:        &maxPods,
		ExternalLabels: map[string]string{"tenant": "team-b"},
	}
	ns := BuildNativeNamespaceObject(req, "team-b", "bob")
	if ns.GetKind() != "Namespace" || ns.GetName() != "team-b" {
		t.Fatalf("unexpected namespace object: %v", ns.Object)
	}
	if got := ns.GetLabels()[wellknown.LabelDisplayName]; got != "team-b" {
		t.Errorf("display-name label = %q, want sanitized team-b", got)
	}
	if _, ok := ns.GetAnnotations()[wellknown.AnnotationCreatedBy]; !ok {
		t.Error("created-by annotation missing")
	}

	quota := BuildNativeResourceQuota(req, "team-b")
	if quota == nil {
		t.Fatal("expected ResourceQuota")
	}
	hard, _, _ := unstructured.NestedMap(quota.Object, "spec", "hard")
	if hard["pods"] != "5" {
		t.Errorf("quota pods = %v", hard["pods"])
	}
	if BuildNativeResourceQuota(&domainv1.WorkspaceCreateRequest{Name: "x"}, "x") != nil {
		t.Error("quota must be nil when no caps are requested")
	}

	view := ProjectNativeWorkspaceView(ns)
	if view.Name != "team-b" || view.Namespace != "team-b" || view.Phase != "Active" {
		t.Errorf("unexpected native view: %+v", view)
	}
	if view.DisplayName != "team-b" {
		t.Errorf("display name = %q", view.DisplayName)
	}
}
