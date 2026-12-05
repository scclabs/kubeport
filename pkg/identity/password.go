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
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"
)

// Password login material for the console user registry.
//
// The registry stores PBKDF2-HMAC-SHA256 hashes, never plaintext. PBKDF2 is in
// the Go standard library (crypto/pbkdf2), which keeps kubeport free of a
// password-hashing dependency; 600k iterations is the OWASP guidance for this
// PRF. The encoded form carries its own parameters, so a future iteration bump
// can still verify hashes written by an older gateway.
const (
	passwordScheme     = "v1"
	passwordIterations = 600_000
	passwordSaltLen    = 16
	passwordKeyLen     = 32
	// PasswordMinLength is the shortest accepted console password.
	PasswordMinLength = 8
	// passwordMaxLength bounds the input so a huge body cannot stall the KDF.
	passwordMaxLength = 1024
)

// ErrPasswordTooWeak reports a password that fails the length policy.
var ErrPasswordTooWeak = errors.New("identity: password must be at least 8 characters")

// ErrPasswordHashMalformed reports a registry entry whose passwordHash cannot
// be parsed. It fails closed: the credential never authenticates.
var ErrPasswordHashMalformed = errors.New("identity: malformed password hash")

// ValidatePassword enforces the console password policy.
func ValidatePassword(plain string) error {
	if utf8.RuneCountInString(plain) < PasswordMinLength {
		return ErrPasswordTooWeak
	}
	if len(plain) > passwordMaxLength {
		return fmt.Errorf("identity: password must be at most %d bytes", passwordMaxLength)
	}
	return nil
}

// HashPassword returns the encoded hash to store in the user registry.
func HashPassword(plain string) (string, error) {
	if err := ValidatePassword(plain); err != nil {
		return "", err
	}
	salt := make([]byte, passwordSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha256.New, plain, salt, passwordIterations, passwordKeyLen)
	if err != nil {
		return "", fmt.Errorf("identity: derive password hash: %w", err)
	}
	enc := base64.RawStdEncoding
	return fmt.Sprintf("%s$%d$%s$%s", passwordScheme, passwordIterations, enc.EncodeToString(salt), enc.EncodeToString(key)), nil
}

// VerifyPassword reports whether plain matches the encoded registry hash.
// Malformed hashes never match.
func VerifyPassword(encoded, plain string) bool {
	iter, salt, want, err := parsePasswordHash(encoded)
	if err != nil {
		return false
	}
	got, err := pbkdf2.Key(sha256.New, plain, salt, iter, len(want))
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(got, want) == 1
}

// PasswordFingerprint returns a stable derived value for a stored password
// hash. Console session tokens carry it so that resetting a password or
// deleting the user invalidates every outstanding session without a session
// store.
func PasswordFingerprint(encoded string) string {
	if encoded == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(encoded))
	return fmt.Sprintf("%x", sum[:16])
}

func parsePasswordHash(encoded string) (iter int, salt, key []byte, err error) {
	parts := strings.Split(encoded, "$")
	if len(parts) != 4 || parts[0] != passwordScheme {
		return 0, nil, nil, ErrPasswordHashMalformed
	}
	iter, err = strconv.Atoi(parts[1])
	if err != nil || iter < 10_000 || iter > 2_000_000 {
		return 0, nil, nil, ErrPasswordHashMalformed
	}
	enc := base64.RawStdEncoding
	salt, err = enc.DecodeString(parts[2])
	if err != nil || len(salt) == 0 {
		return 0, nil, nil, ErrPasswordHashMalformed
	}
	key, err = enc.DecodeString(parts[3])
	if err != nil || len(key) < 16 {
		return 0, nil, nil, ErrPasswordHashMalformed
	}
	return iter, salt, key, nil
}
