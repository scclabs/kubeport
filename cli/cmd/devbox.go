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
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// NewDevboxCommand builds `kpctl devbox`.
func NewDevboxCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "devbox",
		Aliases: []string{"db"},
		Short:   "Interactive dev machines: create, start, stop, resize, ssh",
	}
	c.AddCommand(
		newDevboxCreate(a),
		simpleList(a, "devboxes", "List devboxes with phase, node and SSH coordinates"),
		newDevboxLifecycle(a, "start"),
		newDevboxLifecycle(a, "stop"),
		newDevboxLifecycle(a, "delete"),
		newDevboxResize(a),
		newDevboxSSH(a),
		newDevboxLogs(a),
	)
	return c
}

func newDevboxCreate(a *ui.Attributes) *cobra.Command {
	var (
		image         string
		instanceType  string
		pool          string
		queue         string
		workspace     string
		systemDisk    int32
		idleMinutes   int32
		suspend       bool
		volumeFlags   []string
		pvcMounts     []string
		sharedVolumes []string
		cloudDisks    []string
	)
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a devbox (image, pool, flavor, and volumes auto-default when omitted)",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			ws := workspace
			if ws == "" {
				ws = cl.Workspace
			}
			if ws == "" {
				return &ui.Error{Code: "NO_WORKSPACE", Message: "no workspace selected", Hint: "pass --workspace or set KP_WORKSPACE"}
			}
			volumes, err := parseDevboxVolumes(volumeFlags, pvcMounts, sharedVolumes, cloudDisks)
			if err != nil {
				return &ui.Error{Code: "BAD_ARGS", Message: err.Error()}
			}
			body := map[string]any{
				"name":      args[0],
				"workspace": ws,
			}
			if image != "" {
				body["image"] = image
			}
			if instanceType != "" {
				body["instanceType"] = instanceType
			}
			if pool != "" {
				body["resourcePool"] = pool
			}
			if queue != "" {
				body["queue"] = queue
			}
			if systemDisk > 0 {
				body["systemDiskGiB"] = systemDisk
			}
			if cmd.Flags().Changed("idle-shutdown") {
				body["idleShutdownMinutes"] = idleMinutes
			}
			if suspend {
				body["suspend"] = true
			}
			if len(volumes) > 0 {
				body["volumes"] = volumes
			}
			return createAndMaybeWait(a, cmd, cl, "/v1/devboxes", body, "devbox")
		}),
	}
	c.Flags().StringVar(&image, "image", "", "image reference (optional; defaults to cluster default devbox ClusterImage)")
	c.Flags().StringVarP(&instanceType, "instance-type", "t", "", "compute flavor (optional; defaults to smallest compatible flavor)")
	c.Flags().StringVarP(&pool, "pool", "p", "", "resource pool (optional; auto-selected when omitted)")
	c.Flags().StringVar(&queue, "queue", "", "workload queue (optional; defaults to ondemand, spot is rejected)")
	c.Flags().StringVarP(&workspace, "workspace", "w", "", "tenant workspace")
	c.Flags().Int32Var(&systemDisk, "system-disk-gib", 0, "persistent system disk size in GiB (optional; defaults to 100)")
	c.Flags().Int32Var(&idleMinutes, "idle-shutdown", 30, "auto-suspend after this many idle minutes (0 = never)")
	c.Flags().BoolVar(&suspend, "suspended", false, "create without starting")
	c.Flags().StringArrayVarP(&volumeFlags, "volume", "v", nil, "mount a volume (kind auto-detected): NAME[:MOUNT_PATH[:ro]] (repeatable)")
	c.Flags().StringArrayVar(&pvcMounts, "pvc", nil, "mount a PersistentVolumeClaim: NAME[:MOUNT_PATH[:ro]] (repeatable)")
	c.Flags().StringArrayVar(&sharedVolumes, "shared-volume", nil, "mount a SharedVolume: NAME[:MOUNT_PATH[:ro]] (repeatable)")
	c.Flags().StringArrayVar(&cloudDisks, "cloud-disk", nil, "mount a CloudDisk: NAME[:MOUNT_PATH[:ro]] (repeatable)")
	return c
}

func parseDevboxVolumes(volumeFlags, pvcMounts, sharedVolumes, cloudDisks []string) ([]map[string]any, error) {
	volumes := make([]map[string]any, 0, len(volumeFlags)+len(pvcMounts)+len(sharedVolumes)+len(cloudDisks))
	groups := []struct {
		flag  string
		kind  string
		specs []string
	}{
		{flag: "--volume", kind: "", specs: volumeFlags},
		{flag: "--pvc", kind: "pvc", specs: pvcMounts},
		{flag: "--shared-volume", kind: "sharedVolume", specs: sharedVolumes},
		{flag: "--cloud-disk", kind: "cloudDisk", specs: cloudDisks},
	}
	for _, g := range groups {
		for _, spec := range g.specs {
			v, err := parseVolumeFlag(g.flag, g.kind, spec)
			if err != nil {
				return nil, err
			}
			volumes = append(volumes, v)
		}
	}
	return volumes, nil
}

