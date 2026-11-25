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
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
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

const (
	// WhiteoutPrefix marks a deleted entry in an OCI layer (.wh.<name>).
	WhiteoutPrefix = ".wh."
	// OpaqueMarker marks a replaced directory in an OCI layer (.wh..wh..opq).
	OpaqueMarker = ".wh..wh..opq"
	whiteoutMode = 0o600
)

// Options tune the layer build.
type Options struct {
	// Include is a set of top-level paths to keep; empty keeps everything.
	Include []string
	// Exclude drops prefixes or globs relative to layer root.
	Exclude []string
	// OpaqueDirs lists slash-separated relative paths of OverlayFS directories
	// carrying overlay.opaque=y to emit as .wh..wh..opq markers.
	OpaqueDirs []string
	// UseDevBoxDefaults excludes runtime pseudo-filesystems, container runtime
	// injected /etc files, and host SSH keys captured during DevBox execution.
	UseDevBoxDefaults bool
	// CleanPackageCache drops apt, pip, uv, and npm download caches when true.
	CleanPackageCache bool
}

// DefaultExcludes are the pseudo-filesystems that must never enter a layer.
var DefaultExcludes = []string{"/proc", "/sys", "/dev", "/run", "/tmp/.X11-unix"}

var devBoxExcludeRules = []string{
	"tmp/**", "var/tmp/**", "run/**", "var/run/**", "proc/**", "sys/**", "dev/**",
	".old_root/**",
	"etc/hosts", "etc/hostname", "etc/resolv.conf",
	"etc/ssh/ssh_host_*_key", "etc/ssh/ssh_host_*_key.pub",
	"run/secrets/**", "var/run/secrets/**",
	"root/.local/share/jupyter/runtime/**",
}

var packageCacheExcludeRules = []string{
	"var/cache/apt/archives/**",
	"root/.cache/pip/**",
	"home/*/.cache/pip/**",
	"root/.cache/uv/**",
	"root/.npm/_cacache/**",
}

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

// ReadOpaqueDirsFile loads the .meta/opaque-dirs.json index produced by kp-devbox-init.
// A missing file yields nil, nil so snapshots without an opaque index still succeed.
func ReadOpaqueDirsFile(metaPath string) ([]string, error) {
	raw, err := os.ReadFile(metaPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, fmt.Errorf("read opaque dir index %s: %w", metaPath, err)
	}
	var dirs []string
	if err := json.Unmarshal(raw, &dirs); err != nil {
		return nil, fmt.Errorf("parse opaque dir index %s: %w", metaPath, err)
	}
	return dirs, nil
}

type excludeRule struct {
	matched func(absName, rel string) bool
}

func compileExcludeRules(opts *Options) ([]excludeRule, error) {
	if opts == nil {
		opts = &Options{}
	}
	patterns := make([]string, 0, len(DefaultExcludes)+len(devBoxExcludeRules)+len(packageCacheExcludeRules)+len(opts.Exclude))
	patterns = append(patterns, DefaultExcludes...)
	if opts.UseDevBoxDefaults {
		patterns = append(patterns, devBoxExcludeRules...)
	}
	if opts.CleanPackageCache {
		patterns = append(patterns, packageCacheExcludeRules...)
	}
	patterns = append(patterns, opts.Exclude...)

	rules := make([]excludeRule, 0, len(patterns))
	for _, raw := range patterns {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		// Legacy prefix exclude starting with "/" and containing no glob metacharacters.
		if strings.HasPrefix(trimmed, "/") && !strings.ContainsAny(trimmed, "*?[") {
			prefix := strings.TrimSuffix(trimmed, "/")
			rules = append(rules, excludeRule{
				matched: func(absName, _ string) bool {
					return absName == prefix || strings.HasPrefix(absName, prefix+"/")
				},
			})
			continue
		}
		pat := strings.TrimPrefix(trimmed, "/")
		if base, ok := strings.CutSuffix(pat, "/**"); ok {
			rules = append(rules, excludeRule{
				matched: func(_, rel string) bool {
					return rel == base || strings.HasPrefix(rel, base+"/")
				},
			})
			continue
		}
		if _, err := path.Match(pat, "probe"); err != nil {
			return nil, fmt.Errorf("invalid exclude pattern %q: %w", raw, err)
		}
		rules = append(rules, excludeRule{
			matched: func(_, rel string) bool {
				if ok, _ := path.Match(pat, rel); ok {
					return true
				}
				if base, ok := strings.CutSuffix(pat, "/*"); ok && rel == base {
					return true
				}
				return false
			},
		})
	}
	return rules, nil
}

