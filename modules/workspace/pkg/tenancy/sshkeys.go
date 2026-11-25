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
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/ssh"

	workspacev1alpha1 "github.com/scclabs/kubeport/apis/workspace/v1alpha1"
)

const minRSABits = 2048

// NormalizeAuthorizedKey validates and canonicalizes one OpenSSH public key line.
//
// It rejects:
//   - embedded authorized_keys options (command=, from=, environment=, ...)
//   - SSH certificates
//   - DSA keys and weak RSA keys (< 2048 bits)
//   - multi-line or malformed key payloads
//
// The returned line is strictly "<type> <base64>" with no options or comments.
func NormalizeAuthorizedKey(line string) (string, error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return "", errors.New("ssh key: empty or multi-line key")
	}
	pub, _, options, rest, err := ssh.ParseAuthorizedKey([]byte(trimmed))
	if err != nil {
		return "", fmt.Errorf("ssh key: %w", err)
	}
	if len(options) > 0 {
		return "", errors.New("ssh key: authorized_keys options are not allowed")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return "", errors.New("ssh key: trailing data after key")
	}
	if _, isCert := pub.(*ssh.Certificate); isCert {
		return "", errors.New("ssh key: SSH certificates are not allowed")
	}
	keyType := pub.Type()
	if !knownKeyType(keyType) {
		return "", errors.New("ssh key: unsupported type " + keyType)
	}
	if keyType == ssh.KeyAlgoRSA {
		cpk, ok := pub.(ssh.CryptoPublicKey)
		if !ok {
			return "", errors.New("ssh key: unable to inspect RSA modulus")
		}
		rsaPub, ok := cpk.CryptoPublicKey().(*rsa.PublicKey)
		if !ok || rsaPub.N.BitLen() < minRSABits {
			return "", fmt.Errorf("ssh key: RSA key must be at least %d bits", minRSABits)
		}
	}
	return keyType + " " + base64.StdEncoding.EncodeToString(pub.Marshal()), nil
}

// ParseSSHKey validates one authorized_keys line.
//
// A malformed or unsafe key is rejected at registration rather than written into
// authorized_keys, where sshd would ignore it silently or execute injected options.
func ParseSSHKey(line string) (keyType string, blob []byte, comment string, err error) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.ContainsAny(trimmed, "\r\n") {
		return "", nil, "", errors.New("ssh key: expected \"<type> <base64> [comment]\"")
	}
	pub, parsedComment, options, rest, parseErr := ssh.ParseAuthorizedKey([]byte(trimmed))
	if parseErr != nil {
		return "", nil, "", fmt.Errorf("ssh key: %w", parseErr)
	}
	if len(options) > 0 {
		return "", nil, "", errors.New("ssh key: authorized_keys options are not allowed")
	}
	if strings.TrimSpace(string(rest)) != "" {
		return "", nil, "", errors.New("ssh key: trailing data after key")
	}
	if _, isCert := pub.(*ssh.Certificate); isCert {
		return "", nil, "", errors.New("ssh key: SSH certificates are not allowed")
	}
	keyType = pub.Type()
	if !knownKeyType(keyType) {
		return "", nil, "", errors.New("ssh key: unsupported type " + keyType)
	}
	if keyType == ssh.KeyAlgoRSA {
		cpk, ok := pub.(ssh.CryptoPublicKey)
		if !ok {
			return "", nil, "", errors.New("ssh key: unable to inspect RSA modulus")
		}
		rsaPub, ok := cpk.CryptoPublicKey().(*rsa.PublicKey)
		if !ok || rsaPub.N.BitLen() < minRSABits {
			return "", nil, "", fmt.Errorf("ssh key: RSA key must be at least %d bits", minRSABits)
		}
	}
	return keyType, pub.Marshal(), parsedComment, nil
}

func knownKeyType(t string) bool {
	switch t {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoRSA, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256:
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

// KeyLines returns the validated, canonical authorized_keys lines for a workspace:
// every member's inline keys plus every registered SSHKey whose owner is a member.
//
// Invalid, weak, or option-bearing keys are dropped before reaching authorized_keys,
// and removing a member revokes their SSH access at the next reconcile.
func KeyLines(ws *workspacev1alpha1.Workspace, keys []workspacev1alpha1.SSHKey) []string {
	members := map[string]bool{}
	var out []string
	for _, m := range ws.Spec.Members {
		members[m.Name] = true
		for _, k := range m.SSHPublicKeys {
			if norm, err := NormalizeAuthorizedKey(k); err == nil {
				out = append(out, norm)
			}
		}
	}
	for i := range keys {
		k := &keys[i]
		if !members[k.Spec.Owner] {
			continue
		}
		if norm, err := NormalizeAuthorizedKey(k.Spec.PublicKey); err == nil {
			out = append(out, norm)
		}
	}
	return dedupe(out)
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
