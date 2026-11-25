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

// Package auth implements central IAM (users, API keys, sessions) and Ed25519
// JWK identity delegation for kubeport-cloud -> single-cluster kp-apiserver.
package auth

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
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"
)

const (
	GroupPlatformAdmins = "kp:platform-admins"
	GroupUser           = "kp:user"

	SessionPrefix = "kp_sess_"
	KeyPrefix     = "kp_sk_"
)

// User is a commercial platform identity stored in kubeport-cloud.
type User struct {
	Username     string    `json:"username"`
	DisplayName  string    `json:"displayName,omitempty"`
	Email        string    `json:"email,omitempty"`
	Role         string    `json:"role"` // "platform_admin" | "user"
	Workspaces   []string  `json:"workspaces,omitempty"`
	Groups       []string  `json:"groups,omitempty"`
	PasswordHash string    `json:"-"`
	Disabled     bool      `json:"disabled,omitempty"`
	CreatedAt    time.Time `json:"createdAt"`
	UpdatedAt    time.Time `json:"updatedAt"`
}

// APIKey is a long-lived programmatic credential bound to a User.
type APIKey struct {
	KeyID      string    `json:"keyId"`
	Username   string    `json:"username"`
	Prefix     string    `json:"prefix"`
	TokenHash  string    `json:"-"`
	Role       string    `json:"role"`
	Workspaces []string  `json:"workspaces,omitempty"`
	Revoked    bool      `json:"revoked,omitempty"`
	CreatedAt  time.Time `json:"createdAt"`
}

// Principal is the resolved caller identity on kubeport-cloud requests.
type Principal struct {
	Username      string
	DisplayName   string
	Email         string
	Role          string
	Groups        []string
	Workspaces    []string
	PlatformAdmin bool
}

// Authorize reports whether p may access workspace.
func (p *Principal) Authorize(workspace string) error {
	if p == nil {
		return errors.New("unauthenticated")
	}
	if p.PlatformAdmin || workspace == "" {
		return nil
	}
	if slices.Contains(p.Workspaces, workspace) {
		return nil
	}
	return fmt.Errorf("principal %q is not authorized for workspace %q", p.Username, workspace)
}

