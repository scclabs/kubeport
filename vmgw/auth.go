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

// Package vmgw implements a stateless, namespace-isolated VictoriaMetrics
// tenant query gateway. It verifies callers against kp-apiserver (local Ed25519
// JWKS for STS JWTs and TTL-cached /v1/auth/verify for scoped API keys),
// enforces a strict read-only Prometheus/MetricsQL path allowlist, injects
// VictoriaMetrics's extra_label=namespace=<ns> filter, and applies query
// guardrails (max range, max points, per-namespace concurrency).
package vmgw

import (
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"
)

const (
	defaultJWKSRefreshInterval = 5 * time.Minute
	minJWKSRefreshGap          = 10 * time.Second
	maxAuthCacheEntries        = 4096
	// negativeCacheTTL caches 401/403 verdicts briefly so a client retrying a
	// bad key cannot turn every request into a kp-apiserver round-trip.
	negativeCacheTTL    = 5 * time.Second
	jwtClockSkewSeconds = 30
)

// AuthConfig configures how vmgw authenticates inbound requests against
// kp-apiserver.
type AuthConfig struct {
	// KubeportURL is the base URL of kp-apiserver (e.g. http://kp-kp-apiserver).
	KubeportURL string
	// ExpectedAudience is the required aud claim for STS JWTs (default "metrics").
	ExpectedAudience string
	// RequiredScope is the required scope for both STS JWTs and scoped API keys (default "metrics:read").
	RequiredScope string
	// CacheTTL bounds how long /v1/auth/verify API key results are cached in memory (default 30s).
	CacheTTL time.Duration
	// HTTPClient optionally overrides the HTTP client used to call kp-apiserver.
	HTTPClient *http.Client
	// Now optionally overrides the clock for tests.
	Now func() time.Time
}

// Identity is the verified caller identity returned by Authenticator.
type Identity struct {
	User      string
	Namespace string
	Kind      string // "sts-jwt" or "credential"
}

// AuthError distinguishes 401 Unauthenticated from 403 Forbidden.
type AuthError struct {
	Status  int
	Message string
}

func (e *AuthError) Error() string { return e.Message }

// Authenticator verifies Ed25519 STS JWTs locally via JWKS and scoped API keys
// via TTL-cached calls to kp-apiserver's /v1/auth/verify.
type Authenticator struct {
	baseURL       string
	expectedAud   string
	requiredScope string
	cacheTTL      time.Duration
	client        *http.Client
	now           func() time.Time

	jwksMu          sync.RWMutex
	jwksKeys        map[string]ed25519.PublicKey
	jwksFetchedAt   time.Time
	jwksLastRefresh time.Time

	cacheMu sync.Mutex
	cache   map[string]cachedAuth
}

type cachedAuth struct {
	id        Identity
	err       *AuthError
	expiresAt time.Time
}

// NewAuthenticator builds a stateless Authenticator targeting kp-apiserver.
func NewAuthenticator(cfg AuthConfig) (*Authenticator, error) {
	base := strings.TrimRight(strings.TrimSpace(cfg.KubeportURL), "/")
	if base == "" {
		return nil, errors.New("vmgw: KubeportURL is required")
	}
	aud := strings.TrimSpace(cfg.ExpectedAudience)
	if aud == "" {
		aud = "metrics"
	}
	scope := strings.TrimSpace(cfg.RequiredScope)
	if scope == "" {
		scope = "metrics:read"
	}
	ttl := cfg.CacheTTL
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	cl := cfg.HTTPClient
	if cl == nil {
		cl = &http.Client{Timeout: 5 * time.Second}
	}
	nowFn := cfg.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	return &Authenticator{
		baseURL:       base,
		expectedAud:   aud,
		requiredScope: scope,
		cacheTTL:      ttl,
		client:        cl,
		now:           nowFn,
		jwksKeys:      map[string]ed25519.PublicKey{},
		cache:         map[string]cachedAuth{},
	}, nil
}

// Authenticate validates token for the requested namespace pathNS.
func (a *Authenticator) Authenticate(ctx context.Context, token, pathNS string) (Identity, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "missing bearer token or X-Api-Key"}
	}
	if pathNS == "" {
		return Identity{}, &AuthError{Status: http.StatusBadRequest, Message: "namespace path segment is required"}
	}
	if strings.Count(token, ".") == 2 && !strings.HasPrefix(token, "kp_") {
		return a.verifySTS(ctx, token, pathNS)
	}
	return a.verifyCredential(ctx, token, pathNS)
}

