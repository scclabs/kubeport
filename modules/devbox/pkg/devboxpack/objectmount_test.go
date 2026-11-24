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

package devboxpack

import (
	"errors"
	"slices"
	"strings"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
)

func testObjectMountCR() *storagev1alpha1.ObjectMount {
	return &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "datasets-s3", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace:           "acme",
			Type:                "S3",
			Endpoint:            "s3.us-west-2.amazonaws.com",
			Bucket:              "acme-datasets",
			Prefix:              "raw/v1",
			Region:              "us-west-2",
			CredentialSecretRef: "s3-creds",
			MountPath:           "/mnt/datasets",
			ReadOnly:            true,
			CacheSizeGiB:        20,
		},
	}
}

func testMinioObjectMountCR() *storagev1alpha1.ObjectMount {
	return &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "checkpoints", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace:           "acme",
			Type:                "MinIO",
			Endpoint:            "http://minio.acme.svc:9000",
			Bucket:              "llm-ckpts",
			Prefix:              "run-1",
			CredentialSecretRef: "minio-creds",
			MountPath:           "/mnt/ckpts",
			MemoryLimitMB:       2048,
		},
	}
}

func testPublicObjectMountCR() *storagev1alpha1.ObjectMount {
	return &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "public-open-data", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace: "acme",
			Type:      "S3",
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "open-datasets",
			MountPath: "/mnt/public-s3",
			ReadOnly:  true,
		},
	}
}

func TestValidateVolumesRejectsCloudDiskAndInvalidConfigs(t *testing.T) {
	baseOM := testObjectMountCR()
	badExtraArgsOM := testObjectMountCR()
	badExtraArgsOM.Spec.ExtraArgs = []string{"positional-injection"}
	negMemOM := testObjectMountCR()
	negMemOM.Spec.MemoryLimitMB = -128
	negCacheOM := testObjectMountCR()
	negCacheOM.Spec.CacheSizeGiB = -5

	cases := []struct {
		name         string
		volumes      []devboxv1alpha1.DevBoxVolume
		objectMounts map[string]*storagev1alpha1.ObjectMount
		wantErrIs    error
		wantSubstr   string
	}{
		{
			name: "cloudDisk rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "cloudDisk", Name: "my-disk", MountPath: "/mnt/disk"},
			},
			wantErrIs:  ErrUnsupportedVolumeKind,
			wantSubstr: "cloudDisk",
		},
		{
			name: "removed objectStorage kind rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "objectStorage", Name: "legacy-inline", MountPath: "/mnt/legacy"},
			},
			wantErrIs:  ErrUnsupportedVolumeKind,
			wantSubstr: "unknown volume kind",
		},
		{
			name: "unknown kind rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "nfs", Name: "legacy", MountPath: "/mnt/legacy"},
			},
			wantErrIs:  ErrUnsupportedVolumeKind,
			wantSubstr: "unknown volume kind",
		},
		{
			name: "objectMount missing from map",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "objectMount", Name: "missing"},
			},
			wantErrIs: ErrObjectMountNotFound,
		},
		{
			name: "subPath traversal rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{
					Kind:    "objectMount",
					Name:    baseOM.Name,
					SubPath: "../secrets",
				},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{baseOM.Name: baseOM},
			wantSubstr:   "path traversal",
		},
		{
			name: "reserved mountPath rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{
					Kind:      "objectMount",
					Name:      baseOM.Name,
					MountPath: "/workspace",
				},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{baseOM.Name: baseOM},
			wantSubstr:   "reserved devbox mount path",
		},
		{
			name: "staging subdir mountPath rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{
					Kind:      "objectMount",
					Name:      baseOM.Name,
					MountPath: ObjectMountsBaseDir + "/custom",
				},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{baseOM.Name: baseOM},
			wantSubstr:   "reserved object-mounts staging directory",
		},
		{
			name: "duplicate mountPath rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "sharedVolume", Name: "shared", MountPath: "/mnt/data"},
				{
					Kind:      "objectMount",
					Name:      baseOM.Name,
					MountPath: "/mnt/data/",
				},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{baseOM.Name: baseOM},
			wantSubstr:   "duplicate mountPath",
		},
		{
			name: "extraArgs non-flag rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "objectMount", Name: badExtraArgsOM.Name},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{badExtraArgsOM.Name: badExtraArgsOM},
			wantSubstr:   "must be a flag",
		},
		{
			name: "negative memoryLimitMB rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "objectMount", Name: negMemOM.Name},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{negMemOM.Name: negMemOM},
			wantSubstr:   "memoryLimitMB must be non-negative",
		},
		{
			name: "negative cacheSizeGiB rejected",
			volumes: []devboxv1alpha1.DevBoxVolume{
				{Kind: "objectMount", Name: negCacheOM.Name},
			},
			objectMounts: map[string]*storagev1alpha1.ObjectMount{negCacheOM.Name: negCacheOM},
			wantSubstr:   "cacheSizeGiB must be non-negative",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			db := testBox()
			db.Spec.Volumes = tc.volumes
			_, err := ValidateVolumes(db, tc.objectMounts)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if tc.wantErrIs != nil && !errors.Is(err, tc.wantErrIs) {
				t.Fatalf("err = %v, want errors.Is(%v)", err, tc.wantErrIs)
			}
			if tc.wantSubstr != "" && !strings.Contains(err.Error(), tc.wantSubstr) {
				t.Fatalf("err = %q, want substring %q", err.Error(), tc.wantSubstr)
			}
		})
	}
}

