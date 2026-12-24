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

package auth

import (
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

const (
	defaultJWKSRefreshInterval = 5 * time.Minute
	minUnknownKeyRefreshGap    = 10 * time.Second
	defaultJWKSRefreshTimeout  = 10 * time.Second
	jwtClockSkew               = 30 * time.Second
)

// TrustedJWTOptions configures stateless verification of upstream delegated
// Bearer JWTs against a trusted JWKS endpoint.
type TrustedJWTOptions struct {
	JWKSURL  string
	Issuer   string
	Audience string
	// AllowAdmin lets a JWT with namespaces ["*"] act as a cluster admin.
	// Off by default: a compromised or misconfigured issuer must not be able
	// to mint cluster-wide credentials; admins use static API keys instead.
	AllowAdmin bool
	// GroupsClaim names the IdP claim holding group membership (default
	// "groups"). It is consulted only when the JWT carries no namespaces claim.
	GroupsClaim string
	// NamespacePrefix maps group names such as "kp-ns-team-a" to the namespace
	// "team-a". Empty disables group-derived namespaces.
	NamespacePrefix string
	// AdminGroup grants cluster admin (namespaces ["*"]) to members. This is an
	// explicit operator decision, independent of AllowAdmin.
	AdminGroup string
	HTTPClient *http.Client
	Now        func() time.Time
}

type jwksVerifier struct {
	url        string
	issuer     string
	aud        string
	allowAdmin bool
	groups     string
	nsPrefix   string
	adminGroup string
	client     *http.Client
	now        func() time.Time

	mu            sync.RWMutex
	keys          map[string]parsedJWK
	noKidCounts   map[string]int
	fetchedAt     time.Time
	lastRefresh   time.Time
	refreshFlight callGroup[struct{}]
}

type parsedJWK struct {
	alg string
	ed  ed25519.PublicKey
	rsa *rsa.PublicKey
}

type jwtHeader struct {
	Alg string `json:"alg"`
	Typ string `json:"typ,omitempty"`
	Kid string `json:"kid,omitempty"`
}

type trustedClaims struct {
	Iss        string   `json:"iss"`
	Sub        string   `json:"sub"`
	Aud        any      `json:"aud,omitempty"`
	Exp        int64    `json:"exp"`
	Nbf        int64    `json:"nbf,omitempty"`
	Iat        int64    `json:"iat,omitempty"`
	Jti        string   `json:"jti,omitempty"`
	Role       string   `json:"role,omitempty"`
	Namespaces []string `json:"namespaces,omitempty"`
}

func newJWKSVerifier(opts *TrustedJWTOptions) (*jwksVerifier, error) {
	if opts == nil || strings.TrimSpace(opts.JWKSURL) == "" {
		return nil, errors.New("trusted jwks verifier: JWKSURL is required")
	}
	cl := opts.HTTPClient
	if cl == nil {
		cl = &http.Client{Timeout: 5 * time.Second}
	}
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	groupsClaim := strings.TrimSpace(opts.GroupsClaim)
	if groupsClaim == "" {
		groupsClaim = "groups"
	}
	return &jwksVerifier{
		url:        strings.TrimSpace(opts.JWKSURL),
		issuer:     strings.TrimSpace(opts.Issuer),
		aud:        strings.TrimSpace(opts.Audience),
		allowAdmin: opts.AllowAdmin,
		groups:     groupsClaim,
		nsPrefix:   strings.TrimSpace(opts.NamespacePrefix),
		adminGroup: strings.TrimSpace(opts.AdminGroup),
		client:     cl,
		now:        nowFn,
		keys:       map[string]parsedJWK{},
	}, nil
}

// Verify parses a JWS compact serialization token, validates signature + claims,
// and projects the upstream caller's subject into a caller Principal.
func (v *jwksVerifier) Verify(ctx context.Context, token string) (*identity.Principal, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, identity.ErrUnauthenticated
	}
	hdrRaw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return nil, identity.ErrUnauthenticated
	}
	var hdr jwtHeader
	if err := json.Unmarshal(hdrRaw, &hdr); err != nil {
		return nil, identity.ErrUnauthenticated
	}
	if hdr.Alg != "EdDSA" && hdr.Alg != "RS256" {
		return nil, fmt.Errorf("%w: unsupported JWT alg %q", identity.ErrUnauthenticated, hdr.Alg)
	}

	payRaw, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, identity.ErrUnauthenticated
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, identity.ErrUnauthenticated
	}

	k, err := v.lookupKey(ctx, hdr.Kid, hdr.Alg)
	if err != nil {
		return nil, err
	}
	if k.alg != "" && k.alg != hdr.Alg {
		return nil, fmt.Errorf("%w: JWT alg %q does not match key alg %q", identity.ErrUnauthenticated, hdr.Alg, k.alg)
	}
	signingInput := []byte(parts[0] + "." + parts[1])
	switch hdr.Alg {
	case "EdDSA":
		if k.ed == nil || !ed25519.Verify(k.ed, signingInput, sig) {
			return nil, fmt.Errorf("%w: invalid EdDSA JWT signature", identity.ErrUnauthenticated)
		}
	case "RS256":
		if k.rsa == nil {
			return nil, fmt.Errorf("%w: invalid RS256 key", identity.ErrUnauthenticated)
		}
		sum := sha256.Sum256(signingInput)
		if err := rsa.VerifyPKCS1v15(k.rsa, crypto.SHA256, sum[:], sig); err != nil {
			return nil, fmt.Errorf("%w: invalid RS256 JWT signature", identity.ErrUnauthenticated)
		}
	}

	var claims trustedClaims
	if err := json.Unmarshal(payRaw, &claims); err != nil {
		return nil, identity.ErrUnauthenticated
	}
	var rawClaims map[string]any
	if err := json.Unmarshal(payRaw, &rawClaims); err != nil {
		return nil, identity.ErrUnauthenticated
	}
	now := v.now().Unix()
	if claims.Exp == 0 || now > claims.Exp+int64(jwtClockSkew.Seconds()) {
		return nil, fmt.Errorf("%w: JWT expired", identity.ErrUnauthenticated)
	}
	if claims.Nbf != 0 && now+int64(jwtClockSkew.Seconds()) < claims.Nbf {
		return nil, fmt.Errorf("%w: JWT not yet valid", identity.ErrUnauthenticated)
	}
	if v.issuer != "" && claims.Iss != v.issuer {
		return nil, fmt.Errorf("%w: unexpected JWT issuer %q", identity.ErrUnauthenticated, claims.Iss)
	}
	if v.aud != "" && !audMatches(claims.Aud, v.aud) {
		return nil, fmt.Errorf("%w: unexpected JWT audience", identity.ErrUnauthenticated)
	}
	sub := strings.TrimSpace(claims.Sub)
	if sub == "" {
		return nil, fmt.Errorf("%w: JWT missing subject", identity.ErrUnauthenticated)
	}
	// Fail closed: a delegated JWT must name its namespaces explicitly, either
	// through the namespaces claim or through IdP group membership mapped by
	// --oidc-groups-claim/--oidc-namespace-prefix/--oidc-admin-group.
	namespaces := claims.Namespaces
	adminFromGroup := false
	if len(namespaces) == 0 {
		namespaces, adminFromGroup = v.namespacesFromGroups(v.claimGroups(rawClaims))
	}
	namespaces, err = identity.NormalizeNamespaces(namespaces)
	if err != nil {
		return nil, fmt.Errorf("%w: JWT %s", identity.ErrUnauthenticated, err.Error())
	}
	role, err := identity.ParseRole(claims.Role)
	if err != nil {
		return nil, fmt.Errorf("%w: JWT %s", identity.ErrUnauthenticated, err.Error())
	}
	if !v.allowAdmin && !adminFromGroup && (slices.Contains(namespaces, "*") || role == identity.RoleClusterAdmin) {
		return nil, fmt.Errorf("%w: JWT may not grant namespaces [\"*\"] (cluster admin) unless --trusted-jwt-allow-admin is set", identity.ErrUnauthenticated)
	}
	p := &identity.Principal{
		User:       sub,
		Role:       role,
		Namespaces: namespaces,
	}
	if err := identity.NormalizePrincipal(p); err != nil {
		return nil, fmt.Errorf("%w: JWT %s", identity.ErrUnauthenticated, err.Error())
	}
	return p, nil
}

