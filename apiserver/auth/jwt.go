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
	"bytes"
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
	maxJWKSStaleness           = 24 * time.Hour
	negativeKidTTL             = 30 * time.Second
	maxNegativeKids            = 256
	maxJWTTokenBytes           = 16384
	minRSABitLen               = 2048
	jwtClockSkew               = 30 * time.Second
)

// TrustedJWTOptions configures stateless verification of upstream delegated
// Bearer JWTs against a trusted JWKS endpoint.
type TrustedJWTOptions struct {
	JWKSURL         string
	Issuer          string
	Audience        string
	AllowAdmin      bool
	GroupsClaim     string
	NamespacePrefix string
	AdminGroup      string
	HTTPClient      *http.Client
	Now             func() time.Time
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
	badKids       map[string]time.Time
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

func newJWKSVerifier(opts *TrustedJWTOptions) (*jwksVerifier, error) {
	if opts == nil || strings.TrimSpace(opts.JWKSURL) == "" {
		return nil, errors.New("trusted jwks verifier: JWKSURL is required")
	}
	cl := opts.HTTPClient
	if cl == nil {
		cl = &http.Client{
			Timeout: 5 * time.Second,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 3 {
					return errors.New("jwks: too many redirects")
				}
				prev := via[len(via)-1]
				if prev.URL.Scheme == "https" && req.URL.Scheme != "https" {
					return errors.New("jwks: refusing HTTPS to HTTP redirect downgrade")
				}
				if !strings.EqualFold(prev.URL.Host, req.URL.Host) {
					return errors.New("jwks: refusing cross-host redirect")
				}
				return nil
			},
		}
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
		badKids:    map[string]time.Time{},
	}, nil
}

func parseNumericDate(raw any) (int64, bool) {
	switch v := raw.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i, true
		}
		if f, err := v.Float64(); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
			return int64(f), true
		}
	case float64:
		if !math.IsNaN(v) && !math.IsInf(v, 0) {
			return int64(v), true
		}
	case int64:
		return v, true
	}
	return 0, false
}

func parseStringSliceClaim(raw any) ([]string, bool) {
	if raw == nil {
		return nil, true
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, false
	}
	out := make([]string, 0, len(list))
	for _, item := range list {
		s, ok := item.(string)
		if !ok {
			return nil, false
		}
		out = append(out, s)
	}
	return out, true
}

