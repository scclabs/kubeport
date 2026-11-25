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

// Package storagepack is the storage module's pure layer: claim naming, PVC
// shapes, public-data mirrors and validation. It holds no client, so the
// naming contract that every workload module depends on is unit testable.
package storagepack

import (
	"fmt"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

// ClaimPrefix is the name prefix every storage object turns into.
//
// This is the cross-module contract: a workload says `volumes: [{kind:
// cloudDisk, name: work}]` and the pod mounts `kp-clouddisk-work`. The rule
// lives here once, and trainpack/inferpack apply the same derivation.
const ClaimPrefix = "kp-"

// ClaimName is the PVC a workload mounts for a storage object.
//
// The kind is lower-cased without separators so "cloudDisk" and "cloud_disk"
// produce the same claim; a mismatch here is how a workload silently mounts
// nothing.
func ClaimName(kind, name string) string {
	return ClaimPrefix + strings.ToLower(wellknown.SanitizeName(kind)) + "-" + wellknown.SanitizeName(name)
}

// DiskClaimName is the claim for a CloudDisk.
func DiskClaimName(disk *storagev1alpha1.CloudDisk) string {
	return ClaimName("cloudDisk", disk.Name)
}

// PublicDataClaimName is the mirror claim for a PublicData entry.
func PublicDataClaimName(pd *storagev1alpha1.PublicData) string {
	return ClaimName("publicData", pd.Name)
}

// DiskClaim builds the PVC backing a CloudDisk.
func DiskClaim(disk *storagev1alpha1.CloudDisk) (*corev1.PersistentVolumeClaim, error) {
	size, err := resource.ParseQuantity(disk.Spec.Size)
	if err != nil {
		return nil, fmt.Errorf("spec.size %q: %w", disk.Spec.Size, err)
	}
	if size.Sign() <= 0 {
		return nil, fmt.Errorf("spec.size must be positive, got %q", disk.Spec.Size)
	}
	ws := disk.Spec.Workspace
	if ws == "" {
		ws = disk.Namespace
	}
	ns := disk.Namespace
	if ns == "" {
		ns = wellknown.WorkspaceNamespace(ws)
	}
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      DiskClaimName(disk),
			Namespace: ns,
			Labels: map[string]string{
				wellknown.LabelWorkspace:       ws,
				"app.kubernetes.io/managed-by": "kubeport",
				"kubeport.scclabs.dev/disk":    disk.Name,
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
			StorageClassName: strPtr(disk.Spec.StorageClassName),
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: size},
			},
		},
	}, nil
}

// SharedMount builds the volume + mount for a shared filesystem.
//
// A shared volume is not a PVC of its own: it is a StorageClass plus an
// accepted-workspace list, and each consumer gets a claim from that class. The
// per-tenant sub path is applied here so two tenants never collide on the same
// directory inside the export.
func SharedMount(sv *storagev1alpha1.SharedVolume, workspace, claimName string) (corev1.Volume, corev1.VolumeMount) {
	path := sv.Spec.MountPath
	if path == "" {
		path = "/mnt/shared"
	}
	return corev1.Volume{
			Name: claimName,
			VolumeSource: corev1.VolumeSource{
				PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
					ClaimName: claimName,
					ReadOnly:  sv.Spec.ReadOnly,
				},
			},
		}, corev1.VolumeMount{
			Name:      claimName,
			MountPath: path,
			SubPath:   TenantSubPath(sv, workspace),
			ReadOnly:  sv.Spec.ReadOnly,
		}
}

// TenantSubPath expands the per-tenant sub directory template.
func TenantSubPath(sv *storagev1alpha1.SharedVolume, workspace string) string {
	if sv.Spec.SubPathTemplate == "" {
		return ""
	}
	out := strings.ReplaceAll(sv.Spec.SubPathTemplate, "{workspace}", wellknown.SanitizeName(workspace))
	return strings.TrimPrefix(out, "/")
}

// AllowsWorkspace reports whether a tenant may mount a shared volume.
//
// An empty allow-list means everyone: a cluster's first parallel filesystem is
// usually there for the whole estate, and requiring every tenant to be listed
// before it can read data would make the empty list mean "nobody" instead.
func AllowsWorkspace(sv *storagev1alpha1.SharedVolume, workspace string) bool {
	if len(sv.Spec.AllowedWorkspaces) == 0 {
		return true
	}
	for _, w := range sv.Spec.AllowedWorkspaces {
		if w == workspace {
			return true
		}
	}
	return false
}

// ValidateSharedVolume checks the export contract.
func ValidateSharedVolume(sv *storagev1alpha1.SharedVolume) error {
	switch sv.Spec.Backend {
	case storagev1alpha1.BackendLustre, storagev1alpha1.BackendGPFS,
		storagev1alpha1.BackendNFS, storagev1alpha1.BackendLocal:
	case "":
		return fmt.Errorf("spec.backend is required")
	default:
		return fmt.Errorf("spec.backend %q is not supported", sv.Spec.Backend)
	}
	if sv.Spec.StorageClassName == "" {
		return fmt.Errorf("spec.storageClassName is required")
	}
	if sv.Spec.Capacity != "" {
		if _, err := resource.ParseQuantity(sv.Spec.Capacity); err != nil {
			return fmt.Errorf("spec.capacity: %w", err)
		}
	}
	// A read-only volume everyone can see is a dataset mirror, which is the
	// common case and needs no allow-list.
	return nil
}

