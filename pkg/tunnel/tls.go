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
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
)

// TLSConfigFromFiles builds the agent-side mTLS configuration.
//
// The agent presents certFile/keyFile and validates kp-hub against caFile.
// serverName is the hub's TLS server name (typically the hostname from
// --hub-url) used to verify the hub's serving certificate; when empty, the
// dialer derives it from the dialed host.
func TLSConfigFromFiles(certFile, keyFile, caFile, serverName string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("tunnel: load key pair: %w", err)
	}
	caPEM, err := os.ReadFile(caFile) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, fmt.Errorf("tunnel: read CA bundle: %w", err)
	}
	pool, err := VerifyPeerCerts(caPEM)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
		ServerName:   serverName,
	}, nil
}

// ServerTLSConfigFromFiles builds the hub-side mTLS configuration.
//
// ClientAuth is RequireAndVerifyClientCert: an agent certificate is the only
// credential that may open a tunnel, so an unauthenticated listener would be a
// remote shell into every spoke the hub can reach. ServerName is left empty —
// the hub is the server here, and it verifies the agent's certificate chain,
// not its own name.
func ServerTLSConfigFromFiles(certFile, keyFile, caFile string) (*tls.Config, error) {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return nil, fmt.Errorf("tunnel: load hub key pair: %w", err)
	}
	caPEM, err := os.ReadFile(caFile) // #nosec G304 -- operator-supplied path
	if err != nil {
		return nil, fmt.Errorf("tunnel: read CA bundle: %w", err)
	}
	pool, err := VerifyPeerCerts(caPEM)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{cert},
		ClientCAs:    pool,
		ClientAuth:   tls.RequireAndVerifyClientCert,
	}, nil
}

// LoadClientCA parses a PEM bundle into the certificates it contains.
//
// The hub needs both halves: the pool it verifies agents against, and the
// certificate whose key signs the ones it issues at enrollment — one CA, so an
// issued certificate cannot fail verification for a reason nobody can see.
func LoadClientCA(caPEM []byte) ([]*x509.Certificate, error) {
	var certs []*x509.Certificate
	for {
		var block *pem.Block
		block, caPEM = pem.Decode(caPEM)
		if block == nil {
			break
		}
		if block.Type != "CERTIFICATE" {
			continue
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("tunnel: parse CA certificate: %w", err)
		}
		certs = append(certs, cert)
	}
	if len(certs) == 0 {
		return nil, errors.New("tunnel: CA bundle contains no certificate")
	}
	return certs, nil
}
