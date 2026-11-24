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

package imagehelper

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// maxLayerBytes bounds the compressed layer a helper will hand to a registry.
//
// It is a safety valve, not a quota: the registry enforces the tenant quota.
// An unbounded stream from a devbox whose overlay got symlinked to / would
// otherwise be pushed in full before anyone noticed.
const maxLayerBytes int64 = 200 << 30 // 200 GiB

// Options tune the layer build.
type Options struct {
	// Include is a set of top-level paths to keep; empty keeps everything.
	Include []string
	// Exclude drops prefixes (proc, sys, dev).
	Exclude []string
}

// DefaultExcludes are the pseudo-filesystems that must never enter a layer.
var DefaultExcludes = []string{"/proc", "/sys", "/dev", "/run", "/tmp/.X11-unix"}

type countingWriter struct {
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > maxLayerBytes {
		return 0, fmt.Errorf("compressed layer exceeded %d-byte limit", maxLayerBytes)
	}
	c.n += int64(len(p))
	return len(p), nil
}

// LayerFromDirFile streams dir through tar+gzip directly into a temporary file,
// computing both the uncompressed diffID and the compressed blob digest/size
// without holding the archive in memory. Caller owns removing tmpPath.
func LayerFromDirFile(ctx context.Context, dir string, opts Options) (tmpPath, diffID, blobDigest string, size int64, err error) {
	tmpFile, err := os.CreateTemp("", "kp-layer-*.tar.gz")
	if err != nil {
		return "", "", "", 0, fmt.Errorf("create temp layer: %w", err)
	}
	cleanup := func() {
		_ = tmpFile.Close()
		_ = os.Remove(tmpFile.Name())
	}

	gzHasher := sha256.New()
	var gzCount countingWriter
	gzOut := io.MultiWriter(tmpFile, gzHasher, &gzCount)
	zw, err := gzip.NewWriterLevel(gzOut, gzip.BestSpeed)
	if err != nil {
		cleanup()
		return "", "", "", 0, err
	}

	diffHasher := sha256.New()
	tw := tar.NewWriter(io.MultiWriter(diffHasher, zw))
	seen := map[fileKey]string{}
	excludes := append(append([]string{}, DefaultExcludes...), opts.Exclude...)

	walkErr := filepath.Walk(dir, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil // vanished during the walk: the layer is a point in time
			}
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		name := "/" + filepath.ToSlash(rel)
		for _, ex := range excludes {
			if name == ex || strings.HasPrefix(name, ex+"/") {
				if fi.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if len(opts.Include) > 0 {
			top := "/" + strings.Split(strings.TrimPrefix(name, "/"), "/")[0]
			if !contains(opts.Include, top) {
				if fi.IsDir() && filepath.Dir(name) == "/" {
					return filepath.SkipDir
				}
				return nil
			}
		}
		return appendEntry(tw, p, name, fi, seen)
	})
	if walkErr != nil {
		_ = tw.Close()
		_ = zw.Close()
		cleanup()
		return "", "", "", 0, walkErr
	}
	if err := tw.Close(); err != nil {
		_ = zw.Close()
		cleanup()
		return "", "", "", 0, err
	}
	if err := zw.Close(); err != nil {
		cleanup()
		return "", "", "", 0, err
	}
	if err := tmpFile.Close(); err != nil {
		_ = os.Remove(tmpFile.Name())
		return "", "", "", 0, err
	}

	diffID = "sha256:" + hex.EncodeToString(diffHasher.Sum(nil))
	blobDigest = "sha256:" + hex.EncodeToString(gzHasher.Sum(nil))
	return tmpFile.Name(), diffID, blobDigest, gzCount.n, nil
}

// LayerFromDir tars dir into a gzip layer in memory. Prefer LayerFromDirFile
// for large snapshots/commits to avoid memory pressure.
func LayerFromDir(ctx context.Context, dir string, opts Options) (compressed []byte, diffID string, err error) {
	tmpPath, diffID, _, _, err := LayerFromDirFile(ctx, dir, opts)
	if err != nil {
		return nil, "", err
	}
	defer func() { _ = os.Remove(tmpPath) }()
	compressed, err = os.ReadFile(tmpPath)
	if err != nil {
		return nil, "", err
	}
	return compressed, diffID, nil
}

// fileKey identifies a hard-linked inode.
type fileKey struct {
	dev, ino uint64
}

func appendEntry(tw *tar.Writer, p, name string, fi os.FileInfo, seen map[fileKey]string) error {
	link := ""
	if fi.Mode()&os.ModeSymlink != 0 {
		target, err := os.Readlink(p)
		if err != nil {
			return err
		}
		link = target
	}
	h, err := tar.FileInfoHeader(fi, link)
	if err != nil {
		return err
	}
	h.Name = strings.TrimPrefix(name, "/")
	if fi.IsDir() && !strings.HasSuffix(h.Name, "/") {
		h.Name += "/"
	}
	if fi.Mode().IsRegular() {
		// A second name for an inode already archived is written as a tar
		// hard link. Deciding before WriteHeader is what makes that possible:
		// the type byte is part of the header and cannot be patched later.
		if k, ok := keyOf(fi); ok {
			if first, dup := seen[k]; dup && first != h.Name {
				h.Typeflag = tar.TypeLink
				h.Linkname = first
				h.Size = 0
				return tw.WriteHeader(h)
			}
			seen[k] = h.Name
		}
	}
	if err := tw.WriteHeader(h); err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()
	_, err = io.CopyN(tw, f, fi.Size())
	return err
}

func keyOf(fi os.FileInfo) (fileKey, bool) {
	k, ok := inodeOf(fi)
	return k, ok && k.ino != 0
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s || "/"+v == s {
			return true
		}
	}
	return false
}

// LayerName is the archive name of the first entry of a layer. It is only used
// for the history comment and for tests that want a stable name.
func LayerName(dir string) string {
	return path.Base(filepath.Clean(dir))
}
