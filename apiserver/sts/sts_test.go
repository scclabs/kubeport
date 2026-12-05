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

func TestSessionTokens(t *testing.T) {
	iss, err := NewIssuer("https://apiserver.example.com", nil)
	if err != nil {
		t.Fatalf("NewIssuer: %v", err)
	}
	base := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	iss.now = func() time.Time { return base }

	resp, err := iss.IssueSession("alice@acme", "fp-1", 48*time.Hour)
	if err != nil {
		t.Fatalf("IssueSession: %v", err)
	}
	if resp.ExpiresIn != int64(MaxSessionTTL/time.Second) {
		t.Fatalf("session TTL not clamped: %+v", resp)
	}
	claims, err := iss.VerifySession(resp.AccessToken)
	if err != nil {
		t.Fatalf("VerifySession: %v", err)
	}
	if claims.Subject != "alice@acme" || claims.Audience != SessionAudience || claims.Fingerprint != "fp-1" {
		t.Fatalf("session claims mismatch: %+v", claims)
	}

	// A data-plane token must never be accepted as a console session.
	dp, err := iss.Issue(&TokenRequest{Subject: "alice@acme", Audience: "fileagent"})
	if err != nil {
		t.Fatalf("Issue: %v", err)
	}
	if _, err := iss.VerifySession(dp.AccessToken); err == nil {
		t.Fatal("data-plane token verified as a session")
	}

	// Advancing past expiry must reject.
	iss.now = func() time.Time { return base.Add(MaxSessionTTL + time.Second) }
	if _, err := iss.VerifySession(resp.AccessToken); err == nil {
		t.Fatal("expired session verified")
	}
}