func TestGeeseFSArgsGeneration(t *testing.T) {
	m := ResolvedObjectMount{
		Index:         0,
		Name:          "datasets-s3",
		Type:          "S3",
		Endpoint:      "s3.us-west-2.amazonaws.com",
		Bucket:        "acme-datasets",
		Prefix:        "raw/v1/sub",
		Region:        "us-west-2",
		StagingPath:   ObjectMountsBaseDir + "/0-datasets-s3",
		ReadOnly:      true,
		CacheSizeGiB:  20,
		MemoryLimitMB: 2048,
		ExtraArgs:     []string{"--stat-cache-ttl=30s"},
	}

	got := GeeseFSArgs(&m)
	want := []string{
		"-f",
		"-o", "allow_other",
		"-o", "ro",
		"--endpoint", "https://s3.us-west-2.amazonaws.com",
		"--region", "us-west-2",
		"--list-type", "2",
		"--memory-limit", "2048",
		"--cache", GeeseFSCacheDir,
		"--stat-cache-ttl=30s",
		"acme-datasets:raw/v1/sub",
		ObjectMountsBaseDir + "/0-datasets-s3",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("GeeseFSArgs = %#v\nwant        = %#v", got, want)
	}

	// Custom --list-type in extraArgs must not be duplicated.
	custom := ResolvedObjectMount{
		Endpoint:    "http://minio.acme.svc:9000",
		Bucket:      "scratch",
		StagingPath: ObjectMountsBaseDir + "/1-scratch",
		ExtraArgs:   []string{"--list-type=1"},
	}
	gotCustom := GeeseFSArgs(&custom)
	wantCustom := []string{
		"-f",
		"-o", "allow_other",
		"--endpoint", "http://minio.acme.svc:9000",
		"--list-type=1",
		"scratch",
		ObjectMountsBaseDir + "/1-scratch",
	}
	if !slices.Equal(gotCustom, wantCustom) {
		t.Fatalf("custom GeeseFSArgs = %#v\nwant               = %#v", gotCustom, wantCustom)
	}
}

