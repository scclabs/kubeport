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

package cmd

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/domain/compiler"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// NewDevBoxCommand builds `kpctl devbox` commands.
func NewDevBoxCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "devbox",
		Aliases: []string{"db"},
		Short:   "Manage composed interactive DevBox environments, resize flavors, SSH, and snapshots",
	}
	c.AddCommand(
		newDevBoxCreate(a),
		newSimpleListCmd(a, "List DevBoxes in the namespace", "devboxes"),
		newSimpleGetCmd[domainv1.DevBoxView](a, "Get DevBox details, resources, mounts, and SSH connection info", "devboxes"),
		newSimpleDeleteCmd(a, "Delete a DevBox and cascade companion SSHRoute", "devboxes"),
		newDevBoxSSH(a),
		newNoBodyActionCmd[domainv1.DevBoxView](a, "start", "Start a stopped DevBox", "devboxes"),
		newNoBodyActionCmd[domainv1.DevBoxView](a, "stop", "Stop a running DevBox", "devboxes"),
		newNoBodyActionCmd[domainv1.DevBoxView](a, "restart", "Restart a DevBox", "devboxes"),
		newNoBodyActionCmd[domainv1.DevBoxView](a, "reset-rootdisk", "Reset a DevBox OverlayFS rootDisk", "devboxes"),
		newDevBoxResize(a),
		newDevBoxCommit(a),
		newDevBoxLogs(a),
		newDevBoxExec(a),
	)
	return c
}

func newDevBoxCreate(a *ui.Attributes) *cobra.Command {
	var image, instanceType, resourcePool, rootDiskSize, rootDiskSC, cpu, memory string
	var gpus, idleMinutes, rootDiskRetention int
	var volumes, envs, sshKeys, ports []string
	var sshEnabled, noDefaultSSHKeys bool

	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a DevBox using InstanceType, volumes, and SSH composition",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			volSpecs, err := parseVolumeSpecs(volumes)
			if err != nil {
				return err
			}
			envSpecs, err := parseEnvVarSpecs(envs)
			if err != nil {
				return err
			}
			var portSpecs []domainv1.DevBoxPort
			for _, ps := range ports {
				pName, portRaw, ok := strings.Cut(ps, ":")
				pNum, pErr := strconv.Atoi(portRaw)
				if !ok || pName == "" || pErr != nil || pNum <= 0 {
					return &ui.Error{Code: "INVALID_FLAG", Message: fmt.Sprintf("invalid port %q (expected name:port)", ps)}
				}
				portSpecs = append(portSpecs, domainv1.DevBoxPort{Name: pName, Port: pNum, Protocol: "HTTP"})
			}
			var rootDisk *domainv1.DevBoxRootDiskSpec
			if rootDiskSize != "" || rootDiskSC != "" || cmd.Flags().Changed("root-disk-retention-days") {
				rootDisk = &domainv1.DevBoxRootDiskSpec{Size: rootDiskSize, StorageClassName: rootDiskSC}
				if cmd.Flags().Changed("root-disk-retention-days") {
					days := rootDiskRetention
					rootDisk.RetentionDaysAfterStop = &days
				}
			}
			req := domainv1.DevBoxCreateRequest{
				Name:                args[0],
				Image:               image,
				InstanceType:        instanceType,
				ResourcePool:        resourcePool,
				RootDisk:            rootDisk,
				Volumes:             volSpecs,
				Env:                 envSpecs,
				Ports:               portSpecs,
				IdleShutdownMinutes: idleMinutes,
			}
			if cpu != "" || memory != "" || gpus > 0 {
				req.Resources = &domainv1.ResourceSpec{CPU: cpu, Memory: memory, GPUs: gpus}
			}
			if sshEnabled || len(sshKeys) > 0 {
				authorizedKeys := append([]string(nil), sshKeys...)
				if !noDefaultSSHKeys && len(authorizedKeys) == 0 {
					authorizedKeys = defaultSSHPublicKeys()
				}
				req.SSH = &domainv1.DevBoxSSHConfig{Enabled: true, AuthorizedKeys: authorizedKeys}
			}
			var out domainv1.DevBoxView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "devboxes"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&image, "image", "", "container image (required)")
	c.Flags().StringVar(&instanceType, "instance-type", "", "InstanceType compute flavor name")
	c.Flags().StringVar(&resourcePool, "resource-pool", "", "optional ResourcePool constraint")
	c.Flags().StringVar(&cpu, "cpu", "", "explicit CPU fallback when InstanceType is omitted")
	c.Flags().StringVar(&memory, "memory", "", "explicit memory fallback (e.g. 16Gi)")
	c.Flags().IntVar(&gpus, "gpus", 0, "explicit GPU count fallback")
	c.Flags().StringVar(&rootDiskSize, "root-disk-size", "", "OverlayFS rootDisk size (e.g. 80Gi)")
	c.Flags().StringVar(&rootDiskSC, "root-disk-sc", "", "rootDisk StorageClass override")
	c.Flags().IntVar(&rootDiskRetention, "root-disk-retention-days", 0, "release the DevBox after N days stopped (0 keeps it)")
	c.Flags().StringSliceVar(&volumes, "volume", nil, "volume mount name:/mount/path[:ro]")
	c.Flags().StringSliceVar(&envs, "env", nil, "environment variable KEY=VALUE")
	c.Flags().StringSliceVar(&ports, "port", nil, "exposed port name:port")
	c.Flags().BoolVar(&sshEnabled, "ssh", true, "enable SSH access and SSHRoute projection")
	c.Flags().StringSliceVar(&sshKeys, "ssh-key", nil, "authorized SSH public keys (defaults to ~/.ssh/id_{ed25519,ecdsa,rsa}.pub)")
	c.Flags().BoolVar(&noDefaultSSHKeys, "no-default-ssh-keys", false, "do not auto-add ~/.ssh/id_{ed25519,ecdsa,rsa}.pub when --ssh-key is empty")
	c.Flags().IntVar(&idleMinutes, "idle-shutdown-minutes", 0, "auto-stop after N idle minutes")
	_ = c.MarkFlagRequired("image")
	return c
}