// Verify parses a JWS compact serialization token, validates signature + claims,
// and projects the upstream caller's subject into a caller Principal.
func (v *jwksVerifier) Verify(ctx context.Context, token string) (*identity.Principal, error) {
	if len(token) > maxJWTTokenBytes {
		return nil, fmt.Errorf("%w: JWT exceeds maximum length", identity.ErrUnauthenticated)
	}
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

	dec := json.NewDecoder(bytes.NewReader(payRaw))
	dec.UseNumber()
	var rawClaims map[string]any
	if err := dec.Decode(&rawClaims); err != nil || rawClaims == nil {
		return nil, identity.ErrUnauthenticated
	}

	now := v.now().Unix()
	skew := int64(jwtClockSkew.Seconds())
	exp, hasExp := parseNumericDate(rawClaims["exp"])
	if !hasExp || exp <= 0 || now > exp+skew {
		return nil, fmt.Errorf("%w: JWT expired", identity.ErrUnauthenticated)
	}
	if nbfRaw, exists := rawClaims["nbf"]; exists && nbfRaw != nil {
		nbf, ok := parseNumericDate(nbfRaw)
		if !ok || now+skew < nbf {
			return nil, fmt.Errorf("%w: JWT not yet valid", identity.ErrUnauthenticated)
		}
	}
	if iatRaw, exists := rawClaims["iat"]; exists && iatRaw != nil {
		iat, ok := parseNumericDate(iatRaw)
		if !ok || iat > now+skew {
			return nil, fmt.Errorf("%w: JWT issued in the future", identity.ErrUnauthenticated)
		}
	}

	iss, _ := rawClaims["iss"].(string)
	if v.issuer != "" && iss != v.issuer {
		return nil, fmt.Errorf("%w: unexpected JWT issuer %q", identity.ErrUnauthenticated, iss)
	}
	if v.aud != "" && !audMatches(rawClaims["aud"], v.aud) {
		return nil, fmt.Errorf("%w: unexpected JWT audience", identity.ErrUnauthenticated)
	}
	subRaw, _ := rawClaims["sub"].(string)
	sub := strings.TrimSpace(subRaw)
	if sub == "" {
		return nil, fmt.Errorf("%w: JWT missing subject", identity.ErrUnauthenticated)
	}

	explicitNamespaces, ok := parseStringSliceClaim(rawClaims["namespaces"])
	if !ok {
		return nil, fmt.Errorf("%w: malformed JWT namespaces claim", identity.ErrUnauthenticated)
	}
	namespaces := explicitNamespaces
	adminFromGroup := false
	if len(namespaces) == 0 {
		namespaces, adminFromGroup = v.namespacesFromGroups(v.claimGroups(rawClaims))
	}
	namespaces, err = identity.NormalizeNamespaces(namespaces)
	if err != nil {
		return nil, fmt.Errorf("%w: JWT %s", identity.ErrUnauthenticated, err.Error())
	}

	roleStr, _ := rawClaims["role"].(string)
	role, err := identity.ParseRole(roleStr)
	if err != nil {
		return nil, fmt.Errorf("%w: JWT %s", identity.ErrUnauthenticated, err.Error())
	}

	isUniversal := slices.Contains(namespaces, "*")
	if !v.allowAdmin && !adminFromGroup && (isUniversal || role == identity.RoleClusterAdmin) {
		return nil, fmt.Errorf("%w: JWT may not grant namespaces [\"*\"] (cluster admin) unless --trusted-jwt-allow-admin is set", identity.ErrUnauthenticated)
	}
	// Block prefix-wildcard escalation (e.g. ["a*", ..., "9*"]) and system-namespace
	// grants on all non-admin JWTs: every tenant namespace must be a strict
	// RFC-1123 DNS label outside protected control-plane namespaces.
	if !isUniversal {
		for _, ns := range namespaces {
			if !identity.IsValidNamespaceName(ns) {
				return nil, fmt.Errorf("%w: JWT namespace %q must be a literal RFC-1123 namespace name (wildcards are forbidden)", identity.ErrUnauthenticated, ns)
			}
			if identity.IsSystemNamespace(ns) {
				return nil, fmt.Errorf("%w: JWT may not grant protected system namespace %q", identity.ErrUnauthenticated, ns)
			}
		}
	}
	// When an explicit cluster audience is configured (delegated jump-link mode)
	// and the token carries explicit tenant namespaces, require an explicit role
	// claim so an omitted role never silently escalates a viewer to workspace-member.
	if v.aud != "" && len(explicitNamespaces) > 0 && !isUniversal && !adminFromGroup && role == "" {
		return nil, fmt.Errorf("%w: delegated JWT must specify an explicit role claim", identity.ErrUnauthenticated)
	}

	p := &identity.Principal{
		User:       sub,
		AuthSource: "jwt",
		Role:       role,
		Namespaces: namespaces,
	}
	if err := identity.NormalizePrincipal(p); err != nil {
		return nil, fmt.Errorf("%w: JWT %s", identity.ErrUnauthenticated, err.Error())
	}
	return p, nil
}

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
		if identity.IsValidNamespaceName(ns) && !identity.IsSystemNamespace(ns) && !slices.Contains(out, ns) {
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
	staleBeyondMax := !v.fetchedAt.IsZero() && now.Sub(v.fetchedAt) > maxJWKSStaleness
	_, negHit := false, false
	if kid != "" {
		if exp, exists := v.badKids[kid]; exists && now.Before(exp) {
			negHit = true
		}
	}
	v.mu.RUnlock()

	if ambiguous && fresh {
		return parsedJWK{}, fmt.Errorf("%w: ambiguous signing key (missing kid with multiple %s keys)", identity.ErrUnauthenticated, alg)
	}
	if ok && fresh {
		return k, nil
	}
	if !ok && negHit && fresh {
		return parsedJWK{}, fmt.Errorf("%w: unknown signing key %q", identity.ErrUnauthenticated, kid)
	}
	if err := v.refresh(ctx, !ok); err != nil {
		if ok && !ambiguous && !staleBeyondMax {
			return k, nil
		}
		return parsedJWK{}, fmt.Errorf("%w: %w", identity.ErrUnauthenticated, err)
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	k, ok, ambiguous = findKeyLocked(v.keys, v.noKidCounts, kid, alg)
	if ambiguous {
		return parsedJWK{}, fmt.Errorf("%w: ambiguous signing key (missing kid with multiple %s keys)", identity.ErrUnauthenticated, alg)
	}
	if ok {
		if kid != "" {
			delete(v.badKids, kid)
		}
		return k, nil
	}
	if kid != "" {
		if len(v.badKids) >= maxNegativeKids {
			for bk, exp := range v.badKids {
				if !now.Before(exp) {
					delete(v.badKids, bk)
				}
			}
			if len(v.badKids) >= maxNegativeKids {
				clear(v.badKids)
			}
		}
		v.badKids[kid] = now.Add(negativeKidTTL)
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
			if nVal.BitLen() < minRSABitLen {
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
	clear(v.badKids)
	v.fetchedAt = v.now()
	v.mu.Unlock()
	return nil
}
