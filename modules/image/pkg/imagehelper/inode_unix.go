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

//go:build unix

package imagehelper

import (
	"os"
	"syscall"
)

// inodeOf reads the (device, inode) pair that identifies a hard link.
//
// It is behind a build tag because the answer is platform-specific: the helper
// only ever runs in a Linux container, but the package is compiled on the
// developer's machine too, and a Windows build must not fail on a syscall that
// does not exist there.
func inodeOf(fi os.FileInfo) (fileKey, bool) {
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !ok {
		return fileKey{}, false
	}
	// The conversion is redundant on linux (Stat_t.Dev is uint64 there) and
	// required on darwin (it is int32), and the tag covers both. unconvert
	// judges one GOOS at a time, so it flags the linux view.
	//
	//nolint:unconvert // Stat_t.Dev is int32 on darwin and uint64 on linux
	return fileKey{dev: uint64(st.Dev), ino: st.Ino}, true
}
