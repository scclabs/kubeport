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
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"

	"sigs.k8s.io/yaml"
)

// KeyPrefix marks kubeport static API keys so the gateway never mistakes them
// for delegated JWTs.
const KeyPrefix = "kp_sk_"

// NewKeySecret mints a random API key. The plaintext is shown to its owner
// once; only HashToken(secret) is ever stored.
func NewKeySecret() (string, error) {
	buf := make([]byte, 24)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	return KeyPrefix + hex.EncodeToString(buf), nil
}

// ParseKeys decodes a keys document ({anonymous, keys}) and validates it. It
// is the shared parser for the mounted key file and the API-managed registry.
func ParseKeys(raw []byte) (keys []Key, anonymous bool, err error) {
	doc, err := parseKeyFile(raw)
	if err != nil {
		return nil, false, err
	}
	return doc.Keys, doc.Anonymous, nil
}

// MarshalKeys encodes a validated key list as a keys document.
func MarshalKeys(keys []Key) ([]byte, error) {
	cp := make([]Key, len(keys))
	copy(cp, keys)
	if err := normalizeKeys(cp); err != nil {
		return nil, err
	}
	return yaml.Marshal(keyFile{Keys: cp})
}

// FindKeyByUser returns the index of the key whose user matches, or -1.
func FindKeyByUser(keys []Key, user string) int {
	user = strings.TrimSpace(user)
	for i := range keys {
		if keys[i].User == user {
			return i
		}
	}
	return -1
}

// ErrUserExists is returned when the registry already holds a key for a user.
var ErrUserExists = errors.New("identity: a key for this user already exists")
