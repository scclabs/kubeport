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
// data-plane access (inference gateways, storage/volume agents, sandbox exec,
// SSH relays) and publishes the corresponding RFC 8037 OKP JWKS document.
//
// Pure stdlib: Ed25519 signing/verification and PKCS#8 PEM parsing require zero
// third-party JWT libraries.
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

	// SessionAudience marks console session tokens minted by
	// POST /v1/auth/login. The audience keeps a data-plane STS token from being
	// replayed as a console credential, and vice versa.
	SessionAudience = "kubeport-console"
	// DefaultSessionTTL is how long a console login stays valid.
	DefaultSessionTTL = 12 * time.Hour
	// MaxSessionTTL bounds --session-ttl so a leaked session eventually dies.
	MaxSessionTTL = 24 * time.Hour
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

// Issuer signs and verifies EdDSA STS tokens and serves their public JWKS.
type Issuer struct {
	issuer string
	priv   ed25519.PrivateKey
	pub    ed25519.PublicKey
	kid    string
	now    func() time.Time
}

// NewIssuer constructs an Ed25519 STS issuer.
//
// If signingKeyPEM is empty, a fresh ephemeral Ed25519 key pair is generated
// (suitable for single-replica or local runs). Multi-replica production
// deployments share a PKCS#8 Ed25519 private key via --sts-signing-key.
func NewIssuer(issuerURL string, signingKeyPEM []byte) (*Issuer, error) {
	if issuerURL == "" {
		issuerURL = "kubeport-apiserver"
	}
	var (
		priv ed25519.PrivateKey
		pub  ed25519.PublicKey
		err  error
	)
	if strings.TrimSpace(string(signingKeyPEM)) == "" {
		pub, priv, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("sts: generate ed25519 key: %w", err)
		}
	} else {
		priv, pub, err = parseEd25519PrivateKey(signingKeyPEM)
		if err != nil {
			return nil, err
		}
	}
	return &Issuer{
		issuer: issuerURL,
		priv:   priv,
		pub:    pub,
		kid:    keyID(pub),
		now:    time.Now,
	}, nil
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

// SessionClaims is the verified payload of a console session token.
type SessionClaims struct {
	Issuer      string `json:"iss"`
	Subject     string `json:"sub"`
	Audience    string `json:"aud"`
	IssuedAt    int64  `json:"iat"`
	ExpiresAt   int64  `json:"exp"`
	ID          string `json:"jti"`
	Fingerprint string `json:"pwd,omitempty"`
}

// IssueSession mints a console login token for user.
//
// fingerprint binds the token to the current password verifier: resetting the
// password changes it and invalidates every outstanding session, without a
// server-side session store.
func (i *Issuer) IssueSession(user, fingerprint string, ttl time.Duration) (*TokenResponse, error) {
	user = strings.TrimSpace(user)
	if user == "" {
		return nil, errors.New("sts: session subject is required")
	}
	if ttl <= 0 {
		ttl = DefaultSessionTTL
	}
	if ttl > MaxSessionTTL {
		ttl = MaxSessionTTL
	}
	now := i.now().UTC()
	exp := now.Add(ttl)
	var jtiBuf [16]byte
	if _, err := rand.Read(jtiBuf[:]); err != nil {
		return nil, fmt.Errorf("sts: generate jti: %w", err)
	}
	claims := SessionClaims{
		Issuer:      i.issuer,
		Subject:     user,
		Audience:    SessionAudience,
		IssuedAt:    now.Unix(),
		ExpiresAt:   exp.Unix(),
		ID:          hex.EncodeToString(jtiBuf[:]),
		Fingerprint: fingerprint,
	}
	token, err := i.sign(map[string]string{"alg": "EdDSA", "typ": "JWT", "kid": i.kid}, claims)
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

// VerifySession validates a console session token minted by this issuer. It
// rejects data-plane STS tokens, foreign issuers, and expired sessions.
func (i *Issuer) VerifySession(token string) (*SessionClaims, error) {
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
	if hdr.Alg != "EdDSA" || hdr.Kid != i.kid {
		return nil, errors.New("sts: unexpected session signing key")
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("sts: decode signature: %w", err)
	}
	if !ed25519.Verify(i.pub, []byte(parts[0]+"."+parts[1]), sig) {
		return nil, errors.New("sts: invalid signature")
	}
	clmRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, fmt.Errorf("sts: decode claims: %w", err)
	}
	var claims SessionClaims
	if err := json.Unmarshal(clmRaw, &claims); err != nil {
		return nil, fmt.Errorf("sts: parse claims: %w", err)
	}
	if claims.Audience != SessionAudience {
		return nil, ErrAudienceMismatch
	}
	if claims.Subject == "" || claims.Issuer != i.issuer {
		return nil, errors.New("sts: unexpected session claims")
	}
	if i.now().UTC().Unix() >= claims.ExpiresAt {
		return nil, errors.New("sts: session expired")
	}
	return &claims, nil
}

// sign returns a compact EdDSA JWS over claims.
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

// Verify validates a compact JWS EdDSA token signed by this issuer without
// constraining its audience. Data-plane verifiers should prefer
// VerifyWithAudience to prevent cross-service token replay.
func (i *Issuer) Verify(token string) (*Claims, error) {
	return i.VerifyWithAudience(token, "")
}

// VerifyWithAudience validates a compact JWS EdDSA token signed by this issuer
// and, when expectedAudience is non-empty, requires claims.Audience to match
// exactly.
func (i *Issuer) VerifyWithAudience(token, expectedAudience string) (*Claims, error) {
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
	if hdr.Kid != "" && hdr.Kid != i.kid {
		return nil, fmt.Errorf("sts: unknown kid %q", hdr.Kid)
	}

	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, fmt.Errorf("sts: decode signature: %w", err)
	}
	signingInput := parts[0] + "." + parts[1]
	if !ed25519.Verify(i.pub, []byte(signingInput), sig) {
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
	return map[string]any{
		"keys": []map[string]string{{
			"kty": "OKP",
			"crv": "Ed25519",
			"alg": "EdDSA",
			"use": "sig",
			"kid": i.kid,
			"x":   base64.RawURLEncoding.EncodeToString(i.pub),
		}},
	}
}

// KeyID returns the issuer's active key identifier.
func (i *Issuer) KeyID() string { return i.kid }

func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:8])
}

func parseEd25519PrivateKey(pemBytes []byte) (ed25519.PrivateKey, ed25519.PublicKey, error) {
	block, _ := pem.Decode(pemBytes)
	if block == nil {
		return nil, nil, errors.New("sts: invalid PEM block for signing key")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, nil, fmt.Errorf("sts: parse PKCS#8 signing key: %w", err)
	}
	priv, ok := parsed.(ed25519.PrivateKey)
	if !ok {
		return nil, nil, errors.New("sts: signing key must be Ed25519")
	}
	pub, ok := priv.Public().(ed25519.PublicKey)
	if !ok {
		return nil, nil, errors.New("sts: derive Ed25519 public key")
	}
	return priv, pub, nil
}
