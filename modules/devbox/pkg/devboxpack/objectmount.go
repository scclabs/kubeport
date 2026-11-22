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
	"fmt"
	"path"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	devboxv1alpha1 "github.com/scclabs/kubeport/apis/devbox/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const (
	// ObjectMountsVolumeName is the shared EmptyDir carrying GeeseFS FUSE mounts
	// from privileged native sidecars into the unprivileged main container.
	ObjectMountsVolumeName = "object-mounts"

	// ObjectMountsBaseDir is the staging directory inside the pod where the
	// shared EmptyDir is mounted (Bidirectional in sidecars, HostToContainer in main).
	// Placing each GeeseFS mount in a child directory under this path guarantees
	// Linux rshared->rslave mount propagation across all container runtimes.
	ObjectMountsBaseDir = "/var/lib/kubeport/object-mounts"

	// GeeseFSCacheDir is the in-sidecar directory backed by an EmptyDir when
	// local disk caching (cacheSizeGiB > 0) is requested.
	GeeseFSCacheDir = "/var/cache/geesefs"

	// SecretKeyAccessKey and SecretKeySecretKey are the canonical keys in a
	// workspace object-storage credential Secret.
	SecretKeyAccessKey = "access-key"
	SecretKeySecretKey = "secret-key"
)

// GeeseFSImage is the sidecar image carrying geesefs and fusermount.
// Overridable via KP_GEESEFS_IMAGE (SetGeeseFSImage).
var GeeseFSImage = "ghcr.io/scclabs/kubeport/geesefs:latest"

// SetGeeseFSImage pins the GeeseFS sidecar image ref (e.g. from KP_GEESEFS_IMAGE).
func SetGeeseFSImage(ref string) {
	if strings.TrimSpace(ref) != "" {
		GeeseFSImage = strings.TrimSpace(ref)
	}
}

// ErrUnsupportedVolumeKind is returned when a DevBox requests a removed or
// unknown volume kind such as cloudDisk.
var ErrUnsupportedVolumeKind = errors.New("unsupported devbox volume kind")

// ErrObjectMountNotFound is returned when a kind=objectMount volume references
// an ObjectMount CR that is not present in the resolved map.
var ErrObjectMountNotFound = errors.New("objectMount not found")

// ResolvedObjectMount is the normalized S3-compatible bucket mount produced
// from either a workspace ObjectMount CR (kind=objectMount) or an inline
// DevBoxObjectStorage declaration (kind=objectStorage).
type ResolvedObjectMount struct {
	Index               int
	Name                string
	Type                string
	Endpoint            string
	Bucket              string
	Prefix              string
	Region              string
	CredentialSecretRef string
	MountPath           string
	StagingPath         string
	ReadOnly            bool
	CacheSizeGiB        int32
	MemoryLimitMB       int32
	ExtraArgs           []string
}

var reservedMountPaths = map[string]struct{}{
	"/":                       {},
	"/root":                   {},
	"/home":                   {},
	"/workspace":              {},
	"/var/lib/kubeport":       {},
	"/var/lib/kubeport/upper": {},
	ObjectMountsBaseDir:       {},
	"/etc/kubeport/ssh":       {},
	"/root/.docker":           {},
	"/dev/shm":                {},
}