// SharedVolumeClaim builds the projected PVC inside an authorized tenant
// namespace so workloads can mount kp-sharedvolume-<name> directly.
func SharedVolumeClaim(sv *storagev1alpha1.SharedVolume, workspace string) *corev1.PersistentVolumeClaim {
	capQty, err := resource.ParseQuantity(sv.Spec.Capacity)
	if err != nil || capQty.Sign() <= 0 {
		capQty = resource.MustParse("1Ti")
	}
	accessMode := corev1.ReadWriteMany
	if sv.Spec.Backend == storagev1alpha1.BackendLocal {
		accessMode = corev1.ReadWriteOnce
	}
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ClaimName("sharedVolume", sv.Name),
			Namespace: wellknown.WorkspaceNamespace(workspace),
			Labels: map[string]string{
				wellknown.LabelWorkspace:            workspace,
				"app.kubernetes.io/managed-by":      "kubeport",
				"kubeport.scclabs.dev/sharedvolume": sv.Name,
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{accessMode},
			StorageClassName: strPtr(sv.Spec.StorageClassName),
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: capQty},
			},
		},
	}
}

// PublicDataClaim builds the writable mirror volume for a dataset so SyncPod
// can populate it while tenant workloads mount it read-only.
func PublicDataClaim(pd *storagev1alpha1.PublicData) *corev1.PersistentVolumeClaim {
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      PublicDataClaimName(pd),
			Namespace: wellknown.SystemNamespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by":    "kubeport",
				"kubeport.scclabs.dev/publicData": pd.Name,
			},
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			StorageClassName: strPtr(pd.Spec.StorageClassName),
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{
					corev1.ResourceStorage: resource.MustParse("1Ti"),
				},
			},
		},
	}
}

// SyncJobName is the periodic mirror job of a PublicData entry.
func SyncJobName(pd *storagev1alpha1.PublicData) string {
	return "kp-sync-" + wellknown.SanitizeName(pd.Name)
}

// SyncPod mirrors upstream content into the shared volume.
//
// The mirror writes into the cluster's parallel filesystem rather than a
// dedicated PVC when one is named, because training reads the same dataset
// from the same fast path as everything else.
func SyncPod(pd *storagev1alpha1.PublicData) *corev1.Pod {
	name := SyncJobName(pd)
	var vol corev1.Volume
	if pd.Spec.SharedVolume != "" {
		vol = corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: ClaimName("sharedVolume", pd.Spec.SharedVolume),
			},
		}}
	} else {
		vol = corev1.Volume{Name: "data", VolumeSource: corev1.VolumeSource{
			PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{
				ClaimName: PublicDataClaimName(pd),
			},
		}}
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: wellknown.SystemNamespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by":       "kubeport",
				"kubeport.scclabs.dev/public-data":   pd.Name,
				"kubeport.scclabs.dev/workload-kind": "sync",
			},
		},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{
				Name:         "sync",
				Image:        "ghcr.io/scclabs/kubeport/data-sync:latest",
				Args:         []string{"--source", pd.Spec.Source, "--dest", "/data"},
				VolumeMounts: []corev1.VolumeMount{{Name: "data", MountPath: "/data"}},
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("1"),
					corev1.ResourceMemory: resource.MustParse("2Gi"),
				}},
			}},
			Volumes: []corev1.Volume{vol},
		},
	}
}

// ObjectMountEnv is the environment a FUSE cache layer needs.
func ObjectMountEnv(om *storagev1alpha1.ObjectMount) map[string]string {
	env := map[string]string{
		"KP_OBJECT_ENDPOINT": om.Spec.Endpoint,
		"KP_OBJECT_BUCKET":   om.Spec.Bucket,
		"KP_OBJECT_TYPE":     string(om.Spec.Type),
	}
	if om.Spec.Prefix != "" {
		env["KP_OBJECT_PREFIX"] = om.Spec.Prefix
	}
	if om.Spec.Region != "" {
		env["KP_OBJECT_REGION"] = om.Spec.Region
	}
	if om.Spec.CacheSizeGiB > 0 {
		env["KP_OBJECT_CACHE_GIB"] = fmt.Sprint(om.Spec.CacheSizeGiB)
	}
	if om.Spec.MemoryLimitMB > 0 {
		env["KP_OBJECT_MEMORY_LIMIT_MB"] = fmt.Sprint(om.Spec.MemoryLimitMB)
	}
	return env
}

// ValidateObjectMount checks the bucket contract.
func ValidateObjectMount(om *storagev1alpha1.ObjectMount) error {
	if strings.TrimSpace(om.Spec.Endpoint) == "" || strings.TrimSpace(om.Spec.Bucket) == "" {
		return fmt.Errorf("spec.endpoint and spec.bucket are required")
	}
	if om.Spec.CacheSizeGiB < 0 {
		return fmt.Errorf("spec.cacheSizeGiB must be non-negative")
	}
	if om.Spec.MemoryLimitMB < 0 {
		return fmt.Errorf("spec.memoryLimitMB must be non-negative")
	}
	for i, arg := range om.Spec.ExtraArgs {
		if arg == "" {
			return fmt.Errorf("spec.extraArgs[%d] must not be empty", i)
		}
		if strings.ContainsAny(arg, "\x00\r\n") {
			return fmt.Errorf("spec.extraArgs[%d] contains control characters", i)
		}
		if !strings.HasPrefix(arg, "-") {
			return fmt.Errorf("spec.extraArgs[%d] (%q) must be a flag starting with '-'", i, arg)
		}
	}
	return nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
