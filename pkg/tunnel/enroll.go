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
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"time"
)

// enrollRequest is the body POSTed to the hub's enrollment endpoint.
type enrollRequest struct {
	Token   string `json:"token"`
	Cluster string `json:"cluster"`
	CSR     string `json:"csr"`
}

// enrollResponse carries the issued certificate and the hub's CA bundle.
type enrollResponse struct {
	Certificate string `json:"certificate"`
	CA          string `json:"ca"`
	Message     string `json:"message"`
}

// Enroll exchanges a bootstrap token for the agent's client certificate.
//
// The private key is generated here and never leaves the cluster: only a CSR
// crosses the wire, so even a hub holding the token and its CA key cannot mint
// the agent's identity. A single-use token is what the chart carries, so the
// result is returned in memory and the caller keeps it — the agent has no
// writable filesystem to store it in.
func Enroll(hubURL, token, cluster string) (tls.Certificate, []byte, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	csrDER, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{
		Subject: pkix.Name{CommonName: cluster, Organization: []string{"kubeport:cluster-agent"}},
		// The hub overwrites the SAN with the token's cluster; sending it
		// makes the intent visible in the hub's log.
		DNSNames: []string{cluster},
	}, key)
	if err != nil {
		return tls.Certificate{}, nil, err
	}
	body, err := json.Marshal(enrollRequest{
		Token:   token,
		Cluster: cluster,
		CSR:     base64.StdEncoding.EncodeToString(csrDER),
	})
	if err != nil {
		return tls.Certificate{}, nil, err
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		hubURL+"/api/v1/clusters/enroll", bytes.NewReader(body))
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("tunnel: enroll: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 30 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("tunnel: enroll: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusCreated {
		var e struct {
			Code    string `json:"code"`
			Message string `json:"message"`
			Hint    string `json:"hint"`
		}
		_ = json.Unmarshal(raw, &e)
		if e.Message == "" {
			e.Message = string(raw)
		}
		return tls.Certificate{}, nil, fmt.Errorf("tunnel: enroll rejected (%s): %s", e.Code, e.Message)
	}
	var out enrollResponse
	if err := json.Unmarshal(raw, &out); err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("tunnel: decode enrollment response: %w", err)
	}
	cert, err := tls.X509KeyPair([]byte(out.Certificate), pem.EncodeToMemory(&pem.Block{
		Type: "EC PRIVATE KEY", Bytes: mustMarshalKey(key),
	}))
	if err != nil {
		return tls.Certificate{}, nil, fmt.Errorf("tunnel: build the enrolled key pair: %w", err)
	}
	return cert, []byte(out.CA), nil
}

func mustMarshalKey(key *ecdsa.PrivateKey) []byte {
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		// The only failure mode is a malformed curve, which cannot happen for
		// a key this function just generated.
		panic(err)
	}
	return der
}

// TLSConfigFromEnrollment builds the agent-side mTLS configuration straight
// from an enrollment result, so the agent never needs the filesystem.
func TLSConfigFromEnrollment(cert *tls.Certificate, caPEM []byte, serverName string) (*tls.Config, error) {
	pool, err := VerifyPeerCerts(caPEM)
	if err != nil {
		return nil, err
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{*cert},
		RootCAs:      pool,
		ServerName:   serverName,
	}, nil
}
