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

// Package imagehelper is the code behind cmd/image-helper: the three build
// modes BuildKit cannot express (snapshot, import, commit) and the registry
// half they share.
//
// It is a library rather than a pile of code in main so the parts that are
// easy to get wrong — the manifest shape, the digest convention, reading a
// docker config — are unit-testable without a registry or a filesystem.
package imagehelper

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Media types of the OCI image index the helper writes.
const (
	MediaTypeManifest       = "application/vnd.oci.image.manifest.v1+json"
	MediaTypeDockerManifest = "application/vnd.docker.distribution.manifest.v2+json"
	MediaTypeConfig         = "application/vnd.oci.image.config.v1+json"
	MediaTypeLayerGzip      = "application/vnd.oci.image.layer.v1.tar+gzip"
	MediaTypeDockerConfig   = "application/vnd.docker.container.image.v1+json"
)

// Ref is a parsed image reference: registry/repository:tag.
type Ref struct {
	Registry string
	Repo     string
	Tag      string
}

// ParseRef splits an image reference.
//
// A bare name with no slash is a Docker Hub official image only in docker's
// own rules; here every reference the platform produces names a registry,
// because the helper always pushes to Harbor or GHCR. A reference without a
// dot in its first segment is treated as Docker Hub, which keeps `ubuntu:22.04`
// from being read as a registry named "ubuntu".
func ParseRef(s string) (Ref, error) {
	if s == "" {
		return Ref{}, fmt.Errorf("empty image reference")
	}
	ref := Ref{Registry: "docker.io", Tag: "latest"}
	rest := s
	if i := strings.Index(rest, "/"); i > 0 && (strings.Contains(rest[:i], ".") || strings.Contains(rest[:i], ":") || rest[:i] == "localhost") {
		ref.Registry = rest[:i]
		rest = rest[i+1:]
	}
	if i := strings.LastIndex(rest, ":"); i > strings.LastIndex(rest, "/") {
		ref.Tag = rest[i+1:]
		rest = rest[:i]
	}
	if rest == "" {
		return Ref{}, fmt.Errorf("image reference %q has no repository", s)
	}
	ref.Repo = rest
	return ref, nil
}

// String renders the reference back.
func (r Ref) String() string { return r.Registry + "/" + r.Repo + ":" + r.Tag }

// Name is the path the registry API addresses.
func (r Ref) Name() string { return r.Repo }

// Descriptor is an OCI content descriptor.
type Descriptor struct {
	MediaType string `json:"mediaType"`
	Digest    string `json:"digest"`
	Size      int64  `json:"size"`
}

// Manifest is the OCI image manifest the helper pushes.
type Manifest struct {
	SchemaVersion int          `json:"schemaVersion"`
	MediaType     string       `json:"mediaType"`
	Config        Descriptor   `json:"config"`
	Layers        []Descriptor `json:"layers"`
}

// ConfigBlob is the image config: enough for a runtime to know the platform,
// the command and the rootfs diff ids. Anything richer (history, labels) is
// the caller's business and is passed through.
type ConfigBlob struct {
	Architecture string    `json:"architecture"`
	OS           string    `json:"os"`
	Config       ImageCfg  `json:"config"`
	RootFS       RootFS    `json:"rootfs"`
	History      []History `json:"history,omitempty"`
}

// ImageCfg is the runtime configuration.
type ImageCfg struct {
	Env        []string `json:"Env,omitempty"`
	Entrypoint []string `json:"Entrypoint,omitempty"`
	Cmd        []string `json:"Cmd,omitempty"`
	WorkingDir string   `json:"WorkingDir,omitempty"`
	User       string   `json:"User,omitempty"`
}

// RootFS is the layer chain.
type RootFS struct {
	Type    string   `json:"type"`
	DiffIDs []string `json:"diff_ids"`
}

// History is one build step.
type History struct {
	CreatedBy  string `json:"created_by,omitempty"`
	Comment    string `json:"comment,omitempty"`
	EmptyLayer bool   `json:"empty_layer,omitempty"`
}