func (a *Authenticator) verifySTS(ctx context.Context, token, pathNS string) (Identity, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "malformed STS JWT"}
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "invalid STS JWT header"}
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "invalid STS JWT header JSON"}
	}
	if hdr.Alg != "EdDSA" {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: fmt.Sprintf("unsupported STS JWT alg %q", hdr.Alg)}
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "invalid STS JWT signature encoding"}
	}
	pub, err := a.lookupEd25519Key(ctx, hdr.Kid)
	if err != nil {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: err.Error()}
	}
	if !ed25519.Verify(pub, []byte(parts[0]+"."+parts[1]), sig) {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "invalid STS JWT signature"}
	}

	payRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "invalid STS JWT payload"}
	}
	var claims struct {
		Subject   string `json:"sub"`
		Audience  string `json:"aud"`
		ExpiresAt int64  `json:"exp"`
		Namespace string `json:"namespace"`
		Workspace string `json:"workspace"`
		Scope     string `json:"scope"`
	}
	if err := json.Unmarshal(payRaw, &claims); err != nil {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "invalid STS JWT claims JSON"}
	}
	if claims.ExpiresAt == 0 || a.now().UTC().Unix() >= claims.ExpiresAt+jwtClockSkewSeconds {
		return Identity{}, &AuthError{Status: http.StatusUnauthorized, Message: "STS JWT expired"}
	}
	if a.expectedAud != "" && claims.Audience != a.expectedAud {
		return Identity{}, &AuthError{Status: http.StatusForbidden, Message: fmt.Sprintf("STS JWT audience %q does not match %q", claims.Audience, a.expectedAud)}
	}
	if a.requiredScope != "" && !scopeAllows(claims.Scope, a.requiredScope) {
		return Identity{}, &AuthError{Status: http.StatusForbidden, Message: fmt.Sprintf("STS JWT scope %q does not allow %q", claims.Scope, a.requiredScope)}
	}
	ns := strings.TrimSpace(claims.Namespace)
	if ns == "" {
		ns = strings.TrimSpace(claims.Workspace)
	}
	if ns == "" {
		return Identity{}, &AuthError{Status: http.StatusForbidden, Message: "STS JWT has no namespace claim"}
	}
	if ns != pathNS {
		return Identity{}, &AuthError{Status: http.StatusForbidden, Message: fmt.Sprintf("STS JWT namespace %q does not match %q", ns, pathNS)}
	}
	return Identity{User: claims.Subject, Namespace: ns, Kind: "sts-jwt"}, nil
}

