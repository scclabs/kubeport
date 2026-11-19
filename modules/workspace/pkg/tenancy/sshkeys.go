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

package tenancy

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"strings"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

// ParseSSHKey validates one authorized_keys line.
//
// A malformed key is rejected at registration rather than written into
// authorized_keys, where sshd would ignore it silently and the user would
// discover the problem only when a login failed.
func ParseSSHKey(line string) (keyType string, blob []byte, comment string, err error) {
	fields := strings.Fields(strings.TrimSpace(line))
	if len(fields) < 2 {
		return "", nil, "", errors.New("ssh key: expected \"<type> <base64> [comment]\"")
	}
	keyType, encoded := fields[0], fields[1]
	if !knownKeyType(keyType) {
		return "", nil, "", errors.New("ssh key: unsupported type " + keyType)
	}
	blob, err = base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		return "", nil, "", errors.New("ssh key: body is not base64")
	}
	// The wire format repeats the type as a length-prefixed string; a body
	// that disagrees with the declared type was probably edited by hand.
	if len(blob) < 4 {
		return "", nil, "", errors.New("ssh key: body is truncated")
	}
	n := binary.BigEndian.Uint32(blob[:4])
	if int(n) > len(blob)-4 || string(blob[4:4+n]) != keyType {
		return "", nil, "", errors.New("ssh key: body does not declare type " + keyType)
	}
	if len(fields) > 2 {
		comment = strings.Join(fields[2:], " ")
	}
	return keyType, blob, comment, nil
}

func knownKeyType(t string) bool {
	switch t {
	case "ssh-ed25519", "ssh-rsa", "ecdsa-sha2-nistp256":
		return true
	default:
		return false
	}
}

// Fingerprint renders the OpenSSH SHA256 fingerprint used by `ssh-keygen -l`.
//
// It is what a user compares against their local key, so it must match the
// tool they already trust rather than a bespoke hash.
func Fingerprint(blob []byte) string {
	sum := sha256.Sum256(blob)
	return "SHA256:" + base64.RawStdEncoding.EncodeToString(sum[:])
}

// KeyLines returns the authorized_keys lines for a workspace: every member's
// inline keys plus every registered SSHKey whose owner is a member.
//
// A key whose owner is not (or no longer) a member is dropped, so removing
// someone from the workspace revokes their SSH access at the next reconcile
// without a second revocation step.
func KeyLines(ws *workspacev1alpha1.Workspace, keys []workspacev1alpha1.SSHKey) []string {
	members := map[string]bool{}
	var out []string
	for _, m := range ws.Spec.Members {
		members[m.Name] = true
		for _, k := range m.SSHPublicKeys {
			if k = strings.TrimSpace(k); k != "" {
				out = append(out, normalizeKeyLine(k))
			}
		}
	}
	for i := range keys {
		k := &keys[i]
		if !members[k.Spec.Owner] {
			continue
		}
		if line := strings.TrimSpace(k.Spec.PublicKey); line != "" {
			out = append(out, normalizeKeyLine(line))
		}
	}
	return dedupe(out)
}

// normalizeKeyLine collapses internal whitespace so two spellings of one key
// do not both land in the file.
func normalizeKeyLine(line string) string {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return line
	}
	return strings.Join(fields, " ")
}

func dedupe(lines []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(lines))
	for _, l := range lines {
		if seen[l] {
			continue
		}
		seen[l] = true
		out = append(out, l)
	}
	return out
}