// Digest returns "sha256:<hex>" for a byte slice.
func Digest(b []byte) Descriptor {
	sum := sha256.Sum256(b)
	return Descriptor{Digest: "sha256:" + hex.EncodeToString(sum[:]), Size: int64(len(b))}
}

// Credential is a registry login.
type Credential struct {
	Username string
	Password string
}

// CredentialFromEnv resolves the registry login the same way the builder pod
// is given it: KP_REGISTRY_USER / KP_REGISTRY_PASSWORD, else the docker config
// the tenant pull secret is mounted as.
func CredentialFromEnv(registry string) (Credential, error) {
	if u, p := os.Getenv("KP_REGISTRY_USER"), os.Getenv("KP_REGISTRY_PASSWORD"); u != "" && p != "" {
		return Credential{Username: u, Password: p}, nil
	}
	path := os.Getenv("DOCKER_CONFIG")
	if path == "" {
		home, _ := os.UserHomeDir()
		path = filepath.Join(home, ".docker")
	}
	raw, err := os.ReadFile(filepath.Join(path, "config.json"))
	if err != nil {
		return Credential{}, fmt.Errorf("no registry credential: set KP_REGISTRY_USER/KP_REGISTRY_PASSWORD or mount a docker config (%w)", err)
	}
	return credentialFromDockerConfig(raw, registry)
}

// credentialFromDockerConfig reads one auth entry.
//
// The "auth" field is base64(user:password), which is what every docker login
// writes; the explicit username/password fields are newer and may be present
// instead.
func credentialFromDockerConfig(raw []byte, registry string) (Credential, error) {
	var cfg struct {
		Auths map[string]struct {
			Auth     string `json:"auth"`
			Username string `json:"username"`
			Password string `json:"password"`
		} `json:"auths"`
	}
	if err := json.Unmarshal(raw, &cfg); err != nil {
		return Credential{}, fmt.Errorf("parse docker config: %w", err)
	}
	for host, entry := range cfg.Auths {
		if host != registry && !strings.HasSuffix(host, "/"+registry) && !strings.HasPrefix(registry, host) {
			continue
		}
		if entry.Username != "" || entry.Password != "" {
			return Credential{Username: entry.Username, Password: entry.Password}, nil
		}
		dec, err := base64.StdEncoding.DecodeString(entry.Auth)
		if err != nil {
			return Credential{}, fmt.Errorf("docker config entry for %s: %w", host, err)
		}
		user, pass, ok := strings.Cut(string(dec), ":")
		if !ok {
			return Credential{}, fmt.Errorf("docker config entry for %s is not user:password", host)
		}
		return Credential{Username: user, Password: pass}, nil
	}
	return Credential{}, fmt.Errorf("no credential for registry %s in the docker config", registry)
}

// Client talks to one registry's OCI Distribution API.
type Client struct {
	Ref  Ref
	Cred Credential
	HTTP *http.Client

	token string
}

// NewClient builds a registry client.
func NewClient(ref Ref, cred Credential) *Client {
	return &Client{Ref: ref, Cred: cred, HTTP: &http.Client{Timeout: 5 * time.Minute}}
}

// plaintextRegistries is the set of hosts that speak plain HTTP.
//
// Loopback is implicit: a development registry on 127.0.0.1 cannot have a
// certificate anyone trusts. Anything else has to be named explicitly by the
// operator (see SetPlaintextRegistries), because defaulting a registry host to
// HTTP would silently downgrade every push to a real registry.
var plaintextRegistries []string

// SetPlaintextRegistries names the registry hosts to talk to over HTTP.
func SetPlaintextRegistries(hosts []string) {
	for i := range hosts {
		hosts[i] = strings.TrimSpace(hosts[i])
	}
	plaintextRegistries = hosts
}

// PlaintextHosts returns the hosts this process speaks HTTP to.
//
// Exported for error messages: when a push fails for want of a credential, the
// first question is what the helper was told about the target's scheme, and the
// answer has to come from the process that failed rather than from whoever
// edited the deployment.
func PlaintextHosts() []string {
	return append([]string(nil), plaintextRegistries...)
}