func (a *Authenticator) verifyCredential(ctx context.Context, token, pathNS string) (Identity, error) {
	sum := sha256.Sum256([]byte(token))
	cacheKey := hex.EncodeToString(sum[:]) + ":" + pathNS
	now := a.now()

	a.cacheMu.Lock()
	if entry, ok := a.cache[cacheKey]; ok && now.Before(entry.expiresAt) {
		a.cacheMu.Unlock()
		if entry.err != nil {
			return Identity{}, entry.err
		}
		return entry.id, nil
	}
	a.cacheMu.Unlock()

	q := url.Values{}
	q.Set("namespace", pathNS)
	q.Set("scope", a.requiredScope)
	q.Set("require_namespace", "true")
	verifyURL := a.baseURL + "/v1/auth/verify?" + q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, verifyURL, http.NoBody)
	if err != nil {
		return Identity{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := a.client.Do(req)
	if err != nil {
		return Identity{}, fmt.Errorf("vmgw: auth verify request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16<<10))

	var denied *AuthError
	switch resp.StatusCode {
	case http.StatusUnauthorized:
		denied = &AuthError{Status: http.StatusUnauthorized, Message: "invalid or expired credential"}
	case http.StatusForbidden:
		denied = &AuthError{Status: http.StatusForbidden, Message: "credential forbidden for namespace or scope"}
	case http.StatusNotFound:
		denied = &AuthError{Status: http.StatusNotFound, Message: fmt.Sprintf("namespace %q not found", pathNS)}
	}
	if denied != nil {
		a.store(cacheKey, &cachedAuth{err: denied, expiresAt: now.Add(min(negativeCacheTTL, a.cacheTTL))}, now)
		return Identity{}, denied
	}
	if resp.StatusCode != http.StatusOK {
		return Identity{}, fmt.Errorf("vmgw: auth verify returned HTTP %d", resp.StatusCode)
	}

	verifiedNS := strings.TrimSpace(resp.Header.Get("X-Kubeport-Namespace"))
	if verifiedNS == "" || verifiedNS != pathNS {
		return Identity{}, &AuthError{Status: http.StatusForbidden, Message: "verified namespace mismatch"}
	}
	id := Identity{
		User:      strings.TrimSpace(resp.Header.Get("X-Kubeport-User")),
		Namespace: verifiedNS,
		Kind:      "credential",
	}

	a.store(cacheKey, &cachedAuth{id: id, expiresAt: now.Add(a.cacheTTL)}, now)
	return id, nil
}

func (a *Authenticator) store(key string, entry *cachedAuth, now time.Time) {
	a.cacheMu.Lock()
	defer a.cacheMu.Unlock()
	if len(a.cache) >= maxAuthCacheEntries {
		for k, v := range a.cache {
			if !now.Before(v.expiresAt) {
				delete(a.cache, k)
			}
		}
		if len(a.cache) >= maxAuthCacheEntries {
			a.cache = map[string]cachedAuth{}
		}
	}
	a.cache[key] = *entry
}

func (a *Authenticator) lookupEd25519Key(ctx context.Context, kid string) (ed25519.PublicKey, error) {
	now := a.now()
	a.jwksMu.RLock()
	pub, ok := a.jwksKeys[kid]
	fresh := !a.jwksFetchedAt.IsZero() && now.Sub(a.jwksFetchedAt) < defaultJWKSRefreshInterval
	if !ok && kid == "" && fresh {
		for _, k := range a.jwksKeys {
			pub, ok = k, true
			break
		}
	}
	a.jwksMu.RUnlock()
	if ok && fresh {
		return pub, nil
	}

	if err := a.refreshJWKS(ctx, ok); err != nil {
		if ok {
			return pub, nil
		}
		return nil, err
	}

	a.jwksMu.RLock()
	defer a.jwksMu.RUnlock()
	if k, found := a.jwksKeys[kid]; found {
		return k, nil
	}
	if kid == "" {
		for _, k := range a.jwksKeys {
			return k, nil
		}
	}
	return nil, fmt.Errorf("unknown JWKS kid %q", kid)
}

func (a *Authenticator) refreshJWKS(ctx context.Context, haveKey bool) error {
	now := a.now()
	a.jwksMu.Lock()
	if !haveKey && !a.jwksLastRefresh.IsZero() && now.Sub(a.jwksLastRefresh) < minJWKSRefreshGap {
		a.jwksMu.Unlock()
		return errors.New("JWKS refresh throttled")
	}
	a.jwksLastRefresh = now
	a.jwksMu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, a.baseURL+"/.well-known/jwks.json", http.NoBody)
	if err != nil {
		return err
	}
	resp, err := a.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch JWKS: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch JWKS: HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256<<10))
	if err != nil {
		return fmt.Errorf("read JWKS: %w", err)
	}
	var doc struct {
		Keys []struct {
			Kty string `json:"kty"`
			Crv string `json:"crv"`
			Kid string `json:"kid"`
			X   string `json:"x"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(body, &doc); err != nil {
		return fmt.Errorf("parse JWKS: %w", err)
	}
	parsed := make(map[string]ed25519.PublicKey, len(doc.Keys))
	for _, k := range doc.Keys {
		if k.Kty != "OKP" || k.Crv != "Ed25519" || k.X == "" {
			continue
		}
		raw, decErr := base64.RawURLEncoding.DecodeString(k.X)
		if decErr != nil || len(raw) != ed25519.PublicKeySize {
			continue
		}
		parsed[k.Kid] = ed25519.PublicKey(raw)
	}
	if len(parsed) == 0 {
		return errors.New("JWKS contains no valid Ed25519 keys")
	}
	a.jwksMu.Lock()
	a.jwksKeys = parsed
	a.jwksFetchedAt = a.now()
	a.jwksMu.Unlock()
	return nil
}

func scopeAllows(granted, required string) bool {
	required = strings.TrimSpace(required)
	if required == "" {
		return true
	}
	for _, field := range strings.FieldsFunc(granted, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t'
	}) {
		pat := strings.TrimSpace(field)
		switch {
		case pat == "":
			continue
		case pat == "*", pat == required:
			return true
		case strings.HasSuffix(pat, "*") && strings.HasPrefix(required, strings.TrimSuffix(pat, "*")):
			return true
		}
	}
	return false
}
