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
	"path/filepath"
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
		image                  string
		instanceType           string
		pool                   string
		queue                  string
		workspace              string
		systemDisk             int32
		systemDiskStorageClass string
		noPersistWorkspace     bool
		retentionDays          int32
		idleMinutes            int32
		maxRuntimeHours        int32
		suspend                bool
		sshEnabled             bool
		sshKeys                []string
		sshKeyFiles            []string
		noDefaultSSHKey        bool
		portFlags              []string
		volumeFlags            []string
		pvcMounts              []string
	)
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a devbox (image, pool, flavor, and system disk auto-default when omitted)",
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
			volumes, err := parseDevboxVolumes(volumeFlags, pvcMounts)
			if err != nil {
				return &ui.Error{Code: "BAD_ARGS", Message: err.Error()}
			}
			ports, err := parseDevboxPortFlags(portFlags)
			if err != nil {
				return &ui.Error{Code: "BAD_ARGS", Message: err.Error()}
			}
			resolvedKeys, err := resolveDevboxSSHKeys(sshKeys, sshKeyFiles, noDefaultSSHKey || !sshEnabled)
			if err != nil {
				return err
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
			systemDiskObj := map[string]any{}
			if systemDisk > 0 {
				systemDiskObj["sizeGiB"] = systemDisk
			}
			if sc := strings.TrimSpace(systemDiskStorageClass); sc != "" {
				systemDiskObj["storageClassName"] = sc
			}
			if noPersistWorkspace {
				systemDiskObj["persistWorkspace"] = false
			}
			if cmd.Flags().Changed("retention-days") && retentionDays >= 0 {
				systemDiskObj["retentionDaysAfterStop"] = retentionDays
			}
			if len(systemDiskObj) > 0 {
				body["systemDisk"] = systemDiskObj
			}
			accessObj := map[string]any{}
			sshObj := map[string]any{}
			if cmd.Flags().Changed("ssh-enabled") {
				sshObj["enabled"] = sshEnabled
			}
			if len(resolvedKeys) > 0 {
				sshObj["publicKeys"] = resolvedKeys
			}
			if len(sshObj) > 0 {
				accessObj["ssh"] = sshObj
			}
			if len(ports) > 0 {
				accessObj["ports"] = ports
			}
			if len(accessObj) > 0 {
				body["access"] = accessObj
			}
			lifecycleObj := map[string]any{}
			if cmd.Flags().Changed("idle-shutdown") {
				lifecycleObj["idleShutdownMinutes"] = idleMinutes
			}
			if cmd.Flags().Changed("max-runtime-hours") && maxRuntimeHours >= 0 {
				lifecycleObj["maxRuntimeHours"] = maxRuntimeHours
			}
			if len(lifecycleObj) > 0 {
				body["lifecycle"] = lifecycleObj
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
	c.Flags().StringVar(&systemDiskStorageClass, "system-disk-storage-class", "", "StorageClass backing the persistent system disk PVC (optional; defaults to cluster config)")
	c.Flags().BoolVar(&noPersistWorkspace, "no-persist-workspace", false, "do not mount system disk subPath workspace at /workspace")
	c.Flags().Int32Var(&retentionDays, "retention-days", 0, "auto-delete paused box and system disk after this many days stopped (0 = never)")
	c.Flags().Int32Var(&idleMinutes, "idle-shutdown", 30, "auto-suspend after this many idle minutes (0 = never)")
	c.Flags().Int32Var(&maxRuntimeHours, "max-runtime-hours", 0, "auto-suspend after running continuously for this many hours (0 = unlimited)")
	c.Flags().BoolVar(&suspend, "suspended", false, "create without starting")
	c.Flags().BoolVar(&sshEnabled, "ssh-enabled", true, "enable built-in SSH server on port 22")
	c.Flags().StringArrayVar(&sshKeys, "ssh-key", nil, "OpenSSH public key line authorized for this devbox (repeatable)")
	c.Flags().StringArrayVar(&sshKeyFiles, "ssh-key-file", nil, "path to an OpenSSH .pub key file (repeatable)")
	c.Flags().BoolVar(&noDefaultSSHKey, "no-default-ssh-key", false, "do not auto-load ~/.ssh/id_ed25519.pub or ~/.ssh/id_rsa.pub")
	c.Flags().StringArrayVar(&portFlags, "port", nil, "expose named port: NAME:PORT[/HTTP|GRPC] (repeatable)")
	c.Flags().StringArrayVarP(&volumeFlags, "volume", "v", nil, "mount a PersistentVolumeClaim: CLAIM_NAME[:MOUNT_PATH[:ro]] (repeatable)")
	c.Flags().StringArrayVar(&pvcMounts, "pvc", nil, "alias for --volume: CLAIM_NAME[:MOUNT_PATH[:ro]] (repeatable)")
	return c
}

func parseDevboxPortFlags(flags []string) ([]map[string]any, error) {
	if len(flags) == 0 {
		return nil, nil
	}
	out := make([]map[string]any, 0, len(flags))
	for _, raw := range flags {
		s := strings.TrimSpace(raw)
		if s == "" {
			return nil, fmt.Errorf("invalid --port %q: want NAME:PORT[/HTTP|GRPC]", raw)
		}
		proto := ""
		if slash := strings.IndexByte(s, '/'); slash >= 0 {
			proto = strings.ToUpper(strings.TrimSpace(s[slash+1:]))
			s = s[:slash]
			if proto != "HTTP" && proto != "GRPC" {
				return nil, fmt.Errorf("invalid --port %q: protocol must be HTTP or GRPC", raw)
			}
		}
		name, portStr, ok := strings.Cut(s, ":")
		name = strings.TrimSpace(name)
		portStr = strings.TrimSpace(portStr)
		if !ok || name == "" || portStr == "" {
			return nil, fmt.Errorf("invalid --port %q: want NAME:PORT[/HTTP|GRPC]", raw)
		}
		pNum, err := strconv.Atoi(portStr)
		if err != nil || pNum < 1 || pNum > 65535 {
			return nil, fmt.Errorf("invalid --port %q: port must be between 1 and 65535", raw)
		}
		entry := map[string]any{"name": name, "port": pNum}
		if proto != "" {
			entry["protocol"] = proto
		}
		out = append(out, entry)
	}
	return out, nil
}

func resolveDevboxSSHKeys(inlineKeys, keyFiles []string, noDefault bool) ([]string, error) {
	var collected []string
	addLines := func(raw string) {
		for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			collected = append(collected, trimmed)
		}
	}
	for _, k := range inlineKeys {
		addLines(k)
	}
	for _, path := range keyFiles {
		p := strings.TrimSpace(path)
		if p == "" {
			continue
		}
		data, err := os.ReadFile(p) // #nosec G304 -- user-supplied key path
		if err != nil {
			return nil, &ui.Error{Code: "READ_FAILED", Message: fmt.Sprintf("read SSH key file %q: %v", p, err)}
		}
		addLines(string(data))
	}
	if len(collected) == 0 && !noDefault {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			for _, rel := range []string{"id_ed25519.pub", "id_rsa.pub"} {
				data, err := os.ReadFile(filepath.Join(home, ".ssh", rel)) // #nosec G304 -- standard default user key lookup
				if err != nil {
					continue
				}
				addLines(string(data))
				if len(collected) > 0 {
					break
				}
			}
		}
	}
	if len(collected) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(collected))
	seen := make(map[string]struct{}, len(collected))
	for _, k := range collected {
		if _, dup := seen[k]; dup {
			continue
		}
		seen[k] = struct{}{}
		out = append(out, k)
	}
	return out, nil
}

