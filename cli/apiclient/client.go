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

// Package apiclient is the kpctl client for the kp-apiserver semantic API.
//
// It depends only on cli/ui, so both the root command and its subcommands can
// use it without an import cycle.
package apiclient

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"io"
	"net"
	"net/http"
	"net/url"
	stdpath "path"
	"strings"
	"time"

	"github.com/scclabs/kubeport/cli/ui"
	domainv1 "github.com/scclabs/kubeport/pkg/domain/v1"
)

// Client calls the kp-apiserver semantic API.
type Client struct {
	ServerURL string
	APIKey    string
	Namespace string
	Workspace string
	// IdempotencyKey is sent as Idempotency-Key, which kp-apiserver honors for
	// 24h replay protection and records as an annotation on creates/applies.
	IdempotencyKey string

	http       *http.Client
	streamHTTP *http.Client
}

func newPooledTransport() *http.Transport {
	return &http.Transport{
		Proxy: http.ProxyFromEnvironment,
		DialContext: (&net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}).DialContext,
		MaxIdleConns:          64,
		MaxIdleConnsPerHost:   16,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// NewClient resolves the endpoint and credentials from flags, environment and
// the client config file, in that order.
func NewClient(a *ui.Attributes) (*Client, error) {
	cfg, err := ui.LoadConfig()
	if err != nil {
		cfg = &ui.Config{}
	}
	if _, _, err := a.ResolveContext(cfg); err != nil {
		return nil, err
	}
	serverURL, apiKey, namespace := a.Effective(cfg)
	if serverURL == "" {
		return nil, &ui.Error{
			Code:    "NO_SERVER_URL",
			Message: "no kp-apiserver endpoint configured",
			Hint:    "run `kpctl auth login --server https://api.example.com` or set " + ui.EnvServer,
		}
	}
	tr := newPooledTransport()
	return &Client{
		ServerURL:      strings.TrimRight(serverURL, "/"),
		APIKey:         apiKey,
		Namespace:      namespace,
		Workspace:      namespace,
		IdempotencyKey: a.IdempotencyKey,
		http:           &http.Client{Transport: tr, Timeout: 60 * time.Second},
		streamHTTP:     &http.Client{Transport: tr},
	}, nil
}

func (c *Client) httpClient() *http.Client {
	if c != nil && c.http != nil {
		return c.http
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c *Client) streamClient() *http.Client {
	if c != nil && c.streamHTTP != nil {
		return c.streamHTTP
	}
	if c != nil && c.http != nil {
		return &http.Client{Transport: c.http.Transport}
	}
	return &http.Client{}
}

// TargetNamespace returns the client's effective target namespace.
func (c *Client) TargetNamespace() string {
	if c == nil {
		return ""
	}
	if c.Namespace != "" {
		return c.Namespace
	}
	return c.Workspace
}

// URLPrefix returns `/v1/namespaces/<ns>` when a namespace is active, else `/v1`.
func (c *Client) URLPrefix() string {
	if ns := c.TargetNamespace(); ns != "" {
		return "/v1/namespaces/" + url.PathEscape(ns)
	}
	return "/v1"
}

// NamespacedPath builds `/v1/namespaces/<ns>/<segments...>` when namespaced is true
// and a target namespace is configured, or `/v1/<segments...>` otherwise.
func (c *Client) NamespacedPath(namespaced bool, segments ...string) string {
	clean := make([]string, 0, len(segments))
	for _, s := range segments {
		if s == "" {
			continue
		}
		clean = append(clean, url.PathEscape(s))
	}
	base := "/v1"
	if namespaced {
		base = c.URLPrefix()
	}
	if len(clean) == 0 {
		return base
	}
	return base + "/" + stdpath.Join(clean...)
}

// DoRaw sends raw bytes (such as application/yaml) and decodes JSON into out.
func (c *Client) DoRaw(ctx context.Context, method, reqPath string, rawBody []byte, contentType string, out any) error {
	var reader io.Reader
	if rawBody != nil {
		reader = bytes.NewReader(rawBody)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.ServerURL+reqPath, reader)
	if err != nil {
		return &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	c.decorate(req)

	hc := c.httpClient()
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		hc = c.streamClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return &ui.Error{
			Code:      "SERVER_UNREACHABLE",
			Message:   err.Error(),
			Hint:      "check VPN / DNS for " + c.ServerURL,
			Retryable: true,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
	}
	if resp.StatusCode >= 300 {
		var apiErr ui.Error
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Code != "" {
			return &apiErr
		}
		return &ui.Error{
			Code:      "HTTP_" + strings.ReplaceAll(resp.Status, " ", "_"),
			Message:   strings.TrimSpace(string(raw)),
			Retryable: resp.StatusCode >= 500,
		}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &ui.Error{Code: "DECODE_FAILED", Message: err.Error()}
	}
	return nil
}

// Do performs one API call, decoding into out and mapping failures to *ui.Error.
func (c *Client) Do(ctx context.Context, method, reqPath string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return &ui.Error{Code: "ENCODE_FAILED", Message: err.Error()}
		}
		reader = bytes.NewReader(raw)
	}

	req, err := http.NewRequestWithContext(ctx, method, c.ServerURL+reqPath, reader)
	if err != nil {
		return &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	c.decorate(req)

	hc := c.httpClient()
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		hc = c.streamClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return &ui.Error{
			Code:      "SERVER_UNREACHABLE",
			Message:   err.Error(),
			Hint:      "check VPN / DNS for " + c.ServerURL,
			Retryable: true,
		}
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		return &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
	}

	if resp.StatusCode >= 300 {
		var apiErr ui.Error
		if json.Unmarshal(raw, &apiErr) == nil && apiErr.Code != "" {
			return &apiErr
		}
		return &ui.Error{
			Code:      "HTTP_" + strings.ReplaceAll(resp.Status, " ", "_"),
			Message:   strings.TrimSpace(string(raw)),
			Retryable: resp.StatusCode >= 500,
		}
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return &ui.Error{Code: "DECODE_FAILED", Message: err.Error()}
	}
	return nil
}

// Get is a convenience wrapper for GET requests.
func (c *Client) Get(ctx context.Context, reqPath string, out any) error {
	return c.Do(ctx, http.MethodGet, reqPath, nil, out)
}

// Post is a convenience wrapper for POST requests.
func (c *Client) Post(ctx context.Context, reqPath string, body, out any) error {
	return c.Do(ctx, http.MethodPost, reqPath, body, out)
}

// Patch is a convenience wrapper for PATCH requests.
func (c *Client) Patch(ctx context.Context, reqPath string, body, out any) error {
	return c.Do(ctx, http.MethodPatch, reqPath, body, out)
}

// Put is a convenience wrapper for PUT requests.
func (c *Client) Put(ctx context.Context, reqPath string, body, out any) error {
	return c.Do(ctx, http.MethodPut, reqPath, body, out)
}

// Delete is a convenience wrapper for DELETE requests.
func (c *Client) Delete(ctx context.Context, reqPath string, out any) error {
	return c.Do(ctx, http.MethodDelete, reqPath, nil, out)
}

// FileSession requests a short-lived Ed25519 STS WebDAV session for the active namespace.
func (c *Client) FileSession(ctx context.Context, scope string, ttlSeconds int64) (*domainv1.FileSessionResponse, error) {
	reqBody := domainv1.FileSessionRequest{Scope: scope, TTLSeconds: ttlSeconds}
	var out domainv1.FileSessionResponse
	if err := c.Post(ctx, c.NamespacedPath(true, "volumes:file-session"), reqBody, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// WebDAVList lists files/directories under remotePath on FileServer using STS bearer auth.
func (c *Client) WebDAVList(ctx context.Context, baseURL, stsToken, remotePath string) ([]string, error) {
	target := joinWebDAVURL(baseURL, remotePath)
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", target, http.NoBody)
	if err != nil {
		return nil, &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+stsToken)
	req.Header.Set("Depth", "1")
	hc := c.httpClient()
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		hc = c.streamClient()
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, &ui.Error{Code: "FILESERVER_UNREACHABLE", Message: err.Error(), Retryable: true}
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return nil, &ui.Error{Code: "READ_FAILED", Message: err.Error(), Retryable: true}
	}
	if resp.StatusCode >= 300 {
		return nil, &ui.Error{Code: "FILESERVER_ERROR", Message: strings.TrimSpace(string(raw))}
	}
	var multi struct {
		Responses []struct {
			Href string `xml:"href"`
		} `xml:"response"`
	}
	if xml.Unmarshal(raw, &multi) == nil && len(multi.Responses) > 0 {
		out := make([]string, 0, len(multi.Responses))
		for _, r := range multi.Responses {
			out = append(out, r.Href)
		}
		return out, nil
	}
	return []string{strings.TrimSpace(string(raw))}, nil
}

// WebDAVUpload uploads a stream to remotePath on FileServer using STS bearer auth.
func (c *Client) WebDAVUpload(ctx context.Context, baseURL, stsToken, remotePath string, body io.Reader) error {
	target := joinWebDAVURL(baseURL, remotePath)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, target, body)
	if err != nil {
		return &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+stsToken)
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return &ui.Error{Code: "FILESERVER_UNREACHABLE", Message: err.Error(), Retryable: true}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return &ui.Error{Code: "FILESERVER_ERROR", Message: strings.TrimSpace(string(raw))}
	}
	return nil
}

