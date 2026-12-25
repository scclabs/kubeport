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

// Package sts issues and verifies short-lived Ed25519 (EdDSA) JWTs for direct
// data-plane access (fileserver WebDAV, observability gateways, SSH relays)
// and publishes the corresponding RFC 8037 OKP JWKS document, supporting
// multi-key PEM bundles for zero-downtime key rotation.
package sts

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"strings"
	"time"
)

const (
	// DefaultTTL is the standard data-plane STS token lifetime.
	DefaultTTL = 15 * time.Minute
	// MaxTTL bounds the maximum caller-requested lifetime so leaked tokens expire quickly.
	MaxTTL = time.Hour
)

// TokenRequest describes the scoped data-plane credential to mint.
type TokenRequest struct {
	Subject   string
	Audience  string
	Namespace string
	Workspace string
	Cluster   string
	Scope     string
	Resource  string
	TTL       time.Duration
}

// Claims is the verified payload inside a KubePort STS JWT.
type Claims struct {
	Issuer    string `json:"iss"`
	Subject   string `json:"sub"`
	Audience  string `json:"aud,omitempty"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
	ID        string `json:"jti"`
	Namespace string `json:"namespace,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Cluster   string `json:"cluster,omitempty"`
	Scope     string `json:"scope,omitempty"`
	Resource  string `json:"resource,omitempty"`
}

// TokenResponse is returned by POST /v1/sts/token.
type TokenResponse struct {
	AccessToken string    `json:"access_token"`
	TokenType   string    `json:"token_type"`
	ExpiresIn   int64     `json:"expires_in"`
	ExpiresAt   time.Time `json:"expires_at"`
	KeyID       string    `json:"kid"`
}

type publicKeyEntry struct {
	kid string
	pub ed25519.PublicKey
}

// Issuer signs and verifies EdDSA STS tokens and serves their public JWKS.
type Issuer struct {
	issuer     string
	priv       ed25519.PrivateKey
	pub        ed25519.PublicKey
	kid        string
	verifyKeys []publicKeyEntry
	byKid      map[string]ed25519.PublicKey
	ephemeral  bool
	now        func() time.Time
}

// NewIssuer constructs an Ed25519 STS issuer.
//
// If signingKeyPEM contains multiple PEM blocks, the first private key signs
// newly issued tokens while all keys in the bundle remain valid in Verify and
// JWKS for zero-downtime key rotation. If signingKeyPEM is empty, a random
// ephemeral key pair is generated (`IsEphemeral() == true`).
func NewIssuer(issuerURL string, signingKeyPEM []byte) (*Issuer, error) {
	if issuerURL == "" {
		issuerURL = "kubeport-apiserver"
	}
	var (
		activePriv ed25519.PrivateKey
		activePub  ed25519.PublicKey
		entries    []publicKeyEntry
		byKid      = make(map[string]ed25519.PublicKey)
		ephemeral  bool
	)
	if strings.TrimSpace(string(signingKeyPEM)) == "" {
		pub, priv, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("sts: generate ed25519 key: %w", err)
		}
		activePriv, activePub = priv, pub
		kid := keyID(pub)
		entries = []publicKeyEntry{{kid: kid, pub: pub}}
		byKid[kid] = pub
		ephemeral = true
	} else {
		keys, err := parseEd25519PrivateKeys(signingKeyPEM)
		if err != nil {
			return nil, err
		}
		activePriv, activePub = keys[0].priv, keys[0].pub
		for _, k := range keys {
			if _, dup := byKid[k.kid]; !dup {
				entries = append(entries, publicKeyEntry{kid: k.kid, pub: k.pub})
				byKid[k.kid] = k.pub
			}
		}
	}
	return &Issuer{
		issuer:     issuerURL,
		priv:       activePriv,
		pub:        activePub,
		kid:        keyID(activePub),
		verifyKeys: entries,
		byKid:      byKid,
		ephemeral:  ephemeral,
		now:        time.Now,
	}, nil
}

// IsEphemeral reports whether the issuer is using an in-memory ephemeral key.
func (i *Issuer) IsEphemeral() bool { return i != nil && i.ephemeral }

// ClampTTLSeconds safely converts caller-requested ttlSeconds into a bounded
// time.Duration without int64 multiplication overflow.
func ClampTTLSeconds(ttlSeconds int64) time.Duration {
	if ttlSeconds <= 0 {
		return DefaultTTL
	}
	maxSec := int64(MaxTTL / time.Second)
	if ttlSeconds > maxSec {
		return MaxTTL
	}
	return time.Duration(ttlSeconds) * time.Second
}

