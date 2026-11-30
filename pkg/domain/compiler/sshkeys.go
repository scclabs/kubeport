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

package compiler

import (
	"encoding/base64"
	"encoding/binary"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

const minRSABits = 2048

// ValidateSSHPublicKey validates one OpenSSH public key line, permitting only
// ssh-ed25519, ecdsa-sha2-nistp{256,384,521}, and ssh-rsa (>= 2048 bits) and
// rejecting any leading authorized_keys options (such as command=).
func ValidateSSHPublicKey(raw string) (string, error) {
	line := strings.TrimSpace(raw)
	if line == "" {
		return "", fmt.Errorf("SSH public key cannot be empty")
	}
	if strings.ContainsAny(line, "\r\n\x00") {
		return "", fmt.Errorf("SSH public key must be a single line without control characters")
	}
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return "", fmt.Errorf("invalid SSH public key format: expected '<type> <base64-key> [comment]'")
	}
	keyType := fields[0]
	switch keyType {
	case "ssh-ed25519", "ecdsa-sha2-nistp256", "ecdsa-sha2-nistp384", "ecdsa-sha2-nistp521", "ssh-rsa":
	default:
		return "", fmt.Errorf("unsupported SSH key type %q: allowed ssh-ed25519, ecdsa-sha2-nistp*, or ssh-rsa (>= 2048 bits)", keyType)
	}

	blob, err := base64.StdEncoding.DecodeString(fields[1])
	if err != nil {
		return "", fmt.Errorf("invalid base64 SSH key payload: %w", err)
	}
	wireType, rest, err := readSSHString(blob)
	if err != nil {
		return "", fmt.Errorf("malformed SSH public key blob: %w", err)
	}
	if string(wireType) != keyType {
		return "", fmt.Errorf("SSH key blob type %q does not match header %q", string(wireType), keyType)
	}
	if keyType == "ssh-rsa" {
		_, afterExp, err := readSSHString(rest)
		if err != nil {
			return "", fmt.Errorf("malformed ssh-rsa exponent: %w", err)
		}
		modBytes, _, err := readSSHString(afterExp)
		if err != nil {
			return "", fmt.Errorf("malformed ssh-rsa modulus: %w", err)
		}
		mod := new(big.Int).SetBytes(modBytes)
		if mod.BitLen() < minRSABits {
			return "", fmt.Errorf("ssh-rsa key length %d bits is below minimum %d bits", mod.BitLen(), minRSABits)
		}
	}

	if len(fields) > 2 {
		comment := strings.Join(fields[2:], " ")
		if len(comment) > 128 {
			comment = comment[:128]
		}
		return keyType + " " + fields[1] + " " + comment, nil
	}
	return keyType + " " + fields[1], nil
}

// ValidateAndNormalizeSSHKeys validates every key and returns a deduplicated slice.
func ValidateAndNormalizeSSHKeys(keys []string) ([]string, error) {
	out := make([]string, 0, len(keys))
	seen := map[string]bool{}
	for _, raw := range keys {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		clean, err := ValidateSSHPublicKey(raw)
		if err != nil {
			return nil, err
		}
		if !seen[clean] {
			seen[clean] = true
			out = append(out, clean)
		}
	}
	return out, nil
}

// MergeSSHKeys combines explicit request keys and stored user keys without duplicates.
func MergeSSHKeys(explicit, stored []string) []string {
	out := make([]string, 0, len(explicit)+len(stored))
	seen := map[string]bool{}
	for _, list := range [][]string{explicit, stored} {
		for _, k := range list {
			k = strings.TrimSpace(k)
			if k == "" || seen[k] {
				continue
			}
			seen[k] = true
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

func readSSHString(b []byte) (val, rest []byte, err error) {
	if len(b) < 4 {
		return nil, nil, fmt.Errorf("unexpected EOF")
	}
	n := binary.BigEndian.Uint32(b[:4])
	if uint64(n) > uint64(len(b)-4) {
		return nil, nil, fmt.Errorf("length %d exceeds remaining %d bytes", n, len(b)-4)
	}
	return b[4 : 4+n], b[4+n:], nil
}