func (c *Client) scheme() string { return Scheme(c.Ref.Registry) }

// Scheme reports the scheme a client uses for host.
//
// Exported so a caller can say which one it took: a push that failed against a
// registry speaking the other protocol reads as an auth or connectivity
// problem, and the scheme it actually used is the first thing to rule out.
func Scheme(host string) string {
	if IsPlaintext(host) {
		return "http"
	}
	return "https"
}

// IsPlaintext reports whether host is spoken to over HTTP.
//
// It answers the same question scheme does, for callers that must decide
// something else about the registry — a plaintext registry is almost always a
// local or in-cluster one, which commonly serves anonymously.
func IsPlaintext(host string) bool {
	if strings.HasPrefix(host, "localhost") || strings.Contains(host, "127.0.0.1") {
		return true
	}
	for _, h := range plaintextRegistries {
		if h != "" && h == host {
			return true
		}
	}
	return false
}

// authenticate performs the bearer-token handshake.
//
// Registries answer 401 with a WWW-Authenticate challenge naming the token
// service; asking that service for a scoped token is the only way to push.
// Basic auth alone works on some registries but not Harbor's token auth.
func (c *Client) authenticate(ctx context.Context, scope string) error {
	if c.Cred.Username == "" {
		return nil // anonymous: let the registry decide
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		c.scheme()+"://"+c.Ref.Registry+"/v2/", http.NoBody)
	if err != nil {
		return err
	}
	req.SetBasicAuth(c.Cred.Username, c.Cred.Password)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		// No challenge means the registry accepts basic auth directly.
		return nil
	}
	challenge := resp.Header.Get("WWW-Authenticate")
	realm, params := parseChallenge(challenge)
	if realm == "" {
		return fmt.Errorf("registry %s demanded auth without a realm: %s", c.Ref.Registry, challenge)
	}
	u, err := url.Parse(realm)
	if err != nil {
		return err
	}
	if err := c.validateTokenRealm(u); err != nil {
		return err
	}
	q := u.Query()
	q.Set("scope", scope)
	if svc, ok := params["service"]; ok {
		q.Set("service", svc)
	}
	u.RawQuery = q.Encode()
	tokReq, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), http.NoBody)
	if err != nil {
		return err
	}
	tokReq.SetBasicAuth(c.Cred.Username, c.Cred.Password)
	tokResp, err := c.HTTP.Do(tokReq)
	if err != nil {
		return err
	}
	defer func() { _ = tokResp.Body.Close() }()
	if tokResp.StatusCode < 200 || tokResp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(tokResp.Body, 512))
		return fmt.Errorf("registry %s auth token request failed: %s: %s", c.Ref.Registry, tokResp.Status, strings.TrimSpace(string(msg)))
	}
	var body struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(tokResp.Body).Decode(&body); err != nil {
		return fmt.Errorf("decode token response: %w", err)
	}
	c.token = body.Token
	if c.token == "" {
		c.token = body.AccessToken
	}
	if c.token == "" {
		return fmt.Errorf("registry %s returned no token", c.Ref.Registry)
	}
	return nil
}

func (c *Client) validateTokenRealm(u *url.URL) error {
	if u.Scheme != "https" && (u.Scheme != "http" || c.scheme() != "http") {
		return fmt.Errorf("refusing downgraded or unsupported auth realm scheme %q for registry %s", u.Scheme, c.Ref.Registry)
	}
	if u.Host == "" {
		return fmt.Errorf("registry %s returned auth realm without host", c.Ref.Registry)
	}
	if !isTrustedRealmHost(c.Ref.Registry, u.Host) {
		return fmt.Errorf("refusing to forward credentials to untrusted auth realm %q for registry %s", u.Host, c.Ref.Registry)
	}
	return nil
}