func newDevBoxSSH(a *ui.Attributes) *cobra.Command {
	var dryRun bool
	c := &cobra.Command{
		Use:   "ssh NAME",
		Short: "Print or open an interactive SSH session using the DevBox SSHRoute command",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var view domainv1.DevBoxView
			if err := cl.Get(cmd.Context(), cl.NamespacedPath(true, "devboxes", args[0]), &view); err != nil {
				return err
			}
			if view.SSHCommand == "" {
				return &ui.Error{
					Code:    "SSH_NOT_AVAILABLE",
					Message: "DevBox " + args[0] + " does not have an active SSHGateway route command",
					Hint:    "ensure ssh.enabled=true with an authorized key (`--ssh-key` or ~/.ssh/id_ed25519.pub) and an SSHGateway is configured, or use `kpctl devbox exec`",
				}
			}
			if dryRun || a.Agent {
				return emit(a, map[string]any{"name": view.Name, "sshCommand": view.SSHCommand, "sshRouteName": view.SSHRouteName})
			}
			c := exec.CommandContext(cmd.Context(), "sh", "-c", view.SSHCommand) // #nosec G204 -- user-initiated interactive SSH command returned by kp-apiserver
			c.Stdin = cmd.InOrStdin()
			c.Stdout = cmd.OutOrStdout()
			c.Stderr = cmd.ErrOrStderr()
			return c.Run()
		}),
	}
	c.Flags().BoolVar(&dryRun, "dry-run", false, "print SSH command without launching ssh")
	return c
}

func newDevBoxResize(a *ui.Attributes) *cobra.Command {
	var instanceType, resourcePool, cpu, memory string
	var gpus int
	c := &cobra.Command{
		Use:   "resize NAME",
		Short: "Change DevBox InstanceType or resources cleanly via split-SSA",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.DevBoxResizeRequest{
				InstanceType: instanceType,
				ResourcePool: resourcePool,
			}
			if instanceType == "" && (cpu != "" || memory != "" || cmd.Flags().Changed("gpus")) {
				req.Resources = &domainv1.ResourceSpec{CPU: cpu, Memory: memory, GPUs: gpus}
			}
			var out domainv1.DevBoxView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "devboxes", args[0])+":resize", req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&instanceType, "instance-type", "", "target InstanceType flavor (e.g. cpu-16c61g)")
	c.Flags().StringVar(&resourcePool, "resource-pool", "", "optional target ResourcePool")
	c.Flags().StringVar(&cpu, "cpu", "", "explicit CPU fallback")
	c.Flags().StringVar(&memory, "memory", "", "explicit memory fallback")
	c.Flags().IntVar(&gpus, "gpus", 0, "explicit GPU fallback")
	return c
}