// ValidateVolumes validates every DevBoxVolume on db and resolves all direct
// GeeseFS object storage mounts (both kind=objectMount and kind=objectStorage).
func ValidateVolumes(db *devboxv1alpha1.DevBox, objectMounts map[string]*storagev1alpha1.ObjectMount) ([]ResolvedObjectMount, error) {
	if db == nil || len(db.Spec.Volumes) == 0 {
		return nil, nil
	}

	seenMountPaths := make(map[string]struct{}, len(db.Spec.Volumes))
	var resolved []ResolvedObjectMount

	for i, v := range db.Spec.Volumes {
		if strings.TrimSpace(v.Name) == "" {
			return nil, fmt.Errorf("volumes[%d]: name is required", i)
		}
		if err := validateSubPath(v.SubPath); err != nil {
			return nil, fmt.Errorf("volumes[%d] (%s): subPath: %w", i, v.Name, err)
		}
		if v.Kind != "objectStorage" && v.ObjectStorage != nil {
			return nil, fmt.Errorf("volumes[%d] (%s): objectStorage config is only valid when kind is objectStorage", i, v.Name)
		}

		var mountPath string
		switch v.Kind {
		case "cloudDisk":
			return nil, fmt.Errorf("%w: volumes[%d] (%s): cloudDisk is no longer supported in DevBox; use objectMount or objectStorage for direct object storage mounting", ErrUnsupportedVolumeKind, i, v.Name)
		case "pvc", "sharedVolume", "publicData":
			mountPath = v.MountPath
			if mountPath == "" {
				mountPath = "/mnt/" + v.Name
			}
		case "objectMount":
			var om *storagev1alpha1.ObjectMount
			if objectMounts != nil {
				om = objectMounts[v.Name]
			}
			if om == nil {
				return nil, fmt.Errorf("%w: volumes[%d] references objectMount %q", ErrObjectMountNotFound, i, v.Name)
			}
			if strings.TrimSpace(om.Spec.Endpoint) == "" || strings.TrimSpace(om.Spec.Bucket) == "" {
				return nil, fmt.Errorf("volumes[%d] (%s): objectMount %q must specify spec.endpoint and spec.bucket", i, v.Name, om.Name)
			}
			if strings.TrimSpace(om.Spec.CredentialSecretRef) == "" {
				return nil, fmt.Errorf("volumes[%d] (%s): objectMount %q must specify spec.credentialSecretRef", i, v.Name, om.Name)
			}
			if om.Spec.CacheSizeGiB < 0 {
				return nil, fmt.Errorf("volumes[%d] (%s): objectMount %q cacheSizeGiB must be non-negative", i, v.Name, om.Name)
			}
			prefix, err := joinObjectPrefix(om.Spec.Prefix, v.SubPath)
			if err != nil {
				return nil, fmt.Errorf("volumes[%d] (%s): prefix: %w", i, v.Name, err)
			}
			mountPath = v.MountPath
			if mountPath == "" {
				mountPath = om.Spec.MountPath
			}
			if mountPath == "" {
				mountPath = "/mnt/" + v.Name
			}
			cleanMount, err := validateMountPath(mountPath)
			if err != nil {
				return nil, fmt.Errorf("volumes[%d] (%s): mountPath: %w", i, v.Name, err)
			}
			mountPath = cleanMount

			idx := len(resolved)
			resolved = append(resolved, ResolvedObjectMount{
				Index:               idx,
				Name:                v.Name,
				Type:                string(om.Spec.Type),
				Endpoint:            strings.TrimSpace(om.Spec.Endpoint),
				Bucket:              strings.TrimSpace(om.Spec.Bucket),
				Prefix:              prefix,
				Region:              strings.TrimSpace(om.Spec.Region),
				CredentialSecretRef: strings.TrimSpace(om.Spec.CredentialSecretRef),
				MountPath:           mountPath,
				StagingPath:         stagingMountPath(idx, v.Name),
				ReadOnly:            om.Spec.ReadOnly || v.ReadOnly,
				CacheSizeGiB:        om.Spec.CacheSizeGiB,
			})
		case "objectStorage":
			cfg := v.ObjectStorage
			if cfg == nil {
				return nil, fmt.Errorf("volumes[%d] (%s): objectStorage configuration is required when kind is objectStorage", i, v.Name)
			}
			if strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.Bucket) == "" {
				return nil, fmt.Errorf("volumes[%d] (%s): objectStorage endpoint and bucket are required", i, v.Name)
			}
			if cfg.Type != "" && cfg.Type != "S3" && cfg.Type != "TOS" && cfg.Type != "OSS" && cfg.Type != "MinIO" {
				return nil, fmt.Errorf("volumes[%d] (%s): unsupported objectStorage type %q", i, v.Name, cfg.Type)
			}
			if cfg.CacheSizeGiB < 0 {
				return nil, fmt.Errorf("volumes[%d] (%s): cacheSizeGiB must be non-negative", i, v.Name)
			}
			if cfg.MemoryLimitMB < 0 {
				return nil, fmt.Errorf("volumes[%d] (%s): memoryLimitMB must be non-negative", i, v.Name)
			}
			if err := validateGeeseFSExtraArgs(cfg.ExtraArgs); err != nil {
				return nil, fmt.Errorf("volumes[%d] (%s): extraArgs: %w", i, v.Name, err)
			}
			prefix, err := joinObjectPrefix(cfg.Prefix, v.SubPath)
			if err != nil {
				return nil, fmt.Errorf("volumes[%d] (%s): prefix: %w", i, v.Name, err)
			}
			mountPath = v.MountPath
			if mountPath == "" {
				mountPath = "/mnt/" + v.Name
			}
			cleanMount, err := validateMountPath(mountPath)
			if err != nil {
				return nil, fmt.Errorf("volumes[%d] (%s): mountPath: %w", i, v.Name, err)
			}
			mountPath = cleanMount

			storeType := cfg.Type
			if storeType == "" {
				storeType = "S3"
			}
			idx := len(resolved)
			resolved = append(resolved, ResolvedObjectMount{
				Index:               idx,
				Name:                v.Name,
				Type:                storeType,
				Endpoint:            strings.TrimSpace(cfg.Endpoint),
				Bucket:              strings.TrimSpace(cfg.Bucket),
				Prefix:              prefix,
				Region:              strings.TrimSpace(cfg.Region),
				CredentialSecretRef: strings.TrimSpace(cfg.CredentialSecretRef),
				MountPath:           mountPath,
				StagingPath:         stagingMountPath(idx, v.Name),
				ReadOnly:            v.ReadOnly,
				CacheSizeGiB:        cfg.CacheSizeGiB,
				MemoryLimitMB:       cfg.MemoryLimitMB,
				ExtraArgs:           append([]string(nil), cfg.ExtraArgs...),
			})
		default:
			return nil, fmt.Errorf("%w: volumes[%d] (%s): unknown volume kind %q", ErrUnsupportedVolumeKind, i, v.Name, v.Kind)
		}

		cleanMount, err := validateMountPath(mountPath)
		if err != nil {
			return nil, fmt.Errorf("volumes[%d] (%s): mountPath: %w", i, v.Name, err)
		}
		if _, dup := seenMountPaths[cleanMount]; dup {
			return nil, fmt.Errorf("volumes[%d] (%s): duplicate mountPath %q", i, v.Name, cleanMount)
		}
		seenMountPaths[cleanMount] = struct{}{}
	}

	return resolved, nil
}

