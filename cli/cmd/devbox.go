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
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/hubapi"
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
		simpleList(a, "devboxes", "", "List devboxes with phase, node and SSH coordinates"),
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
		image          string
		instanceType   string
		pool           string
		workspace      string
		systemDisk     int32
		idleMinutes    int32
		suspend        bool
		objectMounts   []string
		objectStorages []string
	)
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a devbox",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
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
			volumes, err := parseDevboxObjectVolumes(objectMounts, objectStorages)
			if err != nil {
				return &ui.Error{Code: "BAD_ARGS", Message: err.Error()}
			}
			body := map[string]any{
				"name":                args[0],
				"workspace":           ws,
				"image":               image,
				"instanceType":        instanceType,
				"resourcePool":        pool,
				"systemDiskGiB":       systemDisk,
				"idleShutdownMinutes": idleMinutes,
				"startSuspended":      suspend,
			}
			if len(volumes) > 0 {
				body["volumes"] = volumes
			}
			return createAndMaybeWait(a, cmd, cl, "/api/v1/devboxes", body, "devbox")
		}),
	}
	c.Flags().StringVar(&image, "image", "", "image reference (required)")
	c.Flags().StringVar(&instanceType, "instance-type", "", "compute flavor (required)")
	c.Flags().StringVar(&pool, "pool", "", "resource pool (required)")
	c.Flags().StringVarP(&workspace, "workspace", "w", "", "tenant workspace")
	c.Flags().Int32Var(&systemDisk, "system-disk-gib", 100, "persistent system disk size")
	c.Flags().Int32Var(&idleMinutes, "idle-shutdown", 30, "auto-suspend after this many idle minutes (0 = never)")
	c.Flags().BoolVar(&suspend, "suspended", false, "create without starting")
	c.Flags().StringArrayVar(&objectMounts, "object-mount", nil, "mount a workspace ObjectMount via GeeseFS: NAME[:MOUNT_PATH[:ro]] (repeatable)")
	c.Flags().StringArrayVar(&objectStorages, "object-storage", nil, "direct GeeseFS object storage mount: endpoint=URL,bucket=NAME[,name=ID,mountPath=/mnt/...,prefix=...,region=...,secret=SECRET,type=S3|TOS|OSS|MinIO,ro=true,cacheGiB=10,memoryLimitMB=1000] (repeatable)")
	return c
}

func parseDevboxObjectVolumes(objectMounts, objectStorages []string) ([]map[string]any, error) {
	volumes := make([]map[string]any, 0, len(objectMounts)+len(objectStorages))
	for _, spec := range objectMounts {
		v, err := parseObjectMountFlag(spec)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, v)
	}
	for _, spec := range objectStorages {
		v, err := parseObjectStorageFlag(spec)
		if err != nil {
			return nil, err
		}
		volumes = append(volumes, v)
	}
	return volumes, nil
}

func parseObjectMountFlag(raw string) (map[string]any, error) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) == 0 || strings.TrimSpace(parts[0]) == "" {
		return nil, fmt.Errorf("--object-mount requires NAME[:MOUNT_PATH[:ro]]")
	}
	if len(parts) > 3 {
		return nil, fmt.Errorf("invalid --object-mount %q: expected NAME[:MOUNT_PATH[:ro]]", raw)
	}
	vol := map[string]any{
		"kind": "objectMount",
		"name": strings.TrimSpace(parts[0]),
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
			return nil, fmt.Errorf("invalid --object-mount mode %q: expected ro or rw", parts[2])
		}
	}
	return vol, nil
}

