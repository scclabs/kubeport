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
	"archive/tar"
	"encoding/json"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
	"github.com/scclabs/kubeport/pkg/volumeio"
)

// NewStorageCommand builds `kpctl storage`.
//
// Each noun is its own parent command. Flattening them all to `storage list`
// meant four children registered the same name and only the last resolved, so
// `storage list` quietly answered about public datasets and the other three
// kinds were unreachable.
func NewStorageCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "storage",
		Short: "Shared parallel storage, cloud disks, object mounts and file transfer",
	}
	c.AddCommand(
		nouns("volume", "volumes", "shared parallel volumes",
			simpleList(a, "sharedvolumes", "", "List shared parallel volumes with capacity")),
		nouns("disk", "disks", "cloud disks",
			simpleList(a, "clouddisks", "", "List cloud disks and their bindings")),
		nouns("objectmount", "objectmounts", "object store mounts",
			simpleList(a, "objectmounts", "", "List object store mounts and cache sizes")),
		nouns("publicdata", "publicdatas", "read-only public data",
			simpleList(a, "publicdata", "", "List read-only public data pools")),
		fileTransfer(a),
		volumeList(a),
	)
	return c
}

// volumeList is `kpctl storage ls VOLUME:PATH [PATH]` — the directory listing
// the console's file manager renders and an agent reads before downloading.
func volumeList(a *ui.Attributes) *cobra.Command {
	return &cobra.Command{
		Use:   "ls VOLUME[:PATH] [PATH]",
		Short: "List files and directories on a shared volume",
		Long: `List one directory of a shared parallel volume.

The volume is namespace-less and cluster-wide, so the path is addressed as
VOLUME:PATH. Without a path the volume root is listed; a second argument sets
the path independently, which reads better in a pipeline.

  kpctl storage ls lustre:/
  kpctl storage ls lustre /datasets/imagenet`,
		Args: cobra.RangeArgs(1, 2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			src, err := parseFileRef(args[0])
			if err != nil {
				return err
			}
			if !src.remote {
				return &ui.Error{
					Code:    "BAD_ARGS",
					Message: args[0] + " is not a volume path",
					Hint:    "address a volume as VOLUME:PATH, e.g. lustre:/datasets",
				}
			}
			if len(args) == 2 {
				src.path = args[1]
			}
			q := url.Values{}
			q.Set("path", src.path)
			var out any
			if err := cl.Get(cmd.Context(),
				"/api/v1/volumes/"+url.PathEscape(src.volume)+"/fs/ls?"+q.Encode(), &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// nouns groups one `list` under its own noun, with the plural as an alias.
// nouns groups `list`, `get`, or other subcommands under one singular noun.
func nouns(use, alias, short string, subs ...*cobra.Command) *cobra.Command {
	c := &cobra.Command{Use: use, Aliases: []string{alias}, Short: short}
	c.AddCommand(subs...)
	return c
}

// simpleList is the shared shape for read-only inventory commands.
func simpleList(a *ui.Attributes, noun, _, desc string) *cobra.Command {
	return &cobra.Command{
		Use:   "list",
		Short: desc,
		Args:  noArgs,
		RunE: newRunE(a, func(cmd *cobra.Command) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			var out any
			if err := cl.Get(cmd.Context(), "/api/v1/"+noun, &out); err != nil {
				return err
			}
			return emit(a, out)
		}),
	}
}

// fileTransfer is `kpctl storage cp`: one positional source, one positional
// destination, either side spelled volume:/path.
//
// The flags it used to take (--upload/--download/--to/--read-only) are gone
// with the stub: two positions in the order they are written is what `cp`
// means everywhere, and --force replaces --read-only because "refuse to
// overwrite" is the safe default, not an opt-in.
func fileTransfer(a *ui.Attributes) *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "cp SRC DST",
		Short: "Copy files between a local path and a shared volume",
		Long: `Copy files between this machine and a shared volume mounted in a compute
cluster.

Either side may be remote, written as VOLUME:PATH. Exactly one side must be
local: a copy between two volumes is a job for a pod on the cluster, not a
stream through this laptop.

  kpctl storage cp ./dataset.tar  lustre:/datasets/
  kpctl storage cp lustre:/ckpt/last.pt ./last.pt`,
		Args: cobra.ExactArgs(2),
		RunE: newRunEArgs(a, func(cmd *cobra.Command, args []string) error {
			cl, err := apiclient.NewClient(a)
			if err != nil {
				return err
			}
			src, err := parseFileRef(args[0])
			if err != nil {
				return err
			}
			dst, err := parseFileRef(args[1])
			if err != nil {
				return err
			}
			switch {
			case src.remote && dst.remote:
				return &ui.Error{
					Code:    "BOTH_REMOTE",
					Message: "both sides are volumes: " + src.raw + " and " + dst.raw,
					Hint:    "run the copy on a devbox, or pass one local path",
				}
			case !src.remote && !dst.remote:
				return &ui.Error{
					Code:    "NO_REMOTE_SIDE",
					Message: "neither side is a volume: " + src.raw + " and " + dst.raw,
					Hint:    "address a volume as VOLUME:PATH, e.g. lustre:/datasets",
				}
			}

			if src.remote {
				return downloadFile(a, cmd, cl, src, dst.local)
			}
			return uploadFile(a, cmd, cl, src.local, dst, force)
		}),
	}
	c.Flags().BoolVar(&force, "force", false, "overwrite existing remote content")
	return c
}

// fileRef is one side of a copy: a volume path, or a local path.
type fileRef struct {
	raw    string
	remote bool
	volume string
	path   string
	local  string
}

// parseFileRef splits VOLUME:PATH.
//
// The test is a colon with no slash before it, so "./a:b" and "/tmp/a:b" stay
// local while "lustre:/x" and "lustre:data" are volume paths. A Windows drive
// letter ("C:\\x") is therefore local, which is what a caller typing it means.
func parseFileRef(s string) (fileRef, error) {
	i := strings.IndexByte(s, ':')
	if i <= 0 || strings.ContainsAny(s[:i], "/\\") || isDriveLetter(s[:i], s[i+1:]) {
		if s == "" {
			return fileRef{}, &ui.Error{Code: "BAD_ARGS", Message: "empty path"}
		}
		return fileRef{raw: s, local: s}, nil
	}
	vol, p := s[:i], s[i+1:]
	if vol == "" {
		return fileRef{}, &ui.Error{Code: "BAD_ARGS", Message: "missing volume name in " + s}
	}
	if p == "" {
		p = "/"
	}
	return fileRef{raw: s, remote: true, volume: vol, path: p}, nil
}

// isDriveLetter reports "C:\..." and "C:/...", which are local on Windows.
//
// Without this a Windows user's upload silently became a volume named "C". A
// one-letter volume is still addressable when it is written the way every
// other volume is, "v:/path", because the slash follows the colon there.
func isDriveLetter(head, rest string) bool {
	if len(head) != 1 || (head[0] < 'A' || head[0] > 'Z') && (head[0] < 'a' || head[0] > 'z') {
		return false
	}
	return strings.HasPrefix(rest, `\`) || strings.HasPrefix(rest, "/")
}

// dirOf returns the containing directory of a local path, or the path itself
// when it is an existing directory. cp keeps the source basename in the
// destination, so "cp x.y volume:/d" lands at /d/x.y.
func dirOf(p string) (string, bool) {
	st, err := os.Stat(p)
	return p, err == nil && st.IsDir()
}

func downloadFile(a *ui.Attributes, cmd *cobra.Command, cl *apiclient.Client, src fileRef, local string) error {
	dir, isDir := dirOf(local)
	if isDir {
		return &ui.Error{
			Code:    "NEEDS_NAME",
			Message: "downloading " + src.raw + " into a directory needs a target name",
			Hint:    "the archive is a tar stream; choose a file, e.g. ./" + path.Base(src.path) + ".tar",
		}
	}
	_ = dir
	q := url.Values{}
	q.Set("path", src.path)
	resp, err := cl.Stream(cmd.Context(), http.MethodGet,
		"/api/v1/volumes/"+url.PathEscape(src.volume)+"/fs/cat?"+q.Encode(), nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	// Write next to the target and rename on success: an interrupted download
	// must not leave a half file that looks like a finished one.
	tmp := local + ".kp-part"
	f, err := os.Create(tmp)
	if err != nil {
		return &ui.Error{Code: "LOCAL_WRITE_FAILED", Message: err.Error()}
	}
	n, copyErr := io.Copy(f, resp.Body)
	closeErr := f.Close()
	if copyErr != nil {
		_ = os.Remove(tmp)
		return &ui.Error{Code: "DOWNLOAD_FAILED", Message: copyErr.Error(), Retryable: true,
			Hint: "re-run the copy; partial data was removed"}
	}
	if closeErr != nil {
		_ = os.Remove(tmp)
		return &ui.Error{Code: "LOCAL_WRITE_FAILED", Message: closeErr.Error()}
	}
	if err := os.Rename(tmp, local); err != nil {
		_ = os.Remove(tmp)
		return &ui.Error{Code: "LOCAL_WRITE_FAILED", Message: err.Error()}
	}
	return emit(a, map[string]any{
		"source": src.raw, "target": local, "bytes": n, "format": "tar",
	})
}

func uploadFile(a *ui.Attributes, cmd *cobra.Command, cl *apiclient.Client, local string, dst fileRef, force bool) error {
	st, err := os.Stat(local)
	if err != nil {
		return &ui.Error{Code: "LOCAL_READ_FAILED", Message: err.Error(),
			Hint: "the local side of an upload must exist"}
	}
	cleanLocal := filepath.Clean(local)
	// The archive is named after the local basename whatever the remote path
	// says: cp means "put this file or directory there", so it keeps its name.
	name := filepath.Base(cleanLocal)
	dstPath, err := volumeio.JoinRemote(dst.path, name)
	if err != nil {
		return &ui.Error{Code: "BAD_ARGS", Message: err.Error()}
	}

	pr, pw := io.Pipe()
	go func() {
		pw.CloseWithError(writeLocalTar(pw, cleanLocal, name))
	}()
	q := url.Values{}
	q.Set("path", destDir(dstPath))
	q.Set("overwrite", strconv.FormatBool(force))
	resp, err := cl.Stream(cmd.Context(), http.MethodPut,
		"/api/v1/volumes/"+url.PathEscape(dst.volume)+"/fs/put?"+q.Encode(), pr, "application/x-tar")
	if err != nil {
		_ = pr.CloseWithError(err)
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var out map[string]any
	_ = json.Unmarshal(raw, &out)
	bytesWritten := any(st.Size())
	if b, ok := out["bytes"]; ok {
		bytesWritten = b
	}
	return emit(a, map[string]any{
		"source": local, "target": dst.volume + ":" + dstPath, "bytes": bytesWritten, "format": "tar",
		"entries": out["entries"],
	})
}

// writeLocalTar streams a local file or directory tree as tar rooted at name.
func writeLocalTar(w io.Writer, local, name string) error {
	tw := tar.NewWriter(w)
	st, err := os.Stat(local)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		if err := writeTarEntry(tw, local, name, st); err != nil {
			return err
		}
		return tw.Close()
	}
	err = filepath.WalkDir(local, func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		rel, err := filepath.Rel(local, p)
		if err != nil {
			return err
		}
		arcPath := name
		if rel != "." {
			arcPath = path.Join(name, filepath.ToSlash(rel))
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		return writeTarEntry(tw, p, arcPath, info)
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

func writeTarEntry(tw *tar.Writer, srcPath, arcPath string, info os.FileInfo) error {
	linkTarget := ""
	if info.Mode()&os.ModeSymlink != 0 {
		var err error
		linkTarget, err = os.Readlink(srcPath)
		if err != nil {
			return err
		}
	}
	h, err := tar.FileInfoHeader(info, linkTarget)
	if err != nil {
		return err
	}
	h.Name = arcPath
	if info.IsDir() && !strings.HasSuffix(h.Name, "/") {
		h.Name += "/"
	}
	h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(srcPath) // #nosec G304 -- user-supplied local upload path
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.Copy(tw, f)
	return err
}

// destDir is the directory an upload extracts into.
func destDir(remote string) string {
	d := path.Dir(remote)
	if d == "." {
		return "/"
	}
	return d
}

// NewCatalogCommand builds `kpctl catalog`.
//
// `model` and `dataset` are parents, not leaves: both used to be registered as
// `catalog list`, so only the last one survived and `kpctl catalog list` had no
// way to reach models at all.
func NewCatalogCommand(a *ui.Attributes) *cobra.Command {
	c := &cobra.Command{
		Use:   "catalog",
		Short: "Models, model versions, datasets and RL trajectory corpora",
	}
	c.AddCommand(
		nouns("model", "models", "model families",
			simpleList(a, "models", "", "List model families"),
			newWorkloadAction(a, "models", "get")),
		nouns("modelversion", "modelversions", "model version artifacts",
			simpleList(a, "modelversions", "", "List model versions"),
			newWorkloadAction(a, "modelversions", "get")),
		nouns("dataset", "datasets", "datasets and trajectory corpora",
			simpleList(a, "datasets", "", "List datasets and RL trajectory corpora"),
			newWorkloadAction(a, "datasets", "get")),
		nouns("datasetversion", "datasetversions", "dataset version snapshots",
			simpleList(a, "datasetversions", "", "List dataset versions"),
			newWorkloadAction(a, "datasetversions", "get")),
	)
	return c
}
