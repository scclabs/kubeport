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

// OIDC SSO for the console.
//
// Authorization Code with PKCE. The ID token is validated against the
// provider's JWKS (signature, issuer, audience, expiry) and its claims become
// the same *identity.Principal a password login produces, so cluster RBAC
// does not know or care which route a caller took.
//
// Deliberately stdlib-only: the flow is discovery + two HTTP calls + one JWKS
// verification, and a dependency that grows its own opinion about claims
// handling would be more code to audit than it saves.

package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/scclabs/kubeport/pkg/identity"
)

// ErrOIDCUnavailable means the API server was not configured with a provider.
var ErrOIDCUnavailable = errors.New("auth: OIDC is not configured")

// OIDCOptions configures single sign-on.
type OIDCOptions struct {
	// Issuer is the provider's issuer URL, e.g. https://login.example.com/oauth2.
	Issuer string
	// ClientID and ClientSecret identify this API server at the provider.
	ClientID     string
	ClientSecret string
	// RedirectURL is where the provider sends the browser back; it must be
	// registered with the provider and usually ends at
	// /api/v1/auth/oidc/callback on the API server's external URL.
	RedirectURL string
	// ConsoleURL is where a finished login lands. The session token is passed
	// in the fragment, which the browser does not send to any server.
	ConsoleURL string
	// Scopes are requested in addition to openid. Default: profile email.
	Scopes []string
}

type discovery struct {
	AuthorizationEndpoint string `json:"authorization_endpoint"`
	TokenEndpoint         string `json:"token_endpoint"`
	JWKSURI               string `json:"jwks_uri"`
	Issuer                string `json:"issuer"`
}

type oidcProvider struct {
	opts   OIDCOptions
	mu     sync.Mutex
	doc    *discovery
	keys   map[string]*rsa.PublicKey
	jwksAt time.Time
	until  time.Time
	// pending holds the PKCE verifier for each in-flight login, keyed by the
	// state parameter. Delete-on-read makes a replayed state useless.
	pending map[string]pendingLogin
	client  *http.Client
}

const (
	jwksRefreshCooldown  = 30 * time.Second
	maxPendingOIDCStates = 4096
)

type pendingLogin struct {
	verifier string
	expires  time.Time
}

func newOIDC(opts *OIDCOptions) *oidcProvider {
	if len(opts.Scopes) == 0 {
		opts.Scopes = []string{"openid", "profile", "email"}
	}
	return &oidcProvider{
		opts:    *opts,
		pending: map[string]pendingLogin{},
		client:  &http.Client{Timeout: 15 * time.Second},
	}
}

// Start builds the provider URL to redirect the browser to.
func (o *oidcProvider) Start(now time.Time) (string, error) {
	doc, err := o.discover(now)
	if err != nil {
		return "", err
	}
	state, err := randomToken()
	if err != nil {
		return "", err
	}
	verifier, err := randomToken()
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256([]byte(verifier))
	u, err := url.Parse(doc.AuthorizationEndpoint)
	if err != nil {
		return "", fmt.Errorf("auth: provider authorization endpoint: %w", err)
	}
	q := u.Query()
	q.Set("response_type", "code")
	q.Set("client_id", o.opts.ClientID)
	q.Set("redirect_uri", o.opts.RedirectURL)
	q.Set("scope", strings.Join(o.opts.Scopes, " "))
	q.Set("state", state)
	q.Set("code_challenge", base64.RawURLEncoding.EncodeToString(sum[:]))
	q.Set("code_challenge_method", "S256")
	u.RawQuery = q.Encode()

	o.mu.Lock()
	for k, p := range o.pending {
		if now.After(p.expires) {
			delete(o.pending, k)
		}
	}
	for len(o.pending) >= maxPendingOIDCStates {
		var oldestKey string
		var oldestExp time.Time
		for k, p := range o.pending {
			if oldestKey == "" || p.expires.Before(oldestExp) {
				oldestKey = k
				oldestExp = p.expires
			}
		}
		if oldestKey == "" {
			break
		}
		delete(o.pending, oldestKey)
	}
	o.pending[state] = pendingLogin{verifier: verifier, expires: now.Add(10 * time.Minute)}
	o.mu.Unlock()
	return u.String(), nil
}