// resolveObjectMountsBestEffort resolves object mounts for pure pod rendering
// callers that do not perform validation upfront. Entries whose ObjectMount CR
// is absent from objectMounts or whose inline spec is incomplete are skipped.
func resolveObjectMountsBestEffort(db *devboxv1alpha1.DevBox, objectMounts map[string]*storagev1alpha1.ObjectMount) []ResolvedObjectMount {
	if db == nil || len(db.Spec.Volumes) == 0 {
		return nil
	}
	var resolved []ResolvedObjectMount
	for _, v := range db.Spec.Volumes {
		switch v.Kind {
		case "objectMount":
			if objectMounts == nil {
				continue
			}
			om := objectMounts[v.Name]
			if om == nil || strings.TrimSpace(om.Spec.Endpoint) == "" || strings.TrimSpace(om.Spec.Bucket) == "" {
				continue
			}
			prefix, err := joinObjectPrefix(om.Spec.Prefix, v.SubPath)
			if err != nil {
				continue
			}
			mountPath := v.MountPath
			if mountPath == "" {
				mountPath = om.Spec.MountPath
			}
			if mountPath == "" {
				mountPath = "/mnt/" + v.Name
			}
			cleanMount, err := validateMountPath(mountPath)
			if err != nil {
				continue
			}
			idx := len(resolved)
			resolved = append(resolved, ResolvedObjectMount{
				Index:               idx,
				Name:                v.Name,
				Type:                string(om.Spec.Type),
				Endpoint:            strings.TrimSpace(om.Spec.Endpoint),
				Bucket:              strings.TrimSpace(om.Spec.Bucket),
				Prefix:              prefix,
				Region:              strings.TrimSpace(om.Spec.Region),
				CredentialSecretRef: strings.TrimSpace(om.Spec.CredentialSecretRef),
				MountPath:           cleanMount,
				StagingPath:         stagingMountPath(idx, v.Name),
				ReadOnly:            om.Spec.ReadOnly || v.ReadOnly,
				CacheSizeGiB:        om.Spec.CacheSizeGiB,
			})
		case "objectStorage":
			cfg := v.ObjectStorage
			if cfg == nil || strings.TrimSpace(cfg.Endpoint) == "" || strings.TrimSpace(cfg.Bucket) == "" {
				continue
			}
			if err := validateGeeseFSExtraArgs(cfg.ExtraArgs); err != nil {
				continue
			}
			prefix, err := joinObjectPrefix(cfg.Prefix, v.SubPath)
			if err != nil {
				continue
			}
			mountPath := v.MountPath
			if mountPath == "" {
				mountPath = "/mnt/" + v.Name
			}
			cleanMount, err := validateMountPath(mountPath)
			if err != nil {
				continue
			}
			storeType := cfg.Type
			if storeType == "" {
				storeType = "S3"
			}
			idx := len(resolved)
			resolved = append(resolved, ResolvedObjectMount{
				Index:               idx,
				Name:                v.Name,
				Type:                storeType,
				Endpoint:            strings.TrimSpace(cfg.Endpoint),
				Bucket:              strings.TrimSpace(cfg.Bucket),
				Prefix:              prefix,
				Region:              strings.TrimSpace(cfg.Region),
				CredentialSecretRef: strings.TrimSpace(cfg.CredentialSecretRef),
				MountPath:           cleanMount,
				StagingPath:         stagingMountPath(idx, v.Name),
				ReadOnly:            v.ReadOnly,
				CacheSizeGiB:        cfg.CacheSizeGiB,
				MemoryLimitMB:       cfg.MemoryLimitMB,
				ExtraArgs:           append([]string(nil), cfg.ExtraArgs...),
			})
		}
	}
	return resolved
}

