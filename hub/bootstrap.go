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
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"sync"
	"time"

	"github.com/scclabs/kubeport/hub/api"
	"github.com/scclabs/kubeport/pkg/tunnel"
)

// bootstrapTTL bounds how long a join token is usable.
//
// The token is the only credential that has no prior relationship with the
// hub, so it is short-lived by default: an operator who runs
// `kpctl cluster join` and does not install the chart within the window is
// expected to run it again, not to leave a bearer credential lying about in a
// values file.
const bootstrapTTL = time.Hour

// errNoAgentCA reports that the hub cannot issue agent certificates.
var errNoAgentCA = errors.New("hub: the tunnel client CA is not configured; pass --tunnel-tls-ca so the hub can issue agent certificates")

// bootstrapToken is one pending cluster enrollment.
type bootstrapToken struct {
	cluster  string
	expires  time.Time
	issuedAt time.Time
}

// bootstrapCache holds pending join tokens in memory.
//
// It is deliberately not persisted: a token that survived a hub restart would
// be a long-lived credential, which is exactly what a bootstrap token is for
// avoiding. A hub restart invalidates every unused token, and the operator
// mints a new one — the same trade Cloudflare and kubeadm make.
type bootstrapCache struct {
	mu     sync.Mutex
	tokens map[string]bootstrapToken // keyed by the token's hash
}

func newBootstrapCache() *bootstrapCache {
	return &bootstrapCache{tokens: map[string]bootstrapToken{}}
}

// issue mints a token for one cluster name.
func (b *bootstrapCache) issue(cluster string, now time.Time) (string, time.Time, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", time.Time{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	exp := now.Add(bootstrapTTL)
	b.mu.Lock()
	defer b.mu.Unlock()
	// Expired tokens are dropped on every issue so the map cannot grow without
	// bound on a hub that is asked for many joins.
	for k, v := range b.tokens {
		if now.After(v.expires) {
			delete(b.tokens, k)
		}
	}
	b.tokens[hashToken(token)] = bootstrapToken{cluster: cluster, expires: exp, issuedAt: now}
	return token, exp, nil
}

// consume redeems a token and returns the cluster it is bound to.
//
// A token is single-use: it is removed before the certificate is signed, so a
// replayed request fails even if the first one is still in flight.
func (b *bootstrapCache) consume(token string, now time.Time) (string, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	key := hashToken(token)
	entry, ok := b.tokens[key]
	if !ok {
		return "", errors.New("invalid or already-used bootstrap token")
	}
	delete(b.tokens, key)
	if now.After(entry.expires) {
		return "", errors.New("bootstrap token expired; mint a new one with `kpctl cluster join`")
	}
	return entry.cluster, nil
}

func hashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

// enrollRequest is POST /api/v1/clusters/enroll.
type enrollRequest struct {
	Token     string `json:"token"`
	Cluster   string `json:"cluster"`
	CSR       string `json:"csr"` // base64 DER PKCS#10
	Requested string `json:"requestedName,omitempty"`
}

// enrollResponse is the agent's certificate material.
type enrollResponse struct {
	Certificate string `json:"certificate"` // PEM
	CA          string `json:"ca"`          // PEM bundle the agent verifies the hub against
}

