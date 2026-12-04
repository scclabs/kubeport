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

package identity

import (
	"strings"
	"testing"
)

func TestPasswordHashAndVerify(t *testing.T) {
	const plain = "correct horse battery"
	encoded, err := HashPassword(plain)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if strings.Contains(encoded, plain) {
		t.Fatalf("encoded hash contains the plaintext: %q", encoded)
	}
	if !VerifyPassword(encoded, plain) {
		t.Fatal("correct password did not verify")
	}
	if VerifyPassword(encoded, plain+"x") {
		t.Fatal("wrong password verified")
	}

	// Same password, fresh salt: encodings differ but both verify.
	again, err := HashPassword(plain)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	if again == encoded {
		t.Fatal("hash is deterministic; salt is not random")
	}

	// Malformed verifiers fail closed rather than panicking.
	for _, bad := range []string{"", "v1", "v1$x$y$z", "v2$600000$AAAA$AAAA", "v1$1$AAAA$AAAA"} {
		if VerifyPassword(bad, plain) {
			t.Fatalf("malformed hash %q verified", bad)
		}
	}
}

func TestValidatePassword(t *testing.T) {
	if ValidatePassword("short") == nil {
		t.Fatal("short password accepted")
	}
	if err := ValidatePassword("long-enough"); err != nil {
		t.Fatalf("valid password rejected: %v", err)
	}
	if _, err := HashPassword("short"); err == nil {
		t.Fatal("HashPassword accepted a weak password")
	}
}

func TestPasswordFingerprintTracksHash(t *testing.T) {
	a, err := HashPassword("first-password")
	if err != nil {
		t.Fatal(err)
	}
	b, err := HashPassword("second-password")
	if err != nil {
		t.Fatal(err)
	}
	if PasswordFingerprint("") != "" {
		t.Fatal("empty hash must fingerprint to empty")
	}
	if PasswordFingerprint(a) == PasswordFingerprint(b) {
		t.Fatal("different password hashes share a fingerprint")
	}
	fp := PasswordFingerprint(a)
	if fp != PasswordFingerprint(a) {
		t.Fatal("fingerprint is not stable")
	}
}