// GeeseFSArgs builds the geesefs CLI arguments for one resolved object mount.
//
// References https://github.com/yandex-cloud/geesefs:
//   - `-f` keeps geesefs in the foreground for sidecar supervision.
//   - `-o allow_other` exposes the FUSE mount to the unprivileged main container.
//   - `--list-type 2` is enabled by default for non-Yandex S3-compatible stores
//     (AWS S3, MinIO, TOS, OSS) unless overridden via extraArgs.
func GeeseFSArgs(m *ResolvedObjectMount) []string {
	args := []string{
		"-f",
		"-o", "allow_other",
	}
	if m.ReadOnly {
		args = append(args, "-o", "ro")
	}
	args = append(args, "--endpoint", normalizeObjectEndpoint(m.Endpoint))
	if m.Region != "" {
		args = append(args, "--region", m.Region)
	}
	if !hasCLIFlag(m.ExtraArgs, "--list-type") {
		args = append(args, "--list-type", "2")
	}
	if m.MemoryLimitMB > 0 {
		args = append(args, "--memory-limit", strconv.Itoa(int(m.MemoryLimitMB)))
	}
	if m.CacheSizeGiB > 0 {
		args = append(args, "--cache", GeeseFSCacheDir)
	}
	args = append(args, m.ExtraArgs...)

	bucketSpec := m.Bucket
	if m.Prefix != "" {
		bucketSpec = m.Bucket + ":" + m.Prefix
	}
	args = append(args, bucketSpec, m.StagingPath)
	return args
}