// enrollAgent exchanges a one-time bootstrap token for a client certificate.
//
// This is the only unauthenticated write on the hub, and the token is the
// credential: it names exactly one cluster, lives one hour, and works once.
// The certificate is signed by the same CA the tunnel listener verifies
// against, and its DNS SAN is the cluster name, which is what
// certAllowsCluster pins on connect. The agent's private key never leaves the
// cluster — only its CSR is sent — so a compromised hub cannot impersonate a
// spoke even with the token.
func (h *Hub) enrollAgent(w http.ResponseWriter, r *http.Request) {
	if h.isStandalone() {
		writeErr(w, h.errStandaloneUnsupported("agent enrollment"))
		return
	}
	if h.agentCA == nil {
		writeErr(w, &api.Error{Status: http.StatusServiceUnavailable, Code: "NO_AGENT_CA",
			Message: errNoAgentCA.Error(),
			Hint:    "run kp-hub with --tunnel-tls-cert/key/ca; enrollment reuses that CA"})
		return
	}
	var req enrollRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErr(w, err)
		return
	}
	if req.Token == "" || req.CSR == "" {
		writeErr(w, api.BadRequest("enroll needs a token and a csr", `{"token":"...","cluster":"bj","csr":"<base64 DER>"}`))
		return
	}
	cluster, err := h.tokens.consume(req.Token, time.Now())
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusUnauthorized, Code: "BAD_TOKEN", Message: err.Error(),
			Hint: "run `kpctl cluster join --name <cluster>` on the hub to mint a new token"})
		return
	}
	if req.Cluster != "" && req.Cluster != cluster {
		// The token names its cluster; a token minted for one cluster must not
		// enroll another.
		writeErr(w, &api.Error{Status: http.StatusForbidden, Code: "TOKEN_CLUSTER_MISMATCH",
			Message: fmt.Sprintf("this token enrolls cluster %q, not %q", cluster, req.Cluster)})
		return
	}

	der, err := base64.StdEncoding.DecodeString(req.CSR)
	if err != nil {
		writeErr(w, api.BadRequest("csr is not base64 DER", "base64.StdEncoding.EncodeToString(csr.Raw)"))
		return
	}
	csr, err := x509.ParseCertificateRequest(der)
	if err != nil {
		writeErr(w, api.BadRequest("csr: "+err.Error(), "generate it with x509.CreateCertificateRequest"))
		return
	}
	if err := csr.CheckSignature(); err != nil {
		writeErr(w, api.BadRequest("csr signature is invalid", "the agent must sign the CSR with the key it will present"))
		return
	}

	leaf, err := signAgentCert(h.agentCA, cluster, csr)
	if err != nil {
		writeErr(w, &api.Error{Status: http.StatusInternalServerError, Code: "SIGN_FAILED", Message: err.Error()})
		return
	}
	writeJSON(w, http.StatusCreated, enrollResponse{
		Certificate: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf})),
		CA:          h.tunnelCA,
	})
}

// signAgentCert issues the cluster's client certificate from its CSR.
func signAgentCert(ca *AgentCA, cluster string, csr *x509.CertificateRequest) ([]byte, error) {
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return nil, err
	}
	now := time.Now()
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: cluster, Organization: []string{"kubeport:cluster-agent"}},
		NotBefore:    now.Add(-5 * time.Minute),
		NotAfter:     now.AddDate(1, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth},
		// The cluster name is the pin: certAllowsCluster rejects a tunnel that
		// claims a cluster this certificate does not name.
		DNSNames: []string{cluster},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, ca.cert, csr.PublicKey, ca.key)
	if err != nil {
		return nil, fmt.Errorf("sign agent certificate: %w", err)
	}
	return der, nil
}

// AgentCA is the signing half of the tunnel client CA.
type AgentCA struct {
	cert *x509.Certificate
	key  any
}

// LoadAgentCA reads the client CA certificate bundle and its private key.
//
// The hub is configured with a PEM bundle, so this re-parses the first
// certificate and expects its key beside it. A bundle whose key is absent
// disables enrollment rather than issuing certificates from a different CA
// than the listener verifies against.
func LoadAgentCA(caPEM, keyPEM []byte) (*AgentCA, error) {
	certs, err := tunnel.LoadClientCA(caPEM)
	if err != nil {
		return nil, err
	}
	return newAgentCA(certs, keyPEM)
}

func newAgentCA(certs []*x509.Certificate, keyPEM []byte) (*AgentCA, error) {
	if len(certs) == 0 {
		return nil, errors.New("agent CA: no certificate in the client CA bundle")
	}
	if len(keyPEM) == 0 {
		return nil, errNoAgentCA
	}
	key, err := parsePrivateKey(keyPEM)
	if err != nil {
		return nil, err
	}
	return &AgentCA{cert: certs[0], key: key}, nil
}

func parsePrivateKey(pemBytes []byte) (any, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, errors.New("agent CA: key is not PEM")
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	if k, err := x509.ParseECPrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS1PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("agent CA: %w", err)
	}
	return k, nil
}

// decodeJSON reads one bounded JSON body.
func decodeJSON(w http.ResponseWriter, r *http.Request, v any) error {
	raw, err := readBody(w, r)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return api.BadRequest("invalid JSON body: "+err.Error(), "")
	}
	return nil
}
