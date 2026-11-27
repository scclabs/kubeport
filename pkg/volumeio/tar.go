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

package volumeio

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
)

// MaxEntryBytes bounds a single extracted file.
//
// The cap exists because the agent runs as the tenant: an unbounded upload is
// an unbounded write into the tenant's quota, and the first symptom would be a
// full shared filesystem for every other tenant on it. Decompression ratios
// make a byte cap on the compressed stream useless, so it is applied per entry
// after the header is read.
const MaxEntryBytes int64 = 64 << 30 // 64 GiB

// MaxArchiveEntries caps the number of tar entries processed in one ExtractTar
// call to defend against inode exhaustion / archive bombs.
const MaxArchiveEntries = 1_000_000

// WriteTar streams the subtree named by src as a tar archive rooted at the
// destination's base name.
//
// Streaming, not staging: a 5 TiB dataset is moved through the client's
// connection, never through a temporary copy on the agent's node.
func WriteTar(w io.Writer, root, src string) error {
	return WriteTarAs(w, root, src, "")
}

// WriteTarAs is WriteTar with an explicit archive name for the root entry.
//
// Upload uses it: the file being sent is named by its local basename, and the
// archive must say "x.tar.gz", not the temporary path the client chose. An
// empty as keeps WriteTar's behaviour of using the volume path.
func WriteTarAs(w io.Writer, root, src, as string) error {
	full, err := Resolve(root, src)
	if err != nil {
		return err
	}
	if err := CheckWithinRoot(root, filepath.Dir(full)); err != nil {
		return err
	}
	info, err := os.Lstat(full)
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		if err := CheckWithinRoot(root, full); err != nil {
			return err
		}
	}
	tw := tar.NewWriter(w)
	prefix := path.Clean("/" + strings.ReplaceAll(src, "\\", "/"))
	if as != "" {
		cleanAs := path.Clean("/" + strings.ReplaceAll(as, "\\", "/"))
		trimmed := strings.TrimPrefix(cleanAs, "/")
		if trimmed == "" || trimmed == "." || strings.Contains(as, "..") {
			return fmt.Errorf("invalid archive prefix %q", as)
		}
		prefix = cleanAs
	}

	walk := func(p string, fi os.FileInfo) error {
		rel, err := filepath.Rel(full, p)
		if err != nil {
			return err
		}
		name := prefix
		if rel != "." {
			name = path.Join(prefix, filepath.ToSlash(rel))
		}
		name = strings.TrimPrefix(name, "/")
		if name == "" {
			name = "."
		}
		linkTarget := ""
		if fi.Mode()&os.ModeSymlink != 0 {
			linkTarget, err = os.Readlink(p)
			if err != nil {
				return err
			}
		}
		h, err := tar.FileInfoHeader(fi, linkTarget)
		if err != nil {
			return err
		}
		if fi.Mode().IsRegular() && fi.Size() > MaxEntryBytes {
			return fmt.Errorf("%s is %d bytes, over the %d-byte single-file limit", name, fi.Size(), MaxEntryBytes)
		}
		h.Name = name
		if fi.IsDir() && h.Name != "." && !strings.HasSuffix(h.Name, "/") {
			h.Name += "/"
		}
		// The archive is content, not a restore: it carries permissions so an
		// executable stays executable, but not the owner, because the UID on
		// the source node means nothing on the destination and a root-owned
		// tar extracted by a non-root consumer fails for the wrong reason.
		h.Uid, h.Gid, h.Uname, h.Gname = 0, 0, "", ""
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

	if !info.IsDir() {
		if err := walk(full, info); err != nil {
			return err
		}
		return tw.Close()
	}
	err = filepath.Walk(full, func(p string, fi os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		// A symlink is archived as a symlink and never descended into: tar's
		// own behaviour, kept explicit so a link cycle inside a volume cannot
		// turn a download into an infinite stream.
		return walk(p, fi)
	})
	if err != nil {
		return err
	}
	return tw.Close()
}

// checkNoSymlinkEscape refuses a destination whose deepest existing ancestor
// resolves outside root.
func checkNoSymlinkEscape(root, dest string) error {
	return CheckWithinRoot(root, filepath.Dir(dest))
}

