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

package sts

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"strings"
	"testing"
	"time"
)

func TestIssueVerifyAndJWKS(t *testing.T) {
	iss, err := NewIssuer("https://apiserver.example.com", nil)
	if err != nil {
		t.Fatalf("NewIssuer: %v", err)
	}
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	iss.now = func() time.Time { return base }

	resp, err := iss.Issue(&TokenRequest{
		Subject:   "alice@acme",
		Audience:  "fileagent",
		Workspace: "acme",
		Cluster:   "beijing-gpu",
		Scope:     "storage:rw",
		Resource:  "disk/data-1",
		TTL:       2 * time.Hour, // must clamp to MaxTTL
	})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if resp.TokenType != "Bearer" || resp.ExpiresIn != int64(MaxTTL/time.Second) {
		t.Fatalf("unexpected token response: %+v", resp)
	}

	claims, err := iss.Verify(resp.AccessToken)
	if err != nil {
		t.Fatalf("Verify: %v", err)
	}
	if claims.Subject != "alice@acme" || claims.Workspace != "acme" || claims.Cluster != "beijing-gpu" || claims.Scope != "storage:rw" {
		t.Fatalf("claims mismatch: %+v", claims)
	}

	// Tampering with payload must fail verification.
	parts := strings.Split(resp.AccessToken, ".")
	parts[1] += "a"
	if _, err := iss.Verify(strings.Join(parts, ".")); err == nil {
		t.Fatal("tampered token must not verify")
	}

	// Advancing clock past expiry must reject.
	iss.now = func() time.Time { return base.Add(MaxTTL + time.Second) }
	if _, err := iss.Verify(resp.AccessToken); err == nil {
		t.Fatal("expired token must not verify")
	}

	// JWKS must publish one Ed25519 OKP key with matching kid.
	jwks := iss.JWKS()
	keys, ok := jwks["keys"].([]map[string]string)
	if !ok || len(keys) != 1 {
		t.Fatalf("unexpected jwks: %+v", jwks)
	}
	if keys[0]["kty"] != "OKP" || keys[0]["crv"] != "Ed25519" || keys[0]["alg"] != "EdDSA" || keys[0]["kid"] != iss.KeyID() || keys[0]["x"] == "" {
		t.Fatalf("unexpected jwk entry: %+v", keys[0])
	}
}

func TestReloadFromPKCS8PEM(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalPKCS8PrivateKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der})

	a, err := NewIssuer("kubeport-apiserver", keyPEM)
	if err != nil {
		t.Fatalf("issuer A: %v", err)
	}
	b, err := NewIssuer("kubeport-apiserver", keyPEM)
	if err != nil {
		t.Fatalf("issuer B: %v", err)
	}
	if a.KeyID() != b.KeyID() {
		t.Fatalf("reloaded key IDs differ: %q vs %q", a.KeyID(), b.KeyID())
	}
	tok, err := a.Issue(&TokenRequest{Subject: "bob@acme"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := b.Verify(tok.AccessToken); err != nil {
		t.Fatalf("replica B failed to verify token signed by replica A: %v", err)
	}
}

func TestVerifyWithAudience(t *testing.T) {
	iss, err := NewIssuer("https://apiserver.example.com", nil)
	if err != nil {
		t.Fatal(err)
	}
	tok, err := iss.Issue(&TokenRequest{
		Subject:   "alice@acme",
		Audience:  "grafana",
		Namespace: "acme",
		Scope:     "metrics:read",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := iss.VerifyWithAudience(tok.AccessToken, "grafana"); err != nil {
		t.Fatalf("matching audience rejected: %v", err)
	}
	if _, err := iss.VerifyWithAudience(tok.AccessToken, "fileserver"); err == nil {
		t.Fatal("mismatched audience must be rejected to prevent cross-service replay")
	}
	noAudTok, err := iss.Issue(&TokenRequest{Subject: "alice@acme", Namespace: "acme"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := iss.VerifyWithAudience(noAudTok.AccessToken, "metrics"); err == nil {
		t.Fatal("empty audience token must be rejected when expectedAudience is specified")
	}
}

func TestDualKeyRotationAndTTLOverflowClamping(t *testing.T) {
	_, priv1, _ := ed25519.GenerateKey(rand.Reader)
	_, priv2, _ := ed25519.GenerateKey(rand.Reader)
	der1, _ := x509.MarshalPKCS8PrivateKey(priv1)
	der2, _ := x509.MarshalPKCS8PrivateKey(priv2)
	pem1 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der1})
	pem2 := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: der2})

	oldIss, err := NewIssuer("kubeport-apiserver", pem1)
	if err != nil || oldIss.IsEphemeral() {
		t.Fatalf("oldIss err=%v ephemeral=%v", err, oldIss.IsEphemeral())
	}
	oldTok, err := oldIss.Issue(&TokenRequest{Subject: "alice", Audience: "fileserver"})
	if err != nil {
		t.Fatal(err)
	}

	// Bundle with new key first + old key second signs with priv2 and still verifies priv1.
	rotated, err := NewIssuer("kubeport-apiserver", append(append([]byte{}, pem2...), pem1...))
	if err != nil {
		t.Fatalf("rotated issuer: %v", err)
	}
	if rotated.KeyID() == oldIss.KeyID() {
		t.Fatal("rotated issuer should sign with the first (new) key")
	}
	if _, err := rotated.VerifyWithAudience(oldTok.AccessToken, "fileserver"); err != nil {
		t.Fatalf("rotated issuer failed to verify in-flight old-key token: %v", err)
	}
	if keys, _ := rotated.JWKS()["keys"].([]map[string]string); len(keys) != 2 {
		t.Fatalf("rotated JWKS keys = %d, want 2", len(keys))
	}

	// Huge ttlSeconds values that would overflow int64 nanoseconds must clamp to MaxTTL.
	if got := ClampTTLSeconds(1<<62 - 1); got != MaxTTL {
		t.Fatalf("ClampTTLSeconds(overflow) = %v, want %v", got, MaxTTL)
	}
	if got := ClampTTLSeconds(-10); got != DefaultTTL {
		t.Fatalf("ClampTTLSeconds(-10) = %v, want %v", got, DefaultTTL)
	}
}