// DeriveGroups computes Kubernetes impersonation groups for a user role.
func DeriveGroups(role string, extra []string) []string {
	out := make([]string, 0, len(extra)+1)
	if strings.EqualFold(strings.TrimSpace(role), "platform_admin") {
		out = append(out, GroupPlatformAdmins)
	} else {
		out = append(out, GroupUser)
	}
	for _, g := range extra {
		g = strings.TrimSpace(g)
		if g != "" && !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out
}

// PrincipalFromUser projects a stored User record onto Principal.
func PrincipalFromUser(u *User) *Principal {
	if u == nil {
		return nil
	}
	groups := DeriveGroups(u.Role, u.Groups)
	admin := slices.Contains(groups, GroupPlatformAdmins) || strings.EqualFold(u.Role, "platform_admin")
	return &Principal{
		Username:      u.Username,
		DisplayName:   u.DisplayName,
		Email:         u.Email,
		Role:          u.Role,
		Groups:        groups,
		Workspaces:    append([]string(nil), u.Workspaces...),
		PlatformAdmin: admin,
	}
}

// HashPassword produces a bcrypt hash suitable for storing on User.
func HashPassword(pw string) (string, error) {
	if strings.TrimSpace(pw) == "" {
		return "", errors.New("password cannot be empty")
	}
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

// VerifyPassword compares plaintext pw against bcrypt hash.
func VerifyPassword(hash, pw string) bool {
	if hash == "" || pw == "" {
		return false
	}
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// HashToken hashes a bearer API key using SHA-256 hex.
func HashToken(tok string) string {
	sum := sha256.Sum256([]byte(tok))
	return hex.EncodeToString(sum[:])
}

// RandomToken creates an opaque bearer token with the given prefix.
func RandomToken(prefix string) (plain, hash string, err error) {
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", "", err
	}
	plain = prefix + hex.EncodeToString(raw[:])
	return plain, HashToken(plain), nil
}

// SessionStore holds active login bearer sessions in memory (or optionally stateless EdDSA).
type SessionStore struct {
	mu       sync.RWMutex
	ttl      time.Duration
	sessions map[string]sessionEntry
}

type sessionEntry struct {
	username  string
	expiresAt time.Time
}

func NewSessionStore(ttl time.Duration) *SessionStore {
	if ttl <= 0 {
		ttl = 12 * time.Hour
	}
	return &SessionStore{
		ttl:      ttl,
		sessions: map[string]sessionEntry{},
	}
}

func (s *SessionStore) Issue(username string) (token string, expiresAt time.Time, err error) {
	plain, _, err := RandomToken(SessionPrefix)
	if err != nil {
		return "", time.Time{}, err
	}
	exp := time.Now().UTC().Add(s.ttl)
	s.mu.Lock()
	s.sessions[plain] = sessionEntry{username: username, expiresAt: exp}
	s.mu.Unlock()
	return plain, exp, nil
}

func (s *SessionStore) Lookup(token string) (string, bool) {
	s.mu.RLock()
	e, ok := s.sessions[token]
	s.mu.RUnlock()
	if !ok || time.Now().UTC().After(e.expiresAt) {
		return "", false
	}
	return e.username, true
}

func (s *SessionStore) Revoke(token string) {
	s.mu.Lock()
	delete(s.sessions, token)
	s.mu.Unlock()
}

// Signer signs short-lived Ed25519 JWTs for downstream kp-apiserver authentication
// and serves the corresponding public JWK Set at /.well-known/jwks.json.
type Signer struct {
	issuer string
	kid    string
	pub    ed25519.PublicKey
	priv   ed25519.PrivateKey
}

// NewSigner constructs a Signer from optional PKCS#8 PEM bytes (generating an
// ephemeral Ed25519 key when pemBytes is empty).
func NewSigner(issuer string, pemBytes []byte) (*Signer, error) {
	if strings.TrimSpace(issuer) == "" {
		issuer = "https://cloud.kubeport.dev"
	}
	var pub ed25519.PublicKey
	var priv ed25519.PrivateKey
	if len(pemBytes) == 0 {
		var err error
		pub, priv, err = ed25519.GenerateKey(rand.Reader)
		if err != nil {
			return nil, fmt.Errorf("generate ed25519 key: %w", err)
		}
	} else {
		block, _ := pem.Decode(pemBytes)
		if block == nil {
			return nil, errors.New("invalid ed25519 private key PEM")
		}
		key, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse ed25519 PKCS#8 key: %w", err)
		}
		edPriv, ok := key.(ed25519.PrivateKey)
		if !ok {
			return nil, fmt.Errorf("expected Ed25519 private key, got %T", key)
		}
		priv = edPriv
		pub = edPriv.Public().(ed25519.PublicKey)
	}
	sum := sha256.Sum256(pub)
	kid := base64.RawURLEncoding.EncodeToString(sum[:8])
	return &Signer{
		issuer: strings.TrimRight(strings.TrimSpace(issuer), "/"),
		kid:    kid,
		pub:    pub,
		priv:   priv,
	}, nil
}

// Issuer returns the JWT iss URL advertised by this signer.
func (s *Signer) Issuer() string { return s.issuer }

// Kid returns the active JWK key ID.
func (s *Signer) Kid() string { return s.kid }

// JWKS returns an RFC 8037 OKP JWK Set document containing the public verifying key.
func (s *Signer) JWKS() map[string]any {
	return map[string]any{
		"keys": []map[string]any{{
			"kty": "OKP",
			"crv": "Ed25519",
			"alg": "EdDSA",
			"use": "sig",
			"kid": s.kid,
			"x":   base64.RawURLEncoding.EncodeToString(s.pub),
		}},
	}
}

// MintDelegatedToken signs a short-lived JWT representing p for downstream cluster
// kp-apiserver calls. TTL defaults to 60s when <= 0.
func (s *Signer) MintDelegatedToken(p *Principal, ttl time.Duration) (string, error) {
	if p == nil || strings.TrimSpace(p.Username) == "" {
		return "", errors.New("principal with username is required")
	}
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	now := time.Now().UTC()
	var jtiBuf [12]byte
	_, _ = rand.Read(jtiBuf[:])

	hdrJSON, _ := json.Marshal(map[string]any{
		"alg": "EdDSA",
		"typ": "JWT",
		"kid": s.kid,
	})
	claims := map[string]any{
		"iss":        s.issuer,
		"sub":        p.Username,
		"groups":     p.Groups,
		"workspaces": p.Workspaces,
		"iat":        now.Unix(),
		"exp":        now.Add(ttl).Unix(),
		"jti":        hex.EncodeToString(jtiBuf[:]),
	}
	payJSON, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	signingInput := base64.RawURLEncoding.EncodeToString(hdrJSON) + "." + base64.RawURLEncoding.EncodeToString(payJSON)
	sig := ed25519.Sign(s.priv, []byte(signingInput))
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}
