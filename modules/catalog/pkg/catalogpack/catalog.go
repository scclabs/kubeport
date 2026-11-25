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

// Package catalogpack is the catalog module's pure layer: version ordering,
// materialization paths and download pods. It holds no client.
package catalogpack

import (
	"fmt"
	"sort"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	catalogv1alpha1 "github.com/scclabs/kubeport/apis/catalog/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

// MaterializerImage pulls weights or datasets from an upstream source into a
// claim. One image serves HF, S3 and OCI because the transfer is the same
// ranged HTTP fetch or object copy in every case.
const MaterializerImage = "ghcr.io/scclabs/kubeport/artifact-puller:latest"

// ModelClaim is the PVC a ModelVersion materializes into.
//
// Infer and train pods mount this claim by name, so the derivation must match
// storagepack.ClaimName("modelVersion", <name>) exactly without importing it.
func ModelClaim(version string) string {
	return "kp-modelversion-" + wellknown.SanitizeName(version)
}

// DatasetClaim is the PVC a DatasetVersion materializes into.
func DatasetClaim(version string) string {
	return "kp-datasetversion-" + wellknown.SanitizeName(version)
}

// ModelMountPath is where weights appear inside a workload.
func ModelMountPath(v *catalogv1alpha1.ModelVersion) string {
	if v.Spec.MountPath != "" {
		return v.Spec.MountPath
	}
	return "/mnt/models"
}

// DatasetMountPath is where data appears inside a workload.
func DatasetMountPath(v *catalogv1alpha1.DatasetVersion) string {
	if v.Spec.MountPath != "" {
		return v.Spec.MountPath
	}
	return "/mnt/datasets"
}

// MaterializedPath is the path a version reports once ready.
//
// It is the claim's mount point with the version directory appended, which is
// what a user puts in a train command: an absolute path that is the same on
// every pod of every job.
func MaterializedPath(mountPath, version string) string {
	return strings.TrimSuffix(mountPath, "/") + "/" + wellknown.SanitizeName(version)
}

// LatestVersion picks the newest version label.
//
// Labels are strings ("v10" sorts before "v9" lexically), so semver-ish
// numeric suffixes are compared numerically when both sides parse, and
// lexically otherwise. Determinism matters more than perfect semver: the
// reported "latest" must not flap between reconciles.
func LatestVersion(labels []string) string {
	if len(labels) == 0 {
		return ""
	}
	sorted := append([]string(nil), labels...)
	sort.Slice(sorted, func(i, j int) bool { return lessVersion(sorted[i], sorted[j]) })
	return sorted[len(sorted)-1]
}

func lessVersion(a, b string) bool {
	na, okA := numericSuffix(a)
	nb, okB := numericSuffix(b)
	if okA && okB && strings.TrimRight(a, "0123456789") == strings.TrimRight(b, "0123456789") {
		return na < nb
	}
	return a < b
}

func numericSuffix(s string) (int64, bool) {
	i := len(s)
	for i > 0 && s[i-1] >= '0' && s[i-1] <= '9' {
		i--
	}
	if i == len(s) {
		return 0, false
	}
	var n int64
	for _, r := range s[i:] {
		n = n*10 + int64(r-'0')
	}
	return n, true
}

// MaterializePod downloads one artifact version into a staging directory on
// its claim, verifies checksums, and atomically promotes to the target path.
func MaterializePod(name, namespace, claim, sourceType, source, revision, dest string) *corev1.Pod {
	env := map[string]string{
		"KP_SOURCE_TYPE":     sourceType,
		"KP_SOURCE":          source,
		"KP_DEST":            dest,
		"KP_STAGING_DIR":     strings.TrimSuffix(dest, "/") + "/.staging",
		"KP_VERIFY_CHECKSUM": "true",
		"KP_ATOMIC_PROMOTE":  "true",
	}
	if revision != "" {
		env["KP_REVISION"] = revision
	}
	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:      name,
			Namespace: namespace,
			Labels: map[string]string{
				"app.kubernetes.io/managed-by": "kubeport",
				"app.kubernetes.io/name":       "artifact-puller",
			},
		},
		Spec: corev1.PodSpec{
			RestartPolicy: corev1.RestartPolicyNever,
			Containers: []corev1.Container{{
				Name:  "puller",
				Image: MaterializerImage,
				Env:   envSlice(env),
				VolumeMounts: []corev1.VolumeMount{
					{Name: "artifact", MountPath: dest},
				},
				Resources: corev1.ResourceRequirements{Requests: corev1.ResourceList{
					corev1.ResourceCPU:    resource.MustParse("2"),
					corev1.ResourceMemory: resource.MustParse("4Gi"),
				}},
			}},
			Volumes: []corev1.Volume{{
				Name: "artifact",
				VolumeSource: corev1.VolumeSource{
					PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim},
				},
			}},
		},
	}
}