// checkSymlinkTarget ensures a symlink created at dest cannot point outside root,
// resolving canonical parent directories and walking intermediate symlinks
// along linkname. Caller must ensure filepath.Dir(dest) already exists and
// stays within root.
func checkSymlinkTarget(root, dest, linkname string) error {
	if linkname == "" {
		return errors.New("symlink has empty target")
	}
	if filepath.IsAbs(linkname) || strings.HasPrefix(linkname, "/") || strings.HasPrefix(linkname, `\`) {
		return errors.New("absolute symlink target escapes the volume")
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if canon, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = canon
	}
	parent := filepath.Dir(dest)
	canonParent, err := filepath.EvalSymlinks(parent)
	if err != nil {
		return fmt.Errorf("resolve symlink parent %q: %w", parent, err)
	}
	if err := ensureWithinCanonicalRoot(absRoot, canonParent); err != nil {
		return errors.New("symlink parent escapes the volume")
	}
	// Walk every path segment in linkname from the canonical parent so an
	// intermediate symlink (such as s1 -> .) followed by ".." cannot collapse
	// directory depth and escape absRoot.
	cur := canonParent
	cleaned := path.Clean(strings.ReplaceAll(linkname, "\\", "/"))
	for _, seg := range strings.Split(cleaned, "/") {
		switch seg {
		case "", ".":
		case "..":
			cur = filepath.Dir(cur)
		default:
			next := filepath.Join(cur, seg)
			if canonNext, err := filepath.EvalSymlinks(next); err == nil {
				cur = canonNext
			} else {
				cur = next
			}
		}
		if err := ensureWithinCanonicalRoot(absRoot, cur); err != nil {
			return errors.New("symlink target escapes the volume")
		}
	}
	resolvedTarget := filepath.Clean(filepath.Join(canonParent, filepath.FromSlash(linkname)))
	return ensureWithinCanonicalRoot(absRoot, resolvedTarget)
}

func ensureWithinCanonicalRoot(absRoot, candidate string) error {
	rel, err := filepath.Rel(absRoot, candidate)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("symlink target escapes the volume")
	}
	return nil
}

// ExtractTar unpacks a tar stream into dir.
//
// Every entry is re-rooted under dir with JoinRemote and the resolved path is
// checked again after join, so a crafted "../.." header cannot write outside
// the volume. Special files (devices, fifos) are refused rather than skipped
// silently: an archive that contains one is not one this service produces, and
// ignoring it would make the extraction "succeed" while dropping data.
func ExtractTar(r io.Reader, root, dir string, overwrite bool) (int, error) {
	target, err := Resolve(root, dir)
	if err != nil {
		return 0, err
	}
	if err := CheckWithinRoot(root, target); err != nil {
		return 0, err
	}
	if err := os.MkdirAll(target, 0o750); err != nil {
		return 0, err
	}
	if err := CheckWithinRoot(root, target); err != nil {
		return 0, err
	}
	tr := tar.NewReader(r)
	n := 0
	for {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			return n, nil
		}
		if err != nil {
			return n, err
		}
		name := strings.TrimPrefix(path.Clean("/"+strings.ReplaceAll(h.Name, "\\", "/")), "/")
		if name == "" || name == "." {
			continue
		}
		if n >= MaxArchiveEntries {
			return n, fmt.Errorf("archive exceeds max entry limit (%d)", MaxArchiveEntries)
		}
		dest, err := Resolve(target, name)
		if err != nil {
			return n, fmt.Errorf("archive entry %q: %w", h.Name, err)
		}
		if err := checkNoSymlinkEscape(target, dest); err != nil {
			return n, fmt.Errorf("archive entry %q: %w", h.Name, err)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if fi, lerr := os.Lstat(dest); lerr == nil && fi.Mode()&os.ModeSymlink != 0 {
				return n, fmt.Errorf("archive entry %q: destination is a symlink", h.Name)
			}
			if err := os.MkdirAll(dest, 0o750); err != nil {
				return n, err
			}
		case tar.TypeReg:
			if h.Size < 0 || h.Size > MaxEntryBytes {
				return n, fmt.Errorf("archive entry %q has invalid size %d (max %d)", h.Name, h.Size, MaxEntryBytes)
			}
			if fi, lerr := os.Lstat(dest); lerr == nil {
				if !overwrite {
					return n, fmt.Errorf("%s already exists (pass --force to overwrite)", name)
				}
				if fi.Mode()&os.ModeSymlink != 0 {
					if err := os.Remove(dest); err != nil {
						return n, err
					}
				}
			}
			if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
				return n, err
			}
			if err := checkNoSymlinkEscape(target, dest); err != nil {
				return n, fmt.Errorf("archive entry %q: %w", h.Name, err)
			}
			mode := os.FileMode(0o640)
			if h.Mode&0o111 != 0 {
				mode = 0o750
			}
			f, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
			if err != nil {
				return n, err
			}
			// LimitReader, not CopyN: a header that claims a size the stream
			// does not carry must fail here rather than pad the file.
			if _, err := io.CopyN(f, tr, h.Size); err != nil {
				_ = f.Close()
				return n, fmt.Errorf("archive entry %q: %w", h.Name, err)
			}
			if err := f.Close(); err != nil {
				return n, err
			}
		case tar.TypeSymlink:
			if !overwrite {
				if _, err := os.Lstat(dest); err == nil {
					return n, fmt.Errorf("%s already exists (pass --force to overwrite)", name)
				}
			}
			// Create and verify parent directories BEFORE validating the symlink
			// target so canonical parent resolution cannot be skipped or tricked
			// by non-existent intermediate symlinked directories (e.g. s1 -> .).
			if err := os.MkdirAll(filepath.Dir(dest), 0o750); err != nil {
				return n, err
			}
			if err := checkNoSymlinkEscape(target, dest); err != nil {
				return n, fmt.Errorf("archive entry %q: %w", h.Name, err)
			}
			if err := checkSymlinkTarget(target, dest, h.Linkname); err != nil {
				return n, fmt.Errorf("archive entry %q: %w", h.Name, err)
			}
			_ = os.Remove(dest)
			if err := os.Symlink(h.Linkname, dest); err != nil {
				return n, err
			}
		default:
			return n, fmt.Errorf("archive entry %q has unsupported type %q", h.Name, string(h.Typeflag))
		}
		n++
	}
}