// WebDAVDownload downloads remotePath from FileServer into dst using STS bearer auth.
func (c *Client) WebDAVDownload(ctx context.Context, baseURL, stsToken, remotePath string, dst io.Writer) error {
	target := joinWebDAVURL(baseURL, remotePath)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, http.NoBody)
	if err != nil {
		return &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+stsToken)
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return &ui.Error{Code: "FILESERVER_UNREACHABLE", Message: err.Error(), Retryable: true}
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode >= 300 {
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		return &ui.Error{Code: "FILESERVER_ERROR", Message: strings.TrimSpace(string(raw))}
	}
	_, err = io.Copy(dst, resp.Body)
	return err
}

func joinWebDAVURL(baseURL, remotePath string) string {
	b := strings.TrimRight(baseURL, "/")
	p := strings.TrimLeft(remotePath, "/")
	if p == "" {
		return b + "/"
	}
	trailingSlash := strings.HasSuffix(p, "/")
	parts := strings.Split(p, "/")
	escaped := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" {
			continue
		}
		escaped = append(escaped, url.PathEscape(seg))
	}
	if len(escaped) == 0 {
		return b + "/"
	}
	out := b + "/" + strings.Join(escaped, "/")
	if trailingSlash {
		out += "/"
	}
	return out
}

