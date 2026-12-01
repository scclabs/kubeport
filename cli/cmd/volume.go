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
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// NewVolumeCommand builds `kpctl volume` commands.
func NewVolumeCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:     "volume",
		Aliases: []string{"vol", "volumes"},
		Short:   "Manage data volumes, FileServer auto-mounting, recycle bin restore, and STS file transfers",
	}
	c.AddCommand(
		newVolumeCreate(a),
		newVolumeList(a),
		newSimpleGetCmd[domainv1.VolumeView](a, "Get volume details and active consumer list", "volumes"),
		newVolumeTrash(a),
		newNoBodyActionCmd[domainv1.VolumeView](a, "restore", "Restore a trashed volume and remount it on FileServer/default", "volumes"),
		newVolumeExpand(a),
		newVolumeDiagnose(a),
		newVolumeSession(a),
		newVolumeLS(a),
		newVolumeCP(a),
	)
	return c
}

func newVolumeDiagnose(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "diagnose NAME",
		Short: "Diagnose PVC provisioning, binding, resizing, and FileServer issues",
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

func newVolumeCreate(a *ui.Attributes) *cobra.Command {
	var size, storageClass, accessMode string
	var expose bool
	c := &cobra.Command{
		Use:   "create NAME",
		Short: "Create a PersistentVolumeClaim and sync FileServer/default",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			req := buildVolumeCreateRequest(args[0], size, storageClass, accessMode, expose, cmd.Flags().Changed("expose"))
			var out domainv1.VolumeView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "volumes"), req, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&size, "size", "10Gi", "storage request size (e.g. 50Gi)")
	c.Flags().StringVar(&storageClass, "storage-class", "", "optional StorageClass override")
	c.Flags().StringVar(&accessMode, "access-mode", "", "access mode: ReadWriteMany|ReadWriteOnce|ReadOnlyMany")
	c.Flags().BoolVar(&expose, "expose", true, "mount automatically inside FileServer/default")
	return c
}

// buildVolumeCreateRequest assembles the create payload. exposeInFileServer is
// only sent when the user set --expose explicitly; otherwise the server derives
// it from the selected StorageClass access mode, so a default RWO class is not
// forced into FileServer mounting.
func buildVolumeCreateRequest(name, size, storageClass, accessMode string, expose, exposeSet bool) domainv1.VolumeCreateRequest {
	req := domainv1.VolumeCreateRequest{
		Name:         name,
		Size:         size,
		StorageClass: storageClass,
		AccessMode:   accessMode,
	}
	if exposeSet {
		req.ExposeInFileServer = &expose
	}
	return req
}

func newVolumeList(a *ui.Attributes) *cobra.Command {
	var state string
	c := &cobra.Command{
		Use:   "list",
		Short: "List namespace data volumes",
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			reqPath := cl.NamespacedPath(true, "volumes")
			if state != "" {
				reqPath += "?state=" + state
			}
			var out any
			if err := cl.Get(cmd.Context(), reqPath, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&state, "state", "active", "filter volume state: active|trashed|all")
	return c
}

func newVolumeTrash(a *ui.Attributes) *cobra.Command {
	var purge bool
	c := &cobra.Command{
		Use:     "trash NAME",
		Aliases: []string{"rm", "delete"},
		Short:   "Soft-delete a volume (unmounting FileServer) or permanently purge with --purge",
		Args:    cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			reqPath := cl.NamespacedPath(true, "volumes", args[0])
			if purge {
				reqPath += "?purge=true"
			}
			var out any
			if err := cl.Delete(cmd.Context(), reqPath, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().BoolVar(&purge, "purge", false, "permanently delete immediately instead of moving to trash")
	return c
}

func newVolumeExpand(a *ui.Attributes) *cobra.Command {
	var size string
	c := &cobra.Command{
		Use:   "expand NAME",
		Short: "Expand a Bound volume's storage capacity",
		Args:  cobra.ExactArgs(1),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := requireNSClient(a)
			if err != nil {
				return err
			}
			var out domainv1.VolumeView
			if err := cl.Post(cmd.Context(), cl.NamespacedPath(true, "volumes", args[0])+":expand", domainv1.VolumeExpandRequest{Size: size}, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
	c.Flags().StringVar(&size, "size", "", "target storage capacity (required)")
	_ = c.MarkFlagRequired("size")
	return c
}

func newVolumeSession(a *ui.Attributes) *cobra.Command {
	var scope string
	var ttl int64
	c := &cobra.Command{
		Use:   "session",
		Short: "Mint a short-lived Ed25519 STS WebDAV file session for the namespace",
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
				remotePath := strings.Replace(dst, ":", "/", 1)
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

			remotePath := strings.Replace(src, ":", "/", 1)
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
