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
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/scclabs/kubeport/cli/apiclient"
	"github.com/scclabs/kubeport/cli/ui"
)

// uploadSandbox streams one local file into a sandbox.
//
// A directory is sent as a tar of itself, which is the only shape that keeps
// "cp ./tree sandbox:/work" from silently uploading an empty file named after
// the directory.
func sandboxUpload(a *ui.Attributes, cmd *cobra.Command, cl *apiclient.Client, claim, local, remote string) error {
	st, err := os.Stat(local)
	if err != nil {
		return &ui.Error{Code: "NO_LOCAL_FILE", Message: err.Error()}
	}
	remote = path.Clean(remote)
	if !path.IsAbs(remote) {
		return &ui.Error{
			Code:    "BAD_REMOTE",
			Message: "remote path must be absolute: " + remote,
			Hint:    "sandbox paths are absolute; try /work/" + filepath.Base(local),
		}
	}
	// "upload x claim:/work" (a directory) means "put x *into* /work", which
	// is what the caller typed even though the path has no trailing slash.
	if st.IsDir() && path.Ext(remote) == "" {
		remote = path.Join(remote, filepath.Base(local))
	}

	pr, pw := io.Pipe()
	werr := make(chan error, 1)
	go func() {
		werr <- writeLocalTar(pw, local, path.Base(remote))
		_ = pw.Close()
	}()

	resp, err := cl.Stream(cmd.Context(), http.MethodPost,
		"/api/v1/sandboxclaims/"+claim+":upload?path="+url.QueryEscape(remote), pr, "application/x-tar")
	// The writer finishes or fails before the response arrives — kp-apiserver has
	// read the whole tar by the time it can answer — so this wait is not racy.
	// A local read failure is handed to the pipe as well, so kp-apiserver stops
	// relaying instead of waiting for a body that will never end.
	werrLocal := <-werr
	if werrLocal != nil {
		_ = pr.CloseWithError(werrLocal)
	} else {
		_ = pr.Close()
	}
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if werrLocal != nil {
		return &ui.Error{Code: "READ_LOCAL", Message: werrLocal.Error()}
	}

	var out struct {
		Remote string `json:"remote"`
		Bytes  int64  `json:"bytes"`
		Files  int    `json:"files"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return &ui.Error{Code: "DECODE_FAILED", Message: err.Error()}
	}
	if a != nil && (a.Agent || (a.Output != "" && a.Output != "table")) {
		return emit(a, map[string]any{"local": local, "remote": out.Remote, "bytes": out.Bytes, "files": out.Files})
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "uploaded %s to %s (%d bytes)\n", local, out.Remote, out.Bytes)
	return nil
}

// sandboxDownload unpacks one remote path into the local filesystem.
//
// The bytes land in a ".kp-part" sibling and are renamed when the trailer says
// the remote tar finished: a download that dies halfway must not leave a file
// that looks complete, and a caller who Ctrl-Cs must not lose the old copy.
func sandboxDownload(a *ui.Attributes, cmd *cobra.Command, cl *apiclient.Client, claim, remote, local string) error {
	remote = path.Clean(remote)
	if !path.IsAbs(remote) {
		return &ui.Error{
			Code:    "BAD_REMOTE",
			Message: "remote path must be absolute: " + remote,
			Hint:    "read the path from `kpctl sandbox exec CLAIM -- pwd`",
		}
	}
	if local == "" {
		local = path.Base(remote)
	}
	if st, err := os.Stat(local); err == nil && st.IsDir() {
		local = filepath.Join(local, path.Base(remote))
	}

	resp, err := cl.Stream(cmd.Context(), http.MethodGet,
		"/api/v1/sandboxclaims/"+claim+":download?path="+url.QueryEscape(remote), nil, "")
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	tmp := local + ".kp-part"
	f, err := os.Create(tmp)
	if err != nil {
		return &ui.Error{Code: "NO_LOCAL_DIR", Message: err.Error()}
	}
	cleanup := func() {
		_ = f.Close()
		_ = os.Remove(tmp)
	}
	n, err := io.Copy(f, resp.Body)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		cleanup()
		return &ui.Error{
			Code:      "TRANSFER_INTERRUPTED",
			Message:   "download from " + remote + " stopped early: " + err.Error(),
			Hint:      "the connection dropped; retry — the partial file was removed",
			Retryable: true,
		}
	}
	// kp-apiserver reports a failed remote tar in a trailer, after the bytes it did
	// manage to send. Without this check a missing file downloads as a valid,
	// empty-looking tarball.
	if msg := resp.Trailer.Get("X-Kubeport-Transfer-Error"); msg != "" {
		cleanup()
		return &ui.Error{Code: "REMOTE_READ_FAILED", Message: "sandbox could not read " + remote + ": " + msg}
	}
	if err := os.Rename(tmp, local); err != nil {
		cleanup()
		return &ui.Error{Code: "RENAME_FAILED", Message: err.Error()}
	}
	if a != nil && (a.Agent || (a.Output != "" && a.Output != "table")) {
		return emit(a, map[string]any{"remote": remote, "local": local, "bytes": n})
	}
	_, _ = fmt.Fprintf(cmd.OutOrStdout(), "downloaded %s to %s (%d bytes)\n", remote, local, n)
	return nil
}