// claimGroups reads the configured group claim, accepting either a string or a
// list; anything else is treated as absent so verification fails closed.
func (v *jwksVerifier) claimGroups(raw map[string]any) []string {
	value, ok := raw[v.groups]
	if !ok {
		return nil
	}
	switch groups := value.(type) {
	case []any:
		out := make([]string, 0, len(groups))
		for _, item := range groups {
			if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
				out = append(out, strings.TrimSpace(s))
			}
		}
		return out
	case []string:
		return groups
	case string:
		if strings.TrimSpace(groups) != "" {
			return []string{strings.TrimSpace(groups)}
		}
	}
	return nil
}

// namespacesFromGroups maps IdP groups to namespaces. The admin group is an
// explicit operator decision, so it grants ["*"] even without AllowAdmin.
func (v *jwksVerifier) namespacesFromGroups(groups []string) ([]string, bool) {
	if len(groups) == 0 {
		return nil, false
	}
	if v.adminGroup != "" && slices.Contains(groups, v.adminGroup) {
		return []string{"*"}, true
	}
	if v.nsPrefix == "" {
		return nil, false
	}
	out := make([]string, 0, len(groups))
	for _, group := range groups {
		if !strings.HasPrefix(group, v.nsPrefix) {
			continue
		}
		ns := strings.TrimSpace(strings.TrimPrefix(group, v.nsPrefix))
		if ns != "" && !slices.Contains(out, ns) {
			out = append(out, ns)
		}
	}
	return out, false
}