func parseDevboxVolumes(volumeFlags, pvcMounts []string) ([]map[string]any, error) {
	volumes := make([]map[string]any, 0, len(volumeFlags)+len(pvcMounts))
	for _, g := range []struct {
		flag  string
		specs []string
	}{
		{flag: "--volume", specs: volumeFlags},
		{flag: "--pvc", specs: pvcMounts},
	} {
		for _, spec := range g.specs {
			v, err := parseVolumeFlag(g.flag, spec)
			if err != nil {
				return nil, err
			}
			volumes = append(volumes, v)
		}
	}
	return volumes, nil
}

func parseVolumeFlag(flagName, raw string) (map[string]any, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return nil, fmt.Errorf("%s requires CLAIM_NAME[:MOUNT_PATH[:ro]]", flagName)
	}
	if len(parts) > 3 {
		return nil, fmt.Errorf("invalid %s %q: expected CLAIM_NAME[:MOUNT_PATH[:ro]]", flagName, raw)
	}
	vol := map[string]any{"claimName": strings.TrimSpace(parts[0])}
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
		Phase     string `json:"phase"`
		SSHHost   string `json:"sshHost"`
		SSHPort   int32  `json:"sshPort"`
		Endpoints *struct {
			SSH string `json:"ssh"`
		} `json:"endpoints"`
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
	if host == "" && info.Status.Endpoints != nil && info.Status.Endpoints.SSH != "" {
		if u, err := url.Parse(info.Status.Endpoints.SSH); err == nil {
			host = u.Hostname()
			if p, pErr := strconv.Atoi(u.Port()); pErr == nil && p > 0 {
				port = int32(p)
			}
		}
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