func TestPodWithObjectMountsBuildsGeeseFSSidecarsAndKeepsMainUnprivileged(t *testing.T) {
	db := testBox()
	db.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{
			Kind:    "objectMount",
			Name:    "datasets-s3",
			SubPath: "train",
		},
		{
			Kind: "objectMount",
			Name: "checkpoints",
		},
		{
			Kind: "objectMount",
			Name: "public-open-data",
		},
		{
			Kind:      "sharedVolume",
			Name:      "team-fs",
			MountPath: "/mnt/shared",
		},
	}

	om := testObjectMountCR()
	minioOM := testMinioObjectMountCR()
	publicOM := testPublicObjectMountCR()
	mounts := map[string]*storagev1alpha1.ObjectMount{
		om.Name:       om,
		minioOM.Name:  minioOM,
		publicOM.Name: publicOM,
	}
	pod := PodWithObjectMounts(db, nil, testFlavor(), mounts)

	// Three GeeseFS native sidecars in InitContainers.
	if len(pod.Spec.InitContainers) != 3 {
		t.Fatalf("initContainers = %d, want 3", len(pod.Spec.InitContainers))
	}

	// Verify first sidecar (from ObjectMount CR, with disk cache and Secret credentials).
	sc0 := pod.Spec.InitContainers[0]
	if sc0.RestartPolicy == nil || *sc0.RestartPolicy != corev1.ContainerRestartPolicyAlways {
		t.Fatalf("sidecar[0] must be a Kubernetes native sidecar (RestartPolicy=Always), got %v", sc0.RestartPolicy)
	}
	if sc0.SecurityContext == nil || sc0.SecurityContext.Privileged == nil || !*sc0.SecurityContext.Privileged {
		t.Fatalf("sidecar[0] must be privileged for Bidirectional FUSE propagation")
	}
	if sc0.StartupProbe == nil || sc0.Lifecycle == nil || sc0.Lifecycle.PreStop == nil {
		t.Fatalf("sidecar[0] must have startupProbe and preStop fusermount lifecycle")
	}
	var hasBiDir, hasCacheMount bool
	for _, vm := range sc0.VolumeMounts {
		if vm.Name == ObjectMountsVolumeName && vm.MountPath == ObjectMountsBaseDir &&
			vm.MountPropagation != nil && *vm.MountPropagation == corev1.MountPropagationBidirectional {
			hasBiDir = true
		}
		if vm.MountPath == GeeseFSCacheDir {
			hasCacheMount = true
		}
	}
	if !hasBiDir || !hasCacheMount {
		t.Fatalf("sidecar[0] mounts invalid: biDir=%v cache=%v mounts=%+v", hasBiDir, hasCacheMount, sc0.VolumeMounts)
	}
	if len(sc0.Env) != 2 || sc0.Env[0].Name != "AWS_ACCESS_KEY_ID" || sc0.Env[0].ValueFrom.SecretKeyRef.Name != "s3-creds" {
		t.Fatalf("sidecar[0] secret env = %+v", sc0.Env)
	}
	if !slices.Contains(sc0.Args, "acme-datasets:raw/v1/train") {
		t.Fatalf("sidecar[0] args missing combined prefix+subPath: %v", sc0.Args)
	}

	// Verify second sidecar memory limit bumped above MemoryLimitMB + 512Mi.
	sc1 := pod.Spec.InitContainers[1]
	if memLim := sc1.Resources.Limits[corev1.ResourceMemory]; memLim.String() != "2560Mi" {
		t.Fatalf("sidecar[1] memory limit = %s, want 2560Mi", memLim.String())
	}

	// Verify third sidecar (anonymous public bucket) has no AWS credential env vars.
	sc2 := pod.Spec.InitContainers[2]
	if len(sc2.Env) != 0 {
		t.Fatalf("anonymous objectMount sidecar should have no credential env, got %+v", sc2.Env)
	}

	// Verify main container stays unprivileged, receives HostToContainer propagation,
	// does NOT receive AWS credentials, and symlinks all three MountPaths.
	main := pod.Spec.Containers[0]
	if main.SecurityContext != nil && main.SecurityContext.Privileged != nil && *main.SecurityContext.Privileged {
		t.Fatalf("main container must remain unprivileged")
	}
	for _, e := range main.Env {
		if e.Name == "AWS_ACCESS_KEY_ID" || e.Name == "AWS_SECRET_ACCESS_KEY" {
			t.Fatalf("main container must not receive S3 credentials: %v", e.Name)
		}
	}
	var hasHostToContainer, hasSharedPVC bool
	for _, vm := range main.VolumeMounts {
		if vm.Name == ObjectMountsVolumeName && vm.MountPath == ObjectMountsBaseDir &&
			vm.MountPropagation != nil && *vm.MountPropagation == corev1.MountPropagationHostToContainer {
			hasHostToContainer = true
		}
		if vm.MountPath == "/mnt/shared" {
			hasSharedPVC = true
		}
	}
	if !hasHostToContainer {
		t.Fatalf("main container missing HostToContainer mount for %s", ObjectMountsVolumeName)
	}
	if !hasSharedPVC {
		t.Fatalf("main container missing sharedVolume mount /mnt/shared")
	}
	// Ensure NO legacy kp-objectmount-* or kp-clouddisk-* PVC was emitted.
	for _, v := range pod.Spec.Volumes {
		if v.PersistentVolumeClaim != nil {
			if strings.HasPrefix(v.PersistentVolumeClaim.ClaimName, "kp-objectmount-") ||
				strings.HasPrefix(v.PersistentVolumeClaim.ClaimName, "kp-clouddisk-") {
				t.Fatalf("unexpected legacy PVC volume %q", v.PersistentVolumeClaim.ClaimName)
			}
		}
	}
	// Command must link all three MountPaths into staging dirs and still run sshd.
	cmdScript := main.Command[2]
	for _, want := range []string{"/mnt/datasets", "/mnt/ckpts", "/mnt/public-s3", "/usr/sbin/sshd"} {
		if !strings.Contains(cmdScript, want) {
			t.Fatalf("main command script missing %q:\n%s", want, cmdScript)
		}
	}

	// PodSpecHash must change when the referenced ObjectMount bucket changes.
	hash1 := pod.Annotations[wellknown.AnnotationPodSpecHash]
	om2 := om.DeepCopy()
	om2.Spec.Bucket = "acme-datasets-v2"
	pod2 := PodWithObjectMounts(db, nil, testFlavor(), map[string]*storagev1alpha1.ObjectMount{
		om2.Name:      om2,
		minioOM.Name:  minioOM,
		publicOM.Name: publicOM,
	})
	if hash1 == pod2.Annotations[wellknown.AnnotationPodSpecHash] {
		t.Fatalf("PodSpecHash must change when referenced ObjectMount changes")
	}
}