func isTrustedRealmHost(registryHost, realmHost string) bool {
	if strings.EqualFold(registryHost, realmHost) {
		return true
	}
	regName, regPort := splitHostPortLax(registryHost)
	realmName, realmPort := splitHostPortLax(realmHost)
	if strings.EqualFold(regName, realmName) {
		return regPort == "" || realmPort == "" || regPort == realmPort
	}
	lowerReg := strings.ToLower(regName)
	lowerRealm := strings.ToLower(realmName)
	if (lowerReg == "registry-1.docker.io" || lowerReg == "index.docker.io" || lowerReg == "docker.io") && lowerRealm == "auth.docker.io" {
		return true
	}
	// Permit subdomains of the same non-IP registry domain (e.g. auth.harbor.example.com).
	if net.ParseIP(regName) == nil && strings.Contains(lowerReg, ".") && strings.HasSuffix(lowerRealm, "."+lowerReg) {
		return true
	}
	return false
}

func splitHostPortLax(hostport string) (host, port string) {
	if h, p, err := net.SplitHostPort(hostport); err == nil {
		return h, p
	}
	return strings.Trim(hostport, "[]"), ""
}

// parseChallenge extracts realm and parameters from a WWW-Authenticate header.
func parseChallenge(h string) (realm string, params map[string]string) {
	params = map[string]string{}
	if i := strings.IndexByte(h, ' '); i >= 0 {
		h = h[i+1:]
	}
	for _, part := range strings.Split(h, ",") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		params[k] = strings.Trim(v, `"`)
	}
	return params["realm"], params
}

func (c *Client) do(ctx context.Context, method, path string, body []byte, contentType string) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	return c.doStream(ctx, method, path, r, int64(len(body)), contentType, "")
}

func (c *Client) doWithHeaders(ctx context.Context, method, path string, body []byte, contentType, accept string) (*http.Response, error) {
	var r io.Reader
	if body != nil {
		r = bytes.NewReader(body)
	}
	return c.doStream(ctx, method, path, r, int64(len(body)), contentType, accept)
}

func (c *Client) doStream(ctx context.Context, method, path string, body io.Reader, size int64, contentType, accept string) (*http.Response, error) {
	if body == nil {
		body = http.NoBody
	}
	req, err := http.NewRequestWithContext(ctx, method, c.scheme()+"://"+c.Ref.Registry+path, body)
	if err != nil {
		return nil, err
	}
	if size >= 0 && body != http.NoBody {
		req.ContentLength = size
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	if accept != "" {
		req.Header.Set("Accept", accept)
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	} else if c.Cred.Username != "" {
		req.SetBasicAuth(c.Cred.Username, c.Cred.Password)
	}
	return c.HTTP.Do(req)
}

// BlobExists checks whether digest is already stored in the target repository.
func (c *Client) BlobExists(ctx context.Context, digest string) (bool, error) {
	if err := c.authenticate(ctx, "repository:"+c.Ref.Name()+":pull,push"); err != nil {
		return false, err
	}
	head, err := c.do(ctx, http.MethodHead, "/v2/"+c.Ref.Name()+"/blobs/"+digest, nil, "")
	if err != nil {
		return false, err
	}
	_ = head.Body.Close()
	return head.StatusCode == http.StatusOK, nil
}

// PushBlob uploads one in-memory blob and returns its descriptor.
func (c *Client) PushBlob(ctx context.Context, mediaType string, body []byte) (Descriptor, error) {
	d := Digest(body)
	return c.PushBlobReader(ctx, mediaType, d.Digest, d.Size, func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	})
}

