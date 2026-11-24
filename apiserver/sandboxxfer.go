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

package apiserver

import (
	"archive/tar"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/scclabs/kubeport/apiserver/api"
	"github.com/scclabs/kubeport/pkg/kinds"
)

// maxSandboxEntry bounds one file crossing the sandbox boundary.
//
// Like the volume agent's, the bound is per entry rather than per request:
// a tarball can legitimately hold many files and the sum says nothing about
// any one of them, but a single entry larger than this is a mistake (a raw
// disk image, a runaway checkpoint) that should fail at the header instead of
// after a terabyte of traffic.
const maxSandboxEntry int64 = 64 << 30

// TrailerError names the header that reports a failed download.
//
// A download has already committed to a 200 and started writing bytes by the
// time the remote tar fails, so the only place left to say "this is not the
// file you asked for" is a trailer. Clients must treat a non-empty value as a
// failure and discard what they received.
const TrailerError = "X-Kubeport-Transfer-Error"

// uploadSandbox streams a tar body into the sandbox at ?path=.
//
// The wire is a tarball in both directions on purpose: a sandbox image may have
// no `cp`, no sftp and no shared mount, but tar is in busybox. The API server
// re-emits each entry rather than piping the client's bytes through, because a
// header is the only place to refuse `..`, an absolute name or an entry that is
// larger than a file transfer should be, and a header cannot be checked after
// the data has already followed it.
func (s *Server) uploadSandbox(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, claim, ns string) {
	remote, err := transferPath(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	pod, container, err := s.sandboxTarget(r, sc, kind, claim, ns)
	if err != nil {
		writeErr(w, err)
		return
	}

	pr, pw := io.Pipe()
	done := make(chan relayResult, 1)
	go func() {
		res := relayTar(r.Body, pw)
		_ = pw.CloseWithError(res.err)
		done <- res
	}()

	stderr := newBoundedBuffer(maxExecOutput)
	runErr := s.streamExec(r.Context(), sc, pod, container,
		// $1 rather than string interpolation: a path with a space or a quote
		// would otherwise become shell syntax.
		[]string{"sh", "-c", `mkdir -p "$1" && exec tar -xf - -C "$1" --no-same-owner`, "kp-upload", path.Dir(remote)},
		remotecommand.StreamOptions{Stdin: pr, Stderr: stderr})

	// The exec can fail while the relay is still blocked writing into the
	// pipe; closing the read end releases it so the result can be collected.
	_ = pr.CloseWithError(io.ErrClosedPipe)
	res := <-done

	switch {
	case res.err != nil:
		writeErr(w, &api.Error{Status: http.StatusBadRequest, Code: "BAD_TAR",
			Message: "the upload body is not a usable tarball: " + res.err.Error(),
			Hint:    "send the bytes as a tar stream; `kpctl sandbox upload` does this for you"})
	case runErr != nil:
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		writeErr(w, &api.Error{Status: http.StatusBadGateway, Code: "UNPACK_FAILED",
			Message: "the sandbox could not unpack the upload: " + msg,
			Hint:    "check that the destination directory is writable by the sandbox's user"})
	default:
		writeJSON(w, http.StatusOK, map[string]any{
			"remote": remote,
			"bytes":  res.bytes,
			"files":  res.files,
		})
	}
}

// downloadSandbox tars ?path= out of the sandbox and streams it to the caller.
func (s *Server) downloadSandbox(w http.ResponseWriter, r *http.Request, sc *scoped, kind *kinds.Kind, claim, ns string) {
	remote, err := transferPath(r)
	if err != nil {
		writeErr(w, err)
		return
	}
	if remote == "/" {
		writeErr(w, api.BadRequest("refusing to download /", "pass a narrower path"))
		return
	}
	pod, container, err := s.sandboxTarget(r, sc, kind, claim, ns)
	if err != nil {
		writeErr(w, err)
		return
	}

	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Trailer", TrailerError)
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	stderr := newBoundedBuffer(maxExecOutput)
	runErr := s.streamExec(r.Context(), sc, pod, container,
		[]string{"sh", "-c", `exec tar -cf - -C "$1" -- "$2"`, "kp-download", path.Dir(remote), path.Base(remote)},
		remotecommand.StreamOptions{Stdout: flushWriter{w: w, f: flusher}, Stderr: stderr})
	if runErr != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = runErr.Error()
		}
		w.Header().Set(TrailerError, msg)
	}
}

// transferPath reads and validates the ?path= a transfer addresses.
//
// Absolute only: the sandbox's working directory belongs to whatever process
// the claim is running, and "where did that file actually land" is not a
// question worth making a caller debug.
func transferPath(r *http.Request) (string, error) {
	p := r.URL.Query().Get("path")
	if p == "" {
		return "", api.BadRequest("a transfer needs a path", "pass ?path=/work/data.bin")
	}
	if !path.IsAbs(p) {
		return "", api.BadRequest("transfer path must be absolute: "+p, "pass ?path=/work/data.bin")
	}
	clean := path.Clean(p)
	if clean != p || strings.Contains(clean, "..") {
		return "", api.BadRequest("transfer path is not canonical: "+p, "pass a clean absolute path")
	}
	return clean, nil
}

