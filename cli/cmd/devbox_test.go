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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/scclabs/kubeport/cli/ui"
)

func TestDevBoxCreateDropsRemovedFlags(t *testing.T) {
	c := newDevBoxCreate(&ui.Attributes{})
	for _, name := range []string{"model", "preemptible"} {
		if c.Flags().Lookup(name) != nil {
			t.Fatalf("kpctl devbox create must not expose removed flag --%s", name)
		}
	}
	if c.Flags().Lookup("volume") == nil {
		t.Fatal("kpctl devbox create must keep --volume for PVC mounts")
	}
	if c.Flags().Lookup("persist-workspace") != nil {
		t.Fatal("kpctl devbox create must not expose the removed --persist-workspace flag")
	}
	if c.Flags().Lookup("root-disk-retention-days") == nil {
		t.Fatal("kpctl devbox create must expose --root-disk-retention-days")
	}
}

func encodeSSHBlob(parts ...[]byte) string {
	var buf []byte
	for _, p := range parts {
		var lenBuf [4]byte
		binary.BigEndian.PutUint32(lenBuf[:], uint32(len(p)))
		buf = append(buf, lenBuf[:]...)
		buf = append(buf, p...)
	}
	return base64.StdEncoding.EncodeToString(buf)
}

func TestSSHPublicKeysFromDir(t *testing.T) {
	dir := t.TempDir()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyType := "ssh-ed25519"
	valid := keyType + " " + encodeSSHBlob([]byte(keyType), pub) + " dev@laptop"

	if err := os.WriteFile(filepath.Join(dir, "id_ed25519.pub"), []byte(valid+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "id_rsa.pub"), []byte("not an SSH key"), 0o600); err != nil {
		t.Fatal(err)
	}

	keys := sshPublicKeysFromDir(dir)
	if len(keys) != 1 || keys[0] != valid {
		t.Fatalf("sshPublicKeysFromDir = %q, want [%q]", keys, valid)
	}
	if got := sshPublicKeysFromDir(filepath.Join(dir, "missing")); len(got) != 0 {
		t.Fatalf("missing directory should yield no keys, got %q", got)
	}
}
