//go:build linux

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

package initroot

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"
)

func lgetxattr(path, attr string) ([]byte, error) {
	buf := make([]byte, 256)
	n, err := unix.Lgetxattr(path, attr, buf)
	if err != nil {
		return nil, err
	}
	return buf[:n], nil
}

// Setup assembles the overlay root, migrates the container's submounts and
// pivots into it. When it returns the process runs inside the persistent
// root and drops mount capabilities.
func Setup(p Paths) error {
	if err := CheckOverlaySupport(p); err != nil {
		return err
	}
	if err := EnsureLayout(p.Root); err != nil {
		return err
	}

	if err := unix.Mount("", "/", "", unix.MS_PRIVATE|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("make mounts private: %w", err)
	}

	if err := os.MkdirAll(p.Lower, 0o755); err != nil {
		return fmt.Errorf("create base-lower: %w", err)
	}
	if err := unix.Mount("/", p.Lower, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
		return fmt.Errorf("bind initial root to base-lower: %w", err)
	}
	if err := unix.Mount("", p.Lower, "", unix.MS_BIND|unix.MS_REMOUNT|unix.MS_RDONLY, ""); err != nil {
		return fmt.Errorf("remount base-lower read-only: %w", err)
	}
	for _, dir := range []string{filepath.Join(p.Lower, strings.TrimSuffix(p.Root, "/")), filepath.Join(p.Lower, RunDirPrefix)} {
		_ = unix.Unmount(dir, unix.MNT_DETACH)
	}

	if err := unix.Mount("overlay", p.Merged(), "overlay", 0, p.Options()); err != nil {
		return fmt.Errorf("mount overlay at %s: %w", p.Merged(), err)
	}

	if err := migrateSubmounts(p); err != nil {
		return err
	}
	if err := pivotRoot(p); err != nil {
		return err
	}
	return DropCapabilities()
}

func migrateSubmounts(p Paths) error {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return fmt.Errorf("open mountinfo: %w", err)
	}
	defer func() { _ = f.Close() }()

	entries, err := ParseMountInfo(f)
	if err != nil {
		return err
	}

	for _, entry := range SubmountsUnderRoot(entries, p.Root, RunDirPrefix) {
		target := filepath.Join(p.Merged(), entry.Target)
		if err := ensurePlaceholder(filepath.Dir(target), filepath.Base(target), entry.Target, entry.FSType); err != nil {
			return err
		}
		if err := unix.Mount(entry.Target, target, "", unix.MS_BIND|unix.MS_REC, ""); err != nil {
			return fmt.Errorf("bind mount %s: %w", entry.Target, err)
		}
	}
	return nil
}

// ensurePlaceholder creates an empty file or directory at the bind target when
// the path is not already present in the overlay. Directory mounts (such as
// /workspace, /tmp, /var/tmp, /run/kp-devbox-ssh, user PVCs, and devpts) are
// detected via os.Stat(src) so minimal images lacking those paths work cleanly.
func ensurePlaceholder(dir, name, src, fsType string) error {
	target := filepath.Join(dir, name)
	if _, err := os.Lstat(target); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("stat %s: %w", target, err)
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create parent of %s: %w", target, err)
	}
	if fsType == "devpts" {
		return os.Mkdir(target, 0o755)
	}
	if info, err := os.Stat(src); err == nil && info.IsDir() {
		return os.Mkdir(target, 0o755)
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("create placeholder %s: %w", target, err)
	}
	return f.Close()
}

func pivotRoot(p Paths) error {
	oldRoot := filepath.Join(p.Merged(), ".old_root")
	if err := os.MkdirAll(oldRoot, 0o700); err != nil {
		return fmt.Errorf("create .old_root: %w", err)
	}
	if err := unix.PivotRoot(p.Merged(), oldRoot); err != nil {
		return fmt.Errorf("pivot_root to %s: %w", p.Merged(), err)
	}
	if err := unix.Chdir("/"); err != nil {
		return fmt.Errorf("chdir to new root: %w", err)
	}
	if err := unix.Unmount("/.old_root", unix.MNT_DETACH); err != nil {
		return fmt.Errorf("detach old root: %w", err)
	}
	if err := os.Remove("/.old_root"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("remove old root mountpoint: %w", err)
	}
	return nil
}

// DropCapabilities removes the capabilities kp-devbox-init needed for mounting
// so the long-running PID 1 cannot remount or bypass the new root.
func DropCapabilities() error {
	var errs []error
	for _, capability := range []int{unix.CAP_SYS_ADMIN, unix.CAP_SYS_MODULE, unix.CAP_SYS_PTRACE, unix.CAP_SYS_CHROOT, unix.CAP_SETUID, unix.CAP_SETGID} {
		if err := unix.Prctl(unix.PR_CAPBSET_DROP, uintptr(capability), 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) && !errors.Is(err, unix.EPERM) {
			errs = append(errs, fmt.Errorf("drop capability %d from bounding set: %w", capability, err))
		}
	}

	caps := unix.CapUserHeader{Version: unix.LINUX_CAPABILITY_VERSION_3}
	data := [2]unix.CapUserData{}
	if err := unix.Capget(&caps, &data[0]); err != nil {
		return errors.Join(append(errs, fmt.Errorf("read capabilities: %w", err))...)
	}
	mask := uint32(1)<<unix.CAP_SYS_ADMIN | uint32(1)<<unix.CAP_SYS_MODULE | uint32(1)<<unix.CAP_SYS_PTRACE | uint32(1)<<unix.CAP_SYS_CHROOT | uint32(1)<<unix.CAP_SETUID | uint32(1)<<unix.CAP_SETGID
	for i := range data {
		data[i].Effective &^= mask
		data[i].Permitted &^= mask
		data[i].Inheritable &^= mask
	}
	if err := unix.Capset(&caps, &data[0]); err != nil && !errors.Is(err, unix.EPERM) {
		errs = append(errs, fmt.Errorf("clear capabilities: %w", err))
	}
	if err := unix.Prctl(unix.PR_CAP_AMBIENT, unix.PR_CAP_AMBIENT_CLEAR_ALL, 0, 0, 0); err != nil && !errors.Is(err, unix.EINVAL) {
		errs = append(errs, fmt.Errorf("clear ambient capabilities: %w", err))
	}
	return errors.Join(errs...)
}

// Sync flushes dirty pages to the root disk before a snapshot or shutdown.
func Sync() error {
	fd, err := unix.Open("/", unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		unix.Sync()
		return fmt.Errorf("open / for syncfs: %w", err)
	}
	defer func() { _ = unix.Close(fd) }()
	if err := unix.Syncfs(fd); err != nil {
		unix.Sync()
		return fmt.Errorf("syncfs root: %w", err)
	}
	return nil
}
