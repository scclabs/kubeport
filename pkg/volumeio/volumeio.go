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

// Package volumeio is the stateless half of `kpctl storage ls` and
// `kpctl storage cp`: it resolves a caller-supplied path inside a mounted
// volume, lists it, and streams files as tar.
//
// It holds no HTTP server and no Kubernetes client, so the same rules run in
// the in-cluster file agent, in the hub, and in a test. The safety rules live
// here rather than in the agent because the agent is a pod inside the tenant
// namespace: a path that escapes the volume is a path that reads every secret
// the tenant's service account can read, and that check must be unit-testable
// rather than reviewed by eye.
package volumeio

import (
	"errors"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Entry is one directory child as the console and kpctl render it.
type Entry struct {
	Name    string `json:"name"`
	Path    string `json:"path"`
	Dir     bool   `json:"dir"`
	Size    int64  `json:"size"`
	Mode    string `json:"mode"`
	ModTime string `json:"modTime"`
	// Link is set for a symlink; a symlink is never followed when listing, so
	// a link into another volume does not silently widen the read.
	Link string `json:"link,omitempty"`
}

// Resolve maps a caller path to a real path inside root.
//
// The path is cleaned and joined, never trusted: " ../../etc/shadow" from a
// caller who can write an annotation would otherwise be resolved by the OS
// against the agent's own filesystem. Absolute paths are allowed and are taken
// relative to the volume root, because that is how a user talks about a shared
// filesystem ("/datasets/imagenet").
func Resolve(root, name string) (string, error) {
	if root == "" {
		return "", errors.New("volume root is not configured")
	}
	if strings.ContainsRune(name, 0) {
		return "", errors.New("path contains a NUL byte")
	}
	// path.Clean collapses "a/../../" to ".." only when it escapes; the join
	// below then puts it under root and the prefix check catches the escape.
	clean := path.Clean("/" + strings.ReplaceAll(name, "\\", "/"))
	if clean == "/" {
		return root, nil
	}
	full := filepath.Join(root, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	absFull, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	rel, err := filepath.Rel(absRoot, absFull)
	if err != nil {
		return "", err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", errors.New("path escapes the volume")
	}
	return absFull, nil
}

// CheckWithinRoot proves that the deepest existing ancestor of p (and p itself
// if it exists as a directory or non-symlink) resolves within the canonical root.
func CheckWithinRoot(root, p string) error {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if canon, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = canon
	}
	cur, err := filepath.Abs(p)
	if err != nil {
		return err
	}
	for {
		resolved, err := filepath.EvalSymlinks(cur)
		if err == nil {
			rel, err := filepath.Rel(absRoot, resolved)
			if err != nil {
				return err
			}
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return errors.New("path follows a symlink out of the volume")
			}
			return nil
		}
		if !os.IsNotExist(err) {
			return err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return errors.New("path follows a symlink out of the volume")
		}
		cur = parent
	}
}

// List answers one directory.
//
// A caller path that is a regular file lists that file alone, so `kpctl storage
// ls volume:/big/file.safetensors` answers a question someone actually asked
// instead of returning a confusing empty list.
func List(root, name string) ([]Entry, error) {
	full, err := Resolve(root, name)
	if err != nil {
		return nil, err
	}
	if err := CheckWithinRoot(root, filepath.Dir(full)); err != nil {
		return nil, err
	}
	st, err := os.Lstat(full)
	if err != nil {
		return nil, err
	}
	base := path.Clean("/" + strings.ReplaceAll(name, "\\", "/"))

	if st.Mode()&fs.ModeSymlink != 0 || !st.IsDir() {
		return []Entry{entryFor(base, filepath.Base(full), full, st)}, nil
	}
	if err := CheckWithinRoot(root, full); err != nil {
		return nil, err
	}
	ents, err := os.ReadDir(full)
	if err != nil {
		return nil, err
	}
	out := make([]Entry, 0, len(ents))
	for _, de := range ents {
		// Lstat, not Stat: an entry that is a symlink is reported as one, and
		// its target is printed rather than followed. A link into a different
		// volume must not turn a directory listing into a read of that volume.
		info, err := os.Lstat(filepath.Join(full, de.Name()))
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, err
		}
		p := path.Join(base, de.Name())
		if !strings.HasPrefix(p, "/") {
			p = "/" + p
		}
		out = append(out, entryFor(p, de.Name(), filepath.Join(full, de.Name()), info))
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Dir != out[j].Dir {
			return out[i].Dir
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// entryFor projects one filesystem object. OnDisk is the real path, used only
// to read a symlink's printed target; the entry itself carries the volume path
// the caller asked in.
func entryFor(p, name, onDisk string, info fs.FileInfo) Entry {
	e := Entry{
		Name:    name,
		Path:    p,
		Dir:     info.IsDir(),
		Size:    info.Size(),
		Mode:    info.Mode().String(),
		ModTime: info.ModTime().UTC().Format(time.RFC3339),
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		if target, err := os.Readlink(onDisk); err == nil {
			e.Link = target
		}
	}
	return e
}

// JoinRemote joins a caller-supplied directory and a file name onto one
// volume path, keeping the result inside the volume.
func JoinRemote(dir, name string) (string, error) {
	if name == "" || name == "." || name == ".." || strings.ContainsRune(name, '/') {
		return "", errors.New("name must be a single path element")
	}
	clean := path.Clean("/" + strings.ReplaceAll(dir, "\\", "/"))
	return path.Join(clean, name), nil
}