// PushBlobReader streams one blob with known digest and size without loading it into memory.
func (c *Client) PushBlobReader(ctx context.Context, mediaType, digest string, size int64, openBody func() (io.ReadCloser, error)) (Descriptor, error) {
	d := Descriptor{MediaType: mediaType, Digest: digest, Size: size}
	scope := "repository:" + c.Ref.Name() + ":pull,push"
	if err := c.authenticate(ctx, scope); err != nil {
		return d, err
	}
	// HEAD first: a layer that is already there (a shared base) costs nothing.
	if head, err := c.do(ctx, http.MethodHead, "/v2/"+c.Ref.Name()+"/blobs/"+d.Digest, nil, ""); err == nil {
		_ = head.Body.Close()
		if head.StatusCode == http.StatusOK {
			return d, nil
		}
	}
	start, err := c.do(ctx, http.MethodPost, "/v2/"+c.Ref.Name()+"/blobs/uploads/", nil, "")
	if err != nil {
		return d, err
	}
	_ = start.Body.Close()
	if start.StatusCode < 200 || start.StatusCode > 299 {
		return d, fmt.Errorf("start blob upload: %s", start.Status)
	}
	loc := start.Header.Get("Location")
	if loc == "" {
		return d, fmt.Errorf("start blob upload: no Location header")
	}
	u, err := url.Parse(loc)
	if err != nil {
		return d, err
	}
	baseURL := &url.URL{Scheme: c.scheme(), Host: c.Ref.Registry}
	resolved := baseURL.ResolveReference(u)
	if !strings.EqualFold(resolved.Host, c.Ref.Registry) {
		return d, fmt.Errorf("refusing cross-host blob upload Location %q for registry %s", resolved.Host, c.Ref.Registry)
	}
	q := resolved.Query()
	q.Set("digest", d.Digest)
	resolved.RawQuery = q.Encode()

	body, err := openBody()
	if err != nil {
		return d, err
	}
	defer func() { _ = body.Close() }()

	put, err := c.doStream(ctx, http.MethodPut, resolved.RequestURI(), body, size, "application/octet-stream", "")
	if err != nil {
		return d, err
	}
	defer func() { _ = put.Body.Close() }()
	if put.StatusCode < 200 || put.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(put.Body, 512))
		return d, fmt.Errorf("upload blob %s: %s: %s", d.Digest, put.Status, strings.TrimSpace(string(msg)))
	}
	return d, nil
}