// GeeseFSSidecar builds the Kubernetes native sidecar (InitContainer with
// RestartPolicy=Always) that runs GeeseFS for one object storage mount, plus an
// optional disk-cache EmptyDir volume when CacheSizeGiB > 0.
func GeeseFSSidecar(m *ResolvedObjectMount) (corev1.Container, *corev1.Volume) {
	bidirectional := corev1.MountPropagationBidirectional
	mounts := []corev1.VolumeMount{{
		Name:             ObjectMountsVolumeName,
		MountPath:        ObjectMountsBaseDir,
		MountPropagation: &bidirectional,
	}}

	var cacheVol *corev1.Volume
	if m.CacheSizeGiB > 0 {
		cacheName := fmt.Sprintf("obj-cache-%d", m.Index)
		sizeLimit := kubeutil.MustQuantity(strconv.Itoa(int(m.CacheSizeGiB)) + "Gi")
		cacheVol = &corev1.Volume{
			Name: cacheName,
			VolumeSource: corev1.VolumeSource{
				EmptyDir: &corev1.EmptyDirVolumeSource{
					SizeLimit: &sizeLimit,
				},
			},
		}
		mounts = append(mounts, corev1.VolumeMount{
			Name:      cacheName,
			MountPath: GeeseFSCacheDir,
		})
	}

	var env []corev1.EnvVar
	if m.CredentialSecretRef != "" {
		env = []corev1.EnvVar{
			{
				Name: "AWS_ACCESS_KEY_ID",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: m.CredentialSecretRef},
						Key:                  SecretKeyAccessKey,
					},
				},
			},
			{
				Name: "AWS_SECRET_ACCESS_KEY",
				ValueFrom: &corev1.EnvVarSource{
					SecretKeyRef: &corev1.SecretKeySelector{
						LocalObjectReference: corev1.LocalObjectReference{Name: m.CredentialSecretRef},
						Key:                  SecretKeySecretKey,
					},
				},
			},
		}
	}

	memLimitMi := int64(1536)
	if m.MemoryLimitMB > 0 {
		if want := int64(m.MemoryLimitMB) + 512; want > memLimitMi {
			memLimitMi = want
		}
	}

	restartAlways := corev1.ContainerRestartPolicyAlways
	mountCheck := fmt.Sprintf("grep -qs ' %s ' /proc/mounts", m.StagingPath)
	unmountCmd := fmt.Sprintf("fusermount -uz %s 2>/dev/null || umount -l %s 2>/dev/null || true", m.StagingPath, m.StagingPath)

	c := corev1.Container{
		Name:            geesefsContainerName(m.Index, m.Name),
		Image:           GeeseFSImage,
		ImagePullPolicy: corev1.PullIfNotPresent,
		RestartPolicy:   &restartAlways,
		Command: []string{
			"/bin/sh", "-c",
			`mkdir -p "$1" && shift && exec geesefs "$@"`,
			"--",
			m.StagingPath,
		},
		Args:         GeeseFSArgs(m),
		Env:          env,
		VolumeMounts: mounts,
		SecurityContext: &corev1.SecurityContext{
			Privileged: kubeutil.PtrTo(true),
		},
		Resources: corev1.ResourceRequirements{
			Requests: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("100m"),
				corev1.ResourceMemory: resource.MustParse("256Mi"),
			},
			Limits: corev1.ResourceList{
				corev1.ResourceCPU:    resource.MustParse("1"),
				corev1.ResourceMemory: kubeutil.MustQuantity(strconv.FormatInt(memLimitMi, 10) + "Mi"),
			},
		},
		StartupProbe: &corev1.Probe{
			ProbeHandler: corev1.ProbeHandler{
				Exec: &corev1.ExecAction{
					Command: []string{"/bin/sh", "-c", mountCheck},
				},
			},
			InitialDelaySeconds: 1,
			PeriodSeconds:       2,
			FailureThreshold:    30,
		},
		Lifecycle: &corev1.Lifecycle{
			PreStop: &corev1.LifecycleHandler{
				Exec: &corev1.ExecAction{
					Command: []string{"/bin/sh", "-c", unmountCmd},
				},
			},
		},
	}
	return c, cacheVol
}