func normalizeOpaqueDirs(dirs []string) (map[string]struct{}, error) {
	out := make(map[string]struct{}, len(dirs))
	for _, dir := range dirs {
		clean := path.Clean(strings.TrimPrefix(filepath.ToSlash(dir), "./"))
		if clean == "." || clean == "" {
			continue
		}
		if clean == ".." || strings.HasPrefix(clean, "../") || path.IsAbs(clean) {
			return nil, fmt.Errorf("opaque dir %q escapes the layer", dir)
		}
		out[clean] = struct{}{}
	}
	return out, nil
}

// LayerFromDirFile streams dir through tar+gzip directly into a temporary file,
// computing both the uncompressed diffID and the compressed blob digest/size
// without holding the archive in memory. Caller owns removing tmpPath.
func LayerFromDirFile(ctx context.Context, dir string, opts *Options) (tmpPath, diffID, blobDigest string, size int64, err error) {
	if opts == nil {
		opts = &Options{}
	}
	excludes, err := compileExcludeRules(opts)
	if err != nil {
		return "", "", "", 0, err
	}
	opaqueSet, err := normalizeOpaqueDirs(opts.OpaqueDirs)
	if err != nil {
		return "", "", "", 0, err
	}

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

	walkErr := filepath.Walk(dir, func(p string, fi os.FileInfo, walkErr error) error {
		if walkErr != nil {
			if errors.Is(walkErr, os.ErrNotExist) {
				return nil
			}
			return walkErr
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
		tarRel := filepath.ToSlash(rel)
		absName := "/" + tarRel
		for _, rule := range excludes {
			if rule.matched(absName, tarRel) {
				if fi.IsDir() {
					return filepath.SkipDir
				}
				return nil
			}
		}
		if len(opts.Include) > 0 {
			top := "/" + strings.Split(strings.TrimPrefix(absName, "/"), "/")[0]
			if !contains(opts.Include, top) {
				if fi.IsDir() && filepath.Dir(absName) == "/" {
					return filepath.SkipDir
				}
				return nil
			}
		}
		return appendEntry(tw, p, absName, tarRel, fi, opaqueSet, seen)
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
func LayerFromDir(ctx context.Context, dir string, opts *Options) (compressed []byte, diffID string, err error) {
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

func appendEntry(tw *tar.Writer, p, absName, tarRel string, fi os.FileInfo, opaqueSet map[string]struct{}, seen map[fileKey]string) error {
	if isZeroCharDevice(fi) {
		return writeWhiteoutHeader(tw, tarRel, fi)
	}
	if fi.Mode()&(fs.ModeNamedPipe|fs.ModeSocket) != 0 {
		return nil
	}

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
	h.Name = strings.TrimPrefix(absName, "/")
	if fi.IsDir() && !strings.HasSuffix(h.Name, "/") {
		h.Name += "/"
	}
	if fi.Mode().IsRegular() {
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
	if fi.IsDir() {
		if _, isOpaque := opaqueSet[tarRel]; isOpaque {
			return tw.WriteHeader(&tar.Header{
				Typeflag: tar.TypeReg,
				Name:     path.Join(tarRel, OpaqueMarker),
				Mode:     whiteoutMode,
				Size:     0,
				ModTime:  fi.ModTime(),
				Format:   tar.FormatPAX,
			})
		}
		return nil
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

func writeWhiteoutHeader(tw *tar.Writer, tarRel string, fi os.FileInfo) error {
	return tw.WriteHeader(&tar.Header{
		Typeflag: tar.TypeReg,
		Name:     path.Join(path.Dir(tarRel), WhiteoutPrefix+path.Base(tarRel)),
		Mode:     whiteoutMode,
		Size:     0,
		ModTime:  fi.ModTime(),
		Format:   tar.FormatPAX,
	})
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

// LayerName is the archive name of the first entry of a layer.
func LayerName(dir string) string {
	return path.Base(filepath.Clean(dir))
}
