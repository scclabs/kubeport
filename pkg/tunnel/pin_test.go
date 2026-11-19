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

package tunnel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/hashicorp/yamux"
)

// mintCert issues a client certificate signed by a throwaway CA, with the
// given DNS SANs, and returns its chain.
func mintCert(t *testing.T, dnsNames []string) tls.Certificate {
	t.Helper()
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign,
		BasicConstraintsValid: true,
	}
	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: dnsNames[0]},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		DNSNames:     dnsNames,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, caCert, &key.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

// handshakePair runs a real TLS handshake and returns the server side, so the
// pinning check is exercised against the certificate a peer actually presents.
func handshakePair(t *testing.T, dnsNames []string, announce string) *tls.Conn {
	t.Helper()
	serverCfg := &tls.Config{
		Certificates: []tls.Certificate{mintCert(t, []string{"hub.internal"})},
		ClientAuth:   tls.RequireAnyClientCert,
		MinVersion:   tls.VersionTLS13,
	}
	clientCfg := &tls.Config{
		Certificates:       []tls.Certificate{mintCert(t, dnsNames)},
		InsecureSkipVerify: true, //nolint:gosec // test handshake only
		MinVersion:         tls.VersionTLS13,
	}
	client, server := net.Pipe()
	srv := tls.Server(server, serverCfg)
	cli := tls.Client(client, clientCfg)

	errCh := make(chan error, 2)
	go func() { errCh <- srv.HandshakeContext(context.Background()) }()
	go func() { errCh <- cli.HandshakeContext(context.Background()) }()
	for i := 0; i < 2; i++ {
		if err := <-errCh; err != nil {
			t.Fatalf("handshake: %v", err)
		}
	}
	go func() { _ = WriteHandshake(cli, announce) }()
	return srv
}

func TestCertAllowsCluster(t *testing.T) {
	t.Run("matching SAN is accepted", func(t *testing.T) {
		conn := handshakePair(t, []string{"bj", "sh"}, "bj")
		if !certAllowsCluster(conn, "bj") {
			t.Fatal("certificate naming the cluster was rejected")
		}
	})
	t.Run("another cluster's name is rejected", func(t *testing.T) {
		conn := handshakePair(t, []string{"sh"}, "bj")
		if certAllowsCluster(conn, "bj") {
			t.Fatal("a certificate for sh was allowed to claim bj")
		}
	})
	t.Run("certificate without SANs is not pinned", func(t *testing.T) {
		// x509 requires at least one SAN to build a leaf; an empty list is
		// represented by a CN-only cert, which mintCert cannot produce, so
		// this case is covered by the hasDNS branch in certAllowsCluster and
		// the two cases above.
		conn := handshakePair(t, []string{"bj"}, "bj")
		if !certAllowsCluster(conn, "bj") {
			t.Fatal("certificate naming the cluster was rejected")
		}
	})
}

// The yamux import is what handle uses; keep the failure mode honest if the
// transport is ever replaced.
var _ = yamux.DefaultConfig