func parseVolumeFlag(flagName, kind, raw string) (map[string]any, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return nil, fmt.Errorf("%s requires NAME[:MOUNT_PATH[:ro]]", flagName)
	}
	if len(parts) > 3 {
		return nil, fmt.Errorf("invalid %s %q: expected NAME[:MOUNT_PATH[:ro]]", flagName, raw)
	}
	name := strings.TrimSpace(parts[0])
	vol := map[string]any{"name": name}
	if kind != "" {
		vol["kind"] = kind
	}
	if len(parts) >= 2 && strings.TrimSpace(parts[1]) != "" {
		vol["mountPath"] = strings.TrimSpace(parts[1])
	}
	if len(parts) == 3 {
		switch strings.ToLower(strings.TrimSpace(parts[2])) {
		case "ro", "readonly", "true":
			vol["readOnly"] = true
		case "rw", "false", "":
		default:
			return nil, fmt.Errorf("invalid %s mode %q: expected ro or rw", flagName, parts[2])
		}
	}
	return vol, nil
}

// newDevboxLifecycle builds start / stop / delete.
func newDevboxLifecycle(a *ui.Attributes, verb string) *cobra.Command {
	short := map[string]string{
		"start":  "Start a suspended devbox",
		"stop":   "Suspend a devbox, keeping its system disk",
		"delete": "Delete a devbox and its system disk",
	}[verb]
	return &cobra.Command{
		Use:   verb + " NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			path := "/v1/devboxes/" + url.PathEscape(args[0])
			var out any
			if verb == "delete" {
				if err := cl.Delete(cmd.Context(), path, &out); err != nil {
					return err
				}
				return emit(a, out)
			}
			if err := cl.Post(cmd.Context(), path+":"+verbAction(verb), nil, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// verbAction maps a CLI verb onto kp-apiserver's action vocabulary. They happen to
// share names; keeping the function means a future verb that does not (such as
// a `hibernate` alias) has one place to land.
func verbAction(verb string) string {
	switch verb {
	case "start":
		return "resume"
	default:
		return verb
	}
}

func newDevboxResize(a *ui.Attributes) *cobra.Command {
	var instanceType, pool string
	c := &cobra.Command{
		Use:   "resize NAME",
		Short: "Change the instance type (and optionally resource pool), including between CPU and GPU pools",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"instanceType": instanceType}
			if pool != "" {
				body["resourcePool"] = pool
			}
			path := "/v1/devboxes/" + url.PathEscape(args[0]) + ":resize"
			if err := cl.Post(cmd.Context(), path, body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVarP(&instanceType, "instance-type", "t", "", "new compute flavor (required)")
	c.Flags().StringVarP(&pool, "pool", "p", "", "optional target resource pool (e.g. switch between CPU and GPU pools)")
	return c
}

type devboxSSHInfo struct {
	Phase   string `json:"phase"`
	SSHHost string `json:"sshHost"`
	SSHPort int32  `json:"sshPort"`
	Spec    struct {
		Suspend *bool `json:"suspend"`
	} `json:"spec"`
	Status struct {
		Phase   string `json:"phase"`
		SSHHost string `json:"sshHost"`
		SSHPort int32  `json:"sshPort"`
	} `json:"status"`
}

func extractDevboxSSH(info *devboxSSHInfo) (phase, host string, port int32) {
	phase = info.Status.Phase
	if phase == "" {
		phase = info.Phase
	}
	host = info.Status.SSHHost
	if host == "" {
		host = info.SSHHost
	}
	port = info.Status.SSHPort
	if port == 0 {
		port = info.SSHPort
	}
	return phase, host, port
}

func newDevboxSSH(a *ui.Attributes) *cobra.Command {
	var (
		sshUser string
		noWake  bool
	)
	c := &cobra.Command{
		Use:   "ssh NAME [-- COMMAND...]",
		Short: "Open an SSH session (or run a command) through the cluster gateway; auto-wakes suspended devboxes",
		Args:  cobra.MinimumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var info devboxSSHInfo
			if err := cl.Get(cmd.Context(), "/v1/devboxes/"+url.PathEscape(args[0]), &info); err != nil {
				return err
			}
			phase, host, port := extractDevboxSSH(&info)
			suspended := strings.EqualFold(phase, "Paused") || (info.Spec.Suspend != nil && *info.Spec.Suspend)
			if suspended && !noWake {
				var resumeOut any
				if err := cl.Post(cmd.Context(), "/v1/devboxes/"+url.PathEscape(args[0])+":resume", nil, &resumeOut); err != nil {
					return err
				}
				timeout := a.Timeout.Duration
				if timeout <= 0 {
					timeout = 2 * time.Minute
				}
				waited, err := waitFor(cmd.Context(), timeout, "devbox "+args[0]+" SSH endpoint", func(ctx context.Context) (bool, any, error) {
					var cur devboxSSHInfo
					if err := cl.Get(ctx, "/v1/devboxes/"+url.PathEscape(args[0]), &cur); err != nil {
						return false, nil, err
					}
					curPhase, curHost, curPort := extractDevboxSSH(&cur)
					if strings.EqualFold(curPhase, "Failed") {
						return false, nil, &ui.Error{Code: "DEVBOX_FAILED", Message: "devbox " + args[0] + " failed while resuming"}
					}
					if strings.EqualFold(curPhase, "Running") && curHost != "" && curPort > 0 {
						return true, cur, nil
					}
					return false, cur, nil
				})
				if err != nil {
					return err
				}
				if updated, ok := waited.(devboxSSHInfo); ok {
					_, host, port = extractDevboxSSH(&updated)
				}
			}
			if (suspended && noWake) || host == "" || port == 0 {
				return &ui.Error{
					Code:      "SSH_NOT_READY",
					Message:   "devbox " + args[0] + " has no SSH endpoint yet",
					Hint:      "wait for phase Running (`kpctl devbox list`) or omit --no-wake to resume",
					Retryable: true,
				}
			}
			user := sshUser
			if user == "" {
				user = "root"
			}
			// The port is always explicit. The old code formatted the port into
			// a string it then threw away and reported `ssh -p <port>`, hiding
			// that nothing was ever executed.
			argv := []string{
				"-p", strconv.Itoa(int(port)),
				"-o", "StrictHostKeyChecking=accept-new",
				user + "@" + host,
			}
			if len(args) > 1 {
				argv = append(argv, args[1:]...)
			}

			// An agent has no TTY, so hand it the command instead of spawning a
			// session that would immediately fail on stdin.
			if a.Agent || a.Output != "table" {
				return emit(a, map[string]any{"command": append([]string{"ssh"}, argv...)})
			}

			sc := exec.CommandContext(cmd.Context(), "ssh", argv...)
			sc.Stdin, sc.Stdout, sc.Stderr = os.Stdin, os.Stdout, os.Stderr
			if err := sc.Run(); err != nil {
				return &ui.Error{Code: "SSH_FAILED", Message: err.Error(), Hint: "check the devbox is Running and your key is authorized"}
			}
			return nil
		}),
	}
	c.Flags().StringVar(&sshUser, "user", "root", "SSH user")
	c.Flags().BoolVar(&noWake, "no-wake", false, "do not resume the devbox when it is suspended")
	return c
}

func newDevboxLogs(a *ui.Attributes) *cobra.Command {
	return newLogsCommand(a, "devboxes", "Stream devbox logs")
}

// newLogsCommand streams plain-text logs from /v1/{plural}/{name}/logs.
func newLogsCommand(a *ui.Attributes, plural, short string) *cobra.Command {
	var (
		follow    bool
		tailLines int64
	)
	c := &cobra.Command{
		Use:   "logs NAME",
		Short: short,
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			q := url.Values{}
			if follow {
				q.Set("follow", "true")
			}
			if tailLines > 0 {
				q.Set("tailLines", strconv.FormatInt(tailLines, 10))
			}
			path := "/v1/" + plural + "/" + url.PathEscape(args[0]) + "/logs"
			if encoded := q.Encode(); encoded != "" {
				path += "?" + encoded
			}
			return streamLogs(a, cmd, cl, path, args[0], follow)
		}),
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow the stream")
	c.Flags().Int64Var(&tailLines, "tail", 200, "number of recent log lines to show")
	return c
}

func streamLogs(a *ui.Attributes, cmd *cobra.Command, cl *apiclient.Client, path, name string, follow bool) error {
	resp, err := cl.Stream(cmd.Context(), http.MethodGet, path, nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	isStructured := a.Agent || (a.Output != "" && a.Output != "table")
	if !follow && isStructured {
		raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
		if readErr != nil {
			return &ui.Error{Code: "READ_FAILED", Message: readErr.Error(), Retryable: true}
		}
		return emit(a, map[string]any{"name": name, "logs": string(raw)})
	}
	if follow && isStructured {
		outFmt := a.Output
		if outFmt == "" || outFmt == "table" || outFmt == "json" {
			outFmt = "jsonl"
		}
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(make([]byte, 0, 64<<10), 4<<20)
		for sc.Scan() {
			if err := ui.Render(cmd.OutOrStdout(), outFmt, map[string]any{"name": name, "line": sc.Text()}); err != nil {
				return err
			}
		}
		if scanErr := sc.Err(); scanErr != nil {
			return &ui.Error{Code: "READ_FAILED", Message: scanErr.Error(), Retryable: true}
		}
		return nil
	}
	if _, err := io.Copy(cmd.OutOrStdout(), resp.Body); err != nil {
		return &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
	}
	return nil
}
