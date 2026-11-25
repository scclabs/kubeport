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

package auth

import (
	"crypto/ed25519"
	"encoding/base64"
	"strings"
	"testing"
	"time"
)

func TestSignerMintsVerifiableEdDSAJWT(t *testing.T) {
	signer, err := NewSigner("https://cloud.example.com", nil)
	if err != nil {
		t.Fatalf("NewSigner: %v", err)
	}
	jwks := signer.JWKS()
	keys := jwks["keys"].([]map[string]any)
	if len(keys) != 1 || keys[0]["kid"] != signer.Kid() {
		t.Fatalf("unexpected JWKS: %+v", jwks)
	}
	pubBytes, err := base64.RawURLEncoding.DecodeString(keys[0]["x"].(string))
	if err != nil {
		t.Fatal(err)
	}

	p := &Principal{
		Username:   "alice@acme",
		Role:       "user",
		Groups:     []string{GroupUser},
		Workspaces: []string{"team-a"},
	}
	tok, err := signer.MintDelegatedToken(p, time.Minute)
	if err != nil {
		t.Fatalf("MintDelegatedToken: %v", err)
	}
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		t.Fatalf("expected 3 JWT segments, got %d", len(parts))
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pubBytes), []byte(parts[0]+"."+parts[1]), sig) {
		t.Fatal("EdDSA signature verification against JWKS public key failed")
	}
}