// Stream performs a request whose response is consumed as a byte stream.
//
// Do reads at most 32 MiB and decodes JSON, which is right for every semantic
// route and wrong for a file: a multi-terabyte read must reach disk as it
// arrives, never through the client's heap. The caller closes the response.
// The http.Client carries no timeout for the same reason — a long download is
// progress, not a hang — so cancellation comes from ctx.
func (c *Client) Stream(ctx context.Context, method, reqPath string, body io.Reader, contentType string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.ServerURL+reqPath, body)
	if err != nil {
		return nil, &ui.Error{Code: "BAD_REQUEST", Message: err.Error()}
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	c.decorate(req)
	resp, err := c.streamClient().Do(req)
	if err != nil {
		return nil, &ui.Error{
			Code:      "SERVER_UNREACHABLE",
			Message:   err.Error(),
			Hint:      "check VPN / DNS for " + c.ServerURL,
			Retryable: true,
		}
	}
	if resp.StatusCode < 300 {
		return resp, nil
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	var apiErr ui.Error
	if json.Unmarshal(raw, &apiErr) == nil && apiErr.Code != "" {
		return nil, &apiErr
	}
	return nil, &ui.Error{
		Code:      "HTTP_" + strings.ReplaceAll(resp.Status, " ", "_"),
		Message:   strings.TrimSpace(string(raw)),
		Retryable: resp.StatusCode >= 500,
	}
}

// decorate applies the endpoint, credential and scoping headers every request
// carries. It exists so the streamed path and the JSON path cannot drift on
// which identity they present.
func (c *Client) decorate(req *http.Request) {
	if c.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.APIKey)
	}
	if ns := c.TargetNamespace(); ns != "" {
		req.Header.Set("X-Kubeport-Namespace", ns)
		req.Header.Set("X-Kubeport-Workspace", ns)
	}
	if c.IdempotencyKey != "" {
		req.Header.Set("Idempotency-Key", c.IdempotencyKey)
	}
}