// Issue mints a signed EdDSA JWT scoped to req.
func (i *Issuer) Issue(req *TokenRequest) (*TokenResponse, error) {
	if req == nil || strings.TrimSpace(req.Subject) == "" {
		return nil, errors.New("sts: subject is required")
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	if ttl > MaxTTL {
		ttl = MaxTTL
	}
	now := i.now().UTC()
	exp := now.Add(ttl)

	var jtiBuf [16]byte
	if _, err := rand.Read(jtiBuf[:]); err != nil {
		return nil, fmt.Errorf("sts: generate jti: %w", err)
	}

	header := map[string]string{
		"alg": "EdDSA",
		"typ": "JWT",
		"kid": i.kid,
	}
	ns := strings.TrimSpace(req.Namespace)
	ws := strings.TrimSpace(req.Workspace)
	if ns == "" {
		ns = ws
	}
	if ws == "" {
		ws = ns
	}
	claims := Claims{
		Issuer:    i.issuer,
		Subject:   req.Subject,
		Audience:  req.Audience,
		IssuedAt:  now.Unix(),
		ExpiresAt: exp.Unix(),
		ID:        hex.EncodeToString(jtiBuf[:]),
		Namespace: ns,
		Workspace: ws,
		Cluster:   req.Cluster,
		Scope:     req.Scope,
		Resource:  req.Resource,
	}

	token, err := i.sign(header, claims)
	if err != nil {
		return nil, err
	}

	return &TokenResponse{
		AccessToken: token,
		TokenType:   "Bearer",
		ExpiresIn:   int64(ttl / time.Second),
		ExpiresAt:   exp,
		KeyID:       i.kid,
	}, nil
}

func (i *Issuer) sign(header map[string]string, claims any) (string, error) {
	hdrJSON, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	clmJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(clmJSON)
	sig := ed25519.Sign(i.priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// ErrAudienceMismatch reports a validly signed token minted for another audience.
var ErrAudienceMismatch = errors.New("sts: unexpected audience")

// Verify validates a compact JWS EdDSA token signed by this issuer.
func (i *Issuer) Verify(token string) (*Claims, error) {
	return i.VerifyWithAudience(token, "")
}

// VerifyWithAudience validates a compact JWS EdDSA token signed by this issuer
// and, when expectedAudience is non-empty, requires claims.Audience to match.
func (i *Issuer) VerifyWithAudience(token, expectedAudience string) (*Claims, error) {
	if len(token) > 16384 {
		return nil, errors.New("sts: token too large")
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("sts: malformed jwt")
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, fmt.Errorf("sts: decode header: %w", err)
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil {
		return nil, fmt.Errorf("sts: parse header: %w", err)
	}
	if hdr.Alg != "EdDSA" {
		return nil, fmt.Errorf("sts: unsupported alg %q", hdr.Alg)
	}
	pub := i.pub
	if hdr.Kid != "" {
		matched, ok := i.byKid[hdr.Kid]
		if !ok {
			return nil, fmt.Errorf("sts: unknown kid %q", hdr.Kid)
		}
		pub = matched
	} else if len(i.verifyKeys) > 1 {
		return nil, errors.New("sts: missing kid with multiple active verification keys")
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("sts: decode signature: %w", err)
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(pub, []byte(signingInput), sig) {
		return nil, errors.New("sts: invalid signature")
	}

	clmRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("sts: decode claims: %w", err)
	}
	var claims Claims
	if err := json.Unmarshal(clmRaw, &claims); err != nil {
		return nil, fmt.Errorf("sts: parse claims: %w", err)
	}
	if claims.Issuer != i.issuer {
		return nil, fmt.Errorf("sts: unexpected issuer %q", claims.Issuer)
	}
	if i.now().UTC().Unix() >= claims.ExpiresAt {
		return nil, errors.New("sts: token expired")
	}
	if wantAud := strings.TrimSpace(expectedAudience); wantAud != "" && claims.Audience != wantAud {
		return nil, fmt.Errorf("%w %q (want %q)", ErrAudienceMismatch, claims.Audience, wantAud)
	}
	return &claims, nil
}

// JWKS returns the RFC 8037 OKP public key set for /.well-known/jwks.json.
func (i *Issuer) JWKS() map[string]any {
	keys := make([]map[string]string, 0, len(i.verifyKeys))
	for _, entry := range i.verifyKeys {
		keys = append(keys, map[string]string{
			"kty": "OKP",
			"crv": "Ed25519",
			"alg": "EdDSA",
			"use": "sig",
			"kid": entry.kid,
			"x":   base64.RawURLEncoding.EncodeToString(entry.pub),
		})
	}
	return map[string]any{"keys": keys}
}

// KeyID returns the issuer's active signing key identifier.
func (i *Issuer) KeyID() string { return i.kid }

func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

type parsedKeyPair struct {
	kid  string
	priv ed25519.PrivateKey
	pub  ed25519.PublicKey
}

func parseEd25519PrivateKeys(pemBytes []byte) ([]parsedKeyPair, error) {
	var out []parsedKeyPair
	rest := pemBytes
	for {
		var block *pem.Block
		block, rest = pem.Decode(rest)
		if block == nil {
			break
		}
		parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("sts: parse PKCS#8 signing key: %w", err)
		}
		priv, ok := parsed.(ed25519.PrivateKey)
		if !ok {
			return nil, errors.New("sts: signing key must be Ed25519")
		}
		pub, ok := priv.Public().(ed25519.PublicKey)
		if !ok {
			return nil, errors.New("sts: derive Ed25519 public key")
		}
		out = append(out, parsedKeyPair{kid: keyID(pub), priv: priv, pub: pub})
	}
	if len(out) == 0 {
		return nil, errors.New("sts: invalid PEM block for signing key")
	}
	return out, nil
}
