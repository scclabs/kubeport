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
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"math/big"
	"testing"
)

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

func TestValidateSSHPublicKey(t *testing.T) {
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	validEd := "ssh-ed25519 " + encodeSSHBlob([]byte("ssh-ed25519"), pub) + " alice@laptop"
	got, err := ValidateSSHPublicKey(validEd)
	if err != nil || got != validEd {
		t.Fatalf("ValidateSSHPublicKey(ed25519) = (%q, %v)", got, err)
	}

	// Weak 1024-bit RSA must be rejected.
	weakMod := new(big.Int).Lsh(big.NewInt(1), 1023).Bytes()
	weakRSA := "ssh-rsa " + encodeSSHBlob([]byte("ssh-rsa"), []byte{1, 0, 1}, weakMod)
	if _, err := ValidateSSHPublicKey(weakRSA); err == nil {
		t.Fatal("expected weak 1024-bit ssh-rsa key to be rejected")
	}

	// Valid 2048-bit RSA passes.
	strongMod := new(big.Int).Lsh(big.NewInt(1), 2047).Bytes()
	strongRSA := "ssh-rsa " + encodeSSHBlob([]byte("ssh-rsa"), []byte{1, 0, 1}, strongMod)
	if _, err := ValidateSSHPublicKey(strongRSA); err != nil {
		t.Fatalf("expected 2048-bit ssh-rsa to pass, got %v", err)
	}

	// Command options and newlines must be rejected.
	if _, err := ValidateSSHPublicKey(`command="/bin/sh" ` + validEd); err == nil {
		t.Fatal("expected authorized_keys option injection to be rejected")
	}
	if _, err := ValidateSSHPublicKey(validEd + "\nssh-ed25519 AAAA"); err == nil {
		t.Fatal("expected multiline SSH key to be rejected")
	}
}
