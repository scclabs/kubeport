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

package inferpack

import (
	"errors"
	"fmt"
	"os"
	"path"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	inferv1alpha1 "github.com/scclabs/kubeport/apis/infer/v1alpha1"
	storagev1alpha1 "github.com/scclabs/kubeport/apis/storage/v1alpha1"
	"github.com/scclabs/kubeport/apis/wellknown"
	"github.com/scclabs/kubeport/pkg/kubeutil"
)

const (
	// ObjectMountsVolumeName is the shared EmptyDir carrying GeeseFS FUSE mounts
	// from privileged native sidecars into the serving container.
	ObjectMountsVolumeName = "object-mounts"

	// ObjectMountsBaseDir is the staging directory inside the pod where the
	// shared EmptyDir is mounted (Bidirectional in sidecars, HostToContainer in main).
	ObjectMountsBaseDir = "/var/lib/kubeport/object-mounts"

	// GeeseFSCacheDir is the in-sidecar directory backed by an EmptyDir when
	// local disk caching (cacheSizeGiB > 0) is requested.
	GeeseFSCacheDir = "/var/cache/geesefs"

	// SecretKeyAccessKey and SecretKeySecretKey are the canonical keys in a
	// workspace object-storage credential Secret.
	SecretKeyAccessKey = "access-key"
	SecretKeySecretKey = "secret-key"
)

// DefaultGeeseFSImage is the sidecar image carrying geesefs and fusermount.
const DefaultGeeseFSImage = "ghcr.io/scclabs/kubeport/geesefs:latest"

// GeeseFSImage returns the sidecar image ref (overridable via KP_GEESEFS_IMAGE).
func GeeseFSImage() string {
	if v := strings.TrimSpace(os.Getenv("KP_GEESEFS_IMAGE")); v != "" {
		return v
	}
	return DefaultGeeseFSImage
}

// ErrUnsupportedVolumeKind is returned when an InferService requests an unknown volume kind.
var ErrUnsupportedVolumeKind = errors.New("unsupported infer volume kind")

// ErrObjectMountNotFound is returned when a kind=objectMount volume references
// an ObjectMount CR that is not present in the resolved map.
var ErrObjectMountNotFound = errors.New("objectMount not found")

// ResolvedObjectMount is the normalized S3-compatible bucket mount produced
// from a workspace ObjectMount CR (kind=objectMount).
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
	"/":                 {},
	"/mnt/models":       {},
	ObjectMountsBaseDir: {},
	"/dev/shm":          {},
}

// ValidateObjectMounts validates every InferVolume on svc and resolves all
// direct GeeseFS object mounts (kind=objectMount referencing workspace ObjectMount CRs).
func ValidateObjectMounts(svc *inferv1alpha1.InferService, objectMounts map[string]*storagev1alpha1.ObjectMount) ([]ResolvedObjectMount, error) {
	if svc == nil || len(svc.Spec.Volumes) == 0 {
		return nil, nil
	}

	seenMountPaths := make(map[string]struct{}, len(svc.Spec.Volumes))
	var resolved []ResolvedObjectMount

	for i, v := range svc.Spec.Volumes {
		if strings.TrimSpace(v.Name) == "" {
			return nil, fmt.Errorf("volumes[%d]: name is required", i)
		}
		if err := validateSubPath(v.SubPath); err != nil {
			return nil, fmt.Errorf("volumes[%d] (%s): subPath: %w", i, v.Name, err)
		}

		var mountPath string
		switch v.Kind {
		case "pvc", "sharedVolume", "cloudDisk", "modelVersion":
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
			if om.Spec.CacheSizeGiB < 0 {
				return nil, fmt.Errorf("volumes[%d] (%s): objectMount %q cacheSizeGiB must be non-negative", i, v.Name, om.Name)
			}
			if om.Spec.MemoryLimitMB < 0 {
				return nil, fmt.Errorf("volumes[%d] (%s): objectMount %q memoryLimitMB must be non-negative", i, v.Name, om.Name)
			}
			if err := validateGeeseFSExtraArgs(om.Spec.ExtraArgs); err != nil {
				return nil, fmt.Errorf("volumes[%d] (%s): objectMount %q extraArgs: %w", i, v.Name, om.Name, err)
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
				MemoryLimitMB:       om.Spec.MemoryLimitMB,
				ExtraArgs:           slices.Clone(om.Spec.ExtraArgs),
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

// GeeseFSArgs builds the geesefs CLI arguments for one resolved object mount.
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
// RestartPolicy=Always) running GeeseFS for one object mount plus an optional
// disk-cache EmptyDir volume.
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
		Image:           GeeseFSImage(),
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

// ApplyObjectMounts wires GeeseFS native sidecars, the shared HostToContainer
// propagation volume, KP_OBJECT_MOUNT_<NAME> staging path env vars, and (when
// spec.command is set) symlink creation at mountPath onto pod.
func ApplyObjectMounts(pod *corev1.Pod, mounts []ResolvedObjectMount) {
	if pod == nil || len(mounts) == 0 || len(pod.Spec.Containers) == 0 {
		return
	}
	pod.Spec.Volumes = append(pod.Spec.Volumes, corev1.Volume{
		Name:         ObjectMountsVolumeName,
		VolumeSource: corev1.VolumeSource{EmptyDir: &corev1.EmptyDirVolumeSource{}},
	})
	hostToContainer := corev1.MountPropagationHostToContainer
	mainC := &pod.Spec.Containers[0]
	mainC.VolumeMounts = append(mainC.VolumeMounts, corev1.VolumeMount{
		Name:             ObjectMountsVolumeName,
		MountPath:        ObjectMountsBaseDir,
		MountPropagation: &hostToContainer,
		ReadOnly:         false,
	})
	for i := range mounts {
		m := &mounts[i]
		sidecar, cacheVol := GeeseFSSidecar(m)
		pod.Spec.InitContainers = append(pod.Spec.InitContainers, sidecar)
		if cacheVol != nil {
			pod.Spec.Volumes = append(pod.Spec.Volumes, *cacheVol)
		}
		envName := "KP_OBJECT_MOUNT_" + strings.ToUpper(strings.ReplaceAll(wellknown.SanitizeName(m.Name), "-", "_"))
		mainC.Env = append(mainC.Env, corev1.EnvVar{Name: envName, Value: m.StagingPath})
	}
	// Only wrap when an explicit Command is configured so images relying on
	// their built-in ENTRYPOINT + Args never treat flag Args as a binary name.
	if len(mainC.Command) > 0 {
		mainC.Command, mainC.Args = wrapCommandWithObjectMountLinks(mainC.Command, mainC.Args, mounts)
	}
}

func wrapCommandWithObjectMountLinks(command, args []string, mounts []ResolvedObjectMount) (outCommand, outArgs []string) {
	if len(mounts) == 0 || len(command) == 0 {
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

	if len(command) == 3 && (command[0] == "/bin/sh" || command[0] == "sh") && command[1] == "-c" && len(args) == 0 {
		return []string{command[0], command[1], prelude + "\n" + command[2]}, nil
	}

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
		return "", fmt.Errorf("path %q conflicts with a reserved infer mount path", cleaned)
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
