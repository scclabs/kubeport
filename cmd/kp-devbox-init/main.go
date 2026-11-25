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

// Command kp-devbox-init is the PID 1 of a DevBox pod. It pins the base image
// identity, assembles the persistent OverlayFS root from the root disk PVC,
// migrates the container's initial submounts, pivots into the overlay, serves
// built-in SSH when enabled, and supervises the user's command until shutdown.
package main

import (
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/scclabs/kubeport/modules/devbox/pkg/initroot"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stderr))
}

// run parses flags and boots the container, returning the managed process exit
// code or 1 if startup fails. Flags must precede "--"; everything after it is
// the user command to supervise.
func run(args []string, stderr *os.File) int {
	logf := func(msg string, kv ...any) {
		_, _ = fmt.Fprintf(stderr, "kp-devbox-init: %s\n", initroot.FormatMessage(msg, kv...))
	}

	fs := flag.NewFlagSet("kp-devbox-init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		root        string
		imageRef    string
		imageDigest string
		lower       string
		installPath string
		gracePeriod time.Duration
		flush       bool
		rebase      bool
		sshListen   string
		sshHostKey  string
		sshAuthKeys string
		sshShell    string
	)
	fs.StringVar(&installPath, "install", "",
		"Copy this binary to the given path and exit; used by the init container that populates the shared volume.")
	fs.StringVar(&root, "root", initroot.DefaultRootDisk,
		"Mount point of the root disk PVC that holds upper/, work/ and merged/.")
	fs.StringVar(&imageRef, "image-ref", os.Getenv("KP_DEVBOX_BASE_IMAGE"),
		"Base image reference the pod was scheduled from; recorded in .meta/base-image.json.")
	fs.StringVar(&imageDigest, "image-digest", os.Getenv("KP_DEVBOX_BASE_IMAGE_DIGEST"),
		"Optional base image digest; verified against the pinned digest once upper/ holds data.")
	fs.StringVar(&lower, "lower", initroot.BaseLower,
		"Path the container's initial / is bound to read-only and used as lowerdir.")
	fs.DurationVar(&gracePeriod, "grace-period", 30*time.Second,
		"How long the managed command gets to exit after SIGTERM before its process group is killed.")
	fs.BoolVar(&rebase, "rebase", false,
		"Discard upper/ and pin the pod's base image as the new lower layer.")
	fs.BoolVar(&flush, "flush", false,
		"Flush the root filesystem and exit; used before taking an online commit snapshot.")
	fs.StringVar(&sshListen, "ssh-listen", "",
		"Address the built-in SSH server binds, e.g. \":22\"; empty disables it.")
	fs.StringVar(&sshHostKey, "ssh-host-key", "",
		"Path to the OpenSSH private host key; defaults to <ssh-dir>/ssh_host_ed25519_key.")
	fs.StringVar(&sshAuthKeys, "ssh-authorized-keys", "",
		"Path to the authorized_keys file; defaults to <ssh-dir>/authorized_keys.")
	fs.StringVar(&sshShell, "ssh-shell", "",
		"Login shell for SSH sessions; empty selects /bin/bash or /bin/sh.")
	if err := fs.Parse(args); err != nil {
		return 1
	}

	if flush {
		if err := initroot.Sync(); err != nil {
			logf("Could not flush the root filesystem", "err", err.Error())
			return 1
		}
		logf("Flushed the root filesystem")
		return 0
	}

	if installPath != "" {
		if err := initroot.Install(installPath); err != nil {
			logf("Could not install kp-devbox-init", "err", err.Error())
			return 1
		}
		logf("Installed kp-devbox-init", "path", installPath)
		return 0
	}

	argv := fs.Args()
	if len(argv) == 0 {
		argv = initroot.DefaultCommand
	}

	var sshOptions *initroot.SSHOptions
	if sshListen != "" {
		sshOptions = &initroot.SSHOptions{
			Listen:             sshListen,
			HostKeyPath:        sshHostKey,
			AuthorizedKeysPath: sshAuthKeys,
			Shell:              sshShell,
		}
	}

	code, err := initroot.Boot(&initroot.BootOptions{
		Root:        root,
		ImageRef:    imageRef,
		ImageDigest: imageDigest,
		Lower:       lower,
		Rebase:      rebase,
		GracePeriod: gracePeriod,
		Command:     initroot.Command{Path: argv[0], Args: argv[1:]},
		SSH:         sshOptions,
		Logf:        logf,
	})
	if err != nil {
		logf("Startup failed", "err", err.Error())
		return 1
	}
	return code
}
