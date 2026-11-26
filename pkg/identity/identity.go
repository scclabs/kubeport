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

// Package identity resolves inbound kp-apiserver credentials (cluster API keys,
// delegated JWTs, or anonymous dev mode) into a caller Principal for logging, STS
// subject attribution, and metadata annotations.
package identity

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"os"
	"strings"

	"sigs.k8s.io/yaml"
)

// Principal is one authenticated caller.
type Principal struct {
	// User is the caller identifier, e.g. "alice@corp".
	User string `json:"user" yaml:"user"`
	// KeyID is an optional key tenant/group tag qualified onto User in
	// QualifiedUser() when User does not already carry "@".
	KeyID string `json:"keyID,omitempty" yaml:"keyID,omitempty"`
}

// Key is one stored API key. Only a hashed form is ever compared; the plain
// key exists only in the client's hands.
type Key struct {
	Principal
	// Hash is the SHA-256 of the secret, hex encoded.
	Hash string `json:"hash" yaml:"hash"`
}

// Store validates cluster-level bearer API keys.
type Store struct {
	keys []Key
	// Anonymous allows requests without a token, which is only safe for a
	// loopback or private-network API server.
	Anonymous bool
}

// ErrUnauthenticated is returned when no key matches.
var ErrUnauthenticated = errors.New("identity: invalid or missing API key")

// NewStore validates the key list once at startup.
//
// A malformed hash is a configuration error and fails loudly rather than
// silently disabling a key: an operator who pastes a plaintext key would
// otherwise believe authentication was on when nothing could ever match.
func NewStore(keys []Key, anonymous bool) (*Store, error) {
	for i := range keys {
		h := strings.ToLower(strings.TrimSpace(keys[i].Hash))
		if len(h) != 64 || strings.Trim(h, "0123456789abcdef") != "" {
			return nil, errors.New("identity: key for " + keys[i].User + " must carry a 64-character SHA-256 hash")
		}
		keys[i].Hash = h
	}
	return &Store{keys: keys, Anonymous: anonymous}, nil
}

// Load reads a key file: {anonymous: bool, keys: [...]}
func Load(path string) (*Store, error) {
	raw, err := os.ReadFile(path) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, err
	}
	var doc struct {
		Anonymous bool  `json:"anonymous" yaml:"anonymous"`
		Keys      []Key `json:"keys" yaml:"keys"`
	}
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		return nil, err
	}
	return NewStore(doc.Keys, doc.Anonymous)
}

// Authenticate resolves a bearer token to a principal.
func (s *Store) Authenticate(token string) (*Principal, error) {
	if s == nil {
		return &Principal{User: "anonymous"}, nil
	}
	if token == "" {
		if s.Anonymous {
			return &Principal{User: "anonymous"}, nil
		}
		return nil, ErrUnauthenticated
	}
	sum := HashToken(token)
	for i := range s.keys {
		// Constant-time comparison keeps a timing oracle out of the key check.
		if subtle.ConstantTimeCompare([]byte(s.keys[i].Hash), []byte(sum)) == 1 {
			p := s.keys[i].Principal
			return &p, nil
		}
	}
	return nil, ErrUnauthenticated
}

// HashToken returns the hex SHA-256 of a secret, the only form ever stored.
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// QualifiedUser renders the caller's formatted identifier, "{user}@{keyID}".
func (p *Principal) QualifiedUser() string {
	if p == nil || p.User == "" {
		return "anonymous"
	}
	user := p.User
	if p.KeyID != "" && !strings.Contains(user, "@") {
		user += "@" + p.KeyID
	}
	return user
}