// PushManifest stores a manifest and returns its descriptor.
func (c *Client) PushManifest(ctx context.Context, m *Manifest) (Descriptor, error) {
	mediaType := m.MediaType
	if mediaType == "" {
		mediaType = MediaTypeManifest
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return Descriptor{}, err
	}
	if err := c.authenticate(ctx, "repository:"+c.Ref.Name()+":pull,push"); err != nil {
		return Descriptor{}, err
	}
	resp, err := c.do(ctx, http.MethodPut, "/v2/"+c.Ref.Name()+"/manifests/"+c.Ref.Tag, raw, mediaType)
	if err != nil {
		return Descriptor{}, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return Descriptor{}, fmt.Errorf("push manifest: %s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	d := Digest(raw)
	d.MediaType = mediaType
	if hdr := resp.Header.Get("Docker-Content-Digest"); hdr != "" {
		d.Digest = hdr
	}
	return d, nil
}

// PullManifest fetches a manifest by tag, returning both the decoded form and
// the raw bytes.
func (c *Client) PullManifest(ctx context.Context, tag string) (Manifest, []byte, error) {
	var m Manifest
	if err := c.authenticate(ctx, "repository:"+c.Ref.Name()+":pull"); err != nil {
		return m, nil, err
	}
	resp, err := c.doWithHeaders(ctx, http.MethodGet, "/v2/"+c.Ref.Name()+"/manifests/"+tag, nil, "",
		MediaTypeManifest+", "+MediaTypeDockerManifest)
	if err != nil {
		return m, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return m, nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return m, raw, fmt.Errorf("pull manifest %s: %s: %s", tag, resp.Status, strings.TrimSpace(string(raw)))
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return m, raw, fmt.Errorf("decode manifest %s: %w", tag, err)
	}
	return m, raw, nil
}

// OpenBlob streams one blob from the registry without buffering it in memory.
// Caller must close the returned ReadCloser.
func (c *Client) OpenBlob(ctx context.Context, digest string) (io.ReadCloser, int64, error) {
	if err := c.authenticate(ctx, "repository:"+c.Ref.Name()+":pull"); err != nil {
		return nil, 0, err
	}
	resp, err := c.do(ctx, http.MethodGet, "/v2/"+c.Ref.Name()+"/blobs/"+digest, nil, "")
	if err != nil {
		return nil, 0, err
	}
	if resp.StatusCode != http.StatusOK {
		_ = resp.Body.Close()
		return nil, 0, fmt.Errorf("get blob %s: %s", digest, resp.Status)
	}
	return resp.Body, resp.ContentLength, nil
}

// GetBlob fetches one blob into memory.
func (c *Client) GetBlob(ctx context.Context, digest string) ([]byte, error) {
	rc, _, err := c.OpenBlob(ctx, digest)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rc.Close() }()
	return io.ReadAll(rc)
}

// DiffIDsFromConfig reads rootfs.diff_ids out of a config blob.
func DiffIDsFromConfig(cfg []byte) []string {
	var c ConfigBlob
	if err := json.Unmarshal(cfg, &c); err != nil {
		return nil
	}
	return c.RootFS.DiffIDs
}

// DigestFromMetadata reads the digest buildctl writes into its metadata file.
//
// buildctl writes {"containerimage.digest":"sha256:..."} under the exporter
// name; the helper only needs the digest, and a missing one is an empty string
// rather than an error because the image is already pushed by then.
func DigestFromMetadata(raw []byte) string {
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return ""
	}
	// BuildKit's metadata carries several digests — the image, its config, and
	// one per layer — and only the first names what was actually pushed. Read
	// it by name; the fallback walks the remaining keys in sorted order so the
	// answer cannot depend on Go's map iteration order, which would otherwise
	// report a config digest as the image digest on some runs and not others.
	if s, ok := m[metadataImageDigest].(string); ok && strings.HasPrefix(s, "sha256:") {
		return s
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		if k != metadataImageDigest && strings.HasSuffix(k, "digest") {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		if s, ok := m[k].(string); ok && strings.HasPrefix(s, "sha256:") {
			return s
		}
	}
	return ""
}

// metadataImageDigest is the key BuildKit writes for the pushed manifest.
const metadataImageDigest = "containerimage.digest"

// BuildConfig renders the image config for a finished layer set.
//
// Architecture and OS come from KP_BUILD_PLATFORM when the build asked for one
// and from the helper's own runtime otherwise: a config that claims amd64 for
// a layer built on arm64 pulls and then fails with an exec format error, which
// is the most confusing possible symptom.
func BuildConfig(layer []byte, diffIDs []string, comment string, ref Ref) ([]byte, error) {
	return BuildConfigFromBase(nil, layer, diffIDs, comment, ref)
}

// BuildConfigFromBase renders the image config while preserving runtime config
// (Env, Entrypoint, Cmd, WorkingDir, User) and history from baseCfg when present.
func BuildConfigFromBase(baseCfg, _ []byte, diffIDs []string, comment string, ref Ref) ([]byte, error) {
	cfg := ConfigBlob{
		Architecture: "amd64",
		OS:           "linux",
		Config: ImageCfg{
			Cmd:        []string{"/bin/sh"},
			WorkingDir: "/",
		},
	}
	if len(baseCfg) > 0 {
		var parsed ConfigBlob
		if err := json.Unmarshal(baseCfg, &parsed); err == nil {
			if parsed.Architecture != "" {
				cfg.Architecture = parsed.Architecture
			}
			if parsed.OS != "" {
				cfg.OS = parsed.OS
			}
			cfg.Config = parsed.Config
			cfg.History = append([]History(nil), parsed.History...)
		}
	}
	if p := os.Getenv("KP_BUILD_PLATFORM"); p != "" {
		if o, a, ok := strings.Cut(p, "/"); ok {
			cfg.Architecture, cfg.OS = a, o
		} else {
			cfg.Architecture = p
		}
	}
	cfg.RootFS = RootFS{Type: "layers", DiffIDs: diffIDs}
	cfg.History = append(cfg.History, History{CreatedBy: "kubeport image-helper", Comment: comment})
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, fmt.Errorf("encode config for %s: %w", ref, err)
	}
	return raw, nil
}