func TestPodWithoutObjectMountsHasZeroSidecars(t *testing.T) {
	db := testBox()
	db.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{Kind: "sharedVolume", Name: "team-fs", MountPath: "/mnt/shared"},
		// Even if a caller passes a legacy cloudDisk directly to Pod(), userVolume ignores it.
		{Kind: "cloudDisk", Name: "old-disk", MountPath: "/mnt/old"},
	}
	pod := Pod(db, testFlavor())
	if len(pod.Spec.InitContainers) != 0 {
		t.Fatalf("expected 0 initContainers when no object mounts configured, got %d", len(pod.Spec.InitContainers))
	}
	for _, v := range pod.Spec.Volumes {
		if v.Name == ObjectMountsVolumeName {
			t.Fatalf("object-mounts EmptyDir must not be added when no object mounts configured")
		}
		if v.PersistentVolumeClaim != nil && strings.HasPrefix(v.PersistentVolumeClaim.ClaimName, "kp-clouddisk-") {
			t.Fatalf("cloudDisk PVC must not be rendered on DevBox pod")
		}
	}
}

func TestCustomCommandWrappedWithObjectMountLinks(t *testing.T) {
	db := testBox()
	db.Spec.Command = []string{"python3", "-m", "http.server"}
	db.Spec.Args = []string{"8000"}
	db.Spec.Volumes = []devboxv1alpha1.DevBoxVolume{
		{
			Kind:      "objectMount",
			Name:      "data",
			MountPath: "/mnt/data",
		},
	}
	om := &storagev1alpha1.ObjectMount{
		ObjectMeta: metav1.ObjectMeta{Name: "data", Namespace: "acme"},
		Spec: storagev1alpha1.ObjectMountSpec{
			Workspace: "acme",
			Type:      "S3",
			Endpoint:  "https://s3.amazonaws.com",
			Bucket:    "my-bucket",
		},
	}
	pod := PodWithObjectMounts(db, nil, testFlavor(), map[string]*storagev1alpha1.ObjectMount{om.Name: om})
	main := pod.Spec.Containers[0]
	if len(main.Command) != 4 || main.Command[0] != "/bin/sh" || main.Command[1] != "-c" || main.Command[3] != "--" {
		t.Fatalf("unexpected wrapped command: %#v", main.Command)
	}
	if !strings.Contains(main.Command[2], `exec "$@"`) || !strings.Contains(main.Command[2], "/mnt/data") {
		t.Fatalf("wrapped script missing exec or symlink: %s", main.Command[2])
	}
	wantArgs := []string{"python3", "-m", "http.server", "8000"}
	if !slices.Equal(main.Args, wantArgs) {
		t.Fatalf("wrapped args = %#v, want %#v", main.Args, wantArgs)
	}
	if pod.Spec.ShareProcessNamespace != nil && *pod.Spec.ShareProcessNamespace {
		t.Fatal("ShareProcessNamespace must be false when privileged GeeseFS sidecars are present")
	}
	for _, shadow := range []string{"/etc", "/etc/kubeport", "/var", "/var/run/secrets"} {
		if _, err := validateMountPath(shadow); err == nil {
			t.Fatalf("validateMountPath(%q) should reject reserved/ancestor shadowing path", shadow)
		}
	}
}