// VersionPodName is the deterministic materializer pod name.
func VersionPodName(kind, name, version string) string {
	return "kp-pull-" + wellknown.SanitizeName(kind) + "-" + wellknown.SanitizeName(name) + "-" + wellknown.SanitizeName(version)
}

// ClaimFor builds the claim that backs a version. Invalid or empty sizes fall
// back safely to 100Gi instead of panicking the controller.
func ClaimFor(name, namespace, claimName, size, storageClass string) *corev1.PersistentVolumeClaim {
	q, err := resource.ParseQuantity(size)
	if err != nil || q.Sign() <= 0 {
		q = resource.MustParse("100Gi")
	}
	labels := map[string]string{
		"app.kubernetes.io/managed-by":  "kubeport",
		"kubeport.scclabs.dev/artifact": name,
	}
	if namespace != "" && namespace != wellknown.SystemNamespace {
		labels[wellknown.LabelWorkspace] = namespace
	}
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{
			Name:      claimName,
			Namespace: namespace,
			Labels:    labels,
		},
		Spec: corev1.PersistentVolumeClaimSpec{
			AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteMany},
			StorageClassName: strPtr(storageClass),
			Resources: corev1.VolumeResourceRequirements{
				Requests: corev1.ResourceList{corev1.ResourceStorage: q},
			},
		},
	}
}

// ExpectedDigest builds the deterministic marker stamped onto a claim once its
// artifact has been verified and promoted.
func ExpectedDigest(sourceType catalogv1alpha1.ArtifactSourceType, source, revision string) string {
	return string(sourceType) + ":" + source + "@" + revision
}

// IsMaterialized reports whether claim is bound AND stamped with the expected
// materialized digest, distinguishing an empty bound PVC from a populated one.
func IsMaterialized(claim *corev1.PersistentVolumeClaim, expectedDigest string) bool {
	if claim == nil || claim.Status.Phase != corev1.ClaimBound {
		return false
	}
	return expectedDigest != "" && claim.Annotations[wellknown.AnnotationMaterializedDigest] == expectedDigest
}

// NeedMaterialization reports whether a version still needs its download.
//
// SharedVolume sources are already materialized by whoever owns the export, so
// they are ready as soon as the SharedVolume exists; everything else needs the
// puller unless pullPolicy is IfNotPresent and the claim is already materialized.
func NeedMaterialization(sourceType catalogv1alpha1.ArtifactSourceType, pullPolicy string, materialized bool) bool {
	if sourceType == catalogv1alpha1.SourceSharedVolume {
		return false
	}
	if pullPolicy == "Always" {
		return true
	}
	return !materialized
}

// ValidateModel checks visibility against ownership.
func ValidateModel(m *catalogv1alpha1.Model) error {
	if m.Spec.DisplayName == "" {
		return fmt.Errorf("spec.displayName is required")
	}
	if m.Spec.Visibility == catalogv1alpha1.VisibilityWorkspace && m.Spec.Workspace == "" {
		return fmt.Errorf("a workspace-visible model needs spec.workspace")
	}
	return nil
}

// ValidateModelVersion checks the pinning contract.
func ValidateModelVersion(v *catalogv1alpha1.ModelVersion) error {
	if v.Spec.Model == "" || v.Spec.Version == "" {
		return fmt.Errorf("spec.model and spec.version are required")
	}
	if v.Spec.Source == "" {
		return fmt.Errorf("spec.source is required")
	}
	switch v.Spec.SourceType {
	case catalogv1alpha1.SourceHF, catalogv1alpha1.SourceS3, catalogv1alpha1.SourceSharedVolume, catalogv1alpha1.SourceOCI:
	default:
		return fmt.Errorf("spec.sourceType %q is not supported", v.Spec.SourceType)
	}
	if v.Spec.SourceType == catalogv1alpha1.SourceSharedVolume && v.Spec.SharedVolume == "" {
		return fmt.Errorf("a SharedVolume source needs spec.sharedVolume")
	}
	return nil
}

func strPtr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// envSlice converts a map to deterministic env vars.
func envSlice(env map[string]string) []corev1.EnvVar {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]corev1.EnvVar, 0, len(keys))
	for _, k := range keys {
		out = append(out, corev1.EnvVar{Name: k, Value: env[k]})
	}
	return out
}