func newDevBoxCommit(a *ui.Attributes) *cobra.Command {
	var repo, tag, compression, consistency, author, comment string
	var prewarm, rebase bool
	c := &cobra.Command{
		Use:   "commit NAME",
		Short: "Snapshot a DevBox into an OCI container image via DevBoxCommit",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := domainv1.DevBoxCommitRequest{
				Repository:  repo,
				Tag:         tag,
				Compression: compression,
				Consistency: consistency,
				Prewarm:     prewarm,
				Rebase:      rebase,
				Author:      author,
				Comment:     comment,
			}
			var out domainv1.DevBoxCommitView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "devboxes", args[0])+":commit", req, &out); err != nil {
				return err
			}
			if a.Wait {
				waited, err := waitDevBoxCommit(cmd.Context(), cl, args[0], out.CommitName, a.Timeout.Duration)
				if err != nil {
					return err
				}
				out = waited
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&repo, "repository", "", "destination OCI repository (required)")
	c.Flags().StringVar(&tag, "tag", "latest", "image tag")
	c.Flags().StringVar(&compression, "compression", "", "compression: zstd|gzip|zstd:chunked")
	c.Flags().StringVar(&consistency, "consistency", "", "snapshot mode: Sync|Freeze|OfflineOnly")
	c.Flags().BoolVar(&prewarm, "prewarm", false, "create cluster ImagePrewarm after commit")
	c.Flags().BoolVar(&rebase, "rebase", false, "rebase DevBox onto committed image")
	c.Flags().StringVar(&author, "author", "", "OCI image author")
	c.Flags().StringVar(&comment, "comment", "", "OCI image commit comment")
	_ = c.MarkFlagRequired("repository")
	return c
}

func waitDevBoxCommit(ctx context.Context, cl *apiclient.Client, boxName, commitName string, timeout time.Duration) (domainv1.DevBoxCommitView, error) {
	if timeout <= 0 {
		timeout = ui.DefaultWaitTimeout
	}
	deadline := time.Now().Add(timeout)
	path := cl.NamespacedPath(true, "devboxes", boxName, "commits", commitName)
	for {
		var view domainv1.DevBoxCommitView
		if err := cl.Get(ctx, path, &view); err == nil {
			switch strings.ToLower(view.Phase) {
			case "ready", "succeeded", "completed", "done":
				return view, nil
			case "failed", "error":
				return view, &ui.Error{
					Code:    "COMMIT_FAILED",
					Message: fmt.Sprintf("DevBoxCommit %s entered phase %q", commitName, view.Phase),
				}
			}
		}
		if time.Now().After(deadline) {
			return domainv1.DevBoxCommitView{}, &ui.Error{
				Code:      "WAIT_TIMEOUT",
				Message:   "timed out waiting for DevBoxCommit " + commitName,
				Retryable: true,
			}
		}
		select {
		case <-ctx.Done():
			return domainv1.DevBoxCommitView{}, ctx.Err()
		case <-time.After(1500 * time.Millisecond):
		}
	}
}

func newDevBoxLogs(a *ui.Attributes) *cobra.Command {
	var container string
	var tail int
	var follow, previous bool
	c := &cobra.Command{
		Use:   "logs NAME",
		Short: "Stream logs from a DevBox pod",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			return streamResourceLogs(cmd, a, "devboxes", args[0], container, tail, follow, previous, 0, false)
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	c.Flags().IntVar(&tail, "tail", 200, "trailing log lines")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow log stream")
	c.Flags().BoolVar(&previous, "previous", false, "read previous crashed container logs")
	return c
}

func newDevBoxExec(a *ui.Attributes) *cobra.Command {
	var container string
	c := &cobra.Command{
		Use:   "exec NAME -- COMMAND...",
		Short: "Run a non-interactive command inside a DevBox",
		Args:  cobra.MinimumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 {
				return &ui.Error{Code: "INVALID_ARGS", Message: "expected `kpctl devbox exec NAME -- COMMAND...`"}
			}
			return execResourceCmd(cmd, a, "devboxes", args[0], container, 0, false, args[1:])
		}),
	}
	c.Flags().StringVarP(&container, "container", "c", "", "container name")
	return c
}

// defaultSSHPublicKeys returns the caller's standard OpenSSH public keys from
// ~/.ssh so `kpctl devbox create` produces a working SSHRoute without a
// separate key-registration round-trip.
func defaultSSHPublicKeys() []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	return sshPublicKeysFromDir(filepath.Join(home, ".ssh"))
}

// sshPublicKeysFromDir loads id_ed25519.pub, id_ecdsa.pub and id_rsa.pub from
// dir. Unreadable or unsupported keys are skipped so a stray file never breaks
// creation.
func sshPublicKeysFromDir(dir string) []string {
	var keys []string
	for _, name := range []string{"id_ed25519.pub", "id_ecdsa.pub", "id_rsa.pub"} {
		raw, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		key, err := compiler.ValidateSSHPublicKey(string(raw))
		if err != nil {
			continue
		}
		keys = append(keys, key)
	}
	return keys
}
