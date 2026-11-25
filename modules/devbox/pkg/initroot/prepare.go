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
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

const (
	// DefaultRootDisk is where the kubelet mounts the root disk PVC in the
	// DevBox container.
	DefaultRootDisk = "/mnt/.kp-rootdisk"
	// RunDirPrefix is the runtime directory holding base-lower, excluded from
	// submount migration and lowerdir.
	RunDirPrefix = "/run/kp-devbox"
	// BaseLower is where the container's initial / is bound read-only.
	BaseLower = RunDirPrefix + "/base-lower"
)

// DefaultCommand keeps the container alive when the image has no long-running
// entrypoint of its own.
var DefaultCommand = []string{"sleep", "infinity"}

// OpaqueFlusher publishes overlay metadata the unprivileged snapshot builder
// cannot read itself. The descriptors it holds stay valid after pivot_root.
type OpaqueFlusher interface {
	Refresh() ([]string, error)
	WriteGeneration(GenerationMeta) error
	Close() error
}

// BootOptions is the resolved configuration for one container start.
type BootOptions struct {
	Root        string
	ImageRef    string
	ImageDigest string
	Lower       string
	Rebase      bool
	GracePeriod time.Duration
	Command     Command
	SSH         *SSHOptions
	Logf        LogFunc

	// Injectable hooks for tests.
	SetupFn      func(Paths) error
	Starter      Starter
	OpenSnapshot func(string) (OpaqueFlusher, error)
	SyncFn       func() error
}

func (o *BootOptions) logf(msg string, kv ...any) {
	if o.Logf != nil {
		o.Logf(msg, kv...)
	}
}

// Boot runs the init sequence: pin the base image, assemble the overlay,
// pivot into it, supervise the user command and checkpoint on exit.
func Boot(opts *BootOptions) (int, error) {
	if opts == nil {
		return 1, errors.New("boot options are required")
	}
	resolved := *opts
	if err := validateBootOptions(&resolved); err != nil {
		return 1, err
	}
	if resolved.SetupFn == nil {
		resolved.SetupFn = Setup
	}
	if resolved.Starter == nil {
		resolved.Starter = DefaultStarter
	}
	if resolved.OpenSnapshot == nil {
		resolved.OpenSnapshot = func(root string) (OpaqueFlusher, error) {
			return OpenOpaqueSnapshot(root)
		}
	}
	if resolved.SyncFn == nil {
		resolved.SyncFn = Sync
	}
	if resolved.Command.Env == nil {
		resolved.Command.Env = os.Environ()
	}

	pin := PinBaseImage
	if resolved.Rebase {
		pin = RebaseUpper
	}
	meta, err := pin(resolved.Root, resolved.ImageRef, resolved.ImageDigest)
	if err != nil {
		return 1, err
	}
	if err := WriteBaseImageMeta(resolved.Root, meta); err != nil {
		return 1, fmt.Errorf("persist base image meta: %w", err)
	}
	resolved.logf("Pinned base image", "imageRef", meta.ImageRef, "imageDigest", meta.ImageDigest, "rebaseCount", meta.RebaseCount)

	if err := EnsureLayout(resolved.Root); err != nil {
		return 1, err
	}

	generation, err := nextGeneration(resolved.Root)
	if err != nil {
		return 1, err
	}

	snapshot, err := resolved.OpenSnapshot(resolved.Root)
	if err != nil {
		return 1, err
	}
	defer func() { _ = snapshot.Close() }()

	if err := snapshot.WriteGeneration(generation); err != nil {
		return 1, err
	}

	paths := Paths{Root: resolved.Root, Lower: resolved.Lower}
	if err := resolved.SetupFn(paths); err != nil {
		return 1, err
	}
	resolved.logf("Root filesystem assembled", "upper", paths.Upper(), "merged", paths.Merged())

	flush := func() error {
		dirs, err := snapshot.Refresh()
		if err != nil {
			return fmt.Errorf("refresh opaque index: %w", err)
		}
		resolved.logf("Refreshed opaque directory index", "opaqueDirs", len(dirs))
		return resolved.SyncFn()
	}

	accessCtx, stopAccess := context.WithCancel(context.Background())
	defer stopAccess()
	if resolved.SSH != nil {
		startSSH(accessCtx, resolved.SSH, resolved.logf)
	}

	code, runErr := Run(resolved.Command, resolved.Starter, ShutdownConfig{
		GracePeriod: resolved.GracePeriod,
		Flush:       flush,
		Logf:        resolved.Logf,
	})

	generation.CleanUnmount = true
	if err := snapshot.WriteGeneration(generation); err != nil {
		resolved.logf("Could not mark clean unmount", "err", err.Error())
	}
	return code, runErr
}

func validateBootOptions(opts *BootOptions) error {
	var errs []error
	if !filepath.IsAbs(opts.Root) {
		errs = append(errs, fmt.Errorf("root disk path %q must be absolute", opts.Root))
	}
	if opts.ImageRef == "" {
		errs = append(errs, errors.New("base image reference is required"))
	}
	if opts.Lower == "" {
		errs = append(errs, errors.New("lower mount path is required"))
	}
	return errors.Join(errs...)
}

func nextGeneration(root string) (GenerationMeta, error) {
	current, err := ReadGenerationMeta(root)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return GenerationMeta{}, err
	}
	next := GenerationMeta{MountedAt: time.Now().UTC(), CleanUnmount: false}
	if current != nil {
		next.Generation = current.Generation + 1
	}
	return next, nil
}