// Finish validates the callback and resolves the caller's claims.
func (o *oidcProvider) Finish(state, code string, now time.Time) (*PrincipalClaims, error) {
	if state == "" || code == "" {
		return nil, errors.New("auth: the provider callback is missing state or code")
	}
	o.mu.Lock()
	p, ok := o.pending[state]
	delete(o.pending, state)
	o.mu.Unlock()
	if !ok || now.After(p.expires) {
		return nil, errors.New("auth: unknown or expired login state; start the sign-in again")
	}

	doc, err := o.discover(now)
	if err != nil {
		return nil, err
	}
	form := url.Values{}
	form.Set("grant_type", "authorization_code")
	form.Set("code", code)
	form.Set("redirect_uri", o.opts.RedirectURL)
	form.Set("client_id", o.opts.ClientID)
	form.Set("code_verifier", p.verifier)
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost,
		doc.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if o.opts.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(o.opts.ClientID), url.QueryEscape(o.opts.ClientSecret))
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("auth: exchange code: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("auth: provider rejected the code exchange (%s)", resp.Status)
	}
	var tok struct {
		IDToken string `json:"id_token"`
	}
	if err := json.Unmarshal(raw, &tok); err != nil || tok.IDToken == "" {
		return nil, errors.New("auth: the provider returned no id_token; the openid scope must be granted")
	}
	return o.verify(tok.IDToken, doc, now)
}

// PrincipalClaims is what a verified ID token says about the caller.
type PrincipalClaims struct {
	// Name is "user@tenant", derived from preferred_username, email, or sub.
	Name string
	// Groups and Workspaces are optional scope restrictions a provider may add;
	// absence means the same as on an account: unrestricted.
	Groups     []string
	Workspaces []string
}

