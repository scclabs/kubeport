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
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/ui"
)

// NewVolumeCommand builds `kpctl volume` for FileServer STS data-plane transfer
// and PVC diagnostics. PVC CRUD uses native Kubernetes APIs (/v1/k8s/... or kubectl).
func NewVolumeCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "volume",
		Aliases: []string{"vol", "volumes"},
		Short:   "FileServer STS transfer sessions and PVC diagnostics",
	}
	c.AddCommand(
		newVolumeSession(a),
		newVolumeLS(a),
		newVolumeCP(a),
		newVolumeDiagnose(a),
	)
	return c
}

func newVolumeDiagnose(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "diagnose NAME",
		Short: "Diagnose a PVC's provisioning, resizing, and mount status",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), cl.NamespacedPath(true, "volumes", args[0])+":diagnose", &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

func newVolumeSession(a *ui.Attributes) *cobra.Command {
	var scope string
	var ttl int64
	c := &cobra.Command{
		Use:   "session",
		Short: "Mint a short-lived FileServer STS session token and endpoint",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			sess, err := cl.FileSession(cmd.Context(), scope, ttl)
			if err != nil {
				return err
			}
			return emit(a, sess)
		}),
	}
	c.Flags().StringVar(&scope, "scope", "files:rw", "STS access scope: files:rw|files:ro")
	c.Flags().Int64Var(&ttl, "ttl", 900, "token lifetime in seconds")
	return c
}

func newVolumeLS(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "ls [REMOTE_PATH]",
		Short: "List files inside namespace FileServer via short-lived STS WebDAV auth",
		Args:  cobra.MaximumNArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			sess, err := cl.FileSession(cmd.Context(), "files:ro", 300)
			if err != nil {
				return err
			}
			if sess.URL == "" {
				return &ui.Error{Code: "FILESERVER_NOT_READY", Message: "FileServer URL is empty (phase: " + sess.FileServerPhase + ")"}
			}
			remotePath := "/"
			if len(args) == 1 {
				remotePath = args[0]
			}
			entries, err := cl.WebDAVList(cmd.Context(), sess.URL, sess.AccessToken, remotePath)
			if err != nil {
				return err
			}
			return emit(a, map[string]any{"url": sess.URL, "path": remotePath, "entries": entries})
		}),
	}
}

func newVolumeCP(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:     "cp SRC DST",
		Short:   "Copy files between local disk and a volume (use vol:/path syntax)",
		Example: "  kpctl volume cp ./train.py datasets:/scripts/train.py -n team-a\n  kpctl volume cp datasets:/output.log ./output.log -n team-a",
		Args:    cobra.ExactArgs(2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			src, dst := args[0], args[1]
			srcRemote := strings.Contains(src, ":")
			dstRemote := strings.Contains(dst, ":")
			if srcRemote == dstRemote {
				return &ui.Error{Code: "INVALID_ARGS", Message: "exactly one side of cp must be remote <volume>:/path"}
			}
			scope := "files:ro"
			if dstRemote {
				scope = "files:rw"
			}
			sess, err := cl.FileSession(cmd.Context(), scope, 600)
			if err != nil {
				return err
			}
			if sess.URL == "" {
				return &ui.Error{Code: "FILESERVER_NOT_READY", Message: "FileServer URL is empty (phase: " + sess.FileServerPhase + ")"}
			}
			if dstRemote {
				remotePath := splitRemoteVolumePath(dst)
				f, openErr := os.Open(src)
				if openErr != nil {
					return &ui.Error{Code: "OPEN_FAILED", Message: openErr.Error()}
				}
				defer func() { _ = f.Close() }()
				if err := cl.WebDAVUpload(cmd.Context(), sess.URL, sess.AccessToken, remotePath, f); err != nil {
					return err
				}
				return emit(a, map[string]any{"uploaded": src, "remote": dst})
			}

			remotePath := splitRemoteVolumePath(src)
			outFile, createErr := os.Create(dst)
			if createErr != nil {
				return &ui.Error{Code: "CREATE_FAILED", Message: createErr.Error()}
			}
			defer func() { _ = outFile.Close() }()
			if err := cl.WebDAVDownload(cmd.Context(), sess.URL, sess.AccessToken, remotePath, outFile); err != nil {
				return err
			}
			return emit(a, map[string]any{"downloaded": src, "local": dst})
		}),
	}
}

func splitRemoteVolumePath(arg string) string {
	vol, rest, ok := strings.Cut(arg, ":")
	if !ok {
		return arg
	}
	trimmed := strings.TrimLeft(rest, "/")
	if trimmed == "" {
		return vol
	}
	return vol + "/" + trimmed
}