func audMatches(raw any, want string) bool {
	switch v := raw.(type) {
	case string:
		return v == want
	case []any:
		for _, item := range v {
			if s, ok := item.(string); ok && s == want {
				return true
			}
		}
	}
	return false
}

func findKeyLocked(keys map[string]parsedJWK, noKidCounts map[string]int, kid, alg string) (key parsedJWK, ok, ambiguous bool) {
	if kid != "" {
		if strings.HasPrefix(kid, "\x00") {
			return parsedJWK{}, false, false
		}
		k, exists := keys[kid]
		if !exists || (k.alg != "" && k.alg != alg) {
			return parsedJWK{}, false, false
		}
		return k, true, false
	}
	if noKidCounts[alg] > 1 {
		return parsedJWK{}, false, true
	}
	matches := 0
	var matched parsedJWK
	for _, candidate := range keys {
		if candidate.alg == "" || candidate.alg == alg {
			matched = candidate
			matches++
			if matches > 1 {
				return parsedJWK{}, false, true
			}
		}
	}
	if matches == 1 {
		return matched, true, false
	}
	return parsedJWK{}, false, false
}

func (v *jwksVerifier) lookupKey(ctx context.Context, kid, alg string) (parsedJWK, error) {
	now := v.now()
	v.mu.RLock()
	k, ok, ambiguous := findKeyLocked(v.keys, v.noKidCounts, kid, alg)
	fresh := !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) < defaultJWKSRefreshInterval
	v.mu.RUnlock()
	if ambiguous && fresh {
		return parsedJWK{}, fmt.Errorf("%w: ambiguous signing key (missing kid with multiple %s keys)", identity.ErrUnauthenticated, alg)
	}
	if ok && fresh {
		return k, nil
	}
	if err := v.refresh(ctx, !ok); err != nil {
		if ok && !ambiguous {
			// Serve cached key briefly if JWKS is transiently unreachable.
			return k, nil
		}
		return parsedJWK{}, fmt.Errorf("%w: %w", identity.ErrUnauthenticated, err)
	}
	v.mu.RLock()
	defer v.mu.RUnlock()
	k, ok, ambiguous = findKeyLocked(v.keys, v.noKidCounts, kid, alg)
	if ambiguous {
		return parsedJWK{}, fmt.Errorf("%w: ambiguous signing key (missing kid with multiple %s keys)", identity.ErrUnauthenticated, alg)
	}
	if ok {
		return k, nil
	}
	return parsedJWK{}, fmt.Errorf("%w: unknown signing key %q", identity.ErrUnauthenticated, kid)
}