// sandboxTarget resolves the pod and container a transfer runs in.
func (s *Server) sandboxTarget(r *http.Request, sc *scoped, kind *kinds.Kind, claim, ns string) (*corev1.Pod, string, error) {
	if ns == "" {
		return nil, "", api.BadRequest("a file transfer needs a workspace",
			"pass --workspace so the API server knows which namespace the sandbox is in")
	}
	pod, err := s.sandboxPod(r, sc, kind, claim, ns)
	if err != nil {
		return nil, "", err
	}
	// A claim creates one container; a pod with several is the pool's choice,
	// and the first is the one the claim's command runs in.
	if len(pod.Spec.Containers) == 0 {
		return nil, "", &api.Error{Status: http.StatusConflict, Code: "NO_CONTAINER",
			Message: "sandbox pod " + pod.Name + " has no containers",
			Hint:    "the pod may still be starting"}
	}
	return pod, pod.Spec.Containers[0].Name, nil
}

// streamExec runs one command with arbitrary streams.
//
// It is the general form of execSandbox: exec needs both outputs buffered into
// JSON, a transfer needs bytes moving in one direction without ever being held
// in the API server's heap.
func (s *Server) streamExec(ctx context.Context, sc *scoped, pod *corev1.Pod, container string,
	command []string, streams remotecommand.StreamOptions) error {
	cs, err := clientsetFor(sc.cfg)
	if err != nil {
		return FromAPI(err)
	}
	opts := &corev1.PodExecOptions{
		Container: container,
		Command:   command,
		Stdin:     streams.Stdin != nil,
		Stdout:    streams.Stdout != nil,
		Stderr:    streams.Stderr != nil,
	}
	request := cs.CoreV1().RESTClient().Post().
		Resource("pods").
		Namespace(pod.Namespace).
		Name(pod.Name).
		SubResource("exec").
		VersionedParams(opts, scheme.ParameterCodec)
	executor, err := remotecommand.NewSPDYExecutor(sc.cfg, http.MethodPost, request.URL())
	if err != nil {
		return &api.Error{Status: http.StatusBadGateway, Code: "EXEC_UNAVAILABLE",
			Message: "cannot reach the sandbox exec endpoint: " + err.Error()}
	}
	return executor.StreamWithContext(ctx, streams)
}

// relayResult is what one upload body turned into.
type relayResult struct {
	bytes int64
	files int
	err   error
}

// relayTar re-emits a tar stream entry by entry, validating each header.
func relayTar(src io.Reader, dst io.Writer) relayResult {
	tr := tar.NewReader(src)
	tw := tar.NewWriter(dst)
	var res relayResult
	symlinks := map[string]struct{}{}

	fail := func(err error) relayResult {
		res.err = err
		return res
	}
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fail(err)
		}
		switch h.Typeflag {
		case tar.TypeReg, tar.TypeDir, tar.TypeLink, tar.TypeSymlink:
		default:
			return fail(fmt.Errorf("entry %q has unsupported tar type %q", h.Name, h.Typeflag))
		}
		name, ok := safeEntryName(h.Name)
		if !ok {
			return fail(fmt.Errorf("entry %q escapes the destination directory", h.Name))
		}
		if _, isSym := symlinks[name]; isSym {
			return fail(fmt.Errorf("entry %q conflicts with an earlier symlink", h.Name))
		}
		for dir := path.Dir(name); dir != "." && dir != "/"; dir = path.Dir(dir) {
			if _, isSym := symlinks[dir]; isSym {
				return fail(fmt.Errorf("entry %q traverses symlink %q", h.Name, dir))
			}
		}
		h.Name = name
		switch h.Typeflag {
		case tar.TypeLink:
			target, ok := safeEntryName(h.Linkname)
			if !ok {
				return fail(fmt.Errorf("hard link %q points at %q, outside the destination", h.Name, h.Linkname))
			}
			h.Linkname = target
		case tar.TypeSymlink:
			// A symlink whose target leaves the tree lets subsequent entries
			// follow it and write outside the destination directory.
			if h.Linkname == "" || path.IsAbs(h.Linkname) {
				return fail(fmt.Errorf("symlink %q points at %q, outside the destination", h.Name, h.Linkname))
			}
			resolved := path.Clean(path.Join(path.Dir(h.Name), h.Linkname))
			if resolved == ".." || strings.HasPrefix(resolved, "../") || path.IsAbs(resolved) {
				return fail(fmt.Errorf("symlink %q points at %q, outside the destination", h.Name, h.Linkname))
			}
			symlinks[name] = struct{}{}
		}
		if h.Size < 0 || h.Size > maxSandboxEntry {
			return fail(fmt.Errorf("entry %q is %d bytes, over the %d limit", h.Name, h.Size, maxSandboxEntry))
		}
		if err := tw.WriteHeader(h); err != nil {
			return fail(err)
		}
		n, err := io.Copy(tw, tr)
		if err != nil {
			return fail(err)
		}
		res.bytes += n
		res.files++
	}
	if err := tw.Close(); err != nil {
		return fail(err)
	}
	return res
}

// safeEntryName accepts a relative name that stays inside its directory.
func safeEntryName(name string) (string, bool) {
	if name == "" || path.IsAbs(name) {
		return "", false
	}
	clean := path.Clean(name)
	if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", false
	}
	return clean, true
}

// flushWriter forwards each write and the http.Flusher behind it.
//
// Without the flush a download arrives in whatever sizes net/http chose, which
// looks exactly like a stalled transfer to a caller watching progress.
type flushWriter struct {
	w io.Writer
	f http.Flusher
}

func (fw flushWriter) Write(p []byte) (int, error) {
	n, err := fw.w.Write(p)
	if fw.f != nil {
		fw.f.Flush()
	}
	return n, err
}
