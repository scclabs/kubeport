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

package hub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"strings"
	"testing"
	"time"
)

func TestBootstrapTokenIsSingleUse(t *testing.T) {
	c := newBootstrapCache()
	now := time.Now()
	token, _, err := c.issue("bj", now)
	if err != nil {
		t.Fatal(err)
	}
	got, err := c.consume(token, now)
	if err != nil {
		t.Fatalf("consume: %v", err)
	}
	if got != "bj" {
		t.Fatalf("cluster = %q", got)
	}
	if _, err := c.consume(token, now); err == nil {
		t.Fatal("a token was redeemed twice")
	}
}

func TestBootstrapTokenExpires(t *testing.T) {
	c := newBootstrapCache()
	now := time.Now()
	token, _, err := c.issue("bj", now)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.consume(token, now.Add(bootstrapTTL+time.Minute)); err == nil {
		t.Fatal("an expired token was accepted")
	}
}

func TestBootstrapTokenNamesItsCluster(t *testing.T) {
	c := newBootstrapCache()
	token, _, err := c.issue("bj", time.Now())
	if err != nil {
		t.Fatal(err)
	}
	// Redemption is what the handler compares against; the cache's answer must
	// stay the token's own cluster so a token minted for bj cannot enroll sh.
	cluster, err := c.consume(token, time.Now())
	if err != nil || cluster != "bj" {
		t.Fatalf("consume = %q, %v", cluster, err)
	}
}

func TestSignAgentCertPinsTheClusterName(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "hub-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	ca := &AgentCA{cert: caCert, key: key}

	agentKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject:  pkix.Name{CommonName: "bj"},
		DNSNames: []string{"bj"},
	}, agentKey)
	if err != nil {
		t.Fatal(err)
	}
	csr, err := x509.ParseCertificateRequest(csrDER)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := signAgentCert(ca, "bj", csr)
	if err != nil {
		t.Fatalf("signAgentCert: %v", err)
	}
	cert, err := x509.ParseCertificate(leaf)
	if err != nil {
		t.Fatal(err)
	}
	if len(cert.DNSNames) != 1 || cert.DNSNames[0] != "bj" {
		t.Fatalf("SANs = %v, want [bj]; the tunnel pins on this", cert.DNSNames)
	}
	if len(cert.ExtKeyUsage) != 1 || cert.ExtKeyUsage[0] != x509.ExtKeyUsageClientAuth {
		t.Fatalf("ext key usage = %v, want client auth only", cert.ExtKeyUsage)
	}
	if err := cert.CheckSignatureFrom(caCert); err != nil {
		t.Fatalf("certificate is not signed by the client CA: %v", err)
	}
}

func TestLoadAgentCARejectsAKeylessBundle(t *testing.T) {
	// A bundle without its key must disable enrollment rather than silently
	// signing with some other CA.
	if _, err := LoadAgentCA([]byte("not a certificate"), nil); err == nil {
		t.Fatal("LoadAgentCA accepted an unparseable bundle")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(3), IsCA: true, KeyUsage: x509.KeyUsageCertSign,
		NotBefore: time.Now(), NotAfter: time.Now().Add(time.Hour), BasicConstraintsValid: true}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	if _, err := LoadAgentCA(caPEM, nil); err == nil || !strings.Contains(err.Error(), "client CA") {
		t.Fatalf("err = %v, want the missing-key error", err)
	}
}
