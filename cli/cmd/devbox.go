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
	"net/url"
	"os"
	"os/exec"
	"strconv"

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
		image        string
		instanceType string
		pool         string
		workspace    string
		systemDisk   int32
		idleMinutes  int32
		suspend      bool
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
	return c
}

// newDevboxLifecycle builds start / stop / delete which differ only in verb.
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
			var body any
			if verb == "stop" {
				body = map[string]any{"action": "suspend"}
			}
			var out any
			if err := cl.Post(cmd.Context(), path+":"+verbAction(verb), body, &out); err != nil {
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
	var instanceType string
	c := &cobra.Command{
		Use:   "resize NAME",
		Short: "Change the instance type, including to and from GPU-less",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			body := map[string]any{"instanceType": instanceType}
			path := "/api/v1/devboxes/" + url.PathEscape(args[0]) + ":resize"
			if err := cl.Post(cmd.Context(), path, body, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&instanceType, "instance-type", "", "new compute flavor (required)")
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
			}
			if err := cl.Get(cmd.Context(), "/api/v1/devboxes/"+url.PathEscape(args[0]), &info); err != nil {
				return err
			}
			if info.SSHHost == "" || info.SSHPort == 0 {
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
				"-p", strconv.Itoa(int(info.SSHPort)),
				"-o", "StrictHostKeyChecking=accept-new",
				user + "@" + info.SSHHost,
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
	var follow bool
	c := &cobra.Command{
		Use:   "logs NAME",
		Short: "Stream devbox logs",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := hubapi.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			path := "/api/v1/devboxes/" + url.PathEscape(args[0]) + "/logs?follow=" + fmt.Sprint(follow)
			if err := cl.Get(cmd.Context(), path, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().BoolVarP(&follow, "follow", "f", false, "follow the stream")
	return c
}