func (v *jwksVerifier) refresh(ctx context.Context, forUnknownKey bool) error {
	_, err := v.refreshFlight.Do("refresh", func() (struct{}, error) {
		refreshCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultJWKSRefreshTimeout)
		defer cancel()
		return struct{}{}, v.doRefresh(refreshCtx, forUnknownKey)
	})
	return err
}

func (v *jwksVerifier) doRefresh(ctx context.Context, forUnknownKey bool) error {
	now := v.now()
	v.mu.Lock()
	if !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) < defaultJWKSRefreshInterval && !forUnknownKey {
		v.mu.Unlock()
		return nil
	}
	if forUnknownKey && !v.lastRefresh.IsZero() && now.Sub(v.lastRefresh) < minUnknownKeyRefreshGap {
		v.mu.Unlock()
		return errors.New("jwks refresh throttled")
	}
	v.lastRefresh = now
	v.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, v.url, http.NoBody)
	if err != nil {
		return fmt.Errorf("build jwks request: %w", err)
	}
	resp, err := v.client.Do(req)
	if err != nil {
		return fmt.Errorf("fetch jwks: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetch jwks: status %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("read jwks: %w", err)
	}
	var doc struct {
		Keys []struct {
			Kty string `json:"kty"`
			Crv string `json:"crv"`
			Kid string `json:"kid"`
			Alg string `json:"alg"`
			Use string `json:"use"`
			X   string `json:"x"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		return fmt.Errorf("decode jwks: %w", err)
	}

	parsed := make(map[string]parsedJWK, len(doc.Keys))
	noKidCounts := make(map[string]int)
	for i := range doc.Keys {
		item := &doc.Keys[i]
		if item.Use != "" && item.Use != "sig" {
			continue
		}
		switch item.Kty {
		case "OKP":
			if item.Crv != "Ed25519" {
				continue
			}
			if item.Alg != "" && item.Alg != "EdDSA" {
				continue
			}
			pubBytes, err := base64.RawURLEncoding.DecodeString(item.X)
			if err != nil || len(pubBytes) != ed25519.PublicKeySize {
				continue
			}
			mapKey := item.Kid
			if mapKey == "" {
				noKidCounts["EdDSA"]++
				mapKey = "\x00EdDSA"
			}
			parsed[mapKey] = parsedJWK{alg: "EdDSA", ed: ed25519.PublicKey(pubBytes)}
		case "RSA":
			if item.Alg != "" && item.Alg != "RS256" {
				continue
			}
			nb, err := base64.RawURLEncoding.DecodeString(item.N)
			if err != nil || len(nb) == 0 {
				continue
			}
			nVal := new(big.Int).SetBytes(nb)
			if nVal.BitLen() < 1024 {
				continue
			}
			eb, err := base64.RawURLEncoding.DecodeString(item.E)
			if err != nil || len(eb) == 0 || len(eb) > 4 {
				continue
			}
			eBig := new(big.Int).SetBytes(eb)
			if !eBig.IsInt64() {
				continue
			}
			e64 := eBig.Int64()
			if e64 < 3 || e64%2 == 0 || e64 > math.MaxInt32 {
				continue
			}
			mapKey := item.Kid
			if mapKey == "" {
				noKidCounts["RS256"]++
				mapKey = "\x00RS256"
			}
			parsed[mapKey] = parsedJWK{
				alg: "RS256",
				rsa: &rsa.PublicKey{N: nVal, E: int(e64)},
			}
		}
	}

	v.mu.Lock()
	v.keys = parsed
	v.noKidCounts = noKidCounts
	v.fetchedAt = v.now()
	v.mu.Unlock()
	return nil
}