func parseObjectStorageFlag(raw string) (map[string]any, error) {
	var (
		name      string
		mountPath string
		subPath   string
		readOnly  bool
		cfg       = map[string]any{}
	)
	for _, token := range strings.Split(raw, ",") {
		token = strings.TrimSpace(token)
		if token == "" {
			continue
		}
		k, v, ok := strings.Cut(token, "=")
		if !ok {
			return nil, fmt.Errorf("invalid --object-storage entry %q: expected key=value", token)
		}
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		switch k {
		case "name":
			name = v
		case "mountPath", "mount":
			mountPath = v
		case "subPath":
			subPath = v
		case "endpoint":
			cfg["endpoint"] = v
		case "bucket":
			cfg["bucket"] = v
		case "prefix":
			cfg["prefix"] = v
		case "region":
			cfg["region"] = v
		case "type":
			cfg["type"] = v
		case "secret", "credentialSecretRef":
			cfg["credentialSecretRef"] = v
		case "ro", "readOnly":
			b, err := strconv.ParseBool(v)
			if err != nil {
				return nil, fmt.Errorf("invalid --object-storage %s=%q: %w", k, v, err)
			}
			readOnly = b
		case "cacheGiB", "cacheSizeGiB":
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid --object-storage %s=%q: must be a non-negative integer", k, v)
			}
			cfg["cacheSizeGiB"] = int32(n)
		case "memoryLimitMB":
			n, err := strconv.ParseInt(v, 10, 32)
			if err != nil || n < 0 {
				return nil, fmt.Errorf("invalid --object-storage %s=%q: must be a non-negative integer", k, v)
			}
			cfg["memoryLimitMB"] = int32(n)
		default:
			return nil, fmt.Errorf("unknown --object-storage key %q", k)
		}
	}
	endpoint, _ := cfg["endpoint"].(string)
	bucket, _ := cfg["bucket"].(string)
	if endpoint == "" || bucket == "" {
		return nil, fmt.Errorf("--object-storage requires endpoint and bucket")
	}
	if name == "" {
		name = bucket
	}
	vol := map[string]any{
		"kind":          "objectStorage",
		"name":          name,
		"objectStorage": cfg,
	}
	if mountPath != "" {
		vol["mountPath"] = mountPath
	}
	if subPath != "" {
		vol["subPath"] = subPath
	}
	if readOnly {
		vol["readOnly"] = true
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
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			path := "/api/v1/devboxes/" + url.PathEscape(args[0])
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

// verbAction maps a CLI verb onto the hub's action vocabulary. They happen to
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
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"instanceType": instanceType}
			if pool != "" {
				body["resourcePool"] = pool
			}
			path := "/api/v1/devboxes/" + url.PathEscape(args[0]) + ":resize"
			if err := cl.Post(cmd.Context(), path, body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&instanceType, "instance-type", "", "new compute flavor (required)")
	c.Flags().StringVar(&pool, "pool", "", "optional target resource pool (e.g. switch between CPU and GPU pools)")
	return c
}

func newDevboxSSH(a *ui.Attributes) *cobra.Command {
	var sshUser string
	c := &cobra.Command{
		Use:   "ssh NAME [-- COMMAND...]",
		Short: "Open an SSH session (or run a command) through the cluster gateway",
		Args:  cobra.MinimumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var info struct {
				SSHHost string `json:"sshHost"`
				SSHPort int32  `json:"sshPort"`
				Status  struct {
					SSHHost string `json:"sshHost"`
					SSHPort int32  `json:"sshPort"`
				} `json:"status"`
			}
			if err := cl.Get(cmd.Context(), "/api/v1/devboxes/"+url.PathEscape(args[0]), &info); err != nil {
				return err
			}
			host := info.Status.SSHHost
			if host == "" {
				host = info.SSHHost
			}
			port := info.Status.SSHPort
			if port == 0 {
				port = info.SSHPort
			}
			if host == "" || port == 0 {
				return &ui.Error{
					Code:      "SSH_NOT_READY",
					Message:   "devbox " + args[0] + " has no SSH endpoint yet",
					Hint:      "wait for phase Running (`kpctl devbox list`) or check `kpctl devbox logs`",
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
	return c
}

func newDevboxLogs(a *ui.Attributes) *cobra.Command {
	return newLogsCommand(a, "devboxes", "Stream devbox logs")
}

// newLogsCommand streams plain-text logs from /api/v1/{plural}/{name}/logs.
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
			cl, err := hubapi.NewClient(a)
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
			path := "/api/v1/" + plural + "/" + url.PathEscape(args[0]) + "/logs"
			if encoded := q.Encode(); encoded != "" {
				path += "?" + encoded
			}
			resp, err := cl.Stream(cmd.Context(), http.MethodGet, path, nil, "")
			if err != nil {
				return err
			}
			defer func() { _ = resp.Body.Close() }()
			if !follow && (a.Agent || (a.Output != "" && a.Output != "table")) {
				raw, readErr := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
				if readErr != nil {
					return &ui.Error{Code: "READ_FAILED", Message: readErr.Error(), Retryable: true}
				}
				return emit(a, map[string]any{"name": args[0], "logs": string(raw)})
			}
			if _, err := io.Copy(cmd.OutOrStdout(), resp.Body); err != nil {
				return &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
			}
			return nil
		}),
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow the stream")
	c.Flags().Int64Var(&tailLines, "tail", 200, "number of recent log lines to show")
	return c
}