// wrapCommandWithObjectMountLinks ensures each resolved object mount's desired
// MountPath points to its propagated GeeseFS staging mountpoint before the main
// container entrypoint runs.
func wrapCommandWithObjectMountLinks(command, args []string, mounts []ResolvedObjectMount) (outCommand, outArgs []string) {
	if len(mounts) == 0 {
		return command, args
	}
	var lines []string
	for i := range mounts {
		m := &mounts[i]
		if m.MountPath == m.StagingPath {
			continue
		}
		parent := path.Dir(m.MountPath)
		qParent := shellQuote(parent)
		qDst := shellQuote(m.MountPath)
		qSrc := shellQuote(m.StagingPath)
		lines = append(lines,
			fmt.Sprintf("mkdir -p %s && if [ -d %s ] && [ ! -L %s ]; then rmdir %s 2>/dev/null || true; fi && ln -sfn %s %s",
				qParent, qDst, qDst, qDst, qSrc, qDst))
	}
	if len(lines) == 0 {
		return command, args
	}
	prelude := strings.Join(lines, "\n")

	// When the command is already `sh -c <script>` (SSHDCommand or DefaultShell),
	// prepend directly to avoid spawning an extra wrapper shell.
	if len(command) == 3 && (command[0] == "/bin/sh" || command[0] == "sh") && command[1] == "-c" && len(args) == 0 {
		out := []string{command[0], command[1], prelude + "\n" + command[2]}
		return out, nil
	}

	// For custom entrypoints, execute the link prelude and then exec the original command+args.
	wrappedCmd := []string{"/bin/sh", "-c", prelude + "\nexec \"$@\"", "--"}
	wrappedArgs := make([]string, 0, len(command)+len(args))
	wrappedArgs = append(wrappedArgs, command...)
	wrappedArgs = append(wrappedArgs, args...)
	return wrappedCmd, wrappedArgs
}

func stagingMountPath(idx int, name string) string {
	return fmt.Sprintf("%s/%d-%s", ObjectMountsBaseDir, idx, wellknown.SanitizeName(name))
}

func geesefsContainerName(idx int, name string) string {
	raw := fmt.Sprintf("geesefs-%d-%s", idx, wellknown.SanitizeName(name))
	if len(raw) > 63 {
		raw = strings.TrimRight(raw[:63], "-")
	}
	return raw
}

func normalizeObjectEndpoint(endpoint string) string {
	ep := strings.TrimSpace(endpoint)
	if strings.HasPrefix(ep, "http://") || strings.HasPrefix(ep, "https://") {
		return ep
	}
	return "https://" + ep
}

func joinObjectPrefix(base, sub string) (string, error) {
	if err := validateSubPath(base); err != nil {
		return "", err
	}
	if err := validateSubPath(sub); err != nil {
		return "", err
	}
	b := strings.Trim(strings.TrimSpace(base), "/")
	s := strings.Trim(strings.TrimSpace(sub), "/")
	switch {
	case b == "":
		return s, nil
	case s == "":
		return b, nil
	default:
		return b + "/" + s, nil
	}
}

func validateSubPath(p string) error {
	if p == "" {
		return nil
	}
	if strings.ContainsRune(p, 0) {
		return fmt.Errorf("contains NUL byte")
	}
	for _, seg := range strings.Split(strings.ReplaceAll(p, `\`, "/"), "/") {
		if seg == ".." {
			return fmt.Errorf("path traversal %q is not allowed", p)
		}
	}
	return nil
}

func validateMountPath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" {
		return "", fmt.Errorf("must not be empty")
	}
	if strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("contains NUL byte")
	}
	if !strings.HasPrefix(p, "/") {
		return "", fmt.Errorf("must be an absolute path, got %q", p)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return "", fmt.Errorf("path traversal %q is not allowed", p)
		}
	}
	cleaned := path.Clean(p)
	if _, reserved := reservedMountPaths[cleaned]; reserved {
		return "", fmt.Errorf("path %q conflicts with a reserved devbox mount path", cleaned)
	}
	if strings.HasPrefix(cleaned, ObjectMountsBaseDir+"/") {
		return "", fmt.Errorf("path %q is inside the reserved object-mounts staging directory", cleaned)
	}
	return cleaned, nil
}

func validateGeeseFSExtraArgs(args []string) error {
	for i, arg := range args {
		if arg == "" {
			return fmt.Errorf("extraArgs[%d] must not be empty", i)
		}
		if strings.ContainsAny(arg, "\x00\r\n") {
			return fmt.Errorf("extraArgs[%d] contains control characters", i)
		}
		if !strings.HasPrefix(arg, "-") {
			return fmt.Errorf("extraArgs[%d] (%q) must be a flag starting with '-'", i, arg)
		}
	}
	return nil
}

func hasCLIFlag(args []string, flag string) bool {
	for _, a := range args {
		if a == flag || strings.HasPrefix(a, flag+"=") {
			return true
		}
	}
	return false
}

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