// verify checks the ID token signature and the standard claims.
func (o *oidcProvider) verify(token string, doc *discovery, now time.Time) (*PrincipalClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return nil, errors.New("auth: the id_token is not a JWS")
	}
	header, err := decodeSegment(parts[0])
	if err != nil {
		return nil, err
	}
	var hdr struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(header, &hdr); err != nil {
		return nil, errors.New("auth: unreadable id_token header")
	}
	// Only RSA: accepting "none" or an HMAC alg here is the classic OIDC
	// confusion bug, and telling the provider which algorithms we honour is
	// part of being a correct client.
	if hdr.Alg != "RS256" {
		return nil, fmt.Errorf("auth: id_token alg %q is not accepted (RS256 only)", hdr.Alg)
	}
	key, err := o.key(hdr.Kid, doc, now)
	if err != nil {
		return nil, err
	}
	sig, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, errors.New("auth: unreadable id_token signature")
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], sig); err != nil {
		return nil, errors.New("auth: id_token signature did not verify")
	}

	payload, err := decodeSegment(parts[1])
	if err != nil {
		return nil, err
	}
	var claims struct {
		Issuer   string          `json:"iss"`
		Audience json.RawMessage `json:"aud"`
		Expiry   int64           `json:"exp"`
		Subject  string          `json:"sub"`
		User     string          `json:"preferred_username"`
		Email    string          `json:"email"`
		Tenant   string          `json:"tenant"`
		Groups   []string        `json:"groups"`
		Scope    struct {
			Workspaces []string `json:"workspaces"`
		} `json:"kubeport"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return nil, errors.New("auth: unreadable id_token claims")
	}
	if claims.Issuer != doc.Issuer {
		return nil, fmt.Errorf("auth: id_token issuer %q does not match the configured provider", claims.Issuer)
	}
	if !audienceMatches(claims.Audience, o.opts.ClientID) {
		return nil, errors.New("auth: id_token was issued for another client")
	}
	if claims.Expiry <= 0 {
		return nil, errors.New("auth: id_token is missing a valid exp claim")
	}
	if now.After(time.Unix(claims.Expiry, 0)) {
		return nil, errors.New("auth: id_token has expired")
	}

	user := firstNonEmpty(claims.User, claims.Email, claims.Subject)
	tenant := firstNonEmpty(claims.Tenant, tenantFromEmail(claims.Email))
	if user == "" || tenant == "" {
		return nil, errors.New("auth: the id_token names no user or tenant; " +
			"configure a tenant claim or use email-shaped logins")
	}
	// The identity the cluster sees is "{user}@{tenant}", so a claim carrying the
	// tenant already would double it.
	name := strings.TrimSuffix(user, "@"+tenant)
	return &PrincipalClaims{
		Name:       strings.ToLower(name + "@" + tenant),
		Groups:     claims.Groups,
		Workspaces: claims.Scope.Workspaces,
	}, nil
}

// discover fetches (and caches for an hour) the provider's endpoints.
func (o *oidcProvider) discover(now time.Time) (*discovery, error) {
	o.mu.Lock()
	if o.doc != nil && now.Before(o.until) {
		doc := o.doc
		o.mu.Unlock()
		return doc, nil
	}
	o.mu.Unlock()

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet,
		strings.TrimRight(o.opts.Issuer, "/")+"/.well-known/openid-configuration", http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("auth: reach the OIDC issuer: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("auth: OIDC discovery at %s answered %s", o.opts.Issuer, resp.Status)
	}
	var doc discovery
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, fmt.Errorf("auth: decode OIDC discovery: %w", err)
	}
	if doc.AuthorizationEndpoint == "" || doc.TokenEndpoint == "" || doc.JWKSURI == "" {
		return nil, errors.New("auth: the OIDC discovery document is missing an endpoint")
	}
	o.mu.Lock()
	o.doc, o.until = &doc, now.Add(time.Hour)
	o.mu.Unlock()
	return &doc, nil
}

// key resolves a signing key by kid, refreshing the JWKS when an unknown kid
// appears (subject to a short cooldown so an attacker cannot force a JWKS
// fetch storm with forged kids).
func (o *oidcProvider) key(kid string, doc *discovery, now time.Time) (*rsa.PublicKey, error) {
	o.mu.Lock()
	if k, ok := o.keys[kid]; ok {
		o.mu.Unlock()
		return k, nil
	}
	recentlyFetched := len(o.keys) > 0 && !o.jwksAt.IsZero() && now.Sub(o.jwksAt) < jwksRefreshCooldown
	o.mu.Unlock()
	if recentlyFetched {
		return nil, fmt.Errorf("auth: the id_token names an unknown signing key %q", kid)
	}

	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, doc.JWKSURI, http.NoBody)
	if err != nil {
		return nil, err
	}
	resp, err := o.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("auth: fetch the OIDC signing keys: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("auth: OIDC JWKS endpoint answered %s", resp.Status)
	}
	var jwks struct {
		Keys []struct {
			Kid string `json:"kid"`
			Kty string `json:"kty"`
			N   string `json:"n"`
			E   string `json:"e"`
		} `json:"keys"`
	}
	if err := json.Unmarshal(raw, &jwks); err != nil {
		return nil, fmt.Errorf("auth: decode the OIDC JWKS: %w", err)
	}
	keys := map[string]*rsa.PublicKey{}
	for _, k := range jwks.Keys {
		if k.Kty != "RSA" || k.N == "" || k.E == "" {
			continue
		}
		n, err := base64.RawURLEncoding.DecodeString(k.N)
		if err != nil {
			continue
		}
		e, err := base64.RawURLEncoding.DecodeString(k.E)
		if err != nil {
			continue
		}
		expBig := new(big.Int).SetBytes(e)
		if !expBig.IsInt64() {
			continue
		}
		exp := expBig.Int64()
		if exp < 3 || exp > 1<<31-1 {
			continue
		}
		keys[k.Kid] = &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(exp)}
	}
	o.mu.Lock()
	o.keys = keys
	o.jwksAt = now
	o.mu.Unlock()
	if k, ok := keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("auth: the provider published no RSA key %q", kid)
}

// SessionForOIDC mints a session from verified claims.
func (st *Store) SessionForOIDC(c *PrincipalClaims) (string, *identity.Principal, time.Time, error) {
	groups := make([]string, 0, len(c.Groups)+1)
	for _, g := range c.Groups {
		if strings.HasPrefix(g, "system:") || strings.HasPrefix(g, "kp:workspace:") {
			continue
		}
		groups = append(groups, g)
	}
	if !slices.Contains(groups, identity.GroupPlatformAdmin) && !slices.Contains(groups, identity.GroupUser) {
		groups = append(groups, identity.GroupUser)
	}
	p := &identity.Principal{User: "", KeyID: "", Groups: groups, Workspaces: c.Workspaces}
	user, tenant, _ := strings.Cut(c.Name, "@")
	p.User, p.KeyID = user, tenant
	return st.issueFor(p)
}

// issueFor mints a session for an arbitrary principal (an SSO login has no
// Account to point at).
func (st *Store) issueFor(p *identity.Principal) (string, *identity.Principal, time.Time, error) {
	if st.sessions == nil {
		return "", nil, time.Time{}, ErrNoStore
	}
	token, expires, err := st.sessions.issuePrincipal(p, time.Now())
	if err != nil {
		return "", nil, time.Time{}, err
	}
	return token, p, expires, nil
}

func decodeSegment(seg string) ([]byte, error) {
	b, err := base64.RawURLEncoding.DecodeString(seg)
	if err != nil {
		return nil, errors.New("auth: the id_token is not base64url")
	}
	return b, nil
}

func randomToken() (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw), nil
}

func audienceMatches(raw json.RawMessage, clientID string) bool {
	var one string
	if err := json.Unmarshal(raw, &one); err == nil {
		return one == clientID
	}
	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return false
	}
	for _, a := range many {
		if a == clientID {
			return true
		}
	}
	return false
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if v != "" {
			return v
		}
	}
	return ""
}

// tenantFromEmail takes the domain of an email as the tenant, which is the
// convention the rest of the platform already uses for "user@tenant".
func tenantFromEmail(email string) string {
	_, domain, ok := strings.Cut(email, "@")
	if !ok {
		return ""
	}
	return domain
}
